package azure

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"

	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

// key is a key with these versions, or with one.
func key(name string, versions ...*fakeazure.Version) *fakeazure.Object {
	if len(versions) == 0 {
		versions = []*fakeazure.Version{{}}
	}
	for _, v := range versions {
		v.Key = fakeazure.NewKey()
	}
	return secret(name, versions...)
}

// removal is how one kind of thing is looked at and deleted.
type removal struct {
	kind   Kind
	look   func(*Client, context.Context, string, string) (Removable, error)
	delete func(*Client, context.Context, string, string, Removable) error
	// vault returns a vault that has one such thing named a, with two versions.
	vault func() *fakeazure.Vault
	// answer is what Azure says where look reads whether the thing would be
	// kept, with these attributes, and asked is the path of that.
	asked, answer string
}

var removals = []removal{
	{Key, (*Client).DeletableKey, (*Client).DeleteKey, func() *fakeazure.Vault {
		v := vault("myvault")
		v.Keys = []*fakeazure.Object{key("a", &fakeazure.Version{Created: t0}, &fakeazure.Version{Created: t0.Add(time.Hour)})}
		return v
	}, "/keys/a/versions", `{"value":[{"kid":"https://myvault.vault.azure.net/keys/a/11111111111111111111111111111111","attributes":{%s}}]}`},
	{Certificate, (*Client).DeletableCertificate, (*Client).DeleteCertificate, func() *fakeazure.Vault {
		v := vault("myvault")
		v.AddCertificate("a", "a.example", t0, t0.AddDate(1, 0, 0))
		renewed := &fakeazure.Version{ID: fakeazure.VersionID(), Created: t0.Add(time.Hour), CER: fakeazure.NewCertificate("a.example", t0, t0.AddDate(2, 0, 0))}
		v.Certificates[0].Versions = append(v.Certificates[0].Versions, renewed)
		return v
	}, "/certificates/a/", `{"id":"https://myvault.vault.azure.net/certificates/a/11111111111111111111111111111111","attributes":{%s}}`},
}

// only is the ID of the one version of the key and of the certificate that
// stock gives a vault.
const only = "cccccccccccccccccccccccccccccccc"

// stock gives a vault what keyChanges are about.
func stock(v *fakeazure.Vault) *fakeazure.Vault {
	v.Keys = append(v.Keys, key("k", &fakeazure.Version{ID: only}))
	v.AddCertificate("cert", "cert.example", t0, t0.AddDate(1, 0, 0))
	for _, of := range [][]*fakeazure.Object{v.Certificates, v.Keys, v.Secrets} {
		of[len(of)-1].Versions[0].ID = only
	}
	return v
}

func stocked() *fakeazure.Vault { return stock(vault("myvault")) }

// keyChanges are the changes to keys and certificates, each as if the user had
// said yes to it, with the right that Azure wants for it.
var keyChanges = map[string]struct {
	do    func(context.Context, *Client) error
	right string
}{
	"DeleteKey": {func(ctx context.Context, c *Client) error {
		return c.DeleteKey(ctx, "myvault", "k", Removable{Deletable{1, 90}, true, only})
	}, "keys/delete"},
	"DeleteCertificate": {func(ctx context.Context, c *Client) error {
		return c.DeleteCertificate(ctx, "myvault", "cert", Removable{Deletable{1, 90}, true, only})
	}, "certificates/delete"},
	"CreateKey": {func(ctx context.Context, c *Client) error {
		_, err := c.CreateKey(ctx, "myvault", KeySpec{Name: "new", Kind: "RSA", Size: 2048})
		return err
	}, "keys/create/action"},
	"NewKeyVersion": {func(ctx context.Context, c *Client) error {
		_, err := c.NewKeyVersion(ctx, "myvault", "k", Renewable{Like: KeySpec{Name: "k", Kind: "EC", Curve: "P-256"}, Operations: []string{"sign", "verify"}, version: only})
		return err
	}, "keys/create/action"},
	"CreateCertificate": {func(ctx context.Context, c *Client) error {
		_, err := c.CreateCertificate(ctx, "myvault", wanted(nil))
		return err
	}, "certificates/create/action"},
	"ImportCertificate": {func(ctx context.Context, c *Client) error {
		_, err := c.ImportCertificate(ctx, "myvault", "new", chosen)
		return err
	}, "certificates/import/action"},
}

// A change to a key or a certificate that Azure refuses is told as what the
// user can do about it, as with a secret: no role, no access policy, a
// firewall, a busy Azure.
func TestKeyChangesSayWhyNot(t *testing.T) {
	for name, change := range keyChanges {
		// The vault can say no to everything, and so to what is read first.
		for refuse, want := range map[string]Reason{fakeazure.NoRole: NoRole, fakeazure.NoPolicy: NoPolicy, fakeazure.Firewall: Firewall, fakeazure.PrivateOnly: PrivateOnly} {
			v := stocked()
			v.Refuse = refuse
			az := fakeazure.New(v)
			client, _ := connect(az)
			if p := Explain(change.do(t.Context(), client)); p == nil || p.Reason != want || len(changes(az)) != 0 {
				t.Errorf("%s, %s: got %+v, and sent %v", name, refuse, p, changes(az))
			}
		}
		// Or only to the change, and then it names the right that is missing.
		v := stocked()
		v.ReadOnly = true
		client, _ := connect(fakeazure.New(v))
		if p := Explain(change.do(t.Context(), client)); p == nil || p.Reason != NoRole || !strings.Contains(p.Message, "'Microsoft.KeyVault/vaults/"+change.right+"'") {
			t.Errorf("%s, where nothing may change: got %+v", name, p)
		}
		for how, tt := range map[string]struct {
			status         int
			inner, message string
			want           Reason
		}{
			"no access policy": {http.StatusForbidden, "AccessDenied", "The user does not have the permission on key vault 'myvault'.", NoPolicy},
			"a firewall":       {http.StatusForbidden, "ForbiddenByFirewall", "Client address is not authorized and caller is not a trusted service.\r\nClient address: 203.0.113.7", Firewall},
			"private only":     {http.StatusForbidden, "ForbiddenByConnection", "Public network access is disabled.", PrivateOnly},
			"a busy Azure":     {http.StatusTooManyRequests, "", "Too many requests.", Throttled},
		} {
			az := fakeazure.New(stocked())
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if !writes(r) {
					return false
				}
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprintf(w, `{"error":{"code":"Refused","message":%q,"innererror":{"code":%q}}}`, tt.message, tt.inner)
				return true
			}
			client, _ := connect(az)
			if p := Explain(change.do(t.Context(), client)); p == nil || p.Reason != tt.want || len(changes(az)) != 1 {
				t.Errorf("%s, %s: got %+v, and sent %v", name, how, p, changes(az))
			}
		}
	}
}

// Azure says with every yes which secret, key or certificate it is about. A
// yes that names another one, or one in another vault, is not a yes to what
// was asked. Something on the way may have answered, and nobody knows what
// Azure has done. A deletion is not waited for then either, and does not count
// as done because the thing never shows up among the deleted ones, and nobody
// waits for something to be back that Azure has not said it brings back. The
// yes to a change of one version names that version as well.
func TestAYesAboutSomethingElse(t *testing.T) {
	const version = "11111111111111111111111111111111"
	const id = "/" + version
	item := func(_ Item, err error) error { return err }
	on := Properties{Enabled: true}
	// asked is the kind and the name that the yes to a change has to name, and
	// version says that the change is for the version of that ID.
	type yesTo struct {
		do      func(context.Context, *Client) error
		asked   string
		version bool
	}
	all := map[string]yesTo{
		"CreateSecret": {func(ctx context.Context, c *Client) error {
			return item(c.CreateSecret(ctx, "myvault", "b", "hunter2", on))
		}, "secrets/b", false},
		"AddVersion": {func(ctx context.Context, c *Client) error {
			return item(c.AddVersion(ctx, "myvault", "a", "hunter2", on, on))
		}, "secrets/a", false},
		"MakeCurrent": {func(ctx context.Context, c *Client) error {
			seen, err := c.Older(ctx, "myvault", "two", version)
			if err != nil {
				return err
			}
			return item(c.MakeCurrent(ctx, "myvault", "two", seen))
		}, "secrets/two", false},
		"CopySecret": {func(ctx context.Context, c *Client) error {
			return item(c.CopySecret(ctx, "myvault", "a", "myvault", "b"))
		}, "secrets/b", false},
		"UpdateSecret": {func(ctx context.Context, c *Client) error {
			return item(c.UpdateSecret(ctx, "myvault", "a", version, on, Properties{}))
		}, "secrets/a", true},
		"Enable": {func(ctx context.Context, c *Client) error { return c.Enable(ctx, "myvault", inList("a"), false) }, "secrets/a", true},
		"DeleteSecret": {func(ctx context.Context, c *Client) error {
			return c.DeleteSecret(ctx, "myvault", "a", Deletable{1, 90})
		}, "secrets/a", false},
		"DeleteListed": {func(ctx context.Context, c *Client) error { return c.DeleteListed(ctx, "myvault", inList("a")) }, "secrets/a", false},
		"RecoverSecret": {func(ctx context.Context, c *Client) error {
			return c.Recover(ctx, "myvault", Secret, "old")
		}, "secrets/old", false},
		"RecoverKey": {func(ctx context.Context, c *Client) error {
			return c.Recover(ctx, "myvault", Key, "old-key")
		}, "keys/old-key", false},
		"RecoverCertificate": {func(ctx context.Context, c *Client) error {
			return c.Recover(ctx, "myvault", Certificate, "old-cert")
		}, "certificates/old-cert", false},
	}
	for name, asked := range map[string]string{"DeleteKey": "keys/k", "DeleteCertificate": "certificates/cert", "CreateKey": "keys/new", "NewKeyVersion": "keys/k"} {
		all[name] = yesTo{keyChanges[name].do, asked, false}
	}
	for name, change := range all {
		kind, called, _ := strings.Cut(change.asked, "/")
		another := "secrets"
		if kind == another {
			another = "keys"
		}
		for how, tt := range map[string]struct {
			id  string
			yes bool
		}{
			"another name":            {"https://myvault.vault.azure.net/" + kind + "/other" + id, false},
			"a name that begins so":   {"https://myvault.vault.azure.net/" + kind + "/" + called + "2" + id, false},
			"another vault":           {"https://other.vault.azure.net/" + change.asked + id, false},
			"a vault that begins so":  {"https://myvault.vault.azure.net.example/" + change.asked + id, false},
			"another host in front":   {"https://myvault.vault.azure.net@other.example/" + change.asked + id, false},
			"another kind":            {"https://myvault.vault.azure.net/" + another + "/" + called + id, false},
			"a deleted one":           {"https://myvault.vault.azure.net/deleted" + change.asked, false},
			"no address":              {"x", false},
			"an address nobody reads": {"https://myvault.vault.azure.net/" + change.asked + "\n" + id, false},
			"other capitals":          {"https://MyVault.vault.azure.net/" + kind + "/" + strings.ToUpper(called) + id, true},
			"with the port of HTTPS":  {"https://myvault.vault.azure.net:443/" + change.asked + id, true},
			"another version":         {"https://myvault.vault.azure.net/" + change.asked + "/22222222222222222222222222222222", !change.version},
			"no version":              {"https://myvault.vault.azure.net/" + change.asked, !change.version},
		} {
			t.Run(name+", "+how, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					v := stocked()
					v.Secrets = append(v.Secrets, secret("a", &fakeazure.Version{ID: version, Value: "x"}), twice("two", version))
					v.Deleted = []*fakeazure.Deleted{{Object: secret("old"), At: t0}}
					v.DeletedKeys = []*fakeazure.Deleted{{Object: key("old-key"), At: t0}}
					v.AddCertificate("old-cert", "old.example", t0, t0.Add(time.Hour))
					v.DeleteCertificate("old-cert", t0)
					az := fakeazure.New(v)
					sent := 0
					az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
						if !writes(r) {
							return false
						}
						sent++
						_ = json.NewEncoder(w).Encode(map[string]any{"key": map[string]string{"kid": tt.id, "kty": "EC"}, "id": tt.id})
						return true
					}
					client, _ := connect(az)
					start := time.Now()
					err := change.do(t.Context(), client)
					if p := Explain(err); tt.yes != (p == nil) || p != nil && (p.Reason != Unsure || strings.Contains(err.Error(), "other") || strings.Contains(err.Error(), "2222") || time.Since(start) > time.Second) {
						t.Errorf("got %+v after %v", p, time.Since(start))
					}
					if sent != 1 {
						t.Errorf("sent %d changes", sent)
					}
				})
			})
		}
	}
}

// A key is deleted as a secret is: with all its versions, and so that it can
// come back. So is a certificate, and its key and its secret go with it.
func TestDeleteKeysAndCertificates(t *testing.T) {
	for _, tt := range removals {
		v := tt.vault()
		v.Keys = append(v.Keys, key("other"))
		az := fakeazure.New(v)
		client, _ := connect(az)
		seen, err := tt.look(client, t.Context(), "myvault", "a")
		// The vault has no purge protection, so somebody could purge it sooner.
		if err != nil || seen.Deletable != (Deletable{Versions: 2, Days: 90}) || !seen.Purgeable {
			t.Errorf("%s: got %+v, %v", tt.kind, seen, err)
		}
		az.Change(func() { v.Protected = true })
		if safe, err := tt.look(client, t.Context(), "myvault", "a"); err != nil || safe.Deletable != seen.Deletable || safe.Purgeable {
			t.Errorf("%s, with purge protection: got %+v, %v", tt.kind, safe, err)
		}
		az.Change(func() { v.Protected = false })
		if len(changes(az)) != 0 {
			t.Errorf("%s: looking sent %v", tt.kind, changes(az))
		}
		if err := tt.delete(client, t.Context(), "myvault", "a", seen); err != nil {
			t.Fatal(err)
		}
		if c := changes(az); !slices.Equal(c, []string{"DELETE myvault /" + string(tt.kind) + "s/a"}) {
			t.Errorf("%s: sent %v", tt.kind, c)
		}
		if got := names(all(t, client, "myvault", tt.kind)); slices.Contains(got, "a") {
			t.Errorf("%s: the vault has %v", tt.kind, got)
		}
		if got := names(all(t, client, "myvault", Key)); !slices.Equal(got, []string{"other"}) {
			t.Errorf("%s: the vault has the keys %v", tt.kind, got)
		}
		gone, err := client.DeletedItems(t.Context(), "myvault", tt.kind)
		if err != nil || len(gone) != 1 || gone[0].Name != "a" || time.Since(gone[0].Deleted) > time.Minute || gone[0].Until == nil || gone[0].Until.Sub(gone[0].Deleted) < 89*24*time.Hour {
			t.Fatalf("%s: got %+v, %v", tt.kind, gone, err)
		}
		if tt.kind == Certificate && (len(v.Secrets) != 0 || len(v.Deleted) != 1 || len(v.DeletedKeys) != 1) {
			t.Errorf("the vault has %d secrets, and keeps %d deleted secrets and %d deleted keys", len(v.Secrets), len(v.Deleted), len(v.DeletedKeys))
		}
		if err := client.Recover(t.Context(), "myvault", tt.kind, "a"); err != nil {
			t.Fatal(err)
		}
		if versions, err := client.Versions(t.Context(), "myvault", tt.kind, "a"); err != nil || len(versions) != 2 {
			t.Errorf("%s: got %+v, %v", tt.kind, versions, err)
		}
	}
}

// Strongroom only deletes what can be brought back, and no word about that is
// not a yes. Where Azure does not say for how long, nobody knows.
func TestDeleteOnlyKeysAndCertificatesThatCanComeBack(t *testing.T) {
	for _, tt := range removals {
		for name, attributes := range map[string]string{
			"an old vault":      `"recoveryLevel":"Purgeable","recoverableDays":0`,
			"only days":         `"recoverableDays":90`,
			"nothing about it":  `"enabled":true`,
			"something unknown": `"recoveryLevel":"Purgeable+Something"`,
		} {
			az := fakeazure.New(tt.vault())
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("Authorization") == "" || r.URL.Path != tt.asked {
					return false
				}
				_, _ = fmt.Fprintf(w, tt.answer, attributes)
				return true
			}
			client, _ := connect(az)
			_, look := tt.look(client, t.Context(), "myvault", "a")
			for _, err := range []error{look, tt.delete(client, t.Context(), "myvault", "a", Removable{})} {
				if err == nil || !strings.Contains(err.Error(), "for good") {
					t.Errorf("%s, %s: got %v", tt.kind, name, err)
				}
			}
			if c := changes(az); len(c) != 0 {
				t.Errorf("%s, %s: sent %v", tt.kind, name, c)
			}
		}
		v := tt.vault()
		v.Forgets = true
		az := fakeazure.New(v)
		client, _ := connect(az)
		if err := tt.delete(client, t.Context(), "myvault", "a", Removable{}); err == nil || !strings.Contains(err.Error(), "for good") || len(changes(az)) != 0 {
			t.Errorf("%s: got %v, and sent %v", tt.kind, err, changes(az))
		}

		for attributes, want := range map[string]int{
			`"recoveryLevel":"CustomizedRecoverable+Purgeable","recoverableDays":7`: 7,
			`"recoveryLevel":"Recoverable+ProtectedSubscription"`:                   0, // it does not say
		} {
			az := fakeazure.New(tt.vault())
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("Authorization") == "" || r.URL.Path != tt.asked {
					return false
				}
				_, _ = fmt.Fprintf(w, tt.answer, attributes)
				return true
			}
			client, _ := connect(az)
			if got, err := tt.look(client, t.Context(), "myvault", "a"); err != nil || got.Days != want {
				t.Errorf("%s, %s: got %+v, %v", tt.kind, attributes, got, err)
			}
		}
	}
}

// The user has said yes to what they saw.
func TestDeleteTheKeyOrCertificateTheUserSaw(t *testing.T) {
	for _, tt := range removals {
		v := tt.vault()
		v.Keeps = 7
		az := fakeazure.New(v)
		client, _ := connect(az)
		now, err := tt.look(client, t.Context(), "myvault", "a")
		if err != nil || now.Deletable != (Deletable{2, 7}) {
			t.Fatalf("%s: got %+v, %v", tt.kind, now, err)
		}
		for _, seen := range []Deletable{{1, 7}, {3, 7}, {2, 90}} {
			if err := tt.delete(client, t.Context(), "myvault", "a", Removable{seen, now.Purgeable, now.newest}); err == nil || !strings.Contains(err.Error(), "changed") {
				t.Errorf("%s, %+v: got %v", tt.kind, seen, err)
			}
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("%s: sent %v", tt.kind, c)
		}
		if err := tt.delete(client, t.Context(), "myvault", "a", now); err != nil {
			t.Errorf("%s: %v", tt.kind, err)
		}

		// Somebody can purge it meanwhile and make another one by that name, with
		// as many versions. Only the IDs of its versions tell the two apart.
		v = tt.vault()
		az = fakeazure.New(v)
		client, _ = connect(az)
		seen, err := tt.look(client, t.Context(), "myvault", "a")
		if err != nil {
			t.Fatal(err)
		}
		az.Change(func() {
			for _, o := range slices.Concat(v.Keys, v.Certificates) {
				for _, version := range o.Versions {
					version.ID = fakeazure.VersionID()
				}
			}
		})
		if err := tt.delete(client, t.Context(), "myvault", "a", seen); err == nil || !strings.Contains(err.Error(), "a has changed meanwhile, so it was not deleted") {
			t.Errorf("another %s by that name: got %v", tt.kind, err)
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("another %s by that name: sent %v", tt.kind, c)
		}
	}
}

// The key of a certificate goes when the certificate is deleted, and not
// alone. Nothing is sent for it, nor for what is not there.
func TestDeleteLeavesTheKeyOfACertificate(t *testing.T) {
	v := vault("myvault")
	v.AddCertificate("web", "shop.contoso.com", t0, t0.AddDate(1, 0, 0))
	az := fakeazure.New(v)
	client, _ := connect(az)
	_, look := client.DeletableKey(t.Context(), "myvault", "web")
	for _, err := range []error{look, client.DeleteKey(t.Context(), "myvault", "web", Removable{})} {
		var stays *NotChanged
		if !errors.As(err, &stays) || !stays.Managed || !strings.Contains(err.Error(), "goes when that is deleted") {
			t.Errorf("a certificate's key: got %v", err)
		}
	}
	for _, tt := range removals {
		_, look := tt.look(client, t.Context(), "myvault", "nothing")
		for _, err := range []error{look, tt.delete(client, t.Context(), "myvault", "nothing", Removable{})} {
			if p := Explain(err); p == nil || p.Reason != NotFound {
				t.Errorf("a %s that is not there: got %+v", tt.kind, p)
			}
		}
	}
	if c := changes(az); len(c) != 0 || len(v.Keys) != 1 {
		t.Errorf("sent %v, and the vault has %d keys", c, len(v.Keys))
	}
}

// Azure can still list what it has said yes to deleting for a moment, as with a
// secret. It would look as if it had not worked.
func TestDeletingKeysAndCertificatesWaitsUntilItIsDone(t *testing.T) {
	for _, tt := range removals {
		synctest.Test(t, func(t *testing.T) {
			az := fakeazure.New(tt.vault())
			az.Settling = 10 * time.Second
			client, _ := connect(az)
			time.Sleep(time.Minute) // since they were made
			seen, err := tt.look(client, t.Context(), "myvault", "a")
			if err != nil {
				t.Fatal(err)
			}
			from := time.Now()
			if err := tt.delete(client, t.Context(), "myvault", "a", seen); err != nil || time.Since(from) < 10*time.Second || time.Since(from) > 12*time.Second {
				t.Fatalf("%s: got %v after %v", tt.kind, err, time.Since(from))
			}
			if got := all(t, client, "myvault", tt.kind); len(got) != 0 {
				t.Errorf("%s: the vault has %v", tt.kind, names(got))
			}

			// Nobody waits forever, nor because of an answer that will stay the same.
			for name, longest := range map[string]time.Duration{"an Azure that takes an hour": 2 * time.Minute, "no right to look": 10 * time.Second} {
				az := fakeazure.New(tt.vault())
				az.Settling = time.Hour
				if longest < time.Minute {
					az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
						if !strings.HasPrefix(r.URL.Path, "/deleted") {
							return false
						}
						w.WriteHeader(http.StatusForbidden)
						return true
					}
				}
				client, _ := connect(az)
				seen, err := tt.look(client, t.Context(), "myvault", "a")
				if err != nil {
					t.Fatal(err)
				}
				from := time.Now()
				if err := tt.delete(client, t.Context(), "myvault", "a", seen); err != nil || time.Since(from) > longest {
					t.Errorf("%s, %s: got %v after %v", tt.kind, name, err, time.Since(from))
				}
			}
		})
	}
}

// The look at what is deleted can stall like any other answer: its headers
// come, and something on the way holds the rest. Nobody gives up on a deletion
// that the user has said yes to, so the wait after it has an end of its own.
// The deletion was made, and that is what is told.
func TestTheWaitAfterAKeyOrCertificateIsDeletedEnds(t *testing.T) {
	for _, tt := range removals {
		synctest.Test(t, func(t *testing.T) {
			az, asked := &losing{Azure: fakeazure.New(tt.vault()), lost: func(*http.Request) bool { return false }}, 0
			az.stuck = func(r *http.Request) bool {
				if r.URL.Path != "/deleted"+string(tt.kind)+"s/a" {
					return false
				}
				asked++
				return true
			}
			client := New(&fakeCredential{}, egress.New(az))
			seen, err := tt.look(client, t.Context(), "myvault", "a")
			if err != nil {
				t.Fatal(err)
			}
			ctx, giveUp := context.WithCancel(t.Context())
			defer giveUp()
			start, ended := time.Now(), make(chan error, 1)
			go func() { ended <- tt.delete(client, ctx, "myvault", "a", seen) }()
			select {
			case err := <-ended:
				if took := time.Since(start).Truncate(time.Second); err != nil || took != 2*time.Minute || asked != 1 {
					t.Errorf("%s: got %v after %v, and looked %d times", tt.kind, err, took, asked)
				}
			case <-time.After(24 * time.Hour):
				t.Errorf("%s: it has not ended after a day", tt.kind)
				giveUp()
				<-ended
			}
			if len(az.wrote) != 1 {
				t.Errorf("%s: sent %v", tt.kind, az.wrote)
			}
		})
	}
}

// A busy Azure says nothing about a deletion, and neither does one that is in
// trouble. If the wait ended there, the list would show the thing as if
// nothing had worked. It goes on, but no longer than it would anyway.
func TestTheWaitAfterAKeyOrCertificateIsDeletedGoesOnWhileAzureIsBusy(t *testing.T) {
	for _, tt := range removals {
		for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable} {
			for name, busy := range map[string]time.Duration{"for a while": 8 * time.Second, "for good": 24 * time.Hour} {
				t.Run(string(tt.kind)+", "+http.StatusText(status)+" "+name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						az := fakeazure.New(tt.vault())
						az.Settling = 20 * time.Second
						client, _ := connect(az)
						time.Sleep(time.Minute) // since they were made
						seen, err := tt.look(client, t.Context(), "myvault", "a")
						if err != nil {
							t.Fatal(err)
						}
						from := time.Now()
						az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
							if !strings.HasPrefix(r.URL.Path, "/deleted") || time.Since(from) > busy {
								return false
							}
							w.WriteHeader(status)
							return true
						}
						err = tt.delete(client, t.Context(), "myvault", "a", seen)
						took := time.Since(from)
						if err != nil || took < 20*time.Second || busy < time.Minute && took > 25*time.Second || took > 2*time.Minute {
							t.Errorf("got %v after %v", err, took)
						}
						if c := changes(az); len(c) != 1 {
							t.Errorf("sent %v", c)
						}
					})
				})
			}
		}
	}
}

// Azure lists at least one version of whatever is there. A list without any is
// not about something that could be deleted, and nobody is asked about it as
// if it had one.
func TestDeleteNeedsAVersion(t *testing.T) {
	for _, tt := range removals {
		az := fakeazure.New(tt.vault())
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != "/"+string(tt.kind)+"s/a/versions" {
				return false
			}
			_, _ = w.Write([]byte(`{"value":[],"nextLink":null}`))
			return true
		}
		client, _ := connect(az)
		_, look := tt.look(client, t.Context(), "myvault", "a")
		for _, err := range []error{look, tt.delete(client, t.Context(), "myvault", "a", Removable{})} {
			if p := Explain(err); p == nil || p.Reason != NotFound {
				t.Errorf("%s: got %+v", tt.kind, p)
			}
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("%s: sent %v", tt.kind, c)
		}
	}
}

// asking keeps what a change has asked of Azure, word for word.
func asking(az *fakeazure.Azure) *[]byte {
	body := new([]byte)
	az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if writes(r) {
			*body, _ = io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(*body))
		}
		return false
	}
	return body
}

// A new key is of the kind that was asked for, and has nothing else that
// somebody could have chosen: which operations it is for, where it is kept
// and when it is replaced are left to Azure.
func TestCreateKey(t *testing.T) {
	later := time.Now().AddDate(1, 0, 0).Truncate(time.Second)
	for _, tt := range []struct {
		spec KeySpec
		kind string
		asks map[string]any
	}{
		{KeySpec{Name: "a", Kind: "RSA", Size: 2048}, "RSA 2048", map[string]any{"kty": "RSA", "key_size": 2048.0}},
		{KeySpec{Name: "b", Kind: "RSA", Size: 3072, Expires: &later}, "RSA 3072", map[string]any{"kty": "RSA", "key_size": 3072.0, "attributes": map[string]any{"exp": float64(later.Unix())}}},
		{KeySpec{Name: "c", Kind: "RSA", Size: 4096}, "RSA 4096", map[string]any{"kty": "RSA", "key_size": 4096.0}},
		{KeySpec{Name: "d", Kind: "EC", Curve: "P-256"}, "EC P-256", map[string]any{"kty": "EC", "crv": "P-256"}},
		{KeySpec{Name: "e", Kind: "EC", Curve: "P-384"}, "EC P-384", map[string]any{"kty": "EC", "crv": "P-384"}},
		{KeySpec{Name: "f", Kind: "EC", Curve: "P-521", Expires: &later}, "EC P-521", map[string]any{"kty": "EC", "crv": "P-521", "attributes": map[string]any{"exp": float64(later.Unix())}}},
	} {
		// It says what the key can be used for and that it is switched on, and
		// does not leave that to Azure: the user was asked about just that.
		ops := []string{"sign", "verify"}
		tt.asks["key_ops"] = []any{"sign", "verify"}
		if tt.spec.Kind == "RSA" {
			ops = []string{"encrypt", "decrypt", "sign", "verify", "wrapKey", "unwrapKey"}
			tt.asks["key_ops"] = []any{"encrypt", "decrypt", "sign", "verify", "wrapKey", "unwrapKey"}
		}
		if tt.asks["attributes"] == nil {
			tt.asks["attributes"] = map[string]any{}
		}
		tt.asks["attributes"].(map[string]any)["enabled"] = true
		if got := Operations(tt.spec.Kind); !slices.Equal(got, ops) {
			t.Errorf("%s: a new key is for %v", tt.kind, got)
		}
		v := vault("myvault")
		v.Keys = []*fakeazure.Object{key("other")}
		az := fakeazure.New(v)
		asked := asking(az)
		client, _ := connect(az)
		made, err := client.CreateKey(t.Context(), "myvault", tt.spec)
		if err != nil {
			t.Fatalf("%s: %v", tt.kind, err)
		}
		expires := made.Expires != nil && tt.spec.Expires != nil && made.Expires.Equal(later) || made.Expires == nil && tt.spec.Expires == nil
		if made.Kind != Key || made.Name != tt.spec.Name || made.Version == "" || !made.Enabled || made.Created.IsZero() || !expires || len(made.Tags) != 0 || made.Managed {
			t.Errorf("%s: got %+v", tt.kind, made)
		}
		if c := changes(az); !slices.Equal(c, []string{"POST myvault /keys/" + tt.spec.Name + "/create"}) {
			t.Errorf("%s: sent %v", tt.kind, c)
		}
		var asks map[string]any
		if err := json.Unmarshal(*asked, &asks); err != nil || !reflect.DeepEqual(asks, tt.asks) {
			t.Errorf("%s: asked for %s, %v", tt.kind, *asked, err)
		}
		info, err := client.KeyDetails(t.Context(), "myvault", tt.spec.Name, made.Version)
		if err != nil || info.Type != tt.kind || info.PublicKey == "" || !slices.Equal(info.Operations, ops) {
			t.Errorf("%s: the vault has %+v, %v", tt.kind, info, err)
		}
		if versions, err := client.Versions(t.Context(), "myvault", Key, tt.spec.Name); err != nil || len(versions) != 1 || versions[0].Version != made.Version {
			t.Errorf("%s: the key has %+v, %v", tt.kind, versions, err)
		}
		if got := names(all(t, client, "myvault", Key)); len(got) != 2 {
			t.Errorf("%s: the vault has %v", tt.kind, got)
		}
	}
}

// The window is not trusted with what a key is to be like. Nothing is asked of
// Azure for a key that Strongroom does not make, and the error says what to
// change.
func TestCreateKeyChecksWhatIsAskedFor(t *testing.T) {
	az := fakeazure.New(vault("myvault"))
	client, cred := connect(az)
	rsa, ec := KeySpec{Name: "a", Kind: "RSA", Size: 2048}, KeySpec{Name: "a", Kind: "EC", Curve: "P-256"}
	if err := errors.Join(CheckKey(rsa), CheckKey(ec)); err != nil {
		t.Fatal(err)
	}
	with := func(spec KeySpec, change func(*KeySpec)) KeySpec {
		change(&spec)
		return spec
	}
	past, long := time.Now().Add(-time.Second), time.Now().AddDate(-1, 0, 0)
	// A year has four digits where a date is written: on the last day of 9999
	// some time zone is in the year after it.
	last, never := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC), time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if soon := last.Add(-time.Second); CheckKey(with(rsa, func(s *KeySpec) { s.Expires = &soon })) != nil {
		t.Error("a key cannot expire in the year 9999")
	}
	bad := map[string][]KeySpec{
		"after the year 9999": {
			with(rsa, func(s *KeySpec) { s.Expires = &last }), with(ec, func(s *KeySpec) { s.Expires = &never }),
		},
		"not a name":              {},
		"RSA or EC":               {},
		"2048, 3072 or 4096 bits": {},
		"no curve":                {with(rsa, func(s *KeySpec) { s.Curve = "P-256" })},
		"P-256, P-384 or P-521":   {},
		"no size":                 {with(ec, func(s *KeySpec) { s.Size = 2048 })},
		"in the past": {
			with(rsa, func(s *KeySpec) { s.Expires = &past }), with(ec, func(s *KeySpec) { s.Expires = &long }),
		},
	}
	for _, name := range []string{"", ".", "..", "a/b", "a?b", "a#b", "a b", "a_b", "a%2fb", strings.Repeat("a", 128), "a\n", "a/create"} {
		bad["not a name"] = append(bad["not a name"], with(rsa, func(s *KeySpec) { s.Name = name }))
	}
	for _, kind := range []string{"", "rsa", "ec", "RSA-HSM", "EC-HSM", "oct", "oct-HSM", "RSA\n"} {
		bad["RSA or EC"] = append(bad["RSA or EC"], with(rsa, func(s *KeySpec) { s.Kind = kind }), with(ec, func(s *KeySpec) { s.Kind = kind }))
	}
	for _, size := range []int{0, 1024, 2047, 2049, 8192, -2048} {
		bad["2048, 3072 or 4096 bits"] = append(bad["2048, 3072 or 4096 bits"], with(rsa, func(s *KeySpec) { s.Size = size }))
	}
	for _, curve := range []string{"", "P-256K", "p-256", "P-224", "secp256k1", "P-256\n"} {
		bad["P-256, P-384 or P-521"] = append(bad["P-256, P-384 or P-521"], with(ec, func(s *KeySpec) { s.Curve = curve }))
	}
	for words, specs := range bad {
		for _, spec := range specs {
			_, err := client.CreateKey(t.Context(), "myvault", spec)
			if check := CheckKey(spec); err == nil || check == nil || !strings.Contains(err.Error(), words) || !strings.Contains(check.Error(), words) {
				t.Errorf("%+v: got %v and %v, want something about %q", spec, err, check, words)
			}
		}
	}
	if _, err := client.CreateKey(t.Context(), "evil.example/", rsa); err == nil {
		t.Error("made a key in a vault that cannot be")
	}
	if n := len(az.Requests()); n != 0 || len(cred.asked) != 0 {
		t.Errorf("%d requests and %d tokens for keys that Strongroom does not make", n, len(cred.asked))
	}
}

// Key Vault would add a version to a key that is there already, and whatever
// uses the key without a version would get the new one.
func TestCreateKeyLeavesOthersAlone(t *testing.T) {
	v := stocked()
	az := fakeazure.New(v)
	client, _ := connect(az)
	for name, words := range map[string]string{"k": "new version", "K": "new version", "cert": "certificate"} {
		_, err := client.CreateKey(t.Context(), "myvault", KeySpec{Name: name, Kind: "EC", Curve: "P-256"})
		if p := Explain(err); p == nil || p.Reason != Exists || !strings.Contains(p.Message, "a key named "+name) || !strings.Contains(p.Message, words) {
			t.Errorf("%s: got %+v", name, p)
		}
	}
	if c := changes(az); len(c) != 0 || len(v.Keys[0].Versions) != 1 {
		t.Errorf("sent %v", c)
	}
}

// Only Azure says that a name is free, on whichever page of its answer, and in
// the form of its errors if it says that there is no such key.
func TestCreateKeyOnlyWhereTheNameIsFree(t *testing.T) {
	spec := KeySpec{Name: "k", Kind: "EC", Curve: "P-256"}
	az := fakeazure.New(stocked())
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.URL.Query().Has("$skiptoken") {
			return false
		}
		_, _ = w.Write([]byte(`{"value":[],"nextLink":"https://myvault.vault.azure.net:443/keys/k/versions?api-version=2025-07-01&$skiptoken=0"}`))
		return true
	}
	client, _ := connect(az)
	_, err := client.CreateKey(t.Context(), "myvault", spec)
	if p := Explain(err); p == nil || p.Reason != Exists || len(changes(az)) != 0 {
		t.Errorf("an empty page first: got %+v, sent %v", p, changes(az))
	}

	for kind, want := range map[string]bool{"application/json": true, "text/plain": false} {
		v := stocked()
		az := fakeazure.New(v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.Method != http.MethodGet {
				return false
			}
			w.Header().Set("Content-Type", kind)
			w.WriteHeader(http.StatusNotFound)
			if want {
				_, _ = w.Write([]byte(`{"error":{"code":"KeyNotFound","message":"not here"}}`))
			} else {
				_, _ = w.Write([]byte("no such page"))
			}
			return true
		}
		client, _ := connect(az)
		// Something on the way does not know what the vault has.
		if _, err := client.CreateKey(t.Context(), "myvault", KeySpec{Name: "new", Kind: "EC", Curve: "P-256"}); (err == nil) != want || (len(changes(az)) == 1) != want {
			t.Errorf("a 404 as %s: got %v, sent %v", kind, err, changes(az))
		}
	}
}

// Azure answers with a list, which is empty where the name has no key, and
// every entry of it says which key it is about. An answer without a list, or
// with an entry that nobody can read, does not say that the name is free: it
// is not Azure's, or not all of it. A new key would become a version of the
// key that has the name.
func TestCreateKeyNeedsAListToKnowThatTheNameIsFree(t *testing.T) {
	for _, body := range []string{``, `{}`, `null`, `[]`, `{"value":null}`, `{"value":{}}`, `{"value":[null]}`, `{"value":[{}]}`, `{"value":[{"attributes":{"enabled":true}}]}`, `{"value":[{"kid":"k"}]}`, `{"nextLink":null}`} {
		v := stocked()
		az := fakeazure.New(v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != "/keys/k/versions" {
				return false
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
			return true
		}
		client, _ := connect(az)
		_, err := client.CreateKey(t.Context(), "myvault", KeySpec{Name: "k", Kind: "EC", Curve: "P-256"})
		if p := Explain(err); p == nil || p.Reason == Exists || p.Reason == Unsure {
			t.Errorf("%s: got %+v", body, p)
		}
		if c := changes(az); len(c) != 0 || len(v.Keys[0].Versions) != 1 {
			t.Errorf("%s: sent %v", body, c)
		}
	}

	// An empty list is Azure's word that the name is free.
	az := fakeazure.New(stocked())
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.URL.Path != "/keys/new/versions" {
			return false
		}
		_, _ = w.Write([]byte(`{"value":[],"nextLink":null}`))
		return true
	}
	client, _ := connect(az)
	if _, err := client.CreateKey(t.Context(), "myvault", KeySpec{Name: "new", Kind: "EC", Curve: "P-256"}); err != nil || len(changes(az)) != 1 {
		t.Errorf("an empty list: got %v, sent %v", err, changes(az))
	}
}

// Azure keeps the name of a deleted key, and of the key of a deleted
// certificate, for as long as they can come back.
func TestCreateKeyWithADeletedName(t *testing.T) {
	v := bin()
	client, _ := connect(fakeazure.New(v))
	for _, name := range []string{"old-key", "old-cert"} {
		_, err := client.CreateKey(t.Context(), "myvault", KeySpec{Name: name, Kind: "RSA", Size: 2048})
		if p := Explain(err); p == nil || p.Reason != Deleted || !strings.Contains(p.Message, "deleted but recoverable") {
			t.Errorf("%s: got %+v", name, p)
		}
	}
	if len(v.Keys) != 0 {
		t.Errorf("the vault has %d keys", len(v.Keys))
	}
}

// Whatever Azure refuses about a key is its clear no, and is told in its words.
func TestAzureRefusesAKey(t *testing.T) {
	az := fakeazure.New(stocked())
	client, _ := connect(az)
	for name, p := range map[string]azkeys.CreateKeyParameters{
		"an RSA key of 1024 bits": {Kty: new(azkeys.KeyTypeRSA), KeySize: new(int32(1024))},
		"a curve that is not one": {Kty: new(azkeys.KeyTypeEC), Curve: new(azkeys.CurveName("P-1"))},
		"a kind that is not one":  {Kty: new(azkeys.KeyType("DSA"))},
		"no kind":                 {},
		"a size and a curve":      {Kty: new(azkeys.KeyTypeEC), Curve: new(azkeys.CurveNameP256), KeySize: new(int32(2048))},
	} {
		_, err := client.makeKey(t.Context(), "myvault", "new", p)
		var refused *azcore.ResponseError
		if got := Explain(err); !errors.As(err, &refused) || refused.StatusCode != http.StatusBadRequest || refused.ErrorCode != "BadParameter" || got.Reason != Other {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// It does not give the key of a certificate a version either.
	_, err := client.makeKey(t.Context(), "myvault", "cert", azkeys.CreateKeyParameters{Kty: new(azkeys.KeyTypeEC), Curve: new(azkeys.CurveNameP256)})
	var refused *azcore.ResponseError
	if !errors.As(err, &refused) || refused.StatusCode != http.StatusForbidden {
		t.Errorf("the key of a certificate: got %v", err)
	}
	if got := names(all(t, client, "myvault", Key)); len(got) != 2 {
		t.Errorf("the vault has %v", got)
	}
}

// A new version of a key is a key of the same kind and the same size or curve,
// made under the same name, for the operations of the version before it and
// with its tags: a new version of a secret takes over the tags that nobody has
// touched as well. A key that may only wrap other keys does not get a version
// that may do more. Dates belong to a version, so it has none. The versions
// before it stay.
func TestNewKeyVersion(t *testing.T) {
	tags, later := map[string]string{"team": "payments", "empty": ""}, t0.AddDate(10, 0, 0)
	for _, tt := range []struct {
		spec KeySpec
		kind string
		ops  []string
		asks map[string]any
	}{
		{KeySpec{Name: "a", Kind: "RSA", Size: 3072}, "RSA 3072", []string{"wrapKey", "unwrapKey"}, map[string]any{"kty": "RSA", "key_size": 3072.0, "key_ops": []any{"wrapKey", "unwrapKey"}}},
		{KeySpec{Name: "a", Kind: "EC", Curve: "P-384"}, "EC P-384", []string{"verify"}, map[string]any{"kty": "EC", "crv": "P-384", "key_ops": []any{"verify"}}},
	} {
		v := vault("myvault")
		az := fakeazure.New(v)
		client, _ := connect(az)
		first, err := client.CreateKey(t.Context(), "myvault", tt.spec)
		if err != nil {
			t.Fatal(err)
		}
		az.Change(func() {
			was := v.Keys[0].Versions[0]
			was.Tags, was.Expires, was.Created, was.Operations = tags, later, t0, tt.ops
		})
		asked := asking(az)
		seen, err := client.Renewable(t.Context(), "myvault", "a")
		if err != nil || seen.Like != tt.spec || !slices.Equal(seen.Operations, tt.ops) || seen.Expires == nil || !seen.Expires.Equal(later) || len(changes(az)) != 1 {
			t.Fatalf("%s: got %+v, %v, and sent %v", tt.kind, seen, err, changes(az))
		}
		added, err := client.NewKeyVersion(t.Context(), "myvault", "a", seen)
		if err != nil {
			t.Fatal(err)
		}
		if added.Kind != Key || added.Name != "a" || added.Version == "" || added.Version == first.Version || !added.Enabled || added.Expires != nil || !maps.Equal(added.Tags, tags) {
			t.Errorf("%s: got %+v", tt.kind, added)
		}
		// As a key is made, and not with what Azure calls rotating.
		if c := changes(az); !slices.Equal(c, []string{"POST myvault /keys/a/create", "POST myvault /keys/a/create"}) {
			t.Errorf("%s: sent %v", tt.kind, c)
		}
		var asks map[string]any
		tt.asks["tags"], tt.asks["attributes"] = map[string]any{"team": "payments", "empty": ""}, map[string]any{"enabled": true}
		if err := json.Unmarshal(*asked, &asks); err != nil || !reflect.DeepEqual(asks, tt.asks) {
			t.Errorf("%s: asked for %s, %v", tt.kind, *asked, err)
		}
		versions, err := client.Versions(t.Context(), "myvault", Key, "a")
		if err != nil || len(versions) != 2 || versions[0].Version != added.Version || versions[1].Version != first.Version || versions[1].Expires == nil {
			t.Fatalf("%s: the key has %+v, %v", tt.kind, versions, err)
		}
		for _, version := range []string{"", added.Version, first.Version} {
			if info, err := client.KeyDetails(t.Context(), "myvault", "a", version); err != nil || info.Type != tt.kind || !slices.Equal(info.Operations, tt.ops) {
				t.Errorf("%s, version %q: got %+v, %v", tt.kind, version, info, err)
			}
		}
		current, err := client.KeyDetails(t.Context(), "myvault", "a", "")
		before, err2 := client.KeyDetails(t.Context(), "myvault", "a", first.Version)
		if err != nil || err2 != nil || current.PublicKey == before.PublicKey {
			t.Errorf("%s: the new version is the key that the one before it is: %v, %v", tt.kind, err, err2)
		}
	}
}

// The key of a certificate gets its versions from Azure, and Strongroom gives
// no version to a key of a kind that it does not make, nor to one that is not
// what the user was asked about. Nothing is sent for those.
func TestNewKeyVersionLeavesOthersAlone(t *testing.T) {
	v := stocked()
	az := fakeazure.New(v)
	client, _ := connect(az)
	like := Renewable{Like: KeySpec{Name: "k", Kind: "EC", Curve: "P-256"}, Operations: []string{"sign", "verify"}, version: only}
	if seen, err := client.Renewable(t.Context(), "myvault", "k"); err != nil || !reflect.DeepEqual(seen, like) {
		t.Fatalf("got %+v, %v", seen, err)
	}
	both := func(name string, seen Renewable) []error {
		_, look := client.Renewable(t.Context(), "myvault", name)
		_, err := client.NewKeyVersion(t.Context(), "myvault", name, seen)
		return []error{look, err}
	}
	for _, err := range both("cert", Renewable{Like: KeySpec{Name: "cert", Kind: "EC", Curve: "P-256"}, Operations: like.Operations, version: only}) {
		if err == nil || !strings.Contains(err.Error(), "belongs to a certificate") {
			t.Errorf("the key of a certificate: got %v", err)
		}
	}
	for _, err := range both("nothing", like) {
		if p := Explain(err); p == nil || p.Reason != NotFound {
			t.Errorf("a key that is not there: got %+v", p)
		}
	}
	for _, seen := range []KeySpec{{Name: "k", Kind: "RSA", Size: 2048}, {Name: "k", Kind: "EC", Curve: "P-384"}, {Name: "k", Kind: "EC", Curve: "P-256", Size: 2048}} {
		if _, err := client.NewKeyVersion(t.Context(), "myvault", "k", Renewable{Like: seen, Operations: like.Operations, version: only}); err == nil || !strings.Contains(err.Error(), "changed") {
			t.Errorf("%+v: got %v", seen, err)
		}
	}
	encode := base64.RawURLEncoding.EncodeToString
	for name, key := range map[string]string{
		"in an HSM":            `"kty":"RSA-HSM","n":"` + encode(bytes.Repeat([]byte{0xff}, 256)) + `","e":"AQAB"`,
		"on a curve in an HSM": `"kty":"EC-HSM","crv":"P-256","x":"AQ","y":"Ag"`,
		"symmetric":            `"kty":"oct-HSM"`,
		"of 1024 bits":         `"kty":"RSA","n":"` + encode(bytes.Repeat([]byte{0xff}, 128)) + `","e":"AQAB"`,
		"on secp256k1":         `"kty":"EC","crv":"P-256K","x":"AQ","y":"Ag"`,
		"of no kind":           `"kid":"https://myvault.vault.azure.net/keys/k/11111111111111111111111111111111"`,
	} {
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != "/keys/k/" {
				return false
			}
			_, _ = fmt.Fprintf(w, `{"key":{%s},"attributes":{"enabled":true}}`, key)
			return true
		}
		for _, err := range both("k", like) {
			if err == nil || !strings.Contains(err.Error(), "does not make") {
				t.Errorf("a key %s: got %v", name, err)
			}
		}
	}
	// Nor to a key whose new version would not be like the current one. A new
	// version is switched on and valid at once, it stays in the vault, and Azure
	// may give it all operations if it is asked for none.
	const current = `{"key":{"kid":"https://myvault.vault.azure.net/keys/k/` + only + `","kty":"EC","crv":"P-256","key_ops":[%s],"x":"AQ","y":"Ag"},"attributes":{%s}%s}`
	answers := func(ops, attributes, more string) {
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != "/keys/k/" {
				return false
			}
			_, _ = fmt.Fprintf(w, current, ops, attributes, more)
			return true
		}
	}
	answers(`"sign","verify"`, fmt.Sprintf(`"enabled":true,"nbf":%d`, t0.Unix()), "")
	if seen, err := client.Renewable(t.Context(), "myvault", "k"); err != nil || !reflect.DeepEqual(seen, like) {
		t.Errorf("a key that has been valid for long: got %+v, %v", seen, err)
	}
	for words, key := range map[string][3]string{
		"is switched off":         {`"sign","verify"`, `"enabled":false`},
		"is not valid yet":        {`"sign","verify"`, fmt.Sprintf(`"enabled":true,"nbf":%d`, time.Now().Add(time.Hour).Unix())},
		"can be exported":         {`"sign","verify"`, `"enabled":true,"exportable":true`},
		"has a release policy":    {`"sign","verify"`, `"enabled":true,"exportable":true`, `,"release_policy":{"contentType":"application/json; charset=utf-8","data":"e30"}`},
		"can be used for nothing": {``, `"enabled":true`},
	} {
		answers(key[0], key[1], key[2])
		for _, err := range both("k", like) {
			if err == nil || !strings.Contains(err.Error(), "the current version of k "+words+", and Strongroom cannot make a version like that") {
				t.Errorf("a key that %s: got %v", words, err)
			}
		}
	}
	if c := changes(az); len(c) != 0 || len(v.Keys[0].Versions) != 1 {
		t.Errorf("sent %v", c)
	}
}

// The user has said yes to a new version of the key as it was. A key that has
// another current version by then, or whose current version has changed, is
// another key than the question was about, also if it is of the same kind.
func TestNewKeyVersionOnlyOfTheKeyTheUserSaw(t *testing.T) {
	for name, change := range map[string]func(*fakeazure.Object){
		"another version of the same kind": func(o *fakeazure.Object) {
			o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Key: fakeazure.NewKey()})
		},
		"the same version, changed since": func(o *fakeazure.Object) { o.Versions[0].Updated = t0 },
		"other operations":                func(o *fakeazure.Object) { o.Versions[0].Operations = []string{"sign"} },
	} {
		v := stocked()
		az := fakeazure.New(v)
		client, _ := connect(az)
		seen, err := client.Renewable(t.Context(), "myvault", "k")
		if err != nil {
			t.Fatal(err)
		}
		az.Change(func() { change(v.Keys[0]) })
		if _, err := client.NewKeyVersion(t.Context(), "myvault", "k", seen); err == nil || !strings.Contains(err.Error(), "k has changed meanwhile, so it got no new version") {
			t.Errorf("%s: got %v", name, err)
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("%s: sent %v", name, c)
		}
	}

	// An answer that does not say which version it is about cannot be compared.
	az := fakeazure.New(stocked())
	client, _ := connect(az)
	seen, err := client.Renewable(t.Context(), "myvault", "k")
	if err != nil {
		t.Fatal(err)
	}
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.URL.Path != "/keys/k/" {
			return false
		}
		_, _ = w.Write([]byte(`{"key":{"kty":"EC","crv":"P-256","key_ops":["sign","verify"],"x":"AQ","y":"Ag"},"attributes":{"enabled":true}}`))
		return true
	}
	_, look := client.Renewable(t.Context(), "myvault", "k")
	_, send := client.NewKeyVersion(t.Context(), "myvault", "k", seen)
	for _, err := range []error{look, send} {
		if p := Explain(err); p == nil || p.Reason != Intercepted || !strings.Contains(p.Message, "not a key as Azure sends it") {
			t.Errorf("a key without the ID of a version: got %+v", p)
		}
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
}
