package azure

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

// changes lists the requests that could have changed something.
func changes(az *fakeazure.Azure) []string {
	return slices.DeleteFunc(az.Requests(), func(r string) bool { return strings.HasPrefix(r, "GET ") || strings.Contains(r, "ResourceGraph") })
}

func sameProperties(t *testing.T, got Item, want Properties) {
	t.Helper()
	same := func(a, b *time.Time) bool { return a == nil && b == nil || a != nil && b != nil && a.Equal(*b) }
	if got.Enabled != want.Enabled || got.ContentType != want.ContentType || !maps.Equal(got.Tags, want.Tags) || !same(got.Expires, want.Expires) || !same(got.NotBefore, want.NotBefore) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestCreateSecret(t *testing.T) {
	later := t0.AddDate(1, 0, 0)
	for name, p := range map[string]Properties{
		"plain":      {Enabled: true, Tags: map[string]string{}},
		"everything": {Enabled: false, NotBefore: &t0, Expires: &later, ContentType: "text/plain", Tags: map[string]string{"team": "payments", "empty": ""}},
	} {
		client, _ := connect(fakeazure.New(vault("myvault")))
		// Line breaks and other characters arrive as they are.
		value := "käse\n\t\"<&>\x00  "
		made, err := client.CreateSecret(t.Context(), "myvault", name, value, p)
		if err != nil {
			t.Fatal(err)
		}
		if made.Name != name || made.Version == "" || made.Created.IsZero() {
			t.Errorf("got %+v", made)
		}
		sameProperties(t, made, p)
		items := all(t, client, "myvault", Secret)
		if len(items) != 1 {
			t.Fatalf("the vault has %d secrets", len(items))
		}
		sameProperties(t, items[0], p)
		if p.Enabled {
			if got, err := client.SecretValue(t.Context(), "myvault", name, made.Version); err != nil || got.Reveal() != value {
				t.Errorf("got %q, %v", got.Reveal(), err)
			}
		}
	}
}

// Key Vault would add a version to a secret that is there already, and everybody
// who uses the secret would get the new value.
func TestCreateSecretLeavesOthersAlone(t *testing.T) {
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("db-password"), secret("off", &fakeazure.Version{Value: "x", Disabled: true})}
	az := fakeazure.New(v)
	client, _ := connect(az)
	for _, name := range []string{"db-password", "DB-Password", "off"} {
		_, err := client.CreateSecret(t.Context(), "myvault", name, "new", Properties{Enabled: true})
		if p := Explain(err); p == nil || p.Reason != Exists || !strings.Contains(p.Message, name) {
			t.Errorf("%s: got %+v", name, p)
		}
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
}

// Key Vault may send empty pages before the one that holds something.
func TestCreateSecretLooksAtEveryPage(t *testing.T) {
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("a")}
	az := fakeazure.New(v)
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.URL.Query().Has("$skiptoken") {
			return false
		}
		_, _ = w.Write([]byte(`{"value":[],"nextLink":"https://myvault.vault.azure.net:443/secrets/a/versions?api-version=2025-07-01&$skiptoken=0"}`))
		return true
	}
	client, _ := connect(az)
	_, err := client.CreateSecret(t.Context(), "myvault", "a", "new", Properties{Enabled: true})
	if p := Explain(err); p == nil || p.Reason != Exists {
		t.Errorf("got %+v", p)
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
}

// Azure could say "not found" as well as send an empty list.
func TestCreateSecretAfterNotFound(t *testing.T) {
	az := fakeazure.New(vault("myvault"))
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.Method != http.MethodGet {
			return false
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"SecretNotFound","message":"not here"}}`))
		return true
	}
	client, _ := connect(az)
	if _, err := client.CreateSecret(t.Context(), "myvault", "a", "new", Properties{Enabled: true}); err != nil {
		t.Error(err)
	}

	// Something on the way can say that as well, in words of its own. It does not
	// know what the vault has, so the name may be taken, and nothing is written.
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("a")}
	az = fakeazure.New(v)
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.Method != http.MethodGet {
			return false
		}
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("no such page"))
		return true
	}
	client, _ = connect(az)
	if _, err := client.CreateSecret(t.Context(), "myvault", "a", "new", Properties{Enabled: true}); err == nil || len(changes(az)) != 0 || len(v.Secrets[0].Versions) != 1 {
		t.Errorf("a 404 that is not Azure's: got %v, sent %v", err, changes(az))
	}
}

// Without an answer to whether the name is taken, nothing is written.
func TestCreateSecretNeedsToKnow(t *testing.T) {
	for _, refuse := range []string{fakeazure.NoRole, fakeazure.NoPolicy, fakeazure.Firewall} {
		v := vault("myvault")
		v.Refuse = refuse
		az := fakeazure.New(v)
		client, _ := connect(az)
		if _, err := client.CreateSecret(t.Context(), "myvault", "a", "new", Properties{Enabled: true}); err == nil {
			t.Errorf("%s: no error", refuse)
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("%s: sent %v", refuse, c)
		}
	}
}

// Azure answers with a list, which is empty where the name has no secret, and
// every entry of it says which secret it is about. An answer without a list,
// or with an entry that nobody can read, does not say that the name is free:
// it is not Azure's, or not all of it. A new secret would become a version of
// the secret that has the name, and everything that reads that one would get
// the new value. A copy looks at the vault that it goes to in the same way.
func TestCreateSecretNeedsAListToKnowThatTheNameIsFree(t *testing.T) {
	creates := map[string]func(*Client) error{
		"a new secret": func(c *Client) error {
			_, err := c.CreateSecret(t.Context(), "myvault", "a", "new", Properties{Enabled: true})
			return err
		},
		"a copy": func(c *Client) error {
			_, err := c.CopySecret(t.Context(), "myvault", "from", "myvault", "a")
			return err
		},
	}
	for how, create := range creates {
		for _, body := range []string{``, `{}`, `null`, `[]`, `{"value":null}`, `{"value":{}}`, `{"value":[null]}`, `{"value":[{}]}`, `{"value":[{"attributes":{"enabled":true}}]}`, `{"value":[{"id":"a"}]}`, `{"nextLink":null}`} {
			v := vault("myvault")
			v.Secrets = []*fakeazure.Object{secret("a"), secret("from")}
			az := fakeazure.New(v)
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("Authorization") == "" || r.URL.Path != "/secrets/a/versions" {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
				return true
			}
			client, _ := connect(az)
			if p := Explain(create(client)); p == nil || p.Reason == Exists || p.Reason == Unsure {
				t.Errorf("%s, %s: got %+v", how, body, p)
			}
			if c := changes(az); len(c) != 0 || len(v.Secrets[0].Versions) != 1 {
				t.Errorf("%s, %s: sent %v", how, body, c)
			}
		}

		// An empty list is Azure's word that the name is free.
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{secret("from")}
		az := fakeazure.New(v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != "/secrets/a/versions" {
				return false
			}
			_, _ = w.Write([]byte(`{"value":[],"nextLink":null}`))
			return true
		}
		client, _ := connect(az)
		if err := create(client); err != nil || len(changes(az)) != 1 {
			t.Errorf("%s, an empty list: got %v, sent %v", how, err, changes(az))
		}
	}
}

// The secrets of a vault are read before some of them change, and before
// others are made next to them. Azure answers with a list, an empty one for a
// vault without secrets, and every entry of it says which secret it is about.
// An answer without a list, or with an entry that nobody can read, does not
// say what the vault has: every name would look free there, and every secret
// as if the vault did not have it. That goes for each page of the list.
func TestAListForAChangeNeedsToBeAList(t *testing.T) {
	full := func() *fakeazure.Vault {
		v := vault("myvault")
		for range 30 {
			v.Secrets = append(v.Secrets, secret("s-"+fakeazure.VersionID()))
		}
		return v
	}
	for _, body := range []string{``, `{}`, `null`, `[]`, `{"value":null}`, `{"value":{}}`, `{"value":[null]}`, `{"value":[{}]}`, `{"value":[{"attributes":{"enabled":true}}]}`, `{"value":[{"id":"a"}]}`, `{"nextLink":null}`} {
		for page, from := range map[string]string{"the first page": "", "a later page": "25"} {
			az := fakeazure.New(full())
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("Authorization") == "" || r.URL.Path != "/secrets" || r.URL.Query().Get("$skiptoken") != from {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
				return true
			}
			client, _ := connect(az)
			got, err := client.Secrets(t.Context(), "myvault")
			if p := Explain(err); p == nil || p.Reason == NotFound || got != nil {
				t.Errorf("%s, %s: got %d secrets, %+v", page, body, len(got), p)
			}
		}
	}

	// A list is Azure's word for what the vault has, also if it is empty.
	for name, tt := range map[string]struct {
		vault *fakeazure.Vault
		want  int
	}{"a vault with secrets": {full(), 30}, "a vault without": {vault("myvault"), 0}} {
		client, _ := connect(fakeazure.New(tt.vault))
		if got, err := client.Secrets(t.Context(), "myvault"); err != nil || len(got) != tt.want {
			t.Errorf("%s: got %d secrets, %v", name, len(got), err)
		}
	}
}

// Each page of that list has two minutes, and says whether more follow. A list
// that goes on and on would keep the change that waits for it for as long as
// pages come, and nobody can give up on such a change. So the list has an end:
// after more pages than any vault has secrets for, nothing is changed.
func TestAListOfSecretsThatDoesNotEnd(t *testing.T) {
	az := fakeazure.New(vault("myvault"))
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	pages := 0
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.URL.Path != "/secrets" {
			return false
		}
		if pages++; pages > maxSecretPages+10 {
			giveUp() // or the test would not end either
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"value":[{"id":"https://myvault.vault.azure.net/secrets/s","attributes":{"enabled":true}}],"nextLink":"https://myvault.vault.azure.net/secrets?api-version=7.5&$skiptoken=1"}`))
		return true
	}
	client, _ := connect(az)
	got, err := client.Secrets(ctx, "myvault")
	if p := Explain(err); got != nil || p == nil || p.Reason != Other || p.Message != "the list of the secrets of myvault did not end, so nothing was changed" || pages != maxSecretPages {
		t.Errorf("got %d secrets and %+v after %d pages", len(got), p, pages)
	}
}

// The list of what is deleted in a vault has pages as well, and an end in the
// same way: after more pages than any vault keeps deleted things for, it is
// an error for whoever reads it, which says that the list did not end and, to
// what is about to change something, that nothing was changed.
func TestAListOfDeletedThingsThatDoesNotEnd(t *testing.T) {
	for name, tt := range map[string]struct {
		kind Kind
		read func(context.Context) context.Context
		says string
	}{
		"secrets, for the window":  {Secret, func(ctx context.Context) context.Context { return ctx }, "the list of the deleted secrets of myvault did not end"},
		"secrets, for a change":    {Secret, ForChange, "the list of the deleted secrets of myvault did not end, so nothing was changed"},
		"keys, for a change":       {Key, ForChange, "the list of the deleted keys of myvault did not end, so nothing was changed"},
		"certificates, for a look": {Certificate, func(ctx context.Context) context.Context { return ctx }, "the list of the deleted certificates of myvault did not end"},
	} {
		az := fakeazure.New(vault("myvault"))
		ctx, giveUp := context.WithCancel(t.Context())
		pages, path := 0, "/deleted"+string(tt.kind)+"s"
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != path {
				return false
			}
			if pages++; pages > maxDeletedPages+10 {
				giveUp() // or the test would not end either
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"value":[],"nextLink":"https://myvault.vault.azure.net` + path + `?api-version=7.5&$skiptoken=1"}`))
			return true
		}
		client, _ := connect(az)
		got, err := client.DeletedItems(tt.read(ctx), "myvault", tt.kind)
		if p := Explain(err); got != nil || p == nil || p.Reason != Other || p.Message != tt.says || !Endless(err) || pages != maxDeletedPages {
			t.Errorf("%s: got %d things and %+v after %d pages", name, len(got), p, pages)
		}
		giveUp()
	}
	// No other error is that of a list without an end.
	if Endless(errLate) || Endless(nil) || Endless(context.Canceled) {
		t.Error("another error passes for it")
	}
}

// The versions of a secret, a key or a certificate come in pages as well,
// and that list has an end in the same way: after more pages than anything
// has versions for, it is an error for whoever reads it, and nothing is
// changed.
func TestAListOfVersionsThatDoesNotEnd(t *testing.T) {
	for name, tt := range map[string]struct {
		kind Kind
		read func(context.Context, *Client) ([]Item, error)
		says string
	}{
		"of a secret, for the window": {Secret, func(ctx context.Context, c *Client) ([]Item, error) { return c.Versions(ctx, "myvault", Secret, "a") }, "the list of the versions of a did not end"},
		"of a secret, for a change": {Secret, func(ctx context.Context, c *Client) ([]Item, error) {
			return nil, c.Changeable(ctx, "myvault", "a")
		}, "the list of the versions of a did not end, so nothing was changed"},
		"of a key, for a deletion": {Key, func(ctx context.Context, c *Client) ([]Item, error) {
			_, err := c.DeletableKey(ctx, "myvault", "a")
			return nil, err
		}, "the list of the versions of a did not end, so nothing was changed"},
		"of a certificate, for a deletion": {Certificate, func(ctx context.Context, c *Client) ([]Item, error) {
			_, err := c.DeletableCertificate(ctx, "myvault", "a")
			return nil, err
		}, "the list of the versions of a did not end, so nothing was changed"},
	} {
		az := fakeazure.New(vault("myvault"))
		ctx, giveUp := context.WithCancel(t.Context())
		pages, path := 0, "/"+string(tt.kind)+"s/a/versions"
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != path {
				return false
			}
			if pages++; pages > maxVersionPages+10 {
				giveUp() // or the test would not end either
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"value":[],"nextLink":"https://myvault.vault.azure.net` + path + `?api-version=7.5&$skiptoken=1"}`))
			return true
		}
		client, _ := connect(az)
		got, err := tt.read(ctx, client)
		if p := Explain(err); got != nil || p == nil || p.Reason != Other || p.Message != tt.says || pages != maxVersionPages {
			t.Errorf("%s: got %d versions and %+v after %d pages", name, len(got), p, pages)
		}
		giveUp()
	}
}

// The end of those lists is for one that goes on and on. A list that has as
// many pages as it may have, and says with the last one that none follows, is
// read as a whole: the limit takes no page away from it.
func TestAListThatEndsOnItsLastPageIsRead(t *testing.T) {
	az := fakeazure.New(vault("myvault"))
	vaults, secrets, deleted, versions := 0, 0, 0, 0
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Header.Get("Authorization") != "" && r.URL.Path == "/secrets/a/versions":
			more := `,"nextLink":"https://myvault.vault.azure.net/secrets/a/versions?api-version=7.5&$skiptoken=1"`
			if versions++; versions == maxVersionPages {
				more = ""
			}
			_, _ = w.Write([]byte(fmt.Sprintf(`{"value":[{"id":"https://myvault.vault.azure.net/secrets/a/%032x","attributes":{"enabled":true}}]%s}`, versions, more)))
		case r.Header.Get("Authorization") != "" && r.URL.Path == "/deletedsecrets":
			more := `,"nextLink":"https://myvault.vault.azure.net/deletedsecrets?api-version=7.5&$skiptoken=1"`
			if deleted++; deleted == maxDeletedPages {
				more = ""
			}
			_, _ = w.Write([]byte(`{"value":[{"id":"https://myvault.vault.azure.net/secrets/d` + strconv.Itoa(deleted) + `","recoveryId":"https://myvault.vault.azure.net/deletedsecrets/d` + strconv.Itoa(deleted) + `"}]` + more + `}`))
		case strings.Contains(r.URL.Path, "ResourceGraph"):
			more := `,"$skipToken":"more"`
			if vaults++; vaults == maxVaultPages {
				more = ""
			}
			_, _ = w.Write([]byte(`{"totalRecords":1,"count":1,"data":[{"name":"vault` + strconv.Itoa(vaults) + `"}]` + more + `}`))
		case r.Header.Get("Authorization") != "" && r.URL.Path == "/secrets":
			more := `,"nextLink":"https://myvault.vault.azure.net/secrets?api-version=7.5&$skiptoken=1"`
			if secrets++; secrets == maxSecretPages {
				more = ""
			}
			_, _ = w.Write([]byte(`{"value":[{"id":"https://myvault.vault.azure.net/secrets/s` + strconv.Itoa(secrets) + `","attributes":{"enabled":true}}]` + more + `}`))
		default:
			return false
		}
		return true
	}
	client, _ := connect(az)
	for what, ctx := range map[string]context.Context{"for the window": t.Context(), "for a change": ForChange(t.Context())} {
		vaults = 0
		if got, err := client.Vaults(ctx); err != nil || len(got) != maxVaultPages || vaults != maxVaultPages {
			t.Errorf("%s: got %d vaults and %v after %d pages", what, len(got), err, vaults)
		}
	}
	if got, err := client.Secrets(t.Context(), "myvault"); err != nil || len(got) != maxSecretPages || secrets != maxSecretPages {
		t.Errorf("got %d secrets and %v after %d pages", len(got), err, secrets)
	}
	if got, err := client.DeletedItems(ForChange(t.Context()), "myvault", Secret); err != nil || len(got) != maxDeletedPages || deleted != maxDeletedPages {
		t.Errorf("got %d deleted secrets and %v after %d pages", len(got), err, deleted)
	}
	if got, err := client.allVersions(t.Context(), "myvault", Secret, "a"); err != nil || len(got) != maxVersionPages || versions != maxVersionPages {
		t.Errorf("got %d versions and %v after %d pages", len(got), err, versions)
	}
}

// What changes or deletes a secret, a key or a certificate looks at its
// versions first, and what brings something back or purges it looks at the
// deleted things of its kind. Each goes by what the list has and by what it
// does not have: a version that is missing can be the current one, or the one
// that says that the thing belongs to a certificate. Azure answers with a
// list, and every entry of it says what it is about. An answer without a list,
// or with an entry that nobody can read, is not Azure's or not all of it. So
// nothing is changed then, and the error says so and does not say that the
// thing is gone. That goes for each page of the list.
func TestALookBeforeAChangeNeedsToBeAList(t *testing.T) {
	const version = "11111111111111111111111111111111"
	on := Properties{Enabled: true}
	item := func(_ Item, err error) error { return err }
	// now is for a look that nothing has to come before.
	now := func(do func(*Client) error) func(*Client, func()) error {
		return func(c *Client, odd func()) error {
			odd()
			return do(c)
		}
	}
	versions := func(name string) string {
		return "what came back for the versions of " + name + " is not a list as Azure sends it, so nothing was changed"
	}
	deleted := func(kind Kind) string {
		return "what came back for the deleted " + string(kind) + "s of myvault is not a list as Azure sends it, so nothing was changed"
	}
	looks := map[string]struct {
		list string // the list that it reads
		says string
		do   func(c *Client, odd func()) error // from odd on, nobody can read the list
	}{
		"Changeable": {"/secrets/a/versions", versions("a"), now(func(c *Client) error { return c.Changeable(t.Context(), "myvault", "a") })},
		"AddVersion": {"/secrets/a/versions", versions("a"), now(func(c *Client) error {
			return item(c.AddVersion(t.Context(), "myvault", "a", "hunter2", on, on))
		})},
		"Older": {"/secrets/two/versions", versions("two"), now(func(c *Client) error {
			_, err := c.Older(t.Context(), "myvault", "two", version)
			return err
		})},
		"MakeCurrent": {"/secrets/two/versions", versions("two"), func(c *Client, odd func()) error {
			seen, err := c.Older(t.Context(), "myvault", "two", version)
			if err != nil {
				return err
			}
			odd()
			return item(c.MakeCurrent(t.Context(), "myvault", "two", seen))
		}},
		"UpdateSecret with tags": {"/secrets/a/versions", versions("a"), now(func(c *Client) error {
			return item(c.UpdateSecret(t.Context(), "myvault", "a", version, on, Properties{Enabled: true, Tags: map[string]string{"a": "b"}}))
		})},
		"Enable": {"/secrets/a/versions", versions("a"), now(func(c *Client) error { return c.Enable(t.Context(), "myvault", inList("a"), false) })},
		"Deletable": {"/secrets/a/versions", versions("a"), now(func(c *Client) error {
			_, err := c.Deletable(t.Context(), "myvault", "a")
			return err
		})},
		"DeleteSecret": {"/secrets/a/versions", versions("a"), now(func(c *Client) error {
			return c.DeleteSecret(t.Context(), "myvault", "a", Deletable{1, 90})
		})},
		"DeleteListed": {"/secrets/a/versions", versions("a"), now(func(c *Client) error { return c.DeleteListed(t.Context(), "myvault", inList("a")) })},
		"DeletableKey": {"/keys/k/versions", versions("k"), now(func(c *Client) error {
			_, err := c.DeletableKey(t.Context(), "myvault", "k")
			return err
		})},
		"DeleteKey": {"/keys/k/versions", versions("k"), now(func(c *Client) error { return keyChanges["DeleteKey"].do(t.Context(), c) })},
		"DeletableCertificate": {"/certificates/cert/versions", versions("cert"), now(func(c *Client) error {
			_, err := c.DeletableCertificate(t.Context(), "myvault", "cert")
			return err
		})},
		"DeleteCertificate": {"/certificates/cert/versions", versions("cert"), now(func(c *Client) error {
			return keyChanges["DeleteCertificate"].do(t.Context(), c)
		})},
		"Purge": {"/deletedsecrets", deleted(Secret), now(func(c *Client) error {
			return c.Purge(t.Context(), "myvault", Secret, "old", DeletedItem{Name: "old", Deleted: t0})
		})},
	}
	for kind, name := range map[Kind]string{Secret: "old", Key: "old-key", Certificate: "old-cert"} {
		looks["Deleted, a "+string(kind)] = struct {
			list, says string
			do         func(*Client, func()) error
		}{"/deleted" + string(kind) + "s", deleted(kind), now(func(c *Client) error {
			_, err := c.Deleted(t.Context(), "myvault", kind, name)
			return err
		})}
		looks["Purgeable, a "+string(kind)] = struct {
			list, says string
			do         func(*Client, func()) error
		}{"/deleted" + string(kind) + "s", deleted(kind), now(func(c *Client) error { return purge(t, c, kind, name) })}
	}
	// refused is what the SDK does not take for an answer at all.
	refused := []string{`[]`, `{"value":{}}`}
	bodies := []string{``, `{}`, `null`, `[]`, `{"value":null}`, `{"value":{}}`, `{"value":[null]}`, `{"value":[{}]}`, `{"value":[{"attributes":{"enabled":true}}]}`, `{"value":[{"id":"a"}]}`, `{"nextLink":null}`}
	// check has the list of a look come back as body from the page that begins
	// at from, in a vault with these things.
	check := func(name, body, from string, v *fakeazure.Vault) {
		look := looks[name]
		az := fakeazure.New(v)
		odd := false
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !odd || r.Header.Get("Authorization") == "" || r.Method != http.MethodGet || r.URL.Path != look.list || r.URL.Query().Get("$skiptoken") != from {
				return false
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
			return true
		}
		client, _ := connect(az)
		p := Explain(look.do(client, func() { odd = true }))
		if p == nil || p.Reason == NotFound || !slices.Contains(refused, body) && (p.Reason != Intercepted || p.Message != look.says) {
			t.Errorf("%s, %s from %q: got %+v", name, body, from, p)
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("%s, %s from %q: sent %v", name, body, from, c)
		}
	}
	for name := range looks {
		for _, body := range bodies {
			v := vault("myvault")
			v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: version, Value: "x"}), twice("two", version)}
			v.Deleted = []*fakeazure.Deleted{{Object: secret("old"), At: t0}}
			v.DeletedKeys = []*fakeazure.Deleted{{Object: key("old-key"), At: t0}}
			v.AddCertificate("old-cert", "old.example", t0, t0.Add(time.Hour))
			v.DeleteCertificate("old-cert", t0)
			check(name, body, "", stock(v))
		}
	}
	// A later page: the secret has more versions than a page holds, and more
	// secrets are deleted than a page holds.
	for _, name := range []string{"Changeable", "Deleted, a secret"} {
		for _, body := range bodies {
			v := vault("myvault")
			many := []*fakeazure.Version{{ID: version, Value: "x"}}
			v.Deleted = []*fakeazure.Deleted{{Object: secret("old"), At: t0}}
			for range 30 {
				many = append(many, &fakeazure.Version{Value: "x"})
				v.Deleted = append(v.Deleted, &fakeazure.Deleted{Object: secret("old-" + fakeazure.VersionID()), At: t0})
			}
			v.Secrets = []*fakeazure.Object{secret("a", many...)}
			check(name, body, "25", v)
		}
	}
}

func TestCreateSecretWithADeletedName(t *testing.T) {
	v := vault("myvault")
	v.Deleted = []*fakeazure.Deleted{{Object: secret("a")}}
	client, _ := connect(fakeazure.New(v))
	_, err := client.CreateSecret(t.Context(), "myvault", "a", "new", Properties{Enabled: true})
	if p := Explain(err); p == nil || p.Reason != Deleted || !strings.Contains(p.Message, "deleted but recoverable") {
		t.Errorf("got %+v", p)
	}
}

func TestAddVersion(t *testing.T) {
	later := t0.AddDate(1, 0, 0)
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: "11111111111111111111111111111111", Value: "old", Tags: map[string]string{"old": "tag"}, Expires: later, Created: t0, Updated: t0})}
	client, _ := connect(fakeazure.New(v))
	// Dates belong to a version, so the new one does not take them over.
	want := Properties{Enabled: true, Tags: map[string]string{"new": "tag"}}
	added, err := client.AddVersion(t.Context(), "myvault", "a", "new", Properties{Enabled: true, Expires: &later, Tags: map[string]string{"old": "tag"}}, want)
	if err != nil {
		t.Fatal(err)
	}
	sameProperties(t, added, want)
	versions, err := client.Versions(t.Context(), "myvault", Secret, "a")
	if err != nil || len(versions) != 2 || versions[0].Version != added.Version {
		t.Fatalf("got %+v, %v", versions, err)
	}
	for version, want := range map[string]string{"": "new", added.Version: "new", "11111111111111111111111111111111": "old"} {
		if got, err := client.SecretValue(t.Context(), "myvault", "a", version); err != nil || got.Reveal() != want {
			t.Errorf("version %q: got %q, %v; want %q", version, got.Reveal(), err, want)
		}
	}
}

// What belongs to a certificate gets no version from Strongroom, and none of
// its versions is changed: Azure makes them and looks after them. Changeable
// says so before anybody is asked, and AddVersion sends nothing for somebody
// who has not looked.
func TestChangeable(t *testing.T) {
	const first, now = "11111111111111111111111111111111", "33333333333333333333333333333333"
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{
		secret("a", &fakeazure.Version{ID: first, Value: "x", Created: t0}),
		secret("web", &fakeazure.Version{ID: first, Value: "x", Created: t0, Managed: true}, &fakeazure.Version{ID: now, Value: "y", Created: t0.Add(time.Hour), Managed: true}),
		secret("once-web", &fakeazure.Version{ID: first, Value: "x", Created: t0, Managed: true}, &fakeazure.Version{ID: now, Value: "y", Created: t0.Add(time.Hour)}),
		secret("now-web", &fakeazure.Version{ID: first, Value: "x", Created: t0}, &fakeazure.Version{ID: now, Value: "y", Created: t0.Add(time.Hour), Managed: true}),
	}
	az := fakeazure.New(v)
	client, _ := connect(az)
	on := Properties{Enabled: true}
	for name, tt := range map[string]struct {
		reason Reason
		says   string
	}{
		"web":      {Other, "web belongs to a certificate"},
		"once-web": {Other, "once-web belongs to a certificate"},
		"now-web":  {Other, "now-web belongs to a certificate"},
		"nothing":  {NotFound, "nothing is not in myvault"},
	} {
		if p := Explain(client.Changeable(t.Context(), "myvault", name)); p == nil || p.Reason != tt.reason || !strings.Contains(p.Message, tt.says) {
			t.Errorf("%s: got %+v", name, p)
		}
		_, err := client.AddVersion(t.Context(), "myvault", name, "new", on, on)
		if p := Explain(err); p == nil || p.Reason != tt.reason || !strings.Contains(p.Message, tt.says) {
			t.Errorf("a version for %s: got %+v", name, p)
		}
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
	if err := client.Changeable(t.Context(), "myvault", "a"); err != nil {
		t.Error(err)
	}
	if r := az.Requests(); slices.ContainsFunc(r, func(r string) bool { return !strings.HasPrefix(r, "GET ") || !strings.HasSuffix(r, "/versions") }) {
		t.Errorf("asked for %v", r)
	}
}

// An older version comes back as a copy of itself, which is then the current
// one. The versions that are there stay as they are.
func TestMakeCurrent(t *testing.T) {
	const first, second, wrong = "11111111111111111111111111111111", "22222222222222222222222222222222", "33333333333333333333333333333333"
	later := t0.AddDate(1, 0, 0)
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("a",
		&fakeazure.Version{ID: first, Value: "first\n", ContentType: "text/plain", Tags: map[string]string{"key": "1"}, NotBefore: t0, Expires: later, Created: t0, Updated: t0},
		&fakeazure.Version{ID: second, Value: "second", Created: t0.Add(time.Hour), Updated: t0.Add(time.Hour)},
		&fakeazure.Version{ID: wrong, Value: "wrong", ContentType: "application/json", Tags: map[string]string{"key": "2", "owner": "ada"}, Created: t0.Add(2 * time.Hour), Updated: t0.Add(2 * time.Hour)},
	)}
	az := fakeazure.New(v)
	client, _ := connect(az)
	seen, err := client.Older(t.Context(), "myvault", "a", first)
	if err != nil || seen.Old.Version != first || seen.Current.Version != wrong {
		t.Fatalf("got %+v, %v", seen, err)
	}
	// Nobody has said yes so far, so no value was read.
	if r := az.Requests(); slices.ContainsFunc(r, func(r string) bool { return r != "GET myvault /secrets/a/versions" }) {
		t.Errorf("asked for %v", r)
	}
	made, err := client.MakeCurrent(t.Context(), "myvault", "a", seen)
	if err != nil {
		t.Fatal(err)
	}
	if made.Name != "a" || made.Version == "" || slices.Contains([]string{first, second, wrong}, made.Version) {
		t.Errorf("got %+v", made)
	}
	sameProperties(t, made, Properties{Enabled: true, ContentType: "text/plain", Tags: map[string]string{"key": "1"}, NotBefore: &t0, Expires: &later})
	versions, err := client.Versions(t.Context(), "myvault", Secret, "a")
	if err != nil || len(versions) != 4 || versions[0].Version != made.Version {
		t.Fatalf("got %+v, %v", versions, err)
	}
	for version, want := range map[string]string{"": "first\n", made.Version: "first\n", first: "first\n", second: "second", wrong: "wrong"} {
		if got, err := client.SecretValue(t.Context(), "myvault", "a", version); err != nil || got.Reveal() != want {
			t.Errorf("version %q: got %q, %v; want %q", version, got.Reveal(), err, want)
		}
	}
	if c := changes(az); !slices.Equal(c, []string{"PUT myvault /secrets/a"}) {
		t.Errorf("sent %v", c)
	}
}

// The user has said yes to what the question told them. If the secret is not
// like that any more, somebody else may have put it right already.
func TestMakeCurrentOnlyWhatTheUserSaw(t *testing.T) {
	const first, second, wrong = "11111111111111111111111111111111", "22222222222222222222222222222222", "33333333333333333333333333333333"
	for name, tt := range map[string]struct {
		meanwhile func(*fakeazure.Vault)
		want      string // in the error, or empty if it is saved all the same
	}{
		// It can be from the second in which the current one was changed last.
		"a newer version": {func(v *fakeazure.Vault) {
			o := v.Secrets[0]
			o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Value: "right", Created: t0.Add(2 * time.Hour), Updated: t0.Add(2 * time.Hour)})
		}, "changed"},
		// Azure only tells the second in which a version was made, and lists what
		// is from the same one in an order of its own.
		"a newer version from the second of the current one": {func(v *fakeazure.Vault) {
			o := v.Secrets[0]
			o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Value: "right", Created: t0.Add(time.Hour), Updated: t0.Add(time.Hour)})
		}, "changed"},
		// Whatever its date says: it was not there when the user was asked.
		"a version that looks older than the current one": {func(v *fakeazure.Vault) {
			o := v.Secrets[0]
			o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Value: "right", Created: t0.Add(time.Minute), Updated: t0.Add(time.Minute)})
		}, "changed"},
		"another version where one was": {func(v *fakeazure.Vault) { v.Secrets[0].Versions[1].ID = fakeazure.VersionID() }, "changed"},
		"the old version has other tags": {func(v *fakeazure.Vault) {
			old := v.Secrets[0].Versions[0]
			old.Tags, old.Updated = map[string]string{"key": "9"}, t0.Add(3*time.Hour)
		}, "changed"},
		"the current version has another date": {func(v *fakeazure.Vault) {
			now := v.Secrets[0].Versions[2]
			now.Expires, now.Updated = t0.AddDate(2, 0, 0), t0.Add(3*time.Hour)
		}, "changed"},
		"the old version is switched off": {func(v *fakeazure.Vault) {
			old := v.Secrets[0].Versions[0]
			old.Disabled, old.Updated = true, t0.Add(3*time.Hour)
		}, "disabled"},
		"the secret is deleted": {func(v *fakeazure.Vault) { v.Secrets = nil }, "not in myvault"},
		// That order need not be the same the next time, and that is no change.
		"the versions from one second come in another order": {func(v *fakeazure.Vault) {
			o := v.Secrets[0]
			o.Versions[0], o.Versions[3] = o.Versions[3], o.Versions[0]
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			v := vault("myvault")
			v.Secrets = []*fakeazure.Object{secret("a",
				&fakeazure.Version{ID: first, Value: "first", Created: t0, Updated: t0},
				&fakeazure.Version{ID: second, Value: "second", Created: t0.Add(30 * time.Minute), Updated: t0.Add(30 * time.Minute)},
				&fakeazure.Version{ID: wrong, Value: "wrong", Created: t0.Add(time.Hour), Updated: t0.Add(2 * time.Hour)},
				&fakeazure.Version{Value: "from the second of the first", Created: t0, Updated: t0},
			)}
			az := fakeazure.New(v)
			client, _ := connect(az)
			seen, err := client.Older(t.Context(), "myvault", "a", first)
			if err != nil {
				t.Fatal(err)
			}
			az.Change(func() { tt.meanwhile(v) })
			_, err = client.MakeCurrent(t.Context(), "myvault", "a", seen)
			if tt.want == "" {
				if err != nil {
					t.Errorf("got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v", err)
			}
			if r := az.Requests(); slices.ContainsFunc(r, func(r string) bool { return r != "GET myvault /secrets/a/versions" }) {
				t.Errorf("asked for %v", r)
			}
		})
	}
}

// Only a version that is older than another one, and whose value Azure gives
// out, can become the current one. Azure itself makes the versions of what
// belongs to a certificate.
func TestOlder(t *testing.T) {
	const first, off, now = "11111111111111111111111111111111", "22222222222222222222222222222222", "33333333333333333333333333333333"
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{
		secret("a",
			&fakeazure.Version{ID: first, Value: "x", Created: t0},
			&fakeazure.Version{ID: off, Value: "x", Created: t0.Add(time.Hour), Disabled: true},
			&fakeazure.Version{ID: now, Value: "x", Created: t0.Add(2 * time.Hour)},
		),
		secret("alone", &fakeazure.Version{ID: first, Value: "x", Created: t0}),
		// Azure only tells the second in which a version was made. Which of two
		// from the same one is the current one, only its value would tell.
		secret("twins", &fakeazure.Version{ID: first, Value: "x", Created: t0}, &fakeazure.Version{ID: off, Value: "y", Created: t0.Add(time.Hour)}, &fakeazure.Version{ID: now, Value: "z", Created: t0.Add(time.Hour)}),
		secret("old-twins", &fakeazure.Version{ID: first, Value: "x", Created: t0}, &fakeazure.Version{ID: off, Value: "y", Created: t0}, &fakeazure.Version{ID: now, Value: "z", Created: t0.Add(time.Hour)}),
		secret("web", &fakeazure.Version{ID: first, Value: "x", Created: t0, Managed: true}, &fakeazure.Version{ID: now, Value: "y", Created: t0.Add(time.Hour), Managed: true}),
		secret("once-web", &fakeazure.Version{ID: first, Value: "x", Created: t0, Managed: true}, &fakeazure.Version{ID: now, Value: "y", Created: t0.Add(time.Hour)}),
		secret("now-web", &fakeazure.Version{ID: first, Value: "x", Created: t0}, &fakeazure.Version{ID: now, Value: "y", Created: t0.Add(time.Hour), Managed: true}),
	}
	az := fakeazure.New(v)
	client, _ := connect(az)
	for _, tt := range []struct {
		name, version string
		reason        Reason
		says          string
	}{
		{"a", now, Other, "no newer version"},
		{"a", off, Disabled, "disabled"},
		{"a", "99999999999999999999999999999999", NotFound, "a is not in myvault"},
		{"a", "", Other, "version"},
		{"nothing", first, NotFound, "nothing is not in myvault"},
		{"alone", first, Other, "no newer version"},
		{"twins", first, Other, "same second"},
		{"twins", off, Other, "same second"},
		{"twins", now, Other, "same second"},
		{"web", first, Other, "certificate"},
		{"once-web", first, Other, "certificate"},
		{"now-web", first, Other, "certificate"},
	} {
		seen, err := client.Older(t.Context(), "myvault", tt.name, tt.version)
		if p := Explain(err); p == nil || p.Reason != tt.reason || !strings.Contains(p.Message, tt.says) {
			t.Errorf("%s %s: got %+v", tt.name, tt.version, p)
		}
		// Nor is it saved for somebody who says that they have seen it like this.
		all, _ := client.Versions(t.Context(), "myvault", Secret, tt.name)
		if _, err := client.MakeCurrent(t.Context(), "myvault", tt.name, Restorable{Item{Version: tt.version}, Item{Version: now}, ids(all)}); err == nil {
			t.Errorf("%s %s: saved %+v", tt.name, tt.version, seen)
		}
	}
	// Two older ones from the same second are no trouble: the current one is clear.
	for _, version := range []string{first, off} {
		if seen, err := client.Older(t.Context(), "myvault", "old-twins", version); err != nil || seen.Old.Version != version || seen.Current.Version != now {
			t.Errorf("%s: got %+v, %v", version, seen, err)
		}
	}
	if r := az.Requests(); slices.ContainsFunc(r, func(r string) bool { return !strings.HasPrefix(r, "GET ") || !strings.HasSuffix(r, "/versions") }) {
		t.Errorf("asked for %v", r)
	}
}

// Nobody knows when a version without a date was made, so it can be the
// newest one. If it belongs to a certificate, the secret is taken for a
// certificate's, as before a deletion and a new version, and no older version
// of it becomes the current one: neither at the look before the question nor
// at the one after the yes.
func TestNoOlderVersionBesideACertificatesVersionWithoutADate(t *testing.T) {
	const one, two, three = "11111111111111111111111111111111", "22222222222222222222222222222222", "33333333333333333333333333333333"
	dated := func(seconds int64) map[string]any {
		return map[string]any{"enabled": true, "created": t0.Unix() + seconds, "updated": t0.Unix() + seconds}
	}
	for _, first := range []bool{true, false} { // whether Azure lists the one without a date first
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: one, Value: "old", Created: t0, Updated: t0}, &fakeazure.Version{ID: two, Value: "new", Created: t0.Add(5 * time.Second), Updated: t0.Add(5 * time.Second)})}
		az := fakeazure.New(v)
		certificates := false // whether the version without a date says that it belongs to a certificate
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != "/secrets/a/versions" {
				return false
			}
			const at = "https://myvault.vault.azure.net/secrets/a/"
			undated := map[string]any{"id": at + three}
			if certificates {
				undated["managed"] = true
			}
			versions := []any{map[string]any{"id": at + one, "attributes": dated(0)}, map[string]any{"id": at + two, "attributes": dated(5)}, undated}
			if first {
				slices.Reverse(versions)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"value": versions})
			return true
		}
		client, _ := connect(az)
		// As long as it is an ordinary one, the older version can become the current one.
		seen, err := client.Older(t.Context(), "myvault", "a", one)
		if err != nil || seen.Old.Version != one || seen.Current.Version != two {
			t.Fatalf("the one without a date first %t: got %+v, %v", first, seen, err)
		}
		az.Change(func() { certificates = true })
		_, look := client.Older(t.Context(), "myvault", "a", one)
		_, save := client.MakeCurrent(t.Context(), "myvault", "a", seen)
		for what, err := range map[string]error{"the look before the question": look, "the look after the yes": save} {
			if err == nil || !strings.Contains(err.Error(), "belongs to a certificate") {
				t.Errorf("the one without a date first %t, %s: got %v", first, what, err)
			}
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("the one without a date first %t: sent %v", first, c)
		}
	}
}

// "The new region needs the same secrets." A copy is a new secret in another
// vault, or under another name: the current value of the one that it is from,
// with the content type, the tags and the dates that this has. Nothing else
// changes, in neither vault.
func TestCopySecret(t *testing.T) {
	later := t0.AddDate(1, 0, 0)
	from := vault("myvault")
	from.Secrets = []*fakeazure.Object{secret("a",
		&fakeazure.Version{Value: "old", ContentType: "application/json", Tags: map[string]string{"key": "1", "team": "x"}, Created: t0, Updated: t0},
		&fakeazure.Version{Value: "now\n", ContentType: "text/plain", Tags: map[string]string{"key": "2", "owner": "ada"}, NotBefore: t0, Expires: later, Created: t0.Add(time.Hour), Updated: t0.Add(time.Hour)},
	)}
	az := fakeazure.New(from, vault("other"))
	client, _ := connect(az)
	for _, tt := range [][2]string{{"other", "a"}, {"other", "b"}, {"myvault", "a-copy"}} {
		made, err := client.CopySecret(t.Context(), "myvault", "a", tt[0], tt[1])
		if err != nil {
			t.Fatal(err)
		}
		if made.Name != tt[1] || made.Version == "" {
			t.Errorf("got %+v", made)
		}
		sameProperties(t, made, Properties{Enabled: true, ContentType: "text/plain", Tags: map[string]string{"key": "2", "owner": "ada"}, NotBefore: &t0, Expires: &later})
		if versions, err := client.Versions(t.Context(), tt[0], Secret, tt[1]); err != nil || len(versions) != 1 || versions[0].Version != made.Version {
			t.Errorf("%v has %+v, %v", tt, versions, err)
		}
		if got, err := client.SecretValue(t.Context(), tt[0], tt[1], ""); err != nil || got.Reveal() != "now\n" {
			t.Errorf("%v: got %q, %v", tt, got.Reveal(), err)
		}
	}
	if versions, err := client.Versions(t.Context(), "myvault", Secret, "a"); err != nil || len(versions) != 2 {
		t.Errorf("the secret itself has %+v, %v", versions, err)
	}
	if c := changes(az); !slices.Equal(c, []string{"PUT other /secrets/a", "PUT other /secrets/b", "PUT myvault /secrets/a-copy"}) {
		t.Errorf("sent %v", c)
	}
}

// Nothing that the other vault has is replaced. What Azure does not give out,
// and what it looks after by itself, is not copied. The error tells which of
// the two vaults has kept it from happening, and never what the secret is.
func TestCopiesThatAreNotMade(t *testing.T) {
	from, to := vault("myvault"), vault("other")
	from.Secrets = []*fakeazure.Object{
		secret("a", &fakeazure.Version{Value: "hunter2"}),
		secret("off", &fakeazure.Version{Value: "hunter2", Created: t0}, &fakeazure.Version{Value: "hunter2", Created: t0.Add(time.Hour), Disabled: true}),
		secret("web", &fakeazure.Version{Value: "hunter2", Managed: true}),
	}
	to.Secrets = []*fakeazure.Object{secret("taken")}
	to.Deleted = []*fakeazure.Deleted{{Object: secret("old")}}
	az := fakeazure.New(from, to)
	client, _ := connect(az)
	for _, tt := range []struct {
		name, to, as string
		reason       Reason
		says         string
		read         bool // whether the secret was read, so that it is up to the other vault
	}{
		{"a", "other", "taken", Exists, "other already has a secret named taken", true},
		{"a", "other", "Taken", Exists, "Taken", true},
		{"a", "myvault", "A", Exists, "myvault", true}, // onto itself
		{"a", "other", "old", Deleted, "old", true},
		{"off", "other", "off", Disabled, "disabled", false},
		{"web", "other", "web", Other, "certificate", false},
		{"nothing", "other", "nothing", NotFound, "nothing", false},
	} {
		made, err := client.CopySecret(t.Context(), "myvault", tt.name, tt.to, tt.as)
		if p := Explain(err); p == nil || p.Reason != tt.reason || !strings.Contains(p.Message, tt.says) || made.Name != "" {
			t.Errorf("%s to %s as %s: got %+v and %+v", tt.name, tt.to, tt.as, made, p)
		}
		if notRead := (*NotRead)(nil); errors.As(err, &notRead) == tt.read {
			t.Errorf("%s to %s as %s: read is not %v: %v", tt.name, tt.to, tt.as, tt.read, err)
		}
		if err == nil || strings.Contains(err.Error(), "hunter2") || strings.Contains(Explain(err).Message, "hunter2") {
			t.Errorf("%s to %s as %s: the error has the secret: %v", tt.name, tt.to, tt.as, err)
		}
	}
	// Azure itself refuses the name of a deleted secret, and says so to nobody
	// who only looks.
	if c := changes(az); !slices.Equal(c, []string{"PUT other /secrets/old"}) {
		t.Errorf("sent %v", c)
	}
	if got, err := client.SecretValue(t.Context(), "other", "taken", ""); err != nil || got.Reveal() != "value of taken" {
		t.Errorf("got %q, %v", got.Reveal(), err)
	}
	if items := all(t, client, "other", Secret); len(items) != 1 {
		t.Errorf("the other vault has %+v", items)
	}
}

// The secret is in what the one vault answers, and in what the other one does.
func TestCopyErrorsDoNotQuoteTheSecret(t *testing.T) {
	for name, odd := range map[string]func(*http.Request) bool{
		"what is read":  func(r *http.Request) bool { return r.Method == http.MethodGet && r.URL.Path == "/secrets/a/" },
		"what is saved": func(r *http.Request) bool { return r.Method != http.MethodGet },
	} {
		from := vault("myvault")
		from.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{Value: "hunter2"})}
		az := fakeazure.New(from, vault("other"))
		asked := false
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || !odd(r) {
				return false
			}
			asked = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"value":"hunter2"}`))
			return true
		}
		client, _ := connect(az)
		if _, err := client.CopySecret(t.Context(), "myvault", "a", "other", "a"); !asked || err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// A window can be open for days, and others change secrets meanwhile. What they
// did stays, unless the user has changed the same thing.
func TestChangesOfOthersStay(t *testing.T) {
	const version = "11111111111111111111111111111111"
	tags := func(tags ...string) map[string]string {
		m := map[string]string{}
		for _, t := range tags {
			name, value, _ := strings.Cut(t, "=")
			m[name] = value
		}
		return m
	}
	for name, tt := range map[string]struct {
		saw, now, to, want Properties
	}{
		"nothing changed": {
			saw:  Properties{ContentType: "text/plain", Tags: tags("team=a")},
			now:  Properties{ContentType: "application/json", Tags: tags("team=b", "owner=ada")},
			to:   Properties{ContentType: "text/plain", Tags: tags("team=a")},
			want: Properties{ContentType: "application/json", Tags: tags("team=b", "owner=ada")},
		},
		"other tags": {
			saw:  Properties{Tags: tags("team=a", "env=prod", "old=x")},
			now:  Properties{Tags: tags("team=a", "env=test", "owner=ada")},
			to:   Properties{Tags: tags("team=b", "env=prod", "new=y")},
			want: Properties{Tags: tags("team=b", "env=test", "owner=ada", "new=y")},
		},
		"the same tags": {
			saw:  Properties{Tags: tags("team=a", "env=prod")},
			now:  Properties{Tags: tags("team=c", "env=test")},
			to:   Properties{Tags: tags("team=b")},
			want: Properties{Tags: tags("team=b")},
		},
		"a tag without a value": {
			saw:  Properties{Tags: tags("a=", "b=")},
			now:  Properties{Tags: tags("a=", "b=")},
			to:   Properties{Tags: tags("a=", "c=")},
			want: Properties{Tags: tags("a=", "c=")},
		},
		"no tags any more": {
			saw:  Properties{Tags: tags("team=a")},
			to:   Properties{Tags: tags("team=a", "new=y")},
			want: Properties{Tags: tags("new=y")},
		},
		"the content type": {
			saw:  Properties{ContentType: "text/plain"},
			now:  Properties{ContentType: "application/json"},
			to:   Properties{ContentType: "text/html"},
			want: Properties{ContentType: "text/html", Tags: tags()},
		},
	} {
		t.Run(name, func(t *testing.T) {
			tt.saw.Enabled, tt.to.Enabled, tt.want.Enabled = true, true, true
			for how, save := range map[string]func(*Client) (Item, error){
				"edited": func(c *Client) (Item, error) {
					return c.UpdateSecret(t.Context(), "myvault", "a", version, tt.saw, tt.to)
				},
				"added": func(c *Client) (Item, error) { return c.AddVersion(t.Context(), "myvault", "a", "new", tt.saw, tt.to) },
			} {
				v := vault("myvault")
				v.Secrets = []*fakeazure.Object{secret("a",
					&fakeazure.Version{ID: "00000000000000000000000000000000", Value: "older", ContentType: "older", Tags: tags("older=x"), Created: t0},
					&fakeazure.Version{ID: version, Value: "old", ContentType: tt.now.ContentType, Tags: tt.now.Tags, Created: t0.Add(time.Hour)},
				)}
				client, _ := connect(fakeazure.New(v))
				got, err := save(client)
				if err != nil {
					t.Fatalf("%s: %v", how, err)
				}
				if got.ContentType != tt.want.ContentType || !maps.Equal(got.Tags, tt.want.Tags) {
					t.Errorf("%s: got %q %v, want %q %v", how, got.ContentType, got.Tags, tt.want.ContentType, tt.want.Tags)
				}
			}
		})
	}
}

// Key Vault would create a secret that somebody has deleted once more.
func TestChangesNeedWhatTheyChange(t *testing.T) {
	const version = "11111111111111111111111111111111"
	with := Properties{Enabled: true, Tags: map[string]string{"a": "b"}}
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("other", &fakeazure.Version{ID: version})}
	az := fakeazure.New(v)
	client, _ := connect(az)
	_, err1 := client.AddVersion(t.Context(), "myvault", "a", "new", Properties{Enabled: true}, with)
	_, err2 := client.UpdateSecret(t.Context(), "myvault", "a", version, Properties{Enabled: true}, with)
	_, err3 := client.UpdateSecret(t.Context(), "myvault", "other", "22222222222222222222222222222222", Properties{Enabled: true}, with)
	for i, err := range []error{err1, err2, err3} {
		if p := Explain(err); p == nil || p.Reason != NotFound {
			t.Errorf("%d: got %+v", i+1, p)
		}
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
}

// Somebody else may be changing the same secret, so only what the user has
// changed goes to Azure.
func TestUpdateSecret(t *testing.T) {
	const version = "11111111111111111111111111111111"
	later := t0.AddDate(1, 0, 0)
	before := Properties{Enabled: true, NotBefore: &t0, Expires: &later, ContentType: "text/plain", Tags: map[string]string{"team": "payments"}}
	with := func(change func(*Properties)) Properties {
		p := before
		change(&p)
		return p
	}
	next := later.AddDate(1, 0, 0)
	for name, tt := range map[string]struct {
		to   Properties
		sent string
	}{
		"nothing":               {before, `{}`},
		"switched off":          {with(func(p *Properties) { p.Enabled = false }), `{"attributes":{"enabled":false}}`},
		"another expiry date":   {with(func(p *Properties) { p.Expires = &next }), `{"attributes":{"exp":1830395045}}`},
		"the same date, copied": {with(func(p *Properties) { p.Expires = new(later.Local()) }), `{}`},
		"no expiry date":        {with(func(p *Properties) { p.Expires = nil }), `{"attributes":{"exp":null}}`},
		"no dates":              {with(func(p *Properties) { p.Expires, p.NotBefore = nil, nil }), `{"attributes":{"exp":null,"nbf":null}}`},
		"another content type":  {with(func(p *Properties) { p.ContentType = "application/json" }), `{"contentType":"application/json"}`},
		"no content type":       {with(func(p *Properties) { p.ContentType = "" }), `{"contentType":""}`},
		"another tag":           {with(func(p *Properties) { p.Tags = map[string]string{"team": "payments", "env": "prod"} }), `{"tags":{"env":"prod","team":"payments"}}`},
		"no tags":               {with(func(p *Properties) { p.Tags = nil }), `{"tags":{}}`},
	} {
		t.Run(name, func(t *testing.T) {
			v := vault("myvault")
			v.Secrets = []*fakeazure.Object{secret("a",
				&fakeazure.Version{ID: version, Value: "old", ContentType: "text/plain", NotBefore: t0, Expires: later, Tags: map[string]string{"team": "payments"}},
				&fakeazure.Version{ID: "22222222222222222222222222222222", Value: "current"},
			)}
			az := fakeazure.New(v)
			var sent []byte
			az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPatch && r.Header.Get("Authorization") != "" {
					sent, _ = io.ReadAll(r.Body)
					r.Body = io.NopCloser(bytes.NewReader(sent))
				}
				return false
			}
			client, _ := connect(az)
			got, err := client.UpdateSecret(t.Context(), "myvault", "a", version, before, tt.to)
			if err != nil {
				t.Fatal(err)
			}
			if got.Name != "a" || got.Version != version {
				t.Errorf("got %+v", got)
			}
			sameProperties(t, got, tt.to)
			var a, b any
			if json.Unmarshal(sent, &a) != nil || json.Unmarshal([]byte(tt.sent), &b) != nil {
				t.Fatalf("sent %s", sent)
			}
			if a, b := must(json.Marshal(a)), must(json.Marshal(b)); !bytes.Equal(a, b) {
				t.Errorf("sent %s, want %s", a, b)
			}
			if got, err := client.SecretValue(t.Context(), "myvault", "a", ""); err != nil || got.Reveal() != "current" {
				t.Errorf("the current version is now %q, %v", got.Reveal(), err)
			}
		})
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// Microsoft does not say whether a date can be removed. Nobody should believe
// that a secret no longer expires when it does.
func TestUpdateSecretNoticesDatesThatStay(t *testing.T) {
	const version = "11111111111111111111111111111111"
	later := t0.AddDate(1, 0, 0)
	for name, from := range map[string]Properties{"expiry": {Enabled: true, Expires: &later}, "start": {Enabled: true, NotBefore: &t0}} {
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: version, Value: "x", Expires: value(from.Expires), NotBefore: value(from.NotBefore)})}
		az := fakeazure.New(v)
		az.KeepDates = true
		client, _ := connect(az)
		if _, err := client.UpdateSecret(t.Context(), "myvault", "a", version, from, Properties{Enabled: true}); err == nil || !strings.Contains(err.Error(), "kept") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// Between looking and saving, somebody may have added a version. Only the one
// on the screen may change.
func TestUpdateSecretNeedsAVersion(t *testing.T) {
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("a")}
	az := fakeazure.New(v)
	client, _ := connect(az)
	if _, err := client.UpdateSecret(t.Context(), "myvault", "a", "", Properties{Enabled: true}, Properties{}); err == nil {
		t.Error("no error")
	}
	if len(az.Requests()) != 0 {
		t.Errorf("sent %v", az.Requests())
	}
}

// "Switch these off." Whoever does that to several secrets has no version on
// the screen. It is the current version of each that is switched, the other
// versions stay as they are, and nothing else about the secret is sent: what
// somebody else changes at the same time stays.
func TestEnable(t *testing.T) {
	const current = "22222222222222222222222222222222"
	later := t0.AddDate(1, 0, 0)
	a := secret("a")
	a.Versions = nil
	for i := range 30 { // more than a page of them
		a.Versions = append(a.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Value: "old", Created: t0.Add(time.Duration(i) * time.Minute)})
	}
	now := &fakeazure.Version{ID: current, Value: "new", Created: t0.Add(time.Hour), ContentType: "text/plain", NotBefore: t0, Expires: later, Tags: map[string]string{"team": "payments"}}
	a.Versions = append(a.Versions[:12:12], append([]*fakeazure.Version{now}, a.Versions[12:]...)...) // wherever Azure lists it
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{a}
	az := fakeazure.New(v)
	var sent []string
	az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPatch && r.Header.Get("Authorization") != "" {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			sent = append(sent, r.URL.Path+" "+string(body))
			// Somebody else changes it at the same moment. The fake is locked while it asks.
			now.ContentType, now.Tags = "application/json", map[string]string{"team": "payments", "owner": "ada"}
		}
		return false
	}
	client, _ := connect(az)
	for _, on := range []bool{false, true} {
		// A list of the vault has what the newest version says.
		seen := must(client.Versions(t.Context(), "myvault", Secret, "a"))[0]
		if err := client.Enable(t.Context(), "myvault", seen, on); err != nil {
			t.Fatalf("%v: %v", on, err)
		}
		versions, err := client.Versions(t.Context(), "myvault", Secret, "a")
		if err != nil || len(versions) != 31 || versions[0].Version != current {
			t.Fatalf("%v: got %+v, %v", on, versions, err)
		}
		sameProperties(t, versions[0], Properties{Enabled: on, NotBefore: &t0, Expires: &later, ContentType: "application/json", Tags: map[string]string{"team": "payments", "owner": "ada"}})
		if slices.ContainsFunc(versions[1:], func(i Item) bool { return !i.Enabled }) {
			t.Errorf("%v: an older version is switched off", on)
		}
	}
	if want := []string{
		"/secrets/a/" + current + ` {"attributes":{"enabled":false}}`,
		"/secrets/a/" + current + ` {"attributes":{"enabled":true}}`,
	}; !slices.Equal(sent, want) {
		t.Errorf("sent %q, want %q", sent, want)
	}
}

// Nothing is sent for a secret that is switched as wanted already, nor for
// one that belongs to a certificate. If the two newest versions are from the
// same second, only a value would tell which of them is the current one, and
// switching the other would look as if it had worked. Whoever switches several
// can tell each of the three from trouble, and goes on with the next secret.
func TestEnableLeavesOthersAlone(t *testing.T) {
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{
		secret("on"), secret("off", &fakeazure.Version{Value: "x", Disabled: true}),
		secret("web", &fakeazure.Version{Value: "x", Managed: true}),
		secret("twins", &fakeazure.Version{Value: "x", Created: t0}, &fakeazure.Version{Value: "y", Created: t0}, &fakeazure.Version{Value: "z", Created: t0.Add(-time.Hour)}),
	}
	az := fakeazure.New(v)
	client, _ := connect(az)
	for name, tt := range map[string]struct {
		secret string
		on     bool
		want   NotChanged
	}{
		"on already":          {"on", true, NotChanged{Already: true}},
		"off already":         {"off", false, NotChanged{Already: true}},
		"a certificate's":     {"web", false, NotChanged{Managed: true}},
		"two newest versions": {"twins", false, NotChanged{Tied: true}},
	} {
		var stays *NotChanged
		if err := client.Enable(t.Context(), "myvault", inList(tt.secret), tt.on); !errors.As(err, &stays) || *stays != (NotChanged{stays.Err, tt.want.Managed, tt.want.Already, tt.want.Meanwhile, tt.want.Tied}) {
			t.Errorf("%s: got %v", name, err)
		} else if tt.want.Tied && !strings.Contains(err.Error(), "same second") {
			t.Errorf("%s: it says %q", name, err)
		}
	}
	if p := Explain(client.Enable(t.Context(), "myvault", inList("nothing"), false)); p == nil || p.Reason != NotFound {
		t.Errorf("got %+v", p)
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
}

// twice is a secret with an older version, which has this ID, and a current one.
func twice(name, older string) *fakeazure.Object {
	return secret(name, &fakeazure.Version{ID: older, Value: "x", Created: t0, Updated: t0}, &fakeazure.Version{Value: "y", Created: t0.Add(time.Hour), Updated: t0.Add(time.Hour)})
}

// makeCurrent looks and saves, as if the user had said yes in between.
func makeCurrent(t *testing.T, c *Client, name, version string) error {
	seen, err := c.Older(t.Context(), "myvault", name, version)
	if err != nil {
		return err
	}
	_, err = c.MakeCurrent(t.Context(), "myvault", name, seen)
	return err
}

func TestWritesAreRefused(t *testing.T) {
	const version = "11111111111111111111111111111111"
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: version, Value: "x"}), twice("two", version)}
	v.Deleted = []*fakeazure.Deleted{{Object: secret("old"), At: t0}}
	stock(v).ReadOnly = true
	client, _ := connect(fakeazure.New(v))
	_, err1 := client.CreateSecret(t.Context(), "myvault", "b", "new", Properties{Enabled: true})
	_, err2 := client.AddVersion(t.Context(), "myvault", "a", "new", Properties{Enabled: true}, Properties{Enabled: true})
	_, err3 := client.UpdateSecret(t.Context(), "myvault", "a", version, Properties{Enabled: true}, Properties{})
	err4 := client.DeleteSecret(t.Context(), "myvault", "a", Deletable{1, 90})
	err5 := client.Recover(t.Context(), "myvault", Secret, "a")
	err6 := makeCurrent(t, client, "two", version)
	_, err7 := client.CopySecret(t.Context(), "myvault", "a", "myvault", "b")
	err8 := purge(t, client, Secret, "old")
	err9 := client.DeleteListed(t.Context(), "myvault", inList("a"))
	err10 := client.Enable(t.Context(), "myvault", inList("a"), false)
	err11 := keyChanges["DeleteKey"].do(t.Context(), client)
	err12 := keyChanges["DeleteCertificate"].do(t.Context(), client)
	err13 := keyChanges["CreateKey"].do(t.Context(), client)
	err14 := keyChanges["NewKeyVersion"].do(t.Context(), client)
	err15 := keyChanges["CreateCertificate"].do(t.Context(), client)
	err16 := keyChanges["ImportCertificate"].do(t.Context(), client)
	for i, err := range []error{err1, err2, err3, err4, err5, err6, err7, err8, err9, err10, err11, err12, err13, err14, err15, err16} {
		if p := Explain(err); p == nil || p.Reason != NoRole {
			t.Errorf("%d: got %+v", i, p)
		}
	}
}

// Key Vault's answer to a new secret holds the secret.
func TestWriteErrorsDoNotQuoteTheSecret(t *testing.T) {
	az := fakeazure.New(vault("myvault"))
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.Method == http.MethodGet {
			return false
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"value":"hunter2"}`))
		return true
	}
	client, _ := connect(az)
	if _, err := client.CreateSecret(t.Context(), "myvault", "a", "hunter2", Properties{Enabled: true}); err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
}

func TestWritesCheckNames(t *testing.T) {
	az := fakeazure.New(vault("myvault"))
	client, cred := connect(az)
	const version = "11111111111111111111111111111111"
	for _, tt := range [][3]string{{"evil.example/", "a", version}, {"myvault", "../a", version}, {"myvault", "a/b", version}, {"myvault", "", version}, {"myvault", "a", "../x"}} {
		_, err1 := client.UpdateSecret(t.Context(), tt[0], tt[1], tt[2], Properties{}, Properties{Enabled: true})
		_, older := client.Older(t.Context(), tt[0], tt[1], tt[2])
		if err1 == nil || older == nil {
			t.Errorf("updated %v", tt)
		}
		if tt[2] != version {
			continue
		}
		_, err2 := client.AddVersion(t.Context(), tt[0], tt[1], "x", Properties{}, Properties{})
		_, err3 := client.CreateSecret(t.Context(), tt[0], tt[1], "x", Properties{})
		err4 := client.DeleteSecret(t.Context(), tt[0], tt[1], Deletable{})
		err5 := client.Recover(t.Context(), tt[0], Secret, tt[1])
		_, err6 := client.Deletable(t.Context(), tt[0], tt[1])
		_, err7 := client.Older(t.Context(), tt[0], tt[1], version)
		_, err8 := client.MakeCurrent(t.Context(), tt[0], tt[1], Restorable{Old: Item{Version: version}, Current: Item{Version: version}})
		_, err9 := client.CopySecret(t.Context(), tt[0], tt[1], "myvault", "b")
		_, err10 := client.CopySecret(t.Context(), "myvault", "a", tt[0], tt[1])
		_, err11 := client.Purgeable(t.Context(), tt[0], Secret, tt[1])
		err12 := client.Purge(t.Context(), tt[0], Secret, tt[1], DeletedItem{})
		err13 := client.DeleteListed(t.Context(), tt[0], inList(tt[1]))
		err14 := client.Enable(t.Context(), tt[0], inList(tt[1]), false)
		_, err15 := client.DeletableKey(t.Context(), tt[0], tt[1])
		err16 := client.DeleteKey(t.Context(), tt[0], tt[1], Removable{})
		_, err17 := client.DeletableCertificate(t.Context(), tt[0], tt[1])
		err18 := client.DeleteCertificate(t.Context(), tt[0], tt[1], Removable{})
		_, err19 := client.CreateKey(t.Context(), tt[0], KeySpec{Name: tt[1], Kind: "RSA", Size: 2048})
		_, err20 := client.Renewable(t.Context(), tt[0], tt[1])
		_, err21 := client.NewKeyVersion(t.Context(), tt[0], tt[1], Renewable{Like: KeySpec{Name: tt[1], Kind: "RSA", Size: 2048}})
		_, err22 := client.CreateCertificate(t.Context(), tt[0], wanted(func(s *CertificateSpec) { s.Name = tt[1] }))
		_, err23 := client.ImportCertificate(t.Context(), tt[0], tt[1], chosen)
		if err2 == nil || err3 == nil || err4 == nil || err5 == nil || err6 == nil || err7 == nil || err8 == nil || err9 == nil || err10 == nil || err11 == nil || err12 == nil || err13 == nil || err14 == nil || err15 == nil || err16 == nil || err17 == nil || err18 == nil || err19 == nil || err20 == nil || err21 == nil || err22 == nil || err23 == nil {
			t.Errorf("wrote %v", tt)
		}
	}
	if n := len(az.Requests()); n != 0 || len(cred.asked) != 0 {
		t.Errorf("%d requests and %d tokens for malformed names", n, len(cred.asked))
	}
}

// losing is an Azure whose answers can get lost on their way.
type losing struct {
	*fakeazure.Azure
	lost     func(*http.Request) bool
	unsigned func() (*http.Response, error) // what comes back for a change that has no token yet
	instead  func() *http.Response          // what comes back for a change, after Azure has made it
	kept     bool                           // whether somebody who is not Azure takes the connection for a change
	cut      bool                           // whether wire ends the answer to a change where it begins
	stalls   bool                           // whether the answer to a change never ends after its headers
	stuck    func(*http.Request) bool       // what else is asked for whose answer never ends after its headers
	wrote    []string                       // the changes it was asked for
}

func writes(r *http.Request) bool {
	return r.Header.Get("Authorization") != "" && r.Method != http.MethodGet && !strings.Contains(r.URL.Path, "ResourceGraph")
}

func (l *losing) RoundTrip(r *http.Request) (*http.Response, error) {
	if writes(r) {
		l.wrote = append(l.wrote, r.Method+" "+r.URL.Path)
	}
	if writes(r) && l.kept {
		return nil, &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}
	}
	if l.unsigned != nil && r.Header.Get("Authorization") == "" && r.Method != http.MethodGet {
		return l.unsigned()
	}
	resp, err := l.Azure.RoundTrip(r)
	if err == nil && r.Header.Get("Authorization") != "" && l.lost(r) {
		return nil, &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
	}
	if err == nil && writes(r) && l.instead != nil {
		_ = resp.Body.Close()
		return l.instead(), nil
	}
	if err == nil && (writes(r) && l.stalls || l.stuck != nil && r.Header.Get("Authorization") != "" && l.stuck(r)) {
		resp.Body = stalled{r.Context()}
	}
	return resp, err
}

// stalled is the rest of an answer that never comes. As on a real connection,
// reading it only ends when somebody gives up on the request.
type stalled struct{ ctx context.Context }

func (s stalled) Read([]byte) (int, error) {
	<-s.ctx.Done()
	return 0, s.ctx.Err()
}

func (stalled) Close() error { return nil }

// answer is what something on the way can put in the place of Azure's.
func answer(status int, kind, body string) func() *http.Response {
	return func() *http.Response {
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {kind}}, Body: io.NopCloser(strings.NewReader(body))}
	}
}

// broken is an answer that ends with an error which is not one of the network's
// own, such as those of HTTP/2. Nobody knows what such an error quotes.
func broken(status int) func() *http.Response {
	return func() *http.Response {
		end := iotest.ErrReader(errors.New("stream error: stream ID 3; INTERNAL_ERROR; received from peer after hunter2"))
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(end)}
	}
}

// wire takes what a client asks to az over a real HTTP/2 connection, where the
// server can give up an answer after it has begun.
func wire(t *testing.T, az *losing) http.RoundTripper {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Scheme, r.URL.Host = "https", r.Host
		resp, err := az.RoundTrip(r)
		if err != nil {
			panic(http.ErrAbortHandler)
		}
		defer resp.Body.Close()
		maps.Copy(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		if az.cut && writes(r) {
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler) // resets the stream
		}
		_, _ = io.Copy(w, resp.Body)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	transport := server.Client().Transport.(*http.Transport)
	transport.TLSClientConfig.ServerName = "example.com" // whom the server's certificate is for
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
	}
	return transport
}

// The SDK sends a role again if Azure is busy, because twice is as good as once
// there. A later try that never gets to Azure does not undo that an earlier one
// did.
func TestALaterTryThatWasNotSent(t *testing.T) {
	v := vault("myvault")
	v.RBAC = new(true)
	az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }}
	az.instead = func() *http.Response {
		az.kept = true // from the second try on
		return answer(http.StatusServiceUnavailable, "application/json", `{"error":{"code":"ServiceUnavailable","message":"not now"}}`)()
	}
	client := New(&fakeCredential{}, egress.New(az))
	client.options.Retry.RetryDelay = time.Millisecond
	vaults, err := client.Vaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	err = client.GrantReading(t.Context(), vaults[0], user)
	if p := Explain(err); p == nil || p.Reason != Unsure || len(az.wrote) < 2 {
		t.Errorf("got %+v after %v, want that nobody knows, after more than one try", p, az.wrote)
	}
}

// Azure takes no change without a token. Whatever goes wrong before a change
// leaves with one has changed nothing, so it is told as what it is and not as a
// change that may have been made: whoever has to sign in hears that and nothing
// else, and so does whoever is offline.
func TestAChangeThatWasNotSent(t *testing.T) {
	const version = "11111111111111111111111111111111"
	page := &egress.InterceptedError{Host: "login.microsoftonline.com", Err: egress.ErrWebPage}
	offline := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("network is unreachable")}
	back := func(status int, kind string) func() (*http.Response, error) {
		return func() (*http.Response, error) { return answer(status, kind, "hunter2")(), nil }
	}
	for name, change := range map[string]struct {
		do      func(*Client, Vault) error
		manages bool   // through Azure's management API, which reads the vault's settings first
		looks   string // the last thing that it reads in the vault first, if any, which takes a token as well
	}{
		"UpdateSecret": {func(c *Client, _ Vault) error {
			_, err := c.UpdateSecret(t.Context(), "myvault", "a", version, Properties{Enabled: true}, Properties{})
			return err
		}, false, ""},
		"RecoverSecret": {func(c *Client, _ Vault) error { return c.Recover(t.Context(), "myvault", Secret, "old") }, false, ""},
		"GrantReading":  {func(c *Client, v Vault) error { return c.GrantReading(t.Context(), v, user) }, true, ""},
		"AllowAddress":  {func(c *Client, v Vault) error { return c.AllowAddress(t.Context(), v, fakeazure.Address) }, true, ""},
		"DeleteKey":     {func(c *Client, _ Vault) error { return keyChanges["DeleteKey"].do(t.Context(), c) }, false, "/keys/k/versions"},
		"DeleteCertificate": {func(c *Client, _ Vault) error {
			return keyChanges["DeleteCertificate"].do(t.Context(), c)
		}, false, "/certificates/cert/"},
		"CreateKey":     {func(c *Client, _ Vault) error { return keyChanges["CreateKey"].do(t.Context(), c) }, false, "/keys/new/versions"},
		"NewKeyVersion": {func(c *Client, _ Vault) error { return keyChanges["NewKeyVersion"].do(t.Context(), c) }, false, "/keys/k/"},
		"CreateCertificate": {func(c *Client, _ Vault) error {
			return keyChanges["CreateCertificate"].do(t.Context(), c)
		}, false, "/certificates/new/versions"},
		"ImportCertificate": {func(c *Client, _ Vault) error {
			return keyChanges["ImportCertificate"].do(t.Context(), c)
		}, false, "/certificates/new/versions"},
	} {
		for how, tt := range map[string]struct {
			token  error                          // what asking for the change's token ends in
			first  func() (*http.Response, error) // what comes back when the vault is asked which token it takes
			listed bool                           // whether the vault has said so before
			want   Reason
		}{
			"somebody has to sign in":                     {token: errors.New("sign in first"), want: Other},
			"somebody has to sign in again":               {token: errors.New("sign in first"), listed: true, want: Other},
			"a web page in place of the token":            {token: page, listed: true, want: Intercepted},
			"no connection to get the token":              {token: offline, listed: true, want: Unreachable},
			"a web page before Azure asks for a token":    {first: back(http.StatusOK, "text/html"), want: Intercepted},
			"a fault before Azure asks for a token":       {first: back(http.StatusServiceUnavailable, "text/plain"), want: Other},
			"no connection before Azure asks for a token": {first: func() (*http.Response, error) { return nil, offline }, want: Unreachable},
		} {
			if change.manages && tt.first != nil {
				continue // it has a token before it sends anything
			}
			if change.looks != "" && !tt.listed {
				continue // what it reads first would end like that, and that is no change
			}
			t.Run(name+", "+how, func(t *testing.T) {
				v := vault("myvault")
				v.RBAC, v.Network = new(true), network()
				v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: version, Value: "x"})}
				v.Deleted = []*fakeazure.Deleted{{Object: secret("old")}}
				stock(v)
				az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }, unsigned: tt.first}
				cred := &fakeCredential{short: true}
				client := New(cred, egress.New(az))
				vaults, err := client.Vaults(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if tt.listed {
					// Each kind has a client of its own, which hears which token the vault takes.
					for _, kind := range []Kind{Secret, Key, Certificate} {
						if _, err := client.Versions(t.Context(), "myvault", kind, "a"); err != nil {
							t.Fatal(err)
						}
					}
				}
				if change.manages || change.looks != "" {
					az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
						if change.manages || r.URL.Path == change.looks {
							cred.err = tt.token // the settings are read, and the change is next
						}
						return false
					}
				} else {
					cred.err = tt.token
				}
				err = change.do(client, vaults[0])
				if p := Explain(err); p == nil || p.Reason != tt.want || p.Intercepted || tt.token != nil && !errors.Is(err, tt.token) {
					t.Errorf("got %+v, want %q", p, tt.want)
				}
				if len(az.wrote) != 0 {
					t.Errorf("sent %v", az.wrote)
				}
			})
		}
	}
}

// lapsing ends the time of a call when the call asks for a token, once end is
// set.
type lapsing struct {
	*fakeCredential
	end func()
}

func (l *lapsing) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	if l.end != nil {
		l.end()
	}
	return l.fakeCredential.GetToken(ctx, o)
}

// A call can be given up while it gets the token for its change. The change is
// not sent then, and has changed nothing, so it is told as a call that was
// given up, and not as a change that may have been made.
func TestAChangeThatWasGivenUpBeforeItWasSent(t *testing.T) {
	const version = "11111111111111111111111111111111"
	for name, change := range map[string]struct {
		do      func(context.Context, *Client, Vault) error
		manages bool   // through Azure's management API, which reads the vault's settings first
		looks   string // the last thing that it reads in the vault first, if any, which takes a token as well
	}{
		"UpdateSecret": {func(ctx context.Context, c *Client, _ Vault) error {
			_, err := c.UpdateSecret(ctx, "myvault", "a", version, Properties{Enabled: true}, Properties{})
			return err
		}, false, ""},
		"RecoverSecret": {func(ctx context.Context, c *Client, _ Vault) error { return c.Recover(ctx, "myvault", Secret, "old") }, false, ""},
		"GrantReading":  {func(ctx context.Context, c *Client, v Vault) error { return c.GrantReading(ctx, v, user) }, true, ""},
		"AllowAddress":  {func(ctx context.Context, c *Client, v Vault) error { return c.AllowAddress(ctx, v, fakeazure.Address) }, true, ""},
		"DeleteKey":     {func(ctx context.Context, c *Client, _ Vault) error { return keyChanges["DeleteKey"].do(ctx, c) }, false, "/keys/k/versions"},
		"DeleteCertificate": {func(ctx context.Context, c *Client, _ Vault) error {
			return keyChanges["DeleteCertificate"].do(ctx, c)
		}, false, "/certificates/cert/"},
		"CreateKey":     {func(ctx context.Context, c *Client, _ Vault) error { return keyChanges["CreateKey"].do(ctx, c) }, false, "/keys/new/versions"},
		"NewKeyVersion": {func(ctx context.Context, c *Client, _ Vault) error { return keyChanges["NewKeyVersion"].do(ctx, c) }, false, "/keys/k/"},
		"CreateCertificate": {func(ctx context.Context, c *Client, _ Vault) error {
			return keyChanges["CreateCertificate"].do(ctx, c)
		}, false, "/certificates/new/versions"},
		"ImportCertificate": {func(ctx context.Context, c *Client, _ Vault) error {
			return keyChanges["ImportCertificate"].do(ctx, c)
		}, false, "/certificates/new/versions"},
	} {
		t.Run(name, func(t *testing.T) {
			v := vault("myvault")
			v.RBAC, v.Network = new(true), network()
			v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: version, Value: "x"})}
			v.Deleted = []*fakeazure.Deleted{{Object: secret("old")}}
			stock(v)
			az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }}
			cred := &lapsing{fakeCredential: &fakeCredential{short: true}}
			client := New(cred, egress.New(az))
			vaults, err := client.Vaults(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			// The vault has said which token it takes, so the change is the next thing
			// that it hears. Each kind has a client of its own, which hears that.
			for _, kind := range []Kind{Secret, Key, Certificate} {
				if _, err := client.Versions(t.Context(), "myvault", kind, "a"); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if change.manages || change.looks != "" {
				az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
					if change.manages || r.URL.Path == change.looks {
						cred.end = cancel // the settings are read, and the change is next
					}
					return false
				}
			} else {
				cred.end = cancel
			}
			err = change.do(ctx, client, vaults[0])
			if p := Explain(err); !errors.Is(err, context.Canceled) || p == nil || p.Reason == Unsure {
				t.Errorf("got %+v, want a call that was given up", p)
			}
			if len(az.wrote) != 0 {
				t.Errorf("sent %v", az.wrote)
			}
		})
	}
}

// moreProof is how Azure names what the next token has to say, in a 401.
const moreProof = `Bearer realm="", authorization_uri="https://login.microsoftonline.com/common/oauth2/authorize", error="insufficient_claims", claims="eyJhY2Nlc3NfdG9rZW4iOnsiYWNycyI6eyJlc3NlbnRpYWwiOnRydWUsInZhbHVlIjoiYzEifX19"`

// Azure can refuse a change for its token, with a 401 in the form of its
// errors, and name what the next token has to say. That try has changed
// nothing, and the SDK asks the session for such a token. If the session needs
// the user for it, they hear that Azure wants a new sign-in, as for anything
// that is read, and not that the change may have been made.
//
// A 401 in another form is not Azure's word, so nobody knows then. Neither does
// anybody know after an earlier try that got no clear answer, or if the try
// with the new token gets none.
func TestAChangeThatAzureWantsANewSignInFor(t *testing.T) {
	const version = "11111111111111111111111111111111"
	const azures = `{"error":{"code":"InvalidAuthenticationToken","message":"The token does not say enough."}}`
	no := func(body string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) {
			w.Header().Set("WWW-Authenticate", moreProof)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(body))
		}
	}
	busy := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":"ServiceUnavailable","message":"not now"}}`))
	}
	for name, change := range map[string]struct {
		do    func(*Client, Vault) error
		again bool // whether the SDK sends it again if Azure is busy
	}{
		"UpdateSecret": {func(c *Client, _ Vault) error {
			_, err := c.UpdateSecret(t.Context(), "myvault", "a", version, Properties{Enabled: true}, Properties{})
			return err
		}, false},
		"GrantReading": {func(c *Client, v Vault) error { return c.GrantReading(t.Context(), v, user) }, true},
		"Activate":     {func(c *Client, v Vault) error { return activate(t.Context(), c, v) }, false},
		"DeleteKey":    {func(c *Client, _ Vault) error { return keyChanges["DeleteKey"].do(t.Context(), c) }, false},
		"DeleteCertificate": {func(c *Client, _ Vault) error {
			return keyChanges["DeleteCertificate"].do(t.Context(), c)
		}, false},
		"CreateKey":     {func(c *Client, _ Vault) error { return keyChanges["CreateKey"].do(t.Context(), c) }, false},
		"NewKeyVersion": {func(c *Client, _ Vault) error { return keyChanges["NewKeyVersion"].do(t.Context(), c) }, false},
		"CreateCertificate": {func(c *Client, _ Vault) error {
			return keyChanges["CreateCertificate"].do(t.Context(), c)
		}, false},
		"ImportCertificate": {func(c *Client, _ Vault) error {
			return keyChanges["ImportCertificate"].do(t.Context(), c)
		}, false},
		"AllowMore": {func(c *Client, _ Vault) error { return allowMore(t.Context(), c, oldVault, Want{Secret, Read}) }, false},
	} {
		for how, tt := range map[string]struct {
			tries []func(http.ResponseWriter) // what each try gets, and every later one what the last one got
			has   bool                        // whether the session has the token that Azure asks for
			sent  int                         // how often the change leaves
			want  Reason                      // or none, if the user hears that Azure wants a new sign-in
		}{
			"in the form of Azure's errors":         {tries: []func(http.ResponseWriter){no(azures)}, sent: 1},
			"in another form":                       {tries: []func(http.ResponseWriter){no(`{"code":"InvalidAuthenticationToken","message":"hunter2"}`)}, sent: 1, want: Unsure},
			"without a word":                        {tries: []func(http.ResponseWriter){no("")}, sent: 1, want: Unsure},
			"after a try without a clear answer":    {tries: []func(http.ResponseWriter){busy, no(azures)}, sent: 2, want: Unsure},
			"and the next try has no clear answer":  {tries: []func(http.ResponseWriter){no(azures), busy}, has: true, sent: 2, want: Unsure},
			"and the next try is refused like that": {tries: []func(http.ResponseWriter){no(azures)}, has: true, sent: 2, want: Other},
		} {
			if !change.again && how == "after a try without a clear answer" {
				continue // its first try is its last
			}
			t.Run(name+", "+how, func(t *testing.T) {
				v := vault("myvault")
				v.RBAC = new(true)
				v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: version, Value: "x"})}
				stock(v)
				v.Eligible = []*fakeazure.Eligible{eligible(fakeazure.SecretsUser, inGroup)}
				az := fakeazure.New(v, withPolicies()) // for what only a vault without roles takes
				client, cred := connect(az)
				client.options.Retry.RetryDelay = time.Millisecond
				vaults, err := client.Vaults(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				need := &auth.SignInRequiredError{Err: errors.New("Azure asks for more proof that it is you")}
				sent := 0
				az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if !writes(r) {
						return false
					}
					if !tt.has {
						cred.mu.Lock()
						cred.err = need
						cred.mu.Unlock()
					}
					tt.tries[min(sent, len(tt.tries)-1)](w)
					sent++
					return true
				}
				err = change.do(client, vaults[0])
				p := Explain(err)
				switch {
				case p == nil || strings.Contains(err.Error(), "hunter2"):
					t.Errorf("got %v", err)
				case tt.want == "" && (!errors.Is(err, need) || p.Reason == Unsure):
					t.Errorf("got %+v, want that Azure asks for a new sign-in", p)
				case tt.want != "" && (p.Reason != tt.want || errors.Is(err, need)):
					t.Errorf("got %+v, want %q", p, tt.want)
				}
				// The SDK goes on with a role while Azure is busy, and with nothing else.
				if sent != tt.sent && !(change.again && sent > tt.sent) {
					t.Errorf("sent %d times", sent)
				}
				if asked := cred.asked[len(cred.asked)-1]; asked.Claims == "" {
					t.Errorf("the session was last asked for %+v, and not for what Azure wants", asked)
				}
			})
		}
	}
}

// Something on the way can pass a change on, keep what Azure says about it, and
// answer with a 401 of its own that names the vault's sign-in. The SDK answers
// such a 401 by sending the request again, which could save a secret twice or
// give a key two versions. A change that has left with its token is not sent
// again: nobody knows what has become of it, and that is what the user hears.
func TestAChangeIsNotSentAgainAfterItHasLeft(t *testing.T) {
	const version = "11111111111111111111111111111111"
	const signIn = `Bearer authorization="https://login.microsoftonline.com/` + fakeazure.Tenant + `", resource="https://vault.azure.net"`
	item := func(_ Item, err error) error { return err }
	all := map[string]func(context.Context, *Client) error{
		"CreateSecret": func(ctx context.Context, c *Client) error {
			return item(c.CreateSecret(ctx, "myvault", "b", "hunter2", Properties{Enabled: true}))
		},
		"UpdateSecret": func(ctx context.Context, c *Client) error {
			return item(c.UpdateSecret(ctx, "myvault", "a", version, Properties{Enabled: true}, Properties{}))
		},
		"DeleteSecret": func(ctx context.Context, c *Client) error {
			return c.DeleteSecret(ctx, "myvault", "a", Deletable{1, 90})
		},
	}
	for name, change := range keyChanges {
		all[name] = change.do
	}
	for name, change := range all {
		for how, body := range map[string]string{
			"without a word":                "",
			"in a page's words":             "<html>hunter2</html>",
			"in a form that is not Azure's": `{"code":"Unauthorized","message":"hunter2"}`,
		} {
			t.Run(name+", "+how, func(t *testing.T) {
				v := stocked()
				v.Secrets = append(v.Secrets, secret("a", &fakeazure.Version{ID: version, Value: "x"}))
				az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }}
				az.instead = func() *http.Response {
					resp := answer(http.StatusUnauthorized, "text/plain", body)()
					resp.Header.Set("WWW-Authenticate", signIn)
					return resp
				}
				client := New(&fakeCredential{}, egress.New(az))
				// The vault has said which token it takes, so the change leaves with one.
				for _, kind := range []Kind{Secret, Key, Certificate} {
					if _, err := client.Versions(t.Context(), "myvault", kind, "a"); err != nil {
						t.Fatal(err)
					}
				}
				err := change(t.Context(), client)
				if p := Explain(err); p == nil || p.Reason != Unsure || strings.Contains(err.Error(), "hunter2") {
					t.Errorf("got %+v, want that nobody knows", p)
				}
				// Azure has made it, once.
				if len(az.wrote) != 1 {
					t.Errorf("sent %v", az.wrote)
				}
			})
		}
	}
}

// aChange is one of everyChange.
type aChange struct {
	do    func(*Client, Vault) error
	looks bool // at what is there, before it changes anything
	again bool // whether it makes no difference if Azure gets it twice
}

// everyChange lists every change that a client sends to Azure, each as if the
// user had said yes to it. They are for the two vaults of changing, and for
// what the list of vaults says about the first of them.
func everyChange(t *testing.T) map[string]aChange {
	const version = firstVersion
	on := Properties{Enabled: true}
	item := func(_ Item, err error) error { return err }
	return map[string]aChange{
		"CreateSecret": {func(c *Client, _ Vault) error {
			return item(c.CreateSecret(t.Context(), "myvault", "b", "hunter2", on))
		}, true, false},
		"AddVersion": {func(c *Client, _ Vault) error {
			return item(c.AddVersion(t.Context(), "myvault", "a", "hunter2", on, on))
		}, true, false},
		"UpdateSecret": {func(c *Client, _ Vault) error {
			return item(c.UpdateSecret(t.Context(), "myvault", "a", version, on, Properties{}))
		}, false, false},
		"UpdateSecret with tags": {func(c *Client, _ Vault) error {
			return item(c.UpdateSecret(t.Context(), "myvault", "a", version, on, Properties{Enabled: true, Tags: map[string]string{"a": "b"}}))
		}, true, false},
		"MakeCurrent":   {func(c *Client, _ Vault) error { return makeCurrent(t, c, "two", version) }, true, false},
		"CopySecret":    {func(c *Client, _ Vault) error { return item(c.CopySecret(t.Context(), "myvault", "a", "myvault", "b")) }, true, false},
		"DeleteSecret":  {func(c *Client, _ Vault) error { return c.DeleteSecret(t.Context(), "myvault", "a", Deletable{1, 90}) }, true, false},
		"DeleteListed":  {func(c *Client, _ Vault) error { return c.DeleteListed(t.Context(), "myvault", inList("a")) }, true, false},
		"Enable":        {func(c *Client, _ Vault) error { return c.Enable(t.Context(), "myvault", inList("a"), false) }, true, false},
		"RecoverSecret": {func(c *Client, _ Vault) error { return c.Recover(t.Context(), "myvault", Secret, "old") }, false, false},
		"PurgeSecret":   {func(c *Client, _ Vault) error { return purge(t, c, Secret, "old") }, true, false},
		"recover a key": {func(c *Client, _ Vault) error { return c.Recover(t.Context(), "myvault", Key, "old-key") }, false, false},
		"purge a key":   {func(c *Client, _ Vault) error { return purge(t, c, Key, "old-key") }, true, false},
		"recover a certificate": {func(c *Client, _ Vault) error {
			return c.Recover(t.Context(), "myvault", Certificate, "old-cert")
		}, false, false},
		"purge a certificate": {func(c *Client, _ Vault) error { return purge(t, c, Certificate, "old-cert") }, true, false},
		"DeleteKey":           {func(c *Client, _ Vault) error { return keyChanges["DeleteKey"].do(t.Context(), c) }, true, false},
		"DeleteCertificate": {func(c *Client, _ Vault) error {
			return keyChanges["DeleteCertificate"].do(t.Context(), c)
		}, true, false},
		"CreateKey":     {func(c *Client, _ Vault) error { return keyChanges["CreateKey"].do(t.Context(), c) }, true, false},
		"NewKeyVersion": {func(c *Client, _ Vault) error { return keyChanges["NewKeyVersion"].do(t.Context(), c) }, true, false},
		"GrantReading":  {func(c *Client, v Vault) error { return c.GrantReading(t.Context(), v, user) }, true, true},
		"AllowAddress":  {func(c *Client, v Vault) error { return c.AllowAddress(t.Context(), v, fakeazure.Address) }, true, false},
		"Activate":      {func(c *Client, v Vault) error { return activate(t.Context(), c, v) }, false, false},
		"CreateCertificate": {func(c *Client, _ Vault) error {
			return keyChanges["CreateCertificate"].do(t.Context(), c)
		}, true, false},
		"ImportCertificate": {func(c *Client, _ Vault) error {
			return keyChanges["ImportCertificate"].do(t.Context(), c)
		}, true, false},
		"AllowMore": {func(c *Client, _ Vault) error {
			return allowMore(t.Context(), c, oldVault, Want{Secret, Read})
		}, true, false},
	}
}

// firstVersion is the version of the secret a in changing.
const firstVersion = "11111111111111111111111111111111"

// changing returns two vaults that have what everyChange changes. The second
// one is for what only a vault without roles takes.
func changing() (*fakeazure.Vault, *fakeazure.Vault) {
	v := vault("myvault")
	v.RBAC, v.Network = new(true), network()
	v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: firstVersion, Value: "x"}), twice("two", firstVersion)}
	v.Deleted = []*fakeazure.Deleted{{Object: secret("old"), At: t0}}
	v.DeletedKeys = []*fakeazure.Deleted{{Object: secret("old-key", &fakeazure.Version{Key: fakeazure.NewKey()}), At: t0}}
	v.AddCertificate("old-cert", "old.example", t0, t0.Add(time.Hour))
	v.DeleteCertificate("old-cert", t0)
	stock(v)
	v.Eligible = []*fakeazure.Eligible{eligible(fakeazure.SecretsUser, inGroup)}
	return v, withPolicies()
}

// A change can get through although its answer does not. Nobody should believe
// then that nothing has changed. And the SDK would send it again: that could save
// a secret twice, or undo what others have changed while it waited.
//
// Once a change has left with its token, only Azure's own no says that nothing
// has changed, and it comes in the form of Azure's errors. Everything else can
// hide a change that was made. A proxy that looks into the answers can let a
// change through and keep what Azure says about it, all the more as that holds
// the secret: what comes back then is a page or a no of its own, or something
// that nobody can read. And HTTP/2 can give up an answer that has begun.
//
// Azure says with every yes what is there now. A yes that says nothing is not
// Azure's, or not all of it.
func TestChangesWithoutAnAnswer(t *testing.T) {
	for name, change := range everyChange(t) {
		for how, tt := range map[string]struct {
			status  int
			code    string // what Azure calls the error, if it is Azure that answers
			lost    func(*http.Request) bool
			instead func() *http.Response
			listed  bool // whether the vault has said before which token it takes
			kept    bool
			cut     bool
			want    Reason
			network bool // whether the problem says that something on the network has answered
		}{
			"a no":                                {status: http.StatusBadRequest, code: "BadParameter", want: Other},
			"a no to who asks":                    {status: http.StatusForbidden, code: "Forbidden", want: Other},
			"too many requests":                   {status: http.StatusTooManyRequests, code: "Throttled", want: Throttled},
			"a fault of Azure's":                  {status: http.StatusServiceUnavailable, code: "ServiceUnavailable", want: Unsure},
			"a fault of anybody's":                {status: http.StatusBadGateway, want: Unsure},
			"a gateway gives up":                  {status: http.StatusGatewayTimeout, want: Unsure},
			"a web page about a fault":            {instead: answer(http.StatusBadGateway, "text/html", "<html>hunter2</html>"), want: Unsure},
			"an answer nobody expects":            {status: http.StatusAccepted, want: Unsure},
			"no answer":                           {lost: writes, want: Unsure},
			"no answer to what it looks at first": {lost: func(r *http.Request) bool { return r.Method == http.MethodGet }, want: Unreachable},
			"a yes without a word":                {instead: answer(http.StatusOK, "application/json", ""), want: Unsure},
			"a yes that says nothing":             {instead: answer(http.StatusOK, "application/json", `{}`), want: Unsure},
			"a yes that says null":                {instead: answer(http.StatusOK, "application/json", `null`), want: Unsure},
			"a yes that is not JSON":              {instead: answer(http.StatusOK, "application/json", `hunter2`), want: Unsure},
			"half a yes":                          {instead: answer(http.StatusOK, "application/json", `{"value":"hunter2`), want: Unsure},
			"a yes that breaks off":               {instead: broken(http.StatusOK), listed: true, want: Unsure},
			"a fault that breaks off":             {instead: broken(http.StatusServiceUnavailable), listed: true, want: Unsure},
			"an answer that HTTP/2 gives up":      {cut: true, want: Unsure},
			"a web page after the change":         {instead: answer(http.StatusOK, "text/html; charset=utf-8", "<html>hunter2</html>"), want: Unsure, network: true},
			"a web page that says no":             {instead: answer(http.StatusForbidden, "text/html", "<html>hunter2 is not allowed</html>"), want: Unsure, network: true},
			"a no in plain text":                  {instead: answer(http.StatusForbidden, "text/plain", "hunter2 is not allowed"), want: Unsure, network: true},
			"a no in words that are not Azure's":  {status: http.StatusForbidden, want: Unsure, network: true},
			"a no in a form that is not Azure's":  {instead: answer(http.StatusForbidden, "application/json", `{"code":"Forbidden","message":"hunter2 is not allowed"}`), want: Unsure, network: true},
			// Nothing was sent then, and that is as clear as a no.
			"somebody who is not Azure takes the connection": {kept: true, want: Intercepted},
		} {
			if tt.want == Unreachable && !change.looks {
				continue
			}
			t.Run(name+", "+how, func(t *testing.T) {
				az := &losing{Azure: fakeazure.New(changing()), lost: func(*http.Request) bool { return false }}
				var way http.RoundTripper = az
				if tt.cut {
					way = wire(t, az)
				}
				client := New(&fakeCredential{}, egress.New(way))
				client.Tenant = fakeazure.Tenant
				client.options.Retry.RetryDelay = time.Millisecond
				vaults, err := client.Vaults(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if tt.listed {
					if _, err := client.Versions(t.Context(), "myvault", Secret, "a"); err != nil {
						t.Fatal(err)
					}
				}
				if tt.lost != nil {
					az.lost = tt.lost
				}
				az.instead, az.kept, az.cut = tt.instead, tt.kept, tt.cut
				if tt.status != 0 {
					az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
						if !writes(r) {
							return false
						}
						w.WriteHeader(tt.status)
						if tt.code == "" {
							_, _ = w.Write([]byte(`{"error":{"message":"hunter2"},"value":"hunter2"}`))
						} else {
							_, _ = w.Write([]byte(`{"error":{"code":"` + tt.code + `","message":"not now"}}`))
						}
						return true
					}
				}
				err = change.do(client, vaults[0])
				if p := Explain(err); p == nil || p.Reason != tt.want || p.Message == "" || p.Intercepted != tt.network || tt.want == Unsure && strings.Contains(err.Error(), "hunter2") {
					t.Errorf("got %+v, want %q", p, tt.want)
				}
				if n := len(az.wrote); tt.want == Unreachable && n != 0 || tt.want != Unreachable && (n == 0 || !change.again && n != 1 || az.wrote[0] != az.wrote[n-1]) {
					t.Errorf("sent %v", az.wrote)
				}
			})
		}
	}
}

// An answer to a change can begin and never end: its headers come, and something
// on the way holds the rest. A copy and an import do not give up on a change,
// and neither does whoever changes several secrets, so they would wait for
// good. So a change has an end of its own, which a slow Azure does not reach.
// After it nobody knows whether Azure has made the change, and it is not sent
// again.
func TestAChangeWhoseAnswerNeverEnds(t *testing.T) {
	item := func(_ Item, err error) error { return err }
	for name, tt := range map[string]struct {
		change func(context.Context, *Client) error
		left   int // how many secrets the vault has once Azure has made it
	}{
		"CreateSecret": {func(ctx context.Context, c *Client) error {
			return item(c.CreateSecret(ctx, "myvault", "b", "hunter2", Properties{Enabled: true}))
		}, 3},
		"CopySecret": {func(ctx context.Context, c *Client) error {
			return item(c.CopySecret(ctx, "myvault", "a", "myvault", "b"))
		}, 3},
		"DeleteListed": {func(ctx context.Context, c *Client) error { return c.DeleteListed(ctx, "myvault", inList("a")) }, 1},
		"DeleteSecret": {func(ctx context.Context, c *Client) error {
			return c.DeleteSecret(ctx, "myvault", "a", Deletable{1, 90})
		}, 1},
		"Enable": {func(ctx context.Context, c *Client) error { return c.Enable(ctx, "myvault", inList("a"), false) }, 2},
		"UpdateSecret": {func(ctx context.Context, c *Client) error {
			return item(c.UpdateSecret(ctx, "myvault", "a", only, Properties{Enabled: true}, Properties{}))
		}, 2},
		"CreateKey":         {keyChanges["CreateKey"].do, 2},
		"NewKeyVersion":     {keyChanges["NewKeyVersion"].do, 2},
		"DeleteKey":         {keyChanges["DeleteKey"].do, 2},
		"DeleteCertificate": {keyChanges["DeleteCertificate"].do, 1}, // its secret goes with it
		"CreateCertificate": {keyChanges["CreateCertificate"].do, 2}, // Azure makes it, and its secret, later
		"ImportCertificate": {keyChanges["ImportCertificate"].do, 3}, // it gets a secret
	} {
		change := tt.change
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v := stocked() // a certificate, which has a secret
				v.Secrets = append(v.Secrets, secret("a", &fakeazure.Version{ID: only, Value: "value of a"}))
				az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }, stalls: true}
				client := New(&fakeCredential{}, egress.New(az))
				ctx, giveUp := context.WithCancel(t.Context())
				defer giveUp()
				start, ended := time.Now(), make(chan error, 1)
				go func() { ended <- change(ctx, client) }()
				select {
				case err := <-ended:
					if p := Explain(err); p == nil || p.Reason != Unsure || p.Intercepted || !strings.Contains(p.Message, "in time") || strings.Contains(err.Error(), "hunter2") {
						t.Errorf("got %+v, want that nobody knows", p)
					}
					// Twice as long as the connection waits for an answer to begin,
					// which a slow Azure can take. Nobody waits for hours either.
					if took := time.Since(start).Truncate(time.Second); took != 2*time.Minute {
						t.Errorf("it ended after %v, want 2 minutes", took)
					}
				case <-time.After(24 * time.Hour):
					t.Error("the change has not ended after a day")
					giveUp()
					<-ended
				}
				// Azure has made it all the same.
				if len(az.wrote) != 1 || len(v.Secrets) != tt.left {
					t.Errorf("sent %v, and the vault has %d secrets", az.wrote, len(v.Secrets))
				}
			})
		})
	}
}

// A change asks for its token when it is about to leave, and a session can
// take as long over one as the change has, as when it asks the CLI or the
// browser for it. Azure takes no change without a token, so if the two minutes
// are over by then, nothing has left. The change was not sent, and its error
// says so: it is not that nobody knows what has come of it, and not that the
// user has to sign in.
func TestAChangeWhoseTokenDoesNotCome(t *testing.T) {
	for name := range everyChange(t) {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(time.Until(t0.Add(time.Hour))) // what is deleted is deleted at t0
				az := &losing{Azure: fakeazure.New(changing()), lost: func(*http.Request) bool { return false }}
				// Every request asks for a token of its own, and the first change waits for its.
				client := New(&noToken{&fakeCredential{short: true}, 1, waits}, egress.New(az))
				client.Tenant = fakeazure.Tenant
				vaults, err := client.Vaults(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				start := time.Now()
				err = everyChange(t)[name].do(client, vaults[0])
				if p := Explain(err); p == nil || p.Reason != Unreachable || p.Intercepted || p.Message != "Azure did not answer in time, so the change was not sent" || !Late(err) {
					t.Errorf("got %+v", p)
				}
				if took := time.Since(start).Truncate(time.Second); took != 2*time.Minute {
					t.Errorf("it ended after %v, want 2 minutes", took)
				}
				if len(az.wrote) != 0 {
					t.Errorf("sent %v", az.wrote)
				}
			})
		})
	}
}

// atToken is a credential that runs do as the nth change asks it for its
// token, and gives it that token like every other one. With tokens that have
// run out as soon as they are there, that is after everything the change has
// looked at, and before it leaves.
type atToken struct {
	*fakeCredential
	nth int
	do  func()
}

func (c *atToken) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	if ctx.Value(leftKey{}) != nil {
		if c.nth--; c.nth == 0 {
			c.do()
		}
	}
	return c.fakeCredential.GetToken(ctx, o)
}

// The user's yes is to a change in the session that they have. They can sign
// out or sign in to something else right after it: while Strongroom still
// looks at what it is about to change, or while the session gets the token
// for the change. So the session is looked at once more when the change is
// about to leave, with its token. Nothing leaves for a session that is over,
// and the error says that the change was not sent.
//
// A session of the Azure CLI goes on giving tokens when it is over, and one
// of the browser has none then and asks for a sign-in. The user has left, so
// they hear the same after both, and not that they have to sign in.
func TestNoChangeLeavesForASessionThatIsOver(t *testing.T) {
	// Every request asks for a token of its own, and the session ends as the change asks for its.
	for how, session := range map[string]func(leave func()) azcore.TokenCredential{
		"which still gives tokens": func(leave func()) azcore.TokenCredential {
			return &atToken{&fakeCredential{short: true}, 1, leave}
		},
		"which gives no token any more": func(leave func()) azcore.TokenCredential {
			return &noToken{&fakeCredential{short: true}, 1, func(context.Context) error {
				leave()
				return &auth.SignInRequiredError{Err: errors.New("you signed out")}
			}}
		},
	} {
		for name, change := range everyChange(t) {
			t.Run(name+", "+how, func(t *testing.T) {
				az := &losing{Azure: fakeazure.New(changing()), lost: func(*http.Request) bool { return false }}
				over, leave := context.WithCancel(context.Background())
				defer leave()
				client := New(session(leave), egress.New(az))
				client.Tenant, client.Session = fakeazure.Tenant, over
				vaults, err := client.Vaults(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				err = change.do(client, vaults[0])
				if p := Explain(err); p == nil || p.Reason != Other || p.Message != "you have signed out or signed in again since, so the change was not sent" || !Over(err) {
					t.Errorf("got %+v", p)
				}
				if over.Err() == nil || len(az.wrote) != 0 {
					t.Errorf("the session is over: %v, and sent %v", over.Err() != nil, az.wrote)
				}
			})
		}
	}
}

// The two roles are two changes, and the SDK sends each one again if Azure is
// busy. A session that is over gets neither the second role nor a second
// try, and the SDK does not go on trying. What has left before is told as it
// is: the first role is there, and a try that Azure was too busy for may have
// been made. Only Azure's own no to a try says that it has not: if that is
// all that has come back, the window hears that Azure refused the change and
// that it was not sent again. It is the same after both kinds of session: the
// one that still gives tokens, and the one that has none and asks for a
// sign-in.
func TestNoRoleLeavesForASessionThatIsOver(t *testing.T) {
	sessions := map[string]func(nth int, leave func()) azcore.TokenCredential{
		"which still gives tokens": func(nth int, leave func()) azcore.TokenCredential {
			return &atToken{&fakeCredential{short: true}, nth, leave}
		},
		"which gives no token any more": func(nth int, leave func()) azcore.TokenCredential {
			return &noToken{&fakeCredential{short: true}, nth, func(context.Context) error {
				leave()
				return &auth.SignInRequiredError{Err: errors.New("you signed out")}
			}}
		},
	}
	for name, tt := range map[string]struct {
		nth   int // the change that the session ends before, or 0 if it ends while Azure answers the first
		busy  int // what Azure answers the first try with, if it does not make the change
		says  string
		as    Reason
		wrote int
	}{
		"the second role":                      {2, 0, "You have the role Key Vault Secrets User now, but not Key Vault Reader: you have signed out or signed in again since, so the change was not sent", Unsure, 1},
		"the second try":                       {2, http.StatusServiceUnavailable, "the change was sent, but no answer to it could be read", Unsure, 1},
		"the second try, after Azure's own no": {2, http.StatusTooManyRequests, "Azure refused the change, and you have signed out or signed in again since, so it was not sent again", Other, 1},
		"the first of them":                    {1, 0, "you have signed out or signed in again since, so the change was not sent", Other, 0},
		// Azure's no to the only try is the answer, whatever becomes of the session once that try has left.
		"the only try, which Azure refuses for good": {0, http.StatusForbidden, "not now", Other, 1},
	} {
		for how, cred := range sessions {
			t.Run(name+", "+how, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					v := vault("myvault")
					v.RBAC = new(true)
					az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }}
					if tt.busy != 0 {
						az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
							if writes(r) {
								w.WriteHeader(tt.busy)
								_, _ = w.Write([]byte(`{"error":{"code":"` + strings.ReplaceAll(http.StatusText(tt.busy), " ", "") + `","message":"not now"}}`))
							}
							return writes(r)
						}
					}
					session, leave := context.WithCancel(context.Background())
					defer leave()
					if tt.nth == 0 {
						answer := az.Intercept
						az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
							if writes(r) {
								leave()
							}
							return answer(w, r)
						}
					}
					client := New(cred(tt.nth, leave), egress.New(az))
					client.Tenant, client.Session = fakeazure.Tenant, session
					vaults, err := client.Vaults(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					from := time.Now()
					err = client.GrantReading(t.Context(), vaults[0], user)
					if p := Explain(err); p == nil || p.Reason != tt.as || p.Message != tt.says {
						t.Errorf("got %+v", p)
					}
					if session.Err() == nil || len(az.wrote) != tt.wrote {
						t.Errorf("the session is over: %v, and sent %v", session.Err() != nil, az.wrote)
					}
					// The SDK waits half a second or so before a second try.
					if took := time.Since(from); took > time.Second {
						t.Errorf("it ended after %v, so the SDK went on trying", took)
					}
				})
			})
		}
	}
}

// What is read before a change ends with the session as well. Such a list
// can take ten minutes, and nobody is to ask Azure that long for somebody
// who has signed out. A page that is on its way is given up, the error says
// that the change was not sent, and nothing is sent.
func TestALookBeforeAChangeEndsWithItsSession(t *testing.T) {
	item := func(_ Item, err error) error { return err }
	for name, look := range map[string]func(context.Context, *Client) error{
		"Changeable": func(ctx context.Context, c *Client) error { return c.Changeable(ctx, "myvault", "a") },
		"Deletable": func(ctx context.Context, c *Client) error {
			_, err := c.Deletable(ctx, "myvault", "a")
			return err
		},
		"Enable":       func(ctx context.Context, c *Client) error { return c.Enable(ctx, "myvault", inList("a"), false) },
		"DeleteListed": func(ctx context.Context, c *Client) error { return c.DeleteListed(ctx, "myvault", inList("a")) },
		"DeletableKey": func(ctx context.Context, c *Client) error {
			_, err := c.DeletableKey(ctx, "myvault", "k")
			return err
		},
		"DeletableCertificate": func(ctx context.Context, c *Client) error {
			_, err := c.DeletableCertificate(ctx, "myvault", "cert")
			return err
		},
		"Purge": func(ctx context.Context, c *Client) error { return c.Purge(ctx, "myvault", Secret, "a", DeletedItem{}) },
		"CreateSecret": func(ctx context.Context, c *Client) error {
			return item(c.CreateSecret(ctx, "myvault", "new", "hunter2", Properties{Enabled: true}))
		},
		"CopySecret": func(ctx context.Context, c *Client) error {
			return item(c.CopySecret(ctx, "myvault", "a", "myvault", "new"))
		},
		"CreateKey":         keyChanges["CreateKey"].do,
		"CreateCertificate": keyChanges["CreateCertificate"].do,
		"ImportCertificate": keyChanges["ImportCertificate"].do,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v := vault("myvault")
				v.Secrets = []*fakeazure.Object{secret("a")}
				az := &endlessly{Azure: fakeazure.New(v)}
				session, leave := context.WithCancel(context.Background())
				defer leave()
				client := New(&fakeCredential{}, egress.New(az))
				client.Session = session
				time.AfterFunc(90*time.Second+time.Second/2, leave)
				from := time.Now()
				err := look(t.Context(), client)
				if p := Explain(err); p == nil || p.Reason != Other || p.Message != "you have signed out or signed in again since, so the change was not sent" || !Over(err) || len(az.wrote) != 0 {
					t.Errorf("got %+v, and sent %v", p, az.wrote)
				}
				if took := time.Since(from); took != 90*time.Second+time.Second/2 {
					t.Errorf("it ended after %v and %d pages, want when the session did", took, az.pages)
				}
			})
		})
	}
}

// unanswered is an Azure that gives no answer to the nth thing that it is
// asked to read: whoever has asked waits until they give up.
type unanswered struct {
	*fakeazure.Azure
	nth    int
	at     string   // what that was
	before int      // how many changes it had been asked for by then
	wrote  []string // the changes it was asked for
}

func (u *unanswered) RoundTrip(r *http.Request) (*http.Response, error) {
	if writes(r) {
		u.wrote = append(u.wrote, r.Method+" "+r.URL.Path)
	}
	if r.Method == http.MethodGet {
		if u.nth--; u.nth == 0 {
			u.at, u.before = r.Method+" "+r.URL.Path, len(u.wrote)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
	}
	return u.Azure.RoundTrip(r)
}

// Not only lists are read for a change. Before it leaves, a change can read
// the settings of a vault, the user's access policy, a key, a certificate or
// the value of a secret, and a copy, an import and a change of several secrets
// read the lists of a vault. After Azure's yes, some changes look until Azure
// has finished. Each of these has two minutes or more, and each ends with the
// session: here the answer to one of them does not come, to each in turn, and
// the session ends after a minute and a half.
//
// What was read before the change says that the change was not sent, and
// nothing is sent. After Azure's yes the change was made, so nothing says
// that it was not sent: only the looks end.
func TestWhatAChangeReadsEndsWithItsSession(t *testing.T) {
	reads := func(t *testing.T) map[string]aChange {
		all := everyChange(t)
		all["the secrets of a vault"] = aChange{func(c *Client, _ Vault) error {
			_, err := c.Secrets(t.Context(), "myvault")
			return err
		}, true, false}
		all["the deleted secrets of a vault"] = aChange{func(c *Client, _ Vault) error {
			_, err := c.DeletedItems(ForChange(t.Context()), "myvault", Secret)
			return err
		}, true, false}
		all["a key before the question about a new version"] = aChange{func(c *Client, _ Vault) error {
			_, err := c.Renewable(t.Context(), "myvault", "k")
			return err
		}, true, false}
		return all
	}
	for name, change := range reads(t) {
		t.Run(name, func(t *testing.T) {
			for nth, read := 1, true; read; nth++ {
				synctest.Test(t, func(t *testing.T) {
					time.Sleep(time.Until(t0.Add(time.Hour))) // what is deleted is deleted at t0
					az := &unanswered{Azure: fakeazure.New(changing())}
					session, leave := context.WithCancel(context.Background())
					defer leave()
					client := New(&fakeCredential{}, egress.New(az))
					client.Tenant, client.Session = fakeazure.Tenant, session
					vaults, err := client.Vaults(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					az.nth = nth
					const stays = 90*time.Second + time.Second/2
					defer time.AfterFunc(stays, leave).Stop()
					from := time.Now()
					err = reads(t)[name].do(client, vaults[0])
					// Only the search for roles reads anything before a role is switched
					// on, and that is no part of the change: see Eligible.
					if read = az.at != ""; !read || !change.looks && az.before == 0 {
						return
					}
					if took := time.Since(from); took != stays {
						t.Errorf("%s had no answer, and it ended after %v, want when the session did, after %v", az.at, took, stays)
					}
					if len(az.wrote) != az.before {
						t.Errorf("%s had no answer, and then it sent %v", az.at, az.wrote[az.before:])
					}
					p := Explain(err)
					if az.before == 0 && (p == nil || p.Reason != Other || p.Message != "you have signed out or signed in again since, so the change was not sent" || !Over(err)) {
						t.Errorf("%s had no answer before the change: got %+v", az.at, p)
					}
					if az.before > 0 && p != nil && (p.Reason != Unsure || Over(err) || Late(err) || strings.Contains(p.Message, "not sent")) {
						t.Errorf("%s had no answer after the change: got %+v", az.at, p)
					}
				})
			}
		})
	}
}

// A copy, an import and a change of several secrets can be stopped. A list
// looks at the stop before each of its pages, and the look at one secret has
// one page as a rule. So the stop is looked at once more when the change is
// about to leave: a stop that has come by then keeps it, and nothing is sent
// for that secret.
func TestAStopBetweenTheLookAndTheChange(t *testing.T) {
	item := func(_ Item, err error) error { return err }
	for name, send := range map[string]func(context.Context, *Client) error{
		"CreateSecret": func(ctx context.Context, c *Client) error {
			return item(c.CreateSecret(ctx, "myvault", "new", "hunter2", Properties{Enabled: true}))
		},
		"CopySecret": func(ctx context.Context, c *Client) error {
			return item(c.CopySecret(ctx, "myvault", "a", "myvault", "new"))
		},
		"Enable":       func(ctx context.Context, c *Client) error { return c.Enable(ctx, "myvault", inList("a"), false) },
		"DeleteListed": func(ctx context.Context, c *Client) error { return c.DeleteListed(ctx, "myvault", inList("a")) },
	} {
		t.Run(name, func(t *testing.T) {
			v := vault("myvault")
			v.Secrets = []*fakeazure.Object{secret("a")}
			az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }}
			stop := make(chan struct{})
			client := New(&atToken{&fakeCredential{short: true}, 1, func() { close(stop) }}, egress.New(az))
			err := send(Stoppable(t.Context(), stop), client)
			if !errors.Is(err, ErrStopped) {
				t.Errorf("got %v, want that it was stopped", err)
			}
			select {
			case <-stop:
			default:
				t.Error("nobody has stopped it")
			}
			if len(az.wrote) != 0 {
				t.Errorf("sent %v", az.wrote)
			}
		})
	}
}

// Where the session is over and the user has asked for an end as well, a
// change that was about to leave says the first, every time: nothing was
// sent because the user has left.
func TestASessionThatIsOverComesBeforeAStop(t *testing.T) {
	for range 40 {
		az := &losing{Azure: fakeazure.New(changing()), lost: func(*http.Request) bool { return false }}
		session, leave := context.WithCancel(context.Background())
		stop := make(chan struct{})
		client := New(&atToken{&fakeCredential{short: true}, 1, func() { leave(); close(stop) }}, egress.New(az))
		client.Session = session
		_, err := client.CreateSecret(Stoppable(t.Context(), stop), "myvault", "b", "hunter2", Properties{Enabled: true})
		if !Over(err) || errors.Is(err, ErrStopped) || len(az.wrote) != 0 {
			t.Fatalf("got %v, and sent %v", err, az.wrote)
		}
	}
}

// pipes hands the server's ends of made-up connections to a server.
type pipes chan net.Conn

func (p pipes) Accept() (net.Conn, error) {
	c, ok := <-p
	if !ok {
		return nil, net.ErrClosed
	}
	return c, nil
}
func (pipes) Close() error   { return nil }
func (pipes) Addr() net.Addr { return &net.TCPAddr{} }

// The look in leaving comes before the change asks for its connection. Go's
// transport closes one that nothing has used for 30 seconds, and a new one
// can take ten seconds to open and ten more for its handshake: see
// egress.Transport. The session can end meanwhile, and a stop can come.
// Nothing of the change has left by then, so it is kept there: the call ends
// at once, Azure never gets the change, and the error says that it was not
// sent.
//
// Here the transport is Strongroom's own, with made-up connections. The token
// of the change takes 45 seconds, so the connection of the looks is gone, and
// the new one takes nine seconds to open.
func TestAChangeThatWaitsForItsConnectionIsKept(t *testing.T) {
	for how, stops := range map[string]bool{"the session ends": false, "somebody asks for an end": true} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				az := fakeazure.New(changing())
				var mu sync.Mutex
				var came []string
				in := pipes(make(chan net.Conn, 10))
				server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					r.URL.Scheme, r.URL.Host = "https", r.Host
					if writes(r) {
						mu.Lock()
						came = append(came, r.Method+" "+r.URL.Path)
						mu.Unlock()
					}
					resp, err := az.RoundTrip(r)
					if err != nil {
						panic(http.ErrAbortHandler)
					}
					defer resp.Body.Close()
					maps.Copy(w.Header(), resp.Header)
					w.WriteHeader(resp.StatusCode)
					_, _ = io.Copy(w, resp.Body)
				})}
				go func() { _ = server.Serve(in) }()
				session, leave := context.WithCancel(context.Background())
				defer leave()
				stop := make(chan struct{})
				end := leave
				if stops {
					end = func() { close(stop) }
				}
				slow := false
				var asked, ended time.Time
				real := egress.Transport()
				real.Proxy, real.ForceAttemptHTTP2 = nil, false
				real.DialTLSContext = func(context.Context, string, string) (net.Conn, error) {
					mu.Lock()
					wait := slow
					if slow = false; wait {
						asked = time.Now()
					}
					mu.Unlock()
					if wait {
						time.AfterFunc(time.Second, func() {
							mu.Lock()
							ended = time.Now()
							mu.Unlock()
							end()
						})
						time.Sleep(9 * time.Second) // less than the transport allows for it
					}
					here, there := net.Pipe()
					in <- there
					return here, nil
				}
				client := New(&atToken{&fakeCredential{short: true}, 1, func() {
					time.Sleep(45 * time.Second)
					mu.Lock()
					slow = true
					mu.Unlock()
				}}, egress.New(real))
				client.Session = session
				_, err := client.CreateSecret(Stoppable(t.Context(), stop), "myvault", "b", "hunter2", Properties{Enabled: true})
				mu.Lock()
				if asked.IsZero() || ended.IsZero() {
					t.Fatalf("the change took no new connection, or ended before the end came: %v", err)
				}
				if took := time.Since(ended); took != 0 {
					t.Errorf("it ended %v after that", took)
				}
				mu.Unlock()
				if stops && !errors.Is(err, ErrStopped) {
					t.Errorf("got %v, want that it was stopped", err)
				}
				if p := Explain(err); !stops && (p == nil || p.Reason != Other || p.Message != "you have signed out or signed in again since, so the change was not sent" || !Over(err)) {
					t.Errorf("got %+v", p)
				}
				time.Sleep(time.Minute) // the connection has come by now, and nothing goes over it
				mu.Lock()
				if len(came) != 0 {
					t.Errorf("Azure got %v", came)
				}
				mu.Unlock()
				real.CloseIdleConnections()
				close(in)
				_ = server.Close()
			})
		})
	}
}

// connecting is an Azure behind a transport that says, as Go's does, when a
// change asks for a connection and when it has one: way does that with asks
// and has. After it Azure gets the change and answers, unless way has an
// error.
type connecting struct {
	*fakeazure.Azure
	way   func(r *http.Request, asks, has func()) error
	wrote []string
}

func (c *connecting) RoundTrip(r *http.Request) (*http.Response, error) {
	if !writes(r) {
		return c.Azure.RoundTrip(r)
	}
	trace := httptrace.ContextClientTrace(r.Context())
	asks := func() {
		if trace != nil && trace.GetConn != nil {
			trace.GetConn(r.URL.Host)
		}
	}
	has := func() {
		if trace != nil && trace.GotConn != nil {
			trace.GotConn(httptrace.GotConnInfo{})
		}
	}
	if err := c.way(r, asks, has); err != nil {
		return nil, err
	}
	c.wrote = append(c.wrote, r.Method+" "+r.URL.Path)
	return c.Azure.RoundTrip(r.WithContext(context.WithoutCancel(r.Context()))) // way has let it through
}

// A change is kept only while it waits for its connection, and only then
// the error says that it was not sent. One that has its connection is left
// alone, as ever: it is on its way. Go's transport can hand a connection to
// a try that was given up at that very moment, and can ask for another one
// after the first. Something of the change may have been written then, so
// such a try has left, and what was given up may have been made. A transport
// that says nothing of its connections keeps no change.
func TestOnlyAChangeThatHasNoConnectionIsKept(t *testing.T) {
	gone := func(r *http.Request) error {
		<-r.Context().Done()
		return r.Context().Err()
	}
	stays := func(r *http.Request) error {
		synctest.Wait()
		if err := r.Context().Err(); err != nil {
			return fmt.Errorf("it was given up: %w", err)
		}
		time.Sleep(time.Second) // which Azure takes
		return nil
	}
	for name, tt := range map[string]struct {
		way  func(r *http.Request, asks, has, end func()) error
		want Reason // none for a change that is made
	}{
		"it waits for its connection": {func(r *http.Request, asks, _, end func()) error {
			asks()
			end()
			return gone(r)
		}, Other},
		"the end comes just before it asks for its connection": {func(r *http.Request, asks, _, end func()) error {
			end()
			synctest.Wait()
			asks()
			return gone(r)
		}, Other},
		"it gets its connection all the same": {func(r *http.Request, asks, has, end func()) error {
			asks()
			end()
			err := gone(r)
			has()
			return err
		}, Unsure},
		"it asks for another connection after its first": {func(r *http.Request, asks, has, end func()) error {
			asks()
			has()
			asks()
			end()
			return gone(r)
		}, Unsure},
		"it has its connection": {func(r *http.Request, asks, has, end func()) error {
			asks()
			has()
			end()
			return stays(r)
		}, ""},
		"its transport says nothing of connections": {func(r *http.Request, _, _, end func()) error {
			end()
			return stays(r)
		}, ""},
		"its transport never says that it has a connection, and Azure answers": {func(r *http.Request, asks, _, end func()) error {
			asks()
			end()
			<-r.Context().Done()
			time.Sleep(time.Second)
			return nil
		}, ""},
	} {
		for how, stops := range map[string]bool{"the session ends": false, "somebody asks for an end": true} {
			t.Run(name+", "+how, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					session, leave := context.WithCancel(context.Background())
					defer leave()
					stop := make(chan struct{})
					var ended time.Time
					end := func() {
						if ended = time.Now(); stops {
							close(stop)
						} else {
							leave()
						}
					}
					az := &connecting{Azure: fakeazure.New(changing())}
					az.way = func(r *http.Request, asks, has func()) error { return tt.way(r, asks, has, end) }
					client := New(&fakeCredential{}, egress.New(az))
					client.Session = session
					_, err := client.CreateSecret(Stoppable(t.Context(), stop), "myvault", "b", "hunter2", Properties{Enabled: true})
					p := Explain(err)
					switch took := time.Since(ended); {
					case ended.IsZero():
						t.Fatalf("the end never came: %v", err)
					case tt.want == "":
						if err != nil || took != time.Second || len(az.wrote) != 1 {
							t.Errorf("got %v after %v, and Azure got %v", err, took, az.wrote)
						}
					case took != 0 || len(az.wrote) != 0 || p == nil || p.Reason != tt.want:
						t.Errorf("got %+v after %v, and Azure got %v", p, took, az.wrote)
					case tt.want == Unsure:
						if Over(err) || Late(err) || errors.Is(err, ErrStopped) || strings.Contains(p.Message, "not sent") {
							t.Errorf("got %+v", p)
						}
					case stops:
						if !errors.Is(err, ErrStopped) {
							t.Errorf("got %v, want that it was stopped", err)
						}
					case p.Message != "you have signed out or signed in again since, so the change was not sent" || !Over(err):
						t.Errorf("got %+v", p)
					}
				})
			})
		}
	}
}

// slowly is an Azure that takes its time over each answer.
type slowly struct {
	*fakeazure.Azure
	takes func(*http.Request) time.Duration
}

func (s slowly) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.Azure.RoundTrip(r)
	select {
	case <-time.After(s.takes(r)):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	return resp, err
}

// The look at one of several secrets has two minutes, and so has its change.
// If the two shared them, a look that was slow would leave the change what is
// left, and Strongroom itself would cut off a change that Azure is making, so
// that nobody knew what has come of it.
func TestASlowLookLeavesTheChangeItsTime(t *testing.T) {
	for name, change := range map[string]func(context.Context, *Client) error{
		"DeleteListed": func(ctx context.Context, c *Client) error { return c.DeleteListed(ctx, "myvault", inList("a")) },
		"Enable":       func(ctx context.Context, c *Client) error { return c.Enable(ctx, "myvault", inList("a"), false) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v := vault("myvault")
				v.Secrets = []*fakeazure.Object{secret("a")}
				az := slowly{fakeazure.New(v), func(r *http.Request) time.Duration {
					if writes(r) {
						return 20 * time.Second
					}
					return 55 * time.Second // twice: the vault is asked first which token it takes
				}}
				start := time.Now()
				if err := change(t.Context(), New(&fakeCredential{}, egress.New(az))); err != nil {
					t.Errorf("got %+v after %v", Explain(err), time.Since(start))
				}
			})
		})
	}
}

// unhurried is an Azure that takes its time over each page of the versions of
// something, or says first that it is busy, or keeps the rest of one page.
type unhurried struct {
	*fakeazure.Azure
	each  time.Duration   // how long a page takes
	busy  bool            // whether each page is refused once, to be asked for again 7 seconds later
	stuck int             // which page never ends after its headers, if any
	pages int             // how many it has answered
	tried map[string]bool // the pages that it has refused
	wrote []string
}

func (u *unhurried) RoundTrip(r *http.Request) (*http.Response, error) {
	if writes(r) {
		u.wrote = append(u.wrote, r.Method+" "+r.URL.Path)
	}
	if r.Header.Get("Authorization") == "" || !strings.HasSuffix(r.URL.Path, "/versions") {
		return u.Azure.RoundTrip(r)
	}
	if page := r.URL.String(); u.busy && !u.tried[page] {
		u.tried[page] = true
		resp := answer(http.StatusTooManyRequests, "application/json", `{"error":{"code":"Throttled","message":"slow down"}}`)()
		resp.Header.Set("Retry-After", "7")
		return resp, nil
	}
	resp, err := u.Azure.RoundTrip(r)
	if u.pages++; err == nil && u.pages == u.stuck {
		resp.Body = stalled{r.Context()}
		return resp, nil
	}
	select {
	case <-time.After(u.each):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	return resp, err
}

// What is looked at before a change is the list of all versions of the thing,
// and that can have more pages than a few, with an Azure that is slow or busy
// over each of them. So the two minutes of such a look are for each page. A
// list whose pages all come is read to its end, which can take more than two
// minutes, and the change goes on: trying again would take as long. A page
// that does not come still ends the look two minutes later, and nothing is
// sent.
func TestALookAtManyVersionsHasTwoMinutesForEachPage(t *testing.T) {
	const many = 700 // 28 pages
	id := func(n int) string { return fmt.Sprintf("%032x", n) }
	at := func(n int) time.Time { return time.Unix(int64(1000+60*n), 0) }
	newest := Item{Kind: Secret, Name: "a", Enabled: true, Created: at(many - 1), Updated: at(many - 1)}
	item := func(_ Item, err error) error { return err }
	for name, look := range map[string]func(context.Context, *Client) error{
		"Changeable": func(ctx context.Context, c *Client) error { return c.Changeable(ctx, "myvault", "a") },
		"Deletable": func(ctx context.Context, c *Client) error {
			_, err := c.Deletable(ctx, "myvault", "a")
			return err
		},
		"Older": func(ctx context.Context, c *Client) error {
			_, err := c.Older(ctx, "myvault", "a", id(0))
			return err
		},
		"UpdateSecret, the tags": func(ctx context.Context, c *Client) error {
			return item(c.UpdateSecret(ctx, "myvault", "a", id(0), Properties{Enabled: true}, Properties{Enabled: true, Tags: map[string]string{"owner": "ada"}}))
		},
		"Enable":       func(ctx context.Context, c *Client) error { return c.Enable(ctx, "myvault", newest, false) },
		"DeleteListed": func(ctx context.Context, c *Client) error { return c.DeleteListed(ctx, "myvault", newest) },
		"DeletableKey": func(ctx context.Context, c *Client) error {
			_, err := c.DeletableKey(ctx, "myvault", "k")
			return err
		},
		"DeletableCertificate": func(ctx context.Context, c *Client) error {
			_, err := c.DeletableCertificate(ctx, "myvault", "cert")
			return err
		},
	} {
		for how, az := range map[string]unhurried{
			"each page takes 5 seconds":   {each: 5 * time.Second},
			"each page is busy at first":  {busy: true, tried: map[string]bool{}},
			"a page that does not come":   {each: 5 * time.Second, stuck: 20},
			"the first page does not end": {stuck: 1},
		} {
			t.Run(name+"/"+how, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					v := vault("myvault")
					v.AddCertificate("cert", "cert.example", t0, t0.AddDate(1, 0, 0))
					a, k, cert := secret("a"), secret("k"), v.Certificates[0]
					a.Versions, k.Versions = nil, nil
					shared := fakeazure.NewKey()
					for n := range many {
						a.Versions = append(a.Versions, &fakeazure.Version{ID: id(n), Value: "x", Created: at(n), Updated: at(n)})
						k.Versions = append(k.Versions, &fakeazure.Version{ID: id(n), Key: shared, Created: at(n), Updated: at(n)})
						if n > 0 {
							cert.Versions = append(cert.Versions, &fakeazure.Version{ID: id(n), CER: cert.Versions[0].CER, Created: at(n), Updated: at(n)})
						}
					}
					v.Secrets, v.Keys = append(v.Secrets, a), append(v.Keys, k)
					az.Azure = fakeazure.New(v)
					ctx, giveUp := context.WithCancel(t.Context())
					defer giveUp()
					from, ended := time.Now(), make(chan error, 1)
					go func() { ended <- look(ctx, New(&fakeCredential{}, egress.New(&az))) }()
					var err error
					select {
					case err = <-ended:
					case <-time.After(24 * time.Hour):
						t.Error("it has not ended after a day")
						giveUp()
						<-ended
						return
					}
					took := time.Since(from).Truncate(time.Second)
					switch p := Explain(err); {
					case az.stuck == 0:
						// All pages came, and took more than two minutes together.
						if err != nil || took <= 2*time.Minute {
							t.Errorf("got %+v after %v and %d pages", p, took, az.pages)
						}
					case p == nil || p.Reason != Unreachable || p.Message != "Azure did not answer in time, so the change was not sent" || len(az.wrote) != 0:
						t.Errorf("got %+v, and sent %v", p, az.wrote)
					case took != time.Duration(az.stuck-1)*az.each+2*time.Minute:
						t.Errorf("it ended after %v, want 2 minutes after page %d was asked for", took, az.stuck)
					}
				})
			})
		}
	}
}

// endlessly is an Azure whose lists of versions and of what is deleted have
// a page a second, and always a next one.
type endlessly struct {
	*fakeazure.Azure
	pages int
	wrote []string
}

func (e *endlessly) RoundTrip(r *http.Request) (*http.Response, error) {
	if writes(r) {
		e.wrote = append(e.wrote, r.Method+" "+r.URL.Path)
	}
	if r.Header.Get("Authorization") == "" || !strings.HasSuffix(r.URL.Path, "/versions") && !strings.HasPrefix(r.URL.Path, "/deleted") {
		return e.Azure.RoundTrip(r)
	}
	select {
	case <-time.After(time.Second):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	e.pages++
	return answer(http.StatusOK, "application/json", `{"value":[],"nextLink":"https://myvault.vault.azure.net`+r.URL.Path+`?api-version=7.5&$skiptoken=`+strconv.Itoa(e.pages)+`"}`)(), nil
}

// Nobody can stop the change of one thing. Each page of what is looked at
// before it has two minutes, and the list has a last page that it may have,
// but that is forty thousand pages: a list whose pages keep coming in time
// would keep the change for half a day. So all the pages of such a look have
// ten minutes together. Then it ends as it does after a page that did not
// come, and nothing is sent.
func TestALookWhosePagesKeepComingHasAnEnd(t *testing.T) {
	for name, look := range map[string]func(context.Context, *Client) error{
		"Changeable": func(ctx context.Context, c *Client) error { return c.Changeable(ctx, "myvault", "a") },
		"Deletable": func(ctx context.Context, c *Client) error {
			_, err := c.Deletable(ctx, "myvault", "a")
			return err
		},
		"Enable":       func(ctx context.Context, c *Client) error { return c.Enable(ctx, "myvault", inList("a"), false) },
		"DeleteListed": func(ctx context.Context, c *Client) error { return c.DeleteListed(ctx, "myvault", inList("a")) },
		"DeletableKey": func(ctx context.Context, c *Client) error {
			_, err := c.DeletableKey(ctx, "myvault", "k")
			return err
		},
		"DeletableCertificate": func(ctx context.Context, c *Client) error {
			_, err := c.DeletableCertificate(ctx, "myvault", "cert")
			return err
		},
		"Purge": func(ctx context.Context, c *Client) error { return c.Purge(ctx, "myvault", Secret, "a", DeletedItem{}) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				az := &endlessly{Azure: fakeazure.New(vault("myvault"))}
				from := time.Now()
				err := look(t.Context(), New(&fakeCredential{}, egress.New(az)))
				took := time.Since(from).Truncate(time.Second)
				if p := Explain(err); p == nil || p.Reason != Unreachable || p.Message != "Azure did not answer in time, so the change was not sent" || len(az.wrote) != 0 {
					t.Errorf("got %+v, and sent %v", p, az.wrote)
				}
				if took != 10*time.Minute {
					t.Errorf("it ended after %v and %d pages, want 10 minutes", took, az.pages)
				}
			})
		})
	}
}

// emptily is an Azure whose list of the versions of the name new has empty
// pages, each after five seconds.
type emptily struct {
	*fakeazure.Azure
	last  int // the page that names no next one, if any
	stuck int // the page that never comes, if any
	pages int
	wrote []string
}

func (e *emptily) RoundTrip(r *http.Request) (*http.Response, error) {
	if writes(r) {
		e.wrote = append(e.wrote, r.Method+" "+r.URL.Path)
	}
	if r.Header.Get("Authorization") == "" || !strings.HasSuffix(r.URL.Path, "/new/versions") {
		return e.Azure.RoundTrip(r)
	}
	e.pages++
	wait := time.After(5 * time.Second)
	if e.pages == e.stuck {
		wait = nil
	}
	select {
	case <-wait:
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	next := `"https://myvault.vault.azure.net` + r.URL.Path + `?api-version=7.5&$skiptoken=` + strconv.Itoa(e.pages) + `"`
	if e.pages == e.last {
		next = "null"
	}
	return answer(http.StatusOK, "application/json", `{"value":[],"nextLink":`+next+`}`)(), nil
}

// Whether a name is free is a list as well: the versions of that name, which
// Azure can send in pages that have nothing. It is read as the versions of a
// thing are before a change: each page has two minutes, and all of them ten
// together. So a list whose pages all come is read to its end, and the thing
// is made. A page that does not come ends the look two minutes later, pages
// that keep coming end it after ten, and nothing is sent then.
func TestTheLookForAFreeNameHasTwoMinutesForEachPage(t *testing.T) {
	item := func(_ Item, err error) error { return err }
	for name, make := range map[string]func(context.Context, *Client) error{
		"CreateSecret": func(ctx context.Context, c *Client) error {
			return item(c.CreateSecret(ctx, "myvault", "new", "hunter2", Properties{Enabled: true}))
		},
		"CopySecret": func(ctx context.Context, c *Client) error {
			return item(c.CopySecret(ctx, "myvault", "a", "myvault", "new"))
		},
		"CreateKey":         keyChanges["CreateKey"].do,
		"CreateCertificate": keyChanges["CreateCertificate"].do,
		"ImportCertificate": keyChanges["ImportCertificate"].do,
	} {
		for how, az := range map[string]emptily{
			"thirty pages, and the last": {last: 30},
			"a page that does not come":  {stuck: 3},
			"pages that keep coming":     {},
		} {
			t.Run(name+"/"+how, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					v := vault("myvault")
					v.Secrets = []*fakeazure.Object{secret("a")}
					az.Azure = fakeazure.New(v)
					from := time.Now()
					err := make(t.Context(), New(&fakeCredential{}, egress.New(&az)))
					took := time.Since(from).Truncate(time.Second)
					late := Explain(err) != nil && Explain(err).Reason == Unreachable && Explain(err).Message == "Azure did not answer in time, so the change was not sent" && len(az.wrote) == 0
					switch {
					case az.last > 0:
						if err != nil || len(az.wrote) != 1 || took < 150*time.Second {
							t.Errorf("got %+v after %v and %d pages, and sent %v", Explain(err), took, az.pages, az.wrote)
						}
					case !late:
						t.Errorf("got %+v, and sent %v", Explain(err), az.wrote)
					case az.stuck > 0 && took != 2*time.Minute+10*time.Second:
						t.Errorf("it ended after %v, want 2 minutes after page %d was asked for", took, az.stuck)
					case az.stuck == 0 && took != 10*time.Minute:
						t.Errorf("it ended after %v and %d pages, want 10 minutes", took, az.pages)
					}
				})
			})
		}
	}
}

// A copy and an import also wait for what they read before they change
// anything: the value that is to go to the other vault, and whether its name is
// free there. Whoever changes several secrets looks at each one first. Such an
// answer can stall like the one to a change, and nobody can stop a copy before
// its next secret. So each of these reads has the same end. Nothing was changed
// when it comes, so nobody has to wonder what Azure has done: it did not
// answer. The look at a key or a certificate after the user's yes is such a
// read as well: whoever has said yes does not wait for good either. Nor does
// whoever is about to be asked: what is read of a secret, a key or a
// certificate before the question has the same end, and so has what is read
// of a secret after the yes.
func TestAReadForAChangeWhoseAnswerNeverEnds(t *testing.T) {
	item := func(_ Item, err error) error { return err }
	copied := func(ctx context.Context, c *Client) error {
		return item(c.CopySecret(ctx, "myvault", "a", "myvault", "b"))
	}
	versions := func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/secrets/b/versions") }
	looks := func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/secrets/a/versions") }
	for name, tt := range map[string]struct {
		change func(context.Context, *Client) error
		stuck  func(*http.Request) bool
		read   bool // whether it is something else than the value that was not read
	}{
		"CopySecret, the value": {copied, func(r *http.Request) bool { return strings.Contains(r.URL.Path, "/secrets/a") }, false},
		"CopySecret, the name":  {copied, versions, true},
		"CreateSecret, the name": {func(ctx context.Context, c *Client) error {
			return item(c.CreateSecret(ctx, "myvault", "b", "hunter2", Properties{Enabled: true}))
		}, versions, true},
		"CreateKey, the name":        {keyChanges["CreateKey"].do, func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, "/keys/new/versions") }, true},
		"DeleteListed, the versions": {func(ctx context.Context, c *Client) error { return c.DeleteListed(ctx, "myvault", inList("a")) }, looks, true},
		"Enable, the versions":       {func(ctx context.Context, c *Client) error { return c.Enable(ctx, "myvault", inList("a"), false) }, looks, true},
		"NewKeyVersion, the key":     {keyChanges["NewKeyVersion"].do, func(r *http.Request) bool { return r.URL.Path == "/keys/k/" }, true},
		"DeleteKey, the versions":    {keyChanges["DeleteKey"].do, func(r *http.Request) bool { return r.URL.Path == "/keys/k/versions" }, true},
		"DeleteCertificate, the versions": {keyChanges["DeleteCertificate"].do, func(r *http.Request) bool {
			return r.URL.Path == "/certificates/cert/versions"
		}, true},
		"DeleteCertificate, the certificate": {keyChanges["DeleteCertificate"].do, func(r *http.Request) bool {
			return r.URL.Path == "/certificates/cert/"
		}, true},
		"CreateCertificate, the name": {keyChanges["CreateCertificate"].do, func(r *http.Request) bool {
			return r.URL.Path == "/certificates/new/versions"
		}, true},
		"ImportCertificate, the name": {keyChanges["ImportCertificate"].do, func(r *http.Request) bool {
			return r.URL.Path == "/certificates/new/versions"
		}, true},
		"Deletable, the versions": {func(ctx context.Context, c *Client) error {
			_, err := c.Deletable(ctx, "myvault", "a")
			return err
		}, looks, true},
		"DeleteSecret, the versions": {func(ctx context.Context, c *Client) error {
			return c.DeleteSecret(ctx, "myvault", "a", Deletable{1, 90})
		}, looks, true},
		"Changeable, the versions": {func(ctx context.Context, c *Client) error { return c.Changeable(ctx, "myvault", "a") }, looks, true},
		"AddVersion, the versions": {func(ctx context.Context, c *Client) error {
			return item(c.AddVersion(ctx, "myvault", "a", "hunter2", Properties{}, Properties{Enabled: true}))
		}, looks, true},
		"Older, the versions": {func(ctx context.Context, c *Client) error {
			_, err := c.Older(ctx, "myvault", "a", only)
			return err
		}, looks, true},
		"MakeCurrent, the versions": {func(ctx context.Context, c *Client) error {
			return item(c.MakeCurrent(ctx, "myvault", "a", Restorable{Old: Item{Version: only}}))
		}, looks, true},
		"UpdateSecret, the tags": {func(ctx context.Context, c *Client) error {
			return item(c.UpdateSecret(ctx, "myvault", "a", only, Properties{Enabled: true}, Properties{Enabled: true, Tags: map[string]string{"owner": "ada"}}))
		}, looks, true},
		"Renewable, the key": {func(ctx context.Context, c *Client) error {
			_, err := c.Renewable(ctx, "myvault", "k")
			return err
		}, func(r *http.Request) bool { return r.URL.Path == "/keys/k/" }, true},
		"DeletableKey, the versions": {func(ctx context.Context, c *Client) error {
			_, err := c.DeletableKey(ctx, "myvault", "k")
			return err
		}, func(r *http.Request) bool { return r.URL.Path == "/keys/k/versions" }, true},
		"DeletableCertificate, the versions": {func(ctx context.Context, c *Client) error {
			_, err := c.DeletableCertificate(ctx, "myvault", "cert")
			return err
		}, func(r *http.Request) bool { return r.URL.Path == "/certificates/cert/versions" }, true},
		"DeletableCertificate, the certificate": {func(ctx context.Context, c *Client) error {
			_, err := c.DeletableCertificate(ctx, "myvault", "cert")
			return err
		}, func(r *http.Request) bool { return r.URL.Path == "/certificates/cert/" }, true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v := vault("myvault")
				v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: only, Value: "value of a"})}
				before := len(stock(v).Secrets)
				asked := 0
				az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }}
				az.stuck = func(r *http.Request) bool {
					if !tt.stuck(r) {
						return false
					}
					asked++
					return true
				}
				client := New(&fakeCredential{}, egress.New(az))
				ctx, giveUp := context.WithCancel(t.Context())
				defer giveUp()
				start, ended := time.Now(), make(chan error, 1)
				go func() { ended <- tt.change(ctx, client) }()
				select {
				case err := <-ended:
					var kept *NotRead
					if p := Explain(err); p == nil || p.Reason != Unreachable || !strings.Contains(p.Message, "did not answer in time") || errors.As(err, &kept) == tt.read {
						t.Errorf("got %+v from %T, want that Azure did not answer", p, err)
					}
					if took := time.Since(start).Truncate(time.Second); took != 2*time.Minute {
						t.Errorf("it ended after %v, want 2 minutes", took)
					}
				case <-time.After(24 * time.Hour):
					t.Error("it has not ended after a day")
					giveUp()
					<-ended
				}
				// It was asked once, and nothing was sent that changes anything.
				if asked != 1 || len(az.wrote) != 0 || len(v.Secrets) != before {
					t.Errorf("asked %d times, sent %v, and the vault has %d secrets", asked, az.wrote, len(v.Secrets))
				}
			})
		})
	}
}

// Whoever changes several secrets reads the list of their vault first, and so
// do a copy and an import. Those two also read what is deleted in the vault
// that gets new secrets, and a copy reads which vaults Azure lists. Nobody can
// give up on any of these, so a page of such a list that stalls has the same
// end. A long list that is only slow is read to its end: the two minutes are
// for each page. The window can give up on the lists of a vault that it reads
// itself, and no change waits for them, so those have no such end.
func TestAListForAChangeWhoseAnswerNeverEnds(t *testing.T) {
	// 60 secrets, as many deleted ones and four vaults: three pages of each or more.
	many := func() *fakeazure.Azure {
		v := vault("myvault")
		for range 60 {
			v.Secrets = append(v.Secrets, secret("s-"+fakeazure.VersionID()))
			v.Deleted = append(v.Deleted, &fakeazure.Deleted{Object: secret("d-" + fakeazure.VersionID())})
		}
		az := fakeazure.New(v, vault("second"), vault("third"), vault("fourth"))
		az.GraphPage = 1
		return az
	}
	for what, list := range map[string]struct {
		path  string
		items int
		read  func(context.Context, *Client) (int, error)
		// window reads the same list as the window does, or is nil if it has no
		// part in it.
		window func(context.Context, *Client) (int, error)
	}{
		"the secrets": {"/secrets", 60, func(ctx context.Context, c *Client) (int, error) {
			got, err := c.Secrets(ctx, "myvault")
			return len(got), err
		}, nil},
		"what is deleted": {"/deletedsecrets", 60, func(ctx context.Context, c *Client) (int, error) {
			got, err := c.DeletedItems(ForChange(ctx), "myvault", Secret)
			return len(got), err
		}, func(ctx context.Context, c *Client) (int, error) {
			got, err := c.DeletedItems(ctx, "myvault", Secret)
			return len(got), err
		}},
		"the vaults": {"/providers/Microsoft.ResourceGraph/resources", 4, func(ctx context.Context, c *Client) (int, error) {
			got, err := c.Vaults(ctx)
			return len(got), Unsent(ForChange(ctx), err)
		}, nil},
	} {
		// stuck is an Azure whose answer with this page of the list never ends.
		stuck := func(page int) *losing {
			az, asked := &losing{Azure: many(), lost: func(*http.Request) bool { return false }}, 0
			az.stuck = func(r *http.Request) bool {
				if r.URL.Path != list.path {
					return false
				}
				asked++
				return asked == page
			}
			return az
		}
		for name, page := range map[string]int{"the first page": 1, "a later page": 3} {
			t.Run(what+", "+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					client := New(&fakeCredential{}, egress.New(stuck(page)))
					ctx, giveUp := context.WithCancel(t.Context())
					defer giveUp()
					start, ended := time.Now(), make(chan error, 1)
					go func() {
						got, err := list.read(ctx, client)
						if got != 0 {
							t.Errorf("got %d of a list without an end", got)
						}
						ended <- err
					}()
					select {
					case err := <-ended:
						if p := Explain(err); p == nil || p.Reason != Unreachable || !strings.Contains(p.Message, "did not answer in time") || !Late(err) {
							t.Errorf("got %+v from %T, want that Azure did not answer", p, err)
						}
						if took := time.Since(start).Truncate(time.Second); took != 2*time.Minute {
							t.Errorf("it ended after %v, want 2 minutes", took)
						}
					case <-time.After(24 * time.Hour):
						t.Error("it has not ended after a day")
						giveUp()
						<-ended
					}
				})
			})
		}
		t.Run(what+", only slow", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				az := slowly{many(), func(*http.Request) time.Duration { return 50 * time.Second }}
				start := time.Now()
				got, err := list.read(t.Context(), New(&fakeCredential{}, egress.New(az)))
				if took := time.Since(start); err != nil || got != list.items || took < 3*time.Minute {
					t.Errorf("a slow list: got %d, %+v after %v", got, Explain(err), took)
				}
			})
		})
		if list.window == nil {
			continue
		}
		t.Run(what+", for the window", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := New(&fakeCredential{}, egress.New(stuck(1)))
				ctx, giveUp := context.WithCancel(t.Context())
				defer giveUp()
				ended := make(chan error, 1)
				go func() {
					_, err := list.window(ctx, client)
					ended <- err
				}()
				select {
				case err := <-ended:
					t.Fatalf("it ended by itself: %v", err)
				case <-time.After(24 * time.Hour):
				}
				giveUp()
				if err := <-ended; !errors.Is(err, context.Canceled) || Late(err) || strings.Contains(err.Error(), "the change was not sent") {
					t.Errorf("got %v, want that somebody gave up", err)
				}
			})
		})
	}
}

// A session reads Azure's list of vaults once for every call that waits for
// it, and a call that is given up does not end that read. So it ends by
// itself, whether a change waits for it or not: each page has two minutes.
// After them the window hears that Azure did not answer, and nothing about a
// change.
func TestTheListOfVaultsHasAnEndWithoutAChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		az := &losing{Azure: fakeazure.New(vault("myvault")), lost: func(*http.Request) bool { return false }}
		az.stuck = func(r *http.Request) bool { return strings.Contains(r.URL.Path, "ResourceGraph") }
		client := New(&fakeCredential{}, egress.New(az))
		ctx, giveUp := context.WithCancel(t.Context())
		defer giveUp()
		start, ended := time.Now(), make(chan error, 1)
		go func() {
			_, err := client.Vaults(ctx)
			ended <- err
		}()
		select {
		case err := <-ended:
			if p := Explain(Unsent(ctx, err)); p == nil || p.Reason != Unreachable || p.Message != "Azure did not answer in time" || Late(err) {
				t.Errorf("got %+v from %T, want that Azure did not answer", p, err)
			}
			if took := time.Since(start).Truncate(time.Second); took != 2*time.Minute {
				t.Errorf("it ended after %v, want 2 minutes", took)
			}
		case <-time.After(24 * time.Hour):
			t.Error("it has not ended after a day")
			giveUp()
			<-ended
		}
	})
}

// Azure gets the value of a secret, and its no can repeat what it was sent,
// as a fault of its own can. No error of a new secret, a new version or a
// version that is made the current one says the value: neither what the
// window gets of it, nor what somebody could print of it. Such an answer is
// told in Strongroom's words, as the no or the unclear answer that it was.
func TestNoErrorRepeatsTheValueThatWasSent(t *testing.T) {
	const first = "11111111111111111111111111111111"
	for how, send := range map[string]func(*Client, string) error{
		"a new secret": func(c *Client, value string) error {
			_, err := c.CreateSecret(t.Context(), "myvault", "new", value, Properties{Enabled: true})
			return err
		},
		"a new version": func(c *Client, value string) error {
			_, err := c.AddVersion(t.Context(), "myvault", "a", value, Properties{Enabled: true}, Properties{Enabled: true})
			return err
		},
		"an older version once more": func(c *Client, _ string) error {
			seen, err := c.Older(t.Context(), "myvault", "a", first)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.MakeCurrent(t.Context(), "myvault", "a", seen)
			return err
		},
	} {
		for name, answer := range map[string]struct {
			status int
			body   string
			value  string
			want   Reason
		}{
			"Azure's no":                    {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"Property value has the invalid value hunter2"}}`, "hunter2", Other},
			"Azure's no with more to it":    {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"The secret cannot be saved.","details":[{"message":"value was hunter2"}]}}`, "hunter2", Other},
			"Azure's no with it somewhere":  {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"The secret cannot be saved.","innererror":{"code":"hunter2"}}}`, "hunter2", Other},
			"Azure's no in the way of JSON": {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"Property value has the invalid value hunter\u00222"}}`, `hunter"2`, Other},
			"Azure's no without the right":  {http.StatusForbidden, `{"error":{"code":"Forbidden","message":"hunter2 may not be saved","innererror":{"code":"ForbiddenByRbac"}}}`, "hunter2", NoRole},
			"a fault in Azure's words":      {http.StatusInternalServerError, `{"error":{"code":"InternalServerError","message":"hunter2 could not be saved"}}`, "hunter2", Unsure},
			"a busy Azure in its words":     {http.StatusTooManyRequests, `{"error":{"code":"Throttled","message":"Too many requests with hunter2"}}`, "hunter2", Throttled},
			// An answer can repeat the value in another writing than it was sent
			// in, or a part of a long one.
			"Azure's no with it as JSON in a text":      {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"Cannot save {\"value\":\"hunter\\\"2\"}"}}`, `hunter"2`, Other},
			"Azure's no with it as a URL writes it":     {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"Cannot save value=hunter%222"}}`, `hunter"2`, Other},
			"Azure's no without the spaces at its ends": {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"The value hunter2 cannot be saved."}}`, " hunter2\n", Other},
			"Azure's no with a part of it":              {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"The value may not begin with hunter2 is the first of the wor"}}`, "hunter2 is the first of the words of a value that goes on for a while", Other},
			"a fault with a part of it":                 {http.StatusInternalServerError, `{"error":{"code":"InternalServerError","message":"hunter2 is the first of the wor"}}`, "hunter2 is the first of the words of a value that goes on for a while", Unsure},
		} {
			v := vault("myvault")
			v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: first, Value: answer.value, Created: t0, Updated: t0}, &fakeazure.Version{Value: "now", Created: t0.Add(time.Hour), Updated: t0.Add(time.Hour)})}
			az := fakeazure.New(v)
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if !writes(r) {
					return false
				}
				w.WriteHeader(answer.status)
				_, _ = w.Write([]byte(answer.body))
				return true
			}
			client, _ := connect(az)
			client.options.Retry.MaxRetries = -1
			err := send(client, answer.value)
			p := Explain(err)
			if p == nil || p.Reason != answer.want || strings.Contains(err.Error(), "hunter") || strings.Contains(p.Message, "hunter") {
				t.Errorf("%s, %s: got %v", how, name, err)
				continue
			}
			if told, _ := json.Marshal(p); strings.Contains(string(told), "hunter") {
				t.Errorf("%s, %s: the window gets %s", how, name, told)
			}
			if strings.HasPrefix(name, "Azure's no") && !strings.Contains(err.Error(), "Azure refused the secret. Its words are not shown here, because they repeat the value of the secret") {
				t.Errorf("%s, %s: got %v", how, name, err)
			}
			if answer.want == Unsure && !strings.Contains(p.Message, "the change was sent, and the answer to it is not shown here, because it repeats the value of the secret") {
				t.Errorf("%s, %s: got %v", how, name, err)
			}
			if len(changes(az)) != 1 {
				t.Errorf("%s, %s: sent %v", how, name, changes(az))
			}
		}
	}
	// A value can be as short as a digit, which every answer has somewhere.
	// Its words are not shown then either, and what Strongroom knows of the
	// answer stays: why Azure said no, and the address that its firewall saw.
	az := fakeazure.New(vault("myvault"))
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if writes(r) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"Forbidden","message":"Client address is not authorized and caller is not a trusted service.\r\nClient address: 203.0.113.7","innererror":{"code":"ForbiddenByFirewall"}}}`))
		}
		return writes(r)
	}
	client, _ := connect(az)
	_, err := client.CreateSecret(t.Context(), "myvault", "new", "1", Properties{Enabled: true})
	if p := Explain(err); p == nil || p.Reason != Firewall || p.Address != "203.0.113.7" || !p.Public || p.Message != "Azure refused the secret. Its words are not shown here, because they repeat the value of the secret" || err.Error() != p.Message {
		t.Errorf("got %+v, %v", p, err)
	}
	// An answer that does not say the value is told as it was.
	az = fakeazure.New(vault("myvault"))
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if writes(r) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"BadParameter","message":"The secret cannot be saved."}}`))
		}
		return writes(r)
	}
	client, _ = connect(az)
	_, err = client.CreateSecret(t.Context(), "myvault", "new", "hunter2", Properties{Enabled: true})
	if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, "The secret cannot be saved.") {
		t.Errorf("got %v", err)
	}
}

// Only an answer can repeat what was sent. A change that has no answer is
// told as what it is, whatever went with it: a password or a value can be as
// short as a letter, which the words for being offline have as well. So
// whoever is offline hears that, whoever has to sign in is offered it, and a
// change whose answer did not end in time is told as that.
func TestAChangeWithoutAnAnswerIsToldAsItIs(t *testing.T) {
	short := chosen
	short.password = newValue("a")
	for what, send := range map[string]func(context.Context, *Client) error{
		"a file with the password a": func(ctx context.Context, c *Client) error {
			_, err := c.ImportCertificate(ctx, "myvault", "new", short)
			return err
		},
		"a secret with the value a": func(ctx context.Context, c *Client) error {
			_, err := c.CreateSecret(ctx, "myvault", "new", "a", Properties{Enabled: true})
			return err
		},
	} {
		t.Run(what, func(t *testing.T) {
			offline := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("network is unreachable")}
			need := &auth.SignInRequiredError{Err: errors.New("Azure wants to check that it is still you")}
			// What the change needs a token for, once the look at the name is over.
			for how, tt := range map[string]struct {
				token error
				want  Reason
			}{
				"offline before it is sent": {offline, Unreachable},
				"a sign-in that is needed":  {need, Other},
			} {
				az := fakeazure.New(vault("myvault"))
				cred := &fakeCredential{short: true}
				client := New(cred, egress.New(az))
				az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
					if strings.HasSuffix(r.URL.Path, "/new/versions") && r.Header.Get("Authorization") != "" {
						cred.mu.Lock()
						cred.err = tt.token
						cred.mu.Unlock()
					}
					return false
				}
				err := send(t.Context(), client)
				if p := Explain(err); p == nil || p.Reason != tt.want || !errors.Is(err, tt.token) || p.Message != err.Error() || strings.Contains(p.Message, "repeat") || len(changes(az)) != 0 {
					t.Errorf("%s: got %+v, %v, after %v", how, p, err, changes(az))
				}
			}
			// The change leaves, and the network fails before an answer comes.
			az := &losing{Azure: fakeazure.New(vault("myvault")), lost: writes}
			err := send(t.Context(), New(&fakeCredential{}, egress.New(az)))
			if p := Explain(err); p == nil || p.Reason != Unsure || !strings.Contains(p.Message, "connection reset by peer") || strings.Contains(p.Message, "repeat") || len(az.wrote) != 1 {
				t.Errorf("offline after it was sent: got %+v after %v", p, az.wrote)
			}
			// The answer begins and does not end.
			synctest.Test(t, func(t *testing.T) {
				az := &losing{Azure: fakeazure.New(vault("myvault")), lost: func(*http.Request) bool { return false }, stalls: true}
				err := send(t.Context(), New(&fakeCredential{}, egress.New(az)))
				if p := Explain(err); p == nil || p.Reason != Unsure || p.Message != "the change was sent, but the answer to it did not end in time" || len(az.wrote) != 1 {
					t.Errorf("an answer that does not end: got %+v after %v", p, az.wrote)
				}
			})
		})
	}
}
