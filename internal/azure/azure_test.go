package azure

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

var t0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// fakeCredential hands out tokens and remembers what they were for.
type fakeCredential struct {
	mu    sync.Mutex
	asked []policy.TokenRequestOptions
	err   error
	short bool // whether a token has run out as soon as it is there, so that every request asks for one
	// elsewhere is the user's object ID in every other tenant than the fake's
	// own, if it is not the same one.
	elsewhere string
}

func (f *fakeCredential) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, o)
	if f.err != nil {
		return azcore.AccessToken{}, f.err
	}
	token, err := fakeazure.Credential{Elsewhere: f.elsewhere}.GetToken(ctx, o)
	if f.short {
		token.ExpiresOn = time.Now().Add(-time.Second) // in the past, because a clock can stand still for a moment
	}
	return token, err
}

func connect(az *fakeazure.Azure) (*Client, *fakeCredential) {
	cred := &fakeCredential{}
	client := New(cred, egress.New(az))
	client.Tenant = fakeazure.Tenant
	return client, cred
}

func vault(name string) *fakeazure.Vault {
	return &fakeazure.Vault{Name: name, Subscription: "Production", SubscriptionID: "00000000-0000-0000-0000-00000000000a", ResourceGroup: "RG-Shared", Location: "westeurope"}
}

func secret(name string, versions ...*fakeazure.Version) *fakeazure.Object {
	if len(versions) == 0 {
		versions = []*fakeazure.Version{{Value: "value of " + name}}
	}
	for _, v := range versions {
		if v.ID == "" {
			v.ID = fakeazure.VersionID()
		}
	}
	return &fakeazure.Object{Name: name, Versions: versions}
}

// pages goes through a list until it ends, fails or the caller stops.
func pages(ctx context.Context, c *Client, vault string, kind Kind) iter.Seq2[[]Item, error] {
	return func(yield func([]Item, error) bool) {
		l, err := c.List(vault, kind)
		if err != nil {
			yield(nil, err)
			return
		}
		for l.More() {
			if page, err := l.Next(ctx); !yield(page, err) || err != nil {
				return
			}
		}
	}
}

func all(t *testing.T, c *Client, vault string, kind Kind) []Item {
	t.Helper()
	var items []Item
	for page, err := range pages(t.Context(), c, vault, kind) {
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, page...)
	}
	return items
}

func TestVaults(t *testing.T) {
	a, b, c := vault("zeta"), vault("Alpha"), vault("beta")
	c.Subscription = "" // the user may not read the subscription
	bad := vault("evil.example/x")
	az := fakeazure.New(a, b, c, bad)
	az.GraphPage = 2
	client, _ := connect(az)

	got, err := client.Vaults(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sub := "00000000-0000-0000-0000-00000000000a"
	want := []Vault{
		{ID: b.ID(), Name: "Alpha", Subscription: "Production", SubscriptionID: sub, ResourceGroup: "rg-shared", Location: "westeurope"},
		{ID: c.ID(), Name: "beta", Subscription: sub, SubscriptionID: sub, ResourceGroup: "rg-shared", Location: "westeurope"},
		{ID: a.ID(), Name: "zeta", Subscription: "Production", SubscriptionID: sub, ResourceGroup: "rg-shared", Location: "westeurope"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// Azure's list of vaults is a list, an empty one for somebody who has none.
// Whoever reads it goes by the vaults that it does not have as well, so it is
// all of the list or an error: a vault that is missing from a part may well
// be the user's.
//
// Azure says with each page how many rows there are in all, and whether the
// page was cut short. By Microsoft's words on paging it can call a page cut
// short that has all there is. So at the end of the list the number decides:
// the list is a part if fewer rows have come than Azure says there are. Only
// an answer without that number goes by the other word, and is whole if that
// is "false". An answer without a list is none.
func TestAnAnswerThatIsNotAllOfTheListOfVaults(t *testing.T) {
	const noList, noRest = "what came back for the list of your vaults is not a list as Azure sends it", "Azure sent only a part of the list of your vaults, and no way to read the rest"
	for name, tt := range map[string]struct {
		pages  []string
		reason Reason
		says   string // "" for a list that is read
		vaults int
	}{
		"an empty object":            {[]string{`{}`}, Intercepted, noList, 0},
		"numbers and no list":        {[]string{`{"totalRecords":250,"count":100}`}, Intercepted, noList, 0},
		"nothing in place of a list": {[]string{`{"totalRecords":0,"count":0,"data":null}`}, Intercepted, noList, 0},
		"a later page without a list": {[]string{
			`{"totalRecords":2,"count":1,"data":[{"name":"myvault"}],"$skipToken":"more"}`, `{}`,
		}, Intercepted, noList, 0},
		// Fewer rows than Azure says there are, whatever it says of the page.
		"1 of 250, called cut short": {[]string{`{"totalRecords":250,"count":1,"resultTruncated":"true","data":[{"name":"myvault"}]}`}, Other, noRest, 0},
		"1 of 250, called whole":     {[]string{`{"totalRecords":250,"count":1,"resultTruncated":"false","data":[{"name":"myvault"}]}`}, Other, noRest, 0},
		"1 of 250, called nothing":   {[]string{`{"totalRecords":250,"count":1,"data":[{"name":"myvault"}]}`}, Other, noRest, 0},
		"2 of 3 in two pages": {[]string{
			`{"totalRecords":3,"count":1,"resultTruncated":"true","data":[{"name":"myvault"}],"$skipToken":"more"}`,
			`{"totalRecords":3,"count":1,"resultTruncated":"false","data":[{"name":"other-vault"}]}`,
		}, Other, noRest, 0},
		// A vault that comes twice has come once: the other row is not the
		// vault that is missing.
		"2 of 2 rows, both the same vault": {[]string{
			`{"totalRecords":2,"count":1,"data":[{"id":"/vaults/myvault","name":"myvault"}],"$skipToken":"more"}`,
			`{"totalRecords":2,"count":1,"data":[{"id":"/vaults/myvault","name":"myvault"}]}`,
		}, Other, noRest, 0},
		"2 of 2 rows, the same vault spelled in two ways": {[]string{
			`{"totalRecords":2,"count":2,"data":[{"id":"/vaults/myvault","name":"myvault"},{"id":"/Vaults/MyVault","name":"MyVault"}]}`,
		}, Other, noRest, 0},
		// No number: Azure's other word decides, and only "false" is a whole list.
		"no number, called cut short": {[]string{`{"count":1,"resultTruncated":"true","data":[{"name":"myvault"}]}`}, Other, noRest, 0},
		"no number and no word":       {[]string{`{"data":[{"name":"myvault"}]}`}, Intercepted, noList, 0},
		"no number, another word":     {[]string{`{"resultTruncated":"False","data":[{"name":"myvault"}]}`}, Intercepted, noList, 0},
		// What is fine as it is.
		"an empty list":                   {[]string{`{"totalRecords":0,"count":0,"resultTruncated":"false","data":[]}`}, "", "", 0},
		"an empty list, called cut short": {[]string{`{"totalRecords":0,"count":0,"resultTruncated":"true","data":[]}`}, "", "", 0},
		"all of two, called cut short": {[]string{
			`{"totalRecords":2,"count":2,"resultTruncated":"true","data":[{"name":"myvault"},{"name":"other-vault"}]}`,
		}, "", "", 2},
		"all of two in two pages": {[]string{
			`{"totalRecords":2,"count":1,"resultTruncated":"true","data":[{"name":"myvault"}],"$skipToken":"more"}`,
			`{"totalRecords":2,"count":1,"resultTruncated":"false","data":[{"name":"other-vault"}]}`,
		}, "", "", 2},
		"no number, called whole": {[]string{`{"count":1,"resultTruncated":"false","data":[{"name":"myvault"}]}`}, "", "", 1},
		// The list has a vault once, however often it came.
		"3 rows of 2, one vault twice": {[]string{
			`{"totalRecords":2,"count":2,"data":[{"id":"/vaults/myvault","name":"myvault"},{"id":"/vaults/other-vault","name":"other-vault"}],"$skipToken":"more"}`,
			`{"totalRecords":2,"count":1,"data":[{"id":"/vaults/myvault","name":"myvault"}]}`,
		}, "", "", 2},
		// A row whose name is no vault's is left out, and is a row all the same.
		"all of three, one of them a vault": {[]string{
			`{"totalRecords":3,"count":3,"resultTruncated":"false","data":[{"name":"myvault"},{"name":"no vault!"},null]}`,
		}, "", "", 1},
	} {
		for who, tell := range map[string]struct {
			read func(context.Context) context.Context
			more string
		}{"for the window": {func(ctx context.Context) context.Context { return ctx }, ""}, "for a change": {ForChange, ", so the change was not sent"}} {
			az := fakeazure.New(vault("myvault"))
			page := 0
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.Contains(r.URL.Path, "ResourceGraph") {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tt.pages[min(page, len(tt.pages)-1)]))
				page++
				return true
			}
			client, _ := connect(az)
			ctx := tell.read(t.Context())
			vaults, err := client.Vaults(ctx)
			p := Explain(Unsent(ctx, err))
			switch {
			case tt.says == "" && (p != nil || vaults == nil || len(vaults) != tt.vaults):
				t.Errorf("%s, %s: got %d vaults and %+v", name, who, len(vaults), p)
			case tt.says != "" && (vaults != nil || p == nil || p.Reason != tt.reason || p.Message != tt.says+tell.more):
				t.Errorf("%s, %s: got %d vaults and %+v", name, who, len(vaults), p)
			}
		}
	}
}

// Azure says with each page of its list of vaults whether more follow. A list
// that goes on and on would keep whoever reads it, and a change that waits for
// it, for as long as pages come. So the list has an end: after more pages than
// any tenant has vaults for it is an error, which says that the list did not
// end and, to a change, that nothing was sent.
func TestAListOfVaultsThatDoesNotEnd(t *testing.T) {
	for name, tt := range map[string]struct {
		read func(context.Context) context.Context
		says string
	}{
		"for the window": {func(ctx context.Context) context.Context { return ctx }, "Azure's list of your vaults did not end"},
		"for a change":   {ForChange, "Azure's list of your vaults did not end, so the change was not sent"},
	} {
		az := fakeazure.New(vault("myvault"))
		ctx, giveUp := context.WithCancel(t.Context())
		pages := 0
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.Contains(r.URL.Path, "ResourceGraph") {
				return false
			}
			if pages++; pages > maxVaultPages+10 {
				giveUp() // or the test would not end either
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"totalRecords":1,"count":1,"data":[{"name":"vault%d"}],"$skipToken":"%d"}`, pages, pages)
			return true
		}
		client, _ := connect(az)
		vaults, err := client.Vaults(ctx)
		if p := Explain(Unsent(tt.read(ctx), err)); vaults != nil || p == nil || p.Reason != Other || p.Message != tt.says || pages != maxVaultPages {
			t.Errorf("%s: got %d vaults and %+v after %d pages", name, len(vaults), p, pages)
		}
		giveUp()
	}
}

func TestNoVaultsIsNotAnError(t *testing.T) {
	client, _ := connect(fakeazure.New())
	if got, err := client.Vaults(t.Context()); err != nil || got == nil || len(got) != 0 {
		t.Errorf("got %v, %v; want an empty list", got, err)
	}
}

func TestItems(t *testing.T) {
	v := vault("myvault")
	expires := t0.AddDate(1, 0, 0)
	v.Secrets = []*fakeazure.Object{secret("db-password", &fakeazure.Version{
		ContentType: "text/plain", Disabled: true, Created: t0, Updated: t0.Add(time.Hour), Expires: expires, NotBefore: t0,
		Tags: map[string]string{"team": "payments"}, Managed: true,
	})}
	v.Keys = []*fakeazure.Object{secret("signing", &fakeazure.Version{Created: t0, Updated: t0, Key: fakeazure.NewKey()})}
	v.Certificates = []*fakeazure.Object{secret("web", &fakeazure.Version{Created: t0, Updated: t0, CER: []byte("der")})}
	client, _ := connect(fakeazure.New(v))

	got := all(t, client, "myvault", Secret)
	if len(got) != 1 {
		t.Fatalf("got %d secrets", len(got))
	}
	s := got[0]
	if s.Kind != Secret || s.Name != "db-password" || s.Enabled || s.ContentType != "text/plain" || !s.Managed || s.Version != "" || s.Tags["team"] != "payments" {
		t.Errorf("got %+v", s)
	}
	if !s.Created.Equal(t0) || !s.Updated.Equal(t0.Add(time.Hour)) || s.Expires == nil || !s.Expires.Equal(expires) || s.NotBefore == nil || !s.NotBefore.Equal(t0) {
		t.Errorf("wrong times: %+v", s)
	}
	if k := all(t, client, "myvault", Key); len(k) != 1 || k[0].Kind != Key || k[0].Name != "signing" || !k[0].Enabled || k[0].Expires != nil || k[0].Tags == nil {
		t.Errorf("keys: %+v", k)
	}
	if c := all(t, client, "myvault", Certificate); len(c) != 1 || c[0].Kind != Certificate || c[0].Name != "web" {
		t.Errorf("certificates: %+v", c)
	}
}

// People write the last second of the year 9999 for "never", and a certificate
// without an end has it too. East of Greenwich that second is in the year 10000,
// which Go does not write as JSON: the window would get no list at all.
func TestADateAtTheEndOfTime(t *testing.T) {
	never := time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)
	here := time.Local
	time.Local = time.FixedZone("east", 3600)
	t.Cleanup(func() { time.Local = here })
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("forever", &fakeazure.Version{Created: t0, Updated: t0, Expires: never, NotBefore: never})}
	v.Keys = []*fakeazure.Object{secret("forever", &fakeazure.Version{Created: t0, Updated: t0, Expires: never, NotBefore: never, Key: fakeazure.NewKey()})}
	v.Certificates = []*fakeazure.Object{secret("forever", &fakeazure.Version{Created: t0, Updated: t0, Expires: never, NotBefore: never, CER: []byte("der")})}
	client, _ := connect(fakeazure.New(v))

	for _, kind := range []Kind{Secret, Key, Certificate} {
		versions, err := client.Versions(t.Context(), "myvault", kind, "forever")
		if err != nil {
			t.Fatal(err)
		}
		for what, got := range map[string][]Item{"list": all(t, client, "myvault", kind), "versions": versions} {
			if len(got) != 1 || got[0].Expires == nil || !got[0].Expires.Equal(never) || got[0].NotBefore == nil || !got[0].NotBefore.Equal(never) {
				t.Fatalf("%s, %s: got %+v", kind, what, got)
			}
			if _, err := json.Marshal(got); err != nil {
				t.Errorf("%s, %s: %v", kind, what, err)
			}
		}
	}
	// Go cannot read this certificate, so its dates are the ones that Azure tells.
	info, err := client.CertificateDetails(t.Context(), "myvault", "forever", "")
	if err != nil || !info.NotAfter.Equal(never) {
		t.Fatalf("got %+v, %v", info, err)
	}
	if _, err := json.Marshal(info); err != nil {
		t.Error(err)
	}
}

// Key Vault returns at most 25 items at a time. The first ones should be usable
// before the last ones arrive.
func TestItemsArriveInPages(t *testing.T) {
	v := vault("big")
	for i := range 60 {
		v.Secrets = append(v.Secrets, secret(fmt.Sprintf("s%02d", i)))
	}
	az := fakeazure.New(v)
	client, _ := connect(az)
	var sizes []int
	seen := map[string]bool{}
	for page, err := range pages(t.Context(), client, "big", Secret) {
		if err != nil {
			t.Fatal(err)
		}
		sizes = append(sizes, len(page))
		for _, item := range page {
			seen[item.Name] = true
		}
	}
	if !slices.Equal(sizes, []int{25, 25, 10}) || len(seen) != 60 {
		t.Errorf("pages %v, %d different items", sizes, len(seen))
	}

	before := len(az.Requests())
	for range pages(t.Context(), client, "big", Secret) {
		break
	}
	if n := len(az.Requests()) - before; n != 1 {
		t.Errorf("kept loading after the caller stopped: %d requests", n)
	}
}

func TestAnErrorOnALaterPageIsReported(t *testing.T) {
	v := vault("big")
	for i := range 30 {
		v.Secrets = append(v.Secrets, secret(fmt.Sprintf("s%02d", i)))
	}
	az := fakeazure.New(v)
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Query().Get("$skiptoken") == "" {
			return false
		}
		w.WriteHeader(http.StatusForbidden)
		return true
	}
	client, _ := connect(az)
	var got int
	var failed error
	for page, err := range pages(t.Context(), client, "big", Secret) {
		got += len(page)
		failed = err
	}
	if got != 25 || failed == nil {
		t.Errorf("got %d items and error %v, want 25 and an error", got, failed)
	}
}

// The SDK gives up on a list after its first error. Nobody may mistake the part
// that arrived for all of it.
func TestAFailedPageEndsTheList(t *testing.T) {
	v := vault("big")
	for i := range 30 {
		v.Secrets = append(v.Secrets, secret(fmt.Sprintf("s%02d", i)))
	}
	client, _ := connect(fakeazure.New(v))
	l, err := client.List("big", Secret)
	if err != nil {
		t.Fatal(err)
	}
	if first, err := l.Next(t.Context()); err != nil || len(first) != 25 || !l.More() {
		t.Fatalf("first page: %d items, %v", len(first), err)
	}
	v.Refuse = fakeazure.Firewall
	for range 2 {
		if _, err := l.Next(t.Context()); err == nil || l.More() {
			t.Fatalf("error %v, more %v; want an error and the end", err, l.More())
		}
	}
	v.Refuse = ""
	if got := all(t, client, "big", Secret); len(got) != 30 {
		t.Errorf("got %d items after starting over", len(got))
	}
}

// Key Vault links to a list's next page with a full address. The vault's token
// must not go anywhere else, and a list must not turn into reading a secret.
func TestListsStayWhereTheyAre(t *testing.T) {
	for _, next := range []string{
		"https://management.azure.com/subscriptions",
		"https://othervault.vault.azure.net/secrets",
		"https://myvault.vault.azure.net/secrets/a/",
		"https://myvault.vault.azure.net/secrets/b/versions",
		"https://myvault.vault.azure.net/secrets%2Fa",
	} {
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{secret("a")}
		az := fakeazure.New(v, vault("othervault"))
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || (r.URL.Path != "/secrets" && r.URL.Path != "/secrets/a/versions") || r.URL.Hostname() != "myvault.vault.azure.net" {
				return false
			}
			_, _ = fmt.Fprintf(w, `{"value":[],"nextLink":%q}`, next)
			return true
		}
		client, _ := connect(az)
		var failed error
		for _, err := range pages(t.Context(), client, "myvault", Secret) {
			failed = err
		}
		if n := len(az.Requests()); failed == nil || n != 2 {
			t.Errorf("a list went on to %s: %v, requests %v", next, failed, az.Requests())
		}
		if _, err := client.Versions(t.Context(), "myvault", Secret, "a"); err == nil || len(az.Requests()) != 3 {
			t.Errorf("a list of versions went on to %s: %v, requests %v", next, err, az.Requests())
		}
	}
}

// Azure can want a new token at any time, so also between two pages.
func TestChallengeOnALaterPage(t *testing.T) {
	v := vault("big")
	for i := range 30 {
		v.Secrets = append(v.Secrets, secret(fmt.Sprintf("s%02d", i)))
	}
	az := fakeazure.New(v)
	challenged := false
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if challenged || r.URL.Query().Get("$skiptoken") == "" {
			return false
		}
		challenged = true
		w.Header().Set("WWW-Authenticate", `Bearer authorization="https://login.microsoftonline.com/`+fakeazure.Tenant+`", resource="https://vault.azure.net"`)
		w.WriteHeader(http.StatusUnauthorized)
		return true
	}
	client, cred := connect(az)
	if got := all(t, client, "big", Secret); len(got) != 30 || len(cred.asked) != 2 {
		t.Errorf("got %d items with %d tokens", len(got), len(cred.asked))
	}
}

func TestVersionsNewestFirst(t *testing.T) {
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("a",
		&fakeazure.Version{ID: "ffffffffffffffffffffffffffffffff", Created: t0},
		&fakeazure.Version{ID: "00000000000000000000000000000000", Created: t0.Add(2 * time.Hour), Disabled: true},
		&fakeazure.Version{ID: "88888888888888888888888888888888", Created: t0.Add(time.Hour)},
	)}
	client, _ := connect(fakeazure.New(v))
	got, err := client.Versions(t.Context(), "myvault", Secret, "a")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, i := range got {
		ids = append(ids, i.Version[:1])
	}
	if strings.Join(ids, "") != "08f" || got[0].Enabled || !got[1].Enabled {
		t.Errorf("got %+v", got)
	}
}

func TestSecretValue(t *testing.T) {
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("a",
		&fakeazure.Version{ID: "11111111111111111111111111111111", Value: "old"},
		&fakeazure.Version{ID: "22222222222222222222222222222222", Value: "new"},
	)}
	client, _ := connect(fakeazure.New(v))
	for version, want := range map[string]string{"": "new", "11111111111111111111111111111111": "old"} {
		got, err := client.SecretValue(t.Context(), "myvault", "a", version)
		if err != nil || got.Reveal() != want {
			t.Errorf("version %q: got %q, %v; want %q", version, got.Reveal(), err, want)
		}
	}
}

// Nothing but a 200 is expected, so the SDK would quote any other answer in its
// error, even one that holds the secret.
func TestErrorsDoNotQuoteTheSecret(t *testing.T) {
	az := fakeazure.New(vault("myvault"))
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" {
			return false
		}
		w.WriteHeader(http.StatusNonAuthoritativeInfo)
		_, _ = w.Write([]byte(`{"value":"hunter2"}`))
		return true
	}
	client, _ := connect(az)
	if got, err := client.SecretValue(t.Context(), "myvault", "a", ""); err == nil || strings.Contains(err.Error(), "hunter2") || got.Reveal() != "" {
		t.Errorf("got %q, %v", got.Reveal(), err)
	}
}

// reading is an Azure where something else answers when a secret's value is
// asked for.
type reading struct {
	*fakeazure.Azure
	instead func() *http.Response
}

func (a *reading) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := a.Azure.RoundTrip(r)
	if err == nil && r.Header.Get("Authorization") != "" && r.Method == http.MethodGet && strings.Count(r.URL.Path, "/") == 3 && !strings.HasSuffix(r.URL.Path, "/versions") {
		_ = resp.Body.Close()
		return a.instead(), nil
	}
	return resp, err
}

// A yes to the reading of a secret holds its value, or what somebody has put in
// its place. However broken it is, no error says any of it. The SDK would name
// the character at which it gave up. An answer that the connection has not
// brought as a whole stays the network's trouble.
func TestErrorsSayNothingOfAYes(t *testing.T) {
	yes := func(body string) func() *http.Response { return answer(http.StatusOK, "application/json", body) }
	for name, tt := range map[string]struct {
		instead func() *http.Response
		network bool // whether it is the network that has failed, whose errors quote nothing
	}{
		"a wrong escape":      {instead: yes(`{"value":"hunter2\q"}`)},
		"something after":     {instead: yes(`{"value":"hunter2" secret}`)},
		"a number":            {instead: yes(`{"value":12345678901234567890123}`)},
		"half of it":          {instead: yes(`{"value":"hunter2`)},
		"no JSON":             {instead: yes(`hunter2`)},
		"another yes":         {instead: answer(http.StatusNonAuthoritativeInfo, "application/json", `{"value":"hunter2"}`)},
		"a yes that is empty": {instead: answer(http.StatusNoContent, "application/json", ``)},
		"a no in a yes":       {instead: answer(http.StatusAccepted, "application/json", `{"error":{"code":"Forbidden","message":"hunter2","innererror":{"code":"ForbiddenByRbac"}}}`)},
		"a connection that ends": {network: true, instead: func() *http.Response {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))}
		}},
	} {
		from := vault("myvault")
		from.Secrets = []*fakeazure.Object{secret("a")}
		az := &reading{fakeazure.New(from, vault("other")), tt.instead}
		client := New(&fakeCredential{}, egress.New(az))
		ctx := policy.WithRetryOptions(t.Context(), policy.RetryOptions{MaxRetries: -1}) // or the test waits for each try
		got, shown := client.SecretValue(ctx, "myvault", "a", "")
		_, copied := client.CopySecret(ctx, "myvault", "a", "other", "a")
		const fixed = "what came back for a is not a secret as Azure sends it"
		for what, err := range map[string]error{"SecretValue": shown, "CopySecret": copied} {
			switch p := Explain(err); {
			case err == nil || strings.Contains(err.Error(), "hunter2"):
				t.Errorf("%s, %s: got %v", name, what, err)
			case tt.network && p.Reason != Unreachable, !tt.network && (p.Reason != Intercepted || err.Error() != fixed || p.Message != fixed):
				t.Errorf("%s, %s: got %v, sorted as %+v", name, what, err, p)
			}
		}
		if asked := az.Requests(); got.Reveal() != "" || slices.ContainsFunc(asked, func(r string) bool { return strings.Contains(r, " other ") }) {
			t.Errorf("%s: got %q, and asked %q", name, got.Reveal(), asked)
		}
	}
}

// A yes to the reading of a secret says which version of which secret it is,
// and has its value. One that does not is no answer: nothing of it is shown,
// copied or compared as if it were the secret that was asked for.
func TestAYesThatIsNotTheSecret(t *testing.T) {
	const old, current = "11111111111111111111111111111111", "22222222222222222222222222222222"
	about := func(name, version, rest string) string {
		return `{"id":"https://myvault.vault.azure.net/secrets/` + name + version + `"` + rest + `}`
	}
	for name, tt := range map[string]struct {
		version string // the one that is asked for, if not the current one
		body    string
	}{
		"not a word":           {body: ``},
		"nothing in it":        {body: `{}`},
		"no value":             {body: about("a", "/"+current, ``)},
		"a value that is null": {body: about("a", "/"+current, `,"value":null`)},
		"not about anything":   {body: `{"value":"hunter2"}`},
		"about another secret": {body: about("b", "/"+current, `,"value":"hunter2"`)},
		"another version":      {version: old, body: about("a", "/"+current, `,"value":"hunter2"`)},
		"about no version":     {version: old, body: about("a", "", `,"value":"hunter2"`)},
	} {
		from := vault("myvault")
		from.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: old, Value: "old"}, &fakeazure.Version{ID: current, Value: "new"})}
		az := &reading{fakeazure.New(from, vault("other")), answer(http.StatusOK, "application/json", tt.body)}
		client := New(&fakeCredential{}, egress.New(az))
		got, err := client.SecretValue(t.Context(), "myvault", "a", tt.version)
		tried := map[string]error{"SecretValue": err}
		if tt.version == "" { // which is the one that a copy is of
			_, tried["CopySecret"] = client.CopySecret(t.Context(), "myvault", "a", "other", "a")
		}
		const fixed = "what came back for a is not a secret as Azure sends it"
		for what, err := range tried {
			if p := Explain(err); err == nil || err.Error() != fixed || p.Reason != Intercepted || p.Message != fixed {
				t.Errorf("%s, %s: got %v, sorted as %+v", name, what, err, p)
			}
		}
		if asked := az.Requests(); got.Reveal() != "" || slices.ContainsFunc(asked, func(r string) bool { return strings.Contains(r, " other ") }) {
			t.Errorf("%s: got %q, and asked %q", name, got.Reveal(), asked)
		}
	}

	// Azure spells a name as it was first written, whatever was asked for.
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("Api-Key")}
	client, _ := connect(fakeazure.New(v))
	if got, err := client.SecretValue(t.Context(), "myvault", "API-key", ""); err != nil || got.Reveal() != "value of Api-Key" {
		t.Errorf("in other letters: got %q, %v", got.Reveal(), err)
	}
}

// A secret that slips into a log line, an error or JSON must not show.
func TestValuesDoNotPrint(t *testing.T) {
	v := newValue("hunter2")
	holder := struct {
		Name   string
		Value  Value
		hidden Value // fmt cannot call methods on this one
	}{"a", v, v}
	var log strings.Builder
	slog.New(slog.NewTextHandler(&log, nil)).Info("x", "value", v, "holder", holder)
	jsonText, jsonErr := json.Marshal(holder)
	for what, text := range map[string]string{
		"%v": fmt.Sprintf("%v", v), "%s": fmt.Sprintf("%s", v), "%q": fmt.Sprintf("%q", v), "%#v": fmt.Sprintf("%#v", v), "%x": fmt.Sprintf("%x", v), "%d": fmt.Sprintf("%d", v),
		"nested %+v": fmt.Sprintf("%+v", holder), "nested %#v": fmt.Sprintf("%#v", holder), "pointer": fmt.Sprintf("%+v", &holder),
		"error": fmt.Errorf("bad %v", v).Error(), "slog": log.String(), "json": string(jsonText),
	} {
		if strings.Contains(text, "hunter2") || strings.Contains(text, fmt.Sprintf("%x", "hunter2")) {
			t.Errorf("%s shows the secret: %s", what, text)
		}
	}
	if jsonErr == nil {
		t.Error("turning a secret into JSON must fail, so that nobody does it by accident")
	}
}

func TestKeyAndCertificateDetails(t *testing.T) {
	v := vault("myvault")
	v.Keys = []*fakeazure.Object{secret("signing", &fakeazure.Version{Key: fakeazure.NewKey()})}
	v.Certificates = []*fakeazure.Object{secret("web", &fakeazure.Version{CER: fakeazure.NewCertificate("shop.contoso.com", t0, t0.AddDate(1, 0, 0))})}
	client, _ := connect(fakeazure.New(v))

	k, err := client.KeyDetails(t.Context(), "myvault", "signing", "")
	if err != nil {
		t.Fatal(err)
	}
	if k.Type != "EC P-256" || !slices.Equal(k.Operations, []string{"sign", "verify"}) {
		t.Errorf("got %+v", k)
	}
	block, _ := pem.Decode([]byte(k.PublicKey))
	if block == nil || block.Type != "PUBLIC KEY" {
		t.Fatalf("not a PEM public key: %q", k.PublicKey)
	}
	if pub, err := x509.ParsePKIXPublicKey(block.Bytes); err != nil || !v.Keys[0].Versions[0].Key.Equal(pub) {
		t.Errorf("a different key came out: %v", err)
	}

	c, err := client.CertificateDetails(t.Context(), "myvault", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Subject != "CN=shop.contoso.com" || c.Issuer != c.Subject || !slices.Equal(c.Names, []string{"shop.contoso.com"}) || !c.NotAfter.Equal(t0.AddDate(1, 0, 0)) || len(c.Thumbprint) != 40 {
		t.Errorf("got %+v", c)
	}
	if block, _ := pem.Decode([]byte(c.PEM)); block == nil || string(block.Bytes) != string(v.Certificates[0].Versions[0].CER) {
		t.Errorf("not the certificate in PEM form: %q", c.PEM)
	}
}

func TestKeyTypes(t *testing.T) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	for kty, want := range map[string]string{"RSA": "RSA 2048", "RSA-HSM": "RSA-HSM 2048", "oct-HSM": "oct-HSM"} {
		az := fakeazure.New(vault("myvault"))
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" {
				return false
			}
			_, _ = fmt.Fprintf(w, `{"key":{"kty":%q,"key_ops":["wrapKey"],"n":%q,"e":%q}}`, kty, encode(k.N.Bytes()), encode(big.NewInt(int64(k.E)).Bytes()))
			return true
		}
		client, _ := connect(az)
		got, err := client.KeyDetails(t.Context(), "myvault", "k", "")
		if err != nil || got.Type != want {
			t.Errorf("%s: got %+v, %v; want %q", kty, got, err, want)
		}
		block, _ := pem.Decode([]byte(got.PublicKey))
		if kty == "oct-HSM" {
			if got.PublicKey != "" {
				t.Errorf("a symmetric key has no public part: %s", got.PublicKey)
			}
		} else if pub, err := x509.ParsePKIXPublicKey(block.Bytes); err != nil || !k.PublicKey.Equal(pub) {
			t.Errorf("%s: a different key came out: %v", kty, err)
		}
	}
}

// A public key that cannot be written down must not become another one.
func TestOddPublicKeys(t *testing.T) {
	encode := base64.RawURLEncoding.EncodeToString
	for what, key := range map[string]string{
		"no exponent":             `"kty":"RSA","n":"` + encode(make([]byte, 256)) + `"`,
		"an exponent of 65 bits":  `"kty":"RSA","n":"` + encode(make([]byte, 256)) + `","e":"` + encode([]byte{1, 0, 0, 0, 0, 0, 0, 0, 3}) + `"`,
		"a point off the curve":   `"kty":"EC","crv":"P-256","x":"AQ","y":"Ag"`,
		"a point that is too big": `"kty":"EC","crv":"P-256","x":"` + encode(bytes.Repeat([]byte{1}, 40)) + `","y":"Ag"`,
		"no point":                `"kty":"EC","crv":"P-256"`,
	} {
		az := fakeazure.New(vault("myvault"))
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" {
				return false
			}
			_, _ = fmt.Fprintf(w, `{"key":{%s}}`, key)
			return true
		}
		client, _ := connect(az)
		if got, err := client.KeyDetails(t.Context(), "myvault", "k", ""); err == nil {
			t.Errorf("%s: got %s", what, got.PublicKey)
		}
	}
}

func TestCertificateNames(t *testing.T) {
	k := fakeazure.NewKey()
	address, _ := url.Parse("spiffe://contoso.com/shop")
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: t0, NotAfter: t0.AddDate(1, 0, 0),
		DNSNames: []string{"shop.contoso.com"}, IPAddresses: []net.IP{net.IPv4(10, 0, 0, 4)}, EmailAddresses: []string{"ops@contoso.com"}, URIs: []*url.URL{address},
	}
	signer, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, k, signer)
	if err != nil {
		t.Fatal(err)
	}
	v := vault("myvault")
	v.Certificates = []*fakeazure.Object{secret("web", &fakeazure.Version{CER: der})}
	client, _ := connect(fakeazure.New(v))
	got, err := client.CertificateDetails(t.Context(), "myvault", "web", "")
	if want := []string{"shop.contoso.com", "10.0.0.4", "ops@contoso.com", "spiffe://contoso.com/shop"}; err != nil || !slices.Equal(got.Names, want) {
		t.Errorf("got %v, %v; want %v", got.Names, err, want)
	}
}

// Made with: openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:secp256k1
const secp256k1 = "MIIBaDCCAQ6gAwIBAgIJALZp4IXbd6+7MAoGCCqGSM49BAMCMBkxFzAVBgNVBAMMDmsxLmNvbnRvc28uY29tMB4XDTI2MTIxNjA3NDIyNloXDTI3MTIxNjA3NDIyNlowGTEXMBUGA1UEAwwOazEuY29udG9zby5jb20wVjAQBgcqhkjOPQIBBgUrgQQACgNCAASFxW+5Gcw5ElaU4XMCw3B8H/vpNR6h8ynLD50zhCO2sJQzw6MtzCmKBFFwhTMywxnR1AYAyPXddEahUTK1Zcyvo0IwQDAZBgNVHREEEjAQgg5rMS5jb250b3NvLmNvbTAOBgNVHQ8BAf8EBAMCB4AwEwYDVR0lBAwwCgYIKwYBBQUHAwEwCgYIKoZIzj0EAwIDSAAwRQIhAL5I0XRqk4I3iMXpYnRJmt9hvPf/YaELY9FuTAqOntwgAiBiPy3EDgYSPNl/1S6BLODUmR6UjiojaK25ey8oKn9qCw=="

// Go cannot read every certificate that Key Vault can hold.
func TestCertificateGoCannotRead(t *testing.T) {
	der, err := base64.StdEncoding.DecodeString(secp256k1)
	if err != nil {
		t.Fatal(err)
	}
	v := vault("myvault")
	v.Certificates = []*fakeazure.Object{secret("k1", &fakeazure.Version{CER: der, NotBefore: t0, Expires: t0.AddDate(1, 0, 0)})}
	client, _ := connect(fakeazure.New(v))
	for _, version := range []string{"", v.Certificates[0].Versions[0].ID} {
		c, err := client.CertificateDetails(t.Context(), "myvault", "k1", version)
		if err != nil {
			t.Fatal(err)
		}
		if c.Subject != "CN=k1" || !slices.Equal(c.Names, []string{"k1"}) || !c.NotAfter.Equal(t0.AddDate(1, 0, 0)) || len(c.Thumbprint) != 40 {
			t.Errorf("got %+v", c)
		}
		if block, _ := pem.Decode([]byte(c.PEM)); block == nil || string(block.Bytes) != string(der) {
			t.Errorf("not the certificate in PEM form: %q", c.PEM)
		}
	}
}

func TestNamesAreChecked(t *testing.T) {
	az := fakeazure.New(vault("myvault"))
	client, cred := connect(az)
	for _, name := range []string{
		"", "a", "my.vault", "myvault.vault.azure.net", "evil.example/", "evil.example#", "evil.example?", "user@evil", "../x", "my vault", "my_vault",
		"-vault", "vault-", "my--vault", "1vault", strings.Repeat("a", 25), "myvault\n", "ｍyvault",
		"\u212aeyvault", "\u0130tvault", // these turn into k and i in lower case
	} {
		for _, err := range pages(t.Context(), client, name, Secret) {
			if err == nil {
				t.Errorf("accepted vault name %q", name)
			}
		}
	}
	for _, name := range []string{"", ".", "..", "a/b", "a?b", "a#b", "a b", "a_b", "a%2fb", strings.Repeat("a", 128), "a\n"} {
		if _, err := client.SecretValue(t.Context(), "myvault", name, ""); err == nil {
			t.Errorf("accepted secret name %q", name)
		}
	}
	for _, version := range []string{"latest", "../x", "11111111-1111-1111-1111-111111111111", strings.Repeat("a", 33)} {
		if _, err := client.SecretValue(t.Context(), "myvault", "a", version); err == nil {
			t.Errorf("accepted version %q", version)
		}
	}
	if n := len(az.Requests()); n != 0 || len(cred.asked) != 0 {
		t.Errorf("%d requests and %d tokens for malformed names", n, len(cred.asked))
	}
}

// Azure shows vault names in whatever case they were typed.
func TestVaultNamesIgnoreCase(t *testing.T) {
	v := vault("MyVault")
	v.Secrets = []*fakeazure.Object{secret("a")}
	client, _ := connect(fakeazure.New(v))
	for _, name := range []string{"MyVault", "myvault"} {
		if got := all(t, client, name, Secret); len(got) != 1 {
			t.Errorf("%s: got %d secrets", name, len(got))
		}
	}
}

// A vault tells the client which token it wants. One that asks for a token
// meant for someone else must not get it.
func TestForgedChallengeGetsNoToken(t *testing.T) {
	for _, resource := range []string{"https://management.azure.com", "https://graph.microsoft.com", "https://evil.example"} {
		az := fakeazure.New(vault("myvault"))
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			w.Header().Set("WWW-Authenticate", `Bearer authorization="https://login.microsoftonline.com/`+fakeazure.Tenant+`", resource="`+resource+`"`)
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
		client, cred := connect(az)
		if _, err := client.SecretValue(t.Context(), "myvault", "a", ""); err == nil {
			t.Errorf("%s: no error", resource)
		}
		if len(cred.asked) != 0 {
			t.Errorf("requested a token for %s: %+v", resource, cred.asked)
		}
	}
}

func TestTokensAreForTheRightService(t *testing.T) {
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("a")}
	client, cred := connect(fakeazure.New(v))
	if _, err := client.Vaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	all(t, client, "myvault", Secret)
	all(t, client, "myvault", Secret)
	if len(cred.asked) != 2 {
		t.Fatalf("asked for %d tokens, want one per service", len(cred.asked))
	}
	if got := cred.asked[0].Scopes[0]; !strings.HasPrefix(got, "https://management.") {
		t.Errorf("the management token is for %s", got)
	}
	if got := cred.asked[1]; got.Scopes[0] != "https://vault.azure.net/.default" || got.TenantID != fakeazure.Tenant {
		t.Errorf("the vault token is for %+v", got)
	}
}

func TestManyAtOnce(t *testing.T) {
	var vaults []*fakeazure.Vault
	for i := range 5 {
		v := vault(fmt.Sprintf("vault%d", i))
		v.Secrets = []*fakeazure.Object{secret("a")}
		v.Keys = []*fakeazure.Object{secret("a", &fakeazure.Version{Key: fakeazure.NewKey()})}
		v.Certificates = []*fakeazure.Object{secret("a", &fakeazure.Version{CER: []byte("x")})}
		vaults = append(vaults, v)
	}
	client, _ := connect(fakeazure.New(vaults...))
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Go(func() {
			for page, err := range pages(t.Context(), client, fmt.Sprintf("vault%d", i%5), []Kind{Secret, Key, Certificate}[i%3]) {
				if err != nil || len(page) != 1 {
					t.Errorf("got %v, %v", page, err)
				}
			}
		})
	}
	wg.Wait()
}

func TestProblems(t *testing.T) {
	refused := func(code string) func(*fakeazure.Azure, *fakeazure.Vault) {
		return func(_ *fakeazure.Azure, v *fakeazure.Vault) { v.Refuse = code }
	}
	answer := func(status int, body string) func(*fakeazure.Azure, *fakeazure.Vault) {
		return func(az *fakeazure.Azure, _ *fakeazure.Vault) {
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
				return true
			}
		}
	}
	for _, tt := range []struct {
		name    string
		setup   func(*fakeazure.Azure, *fakeazure.Vault)
		vault   string
		want    Problem
		message string
	}{
		{"no role", refused(fakeazure.NoRole), "myvault", Problem{Reason: NoRole}, "Caller is not authorized"},
		{"no access policy", refused(fakeazure.NoPolicy), "myvault", Problem{Reason: NoPolicy}, "does not have secrets list permission"},
		{"firewall", refused(fakeazure.Firewall), "myvault", Problem{Reason: Firewall, Address: fakeazure.Address, Public: true}, "Client address is not authorized"},
		{"private endpoint only", refused(fakeazure.PrivateOnly), "myvault", Problem{Reason: PrivateOnly}, "Public network access is disabled"},
		{"firewall in an unknown form", answer(403, `{"error":{"code":"Forbidden","message":"Request was not allowed by NSP rules and the client address is not authorized\r\nClient address: 2001:db8::1\r\n","innererror":{"code":"ForbiddenByNsp"}}}`),
			"myvault", Problem{Reason: Firewall, Address: "2001:db8::1"}, "NSP rules"},
		{"firewall as the documentation shows it", answer(403, `{"error":{"code":"Forbidden","message":"Client address (203.0.113.7) is not authorized and caller is not a trusted service","innererror":{"code":"ForbiddenByFirewall"}}}`),
			"myvault", Problem{Reason: Firewall, Address: "203.0.113.7", Public: true}, "is not authorized"},
		{"an address that no firewall takes", answer(403, `{"error":{"code":"Forbidden","message":"Client address is not authorized.\r\nClient address: 10.0.0.1\r\n","innererror":{"code":"ForbiddenByFirewall"}}}`),
			"myvault", Problem{Reason: Firewall, Address: "10.0.0.1"}, "is not authorized"},
		{"disabled", refused("SecretDisabled"), "myvault", Problem{Reason: Disabled}, "Refused"},
		{"an access policy without the permission", answer(403, `{"error":{"code":"Forbidden","message":"The user, group or application 'appid=04b07795-8ddb-461a-bbee-02f9e1bf7b46;oid=aaaaaaaa-0000-0000-0000-000000000001;numgroups=1;iss=https://sts.windows.net/11111111-1111-1111-1111-111111111111/' does not have keys list permission on key vault 'myvault;location=westeurope'. For help resolving this issue, please see https://go.microsoft.com/fwlink/?linkid=2125287","innererror":{"code":"ForbiddenByPolicy"}}}`),
			"myvault", Problem{Reason: NoPolicy}, "does not have keys list permission"},
		{"no access policy, by its other code", answer(403, `{"error":{"code":"Forbidden","message":"Access denied","innererror":{"code":"AccessDenied"}}}`), "myvault", Problem{Reason: NoPolicy}, "Access denied"},
		{"some other refusal", refused("SomethingElse"), "myvault", Problem{Reason: Other}, "Refused"},
		{"no such vault", nil, "gone", Problem{Reason: Unreachable}, "no such host"},
		{"throttled", answer(429, `{"error":{"code":"Throttled","message":"Too many"}}`), "myvault", Problem{Reason: Throttled}, "Too many"},
		{"a gateway in trouble", answer(502, `<html><body>Bad gateway</body></html>`), "myvault", Problem{Reason: Other}, "something on the way, such as a proxy, answered 502"},
		{"a proxy in the way", func(az *fakeazure.Azure, _ *fakeazure.Vault) {
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<html><body>Blocked</body></html>"))
				return true
			}
		}, "myvault", Problem{Reason: Intercepted}, "instead of myvault.vault.azure.net"},
		{"empty answer", answer(403, ``), "myvault", Problem{Reason: Other}, "something on the way, such as a proxy, answered 403"},
		// Only Azure knows what a vault does not have, and it says so in the form of its errors.
		{"not there", answer(404, `{"error":{"code":"SecretNotFound","message":"A secret with (name/id) a was not found in this key vault."}}`), "myvault", Problem{Reason: NotFound}, "was not found"},
		{"not there, without words", answer(404, `{"error":{"code":"SecretNotFound"}}`), "myvault", Problem{Reason: NotFound}, "Azure answered 404 Not Found"},
		// Nobody knows who has sent any other 404, so its message does not say that it was Azure.
		{"a 404 in words that are not Azure's", answer(404, `no such page`), "myvault", Problem{Reason: Other}, "something on the way, such as a proxy, answered 404 Not Found"},
		{"a 404 in a form that is not Azure's", answer(404, `{"code":"NotFound","message":"nothing here"}`), "myvault", Problem{Reason: Other}, "something on the way, such as a proxy, answered 404 Not Found"},
		{"a 404 without any words", answer(404, ``), "myvault", Problem{Reason: Other}, "something on the way, such as a proxy, answered 404 Not Found"},
		{"wrong tenant", answer(401, `{"error":{"code":"Unauthorized","message":"AKV10032: Invalid issuer. Expected one of https://sts.windows.net/x/"}}`), "myvault", Problem{Reason: WrongTenant}, "AKV10032"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := vault("myvault")
			az := fakeazure.New(v)
			if tt.setup != nil {
				tt.setup(az, v)
			}
			client, _ := connect(az)
			var failed error
			for _, err := range pages(t.Context(), client, tt.vault, Secret) {
				failed = err
			}
			got := Explain(failed)
			if got == nil {
				t.Fatal("no problem reported")
			}
			if got.Reason != tt.want.Reason || got.Address != tt.want.Address || got.Public != tt.want.Public || !strings.Contains(got.Message, tt.message) {
				t.Errorf("got %+v, want %+v with %q", got, tt.want, tt.message)
			}
			if strings.Contains(got.Message, "<html>") || strings.Contains(got.Message, "\r") || strings.Contains(got.Message, "----") {
				t.Errorf("message is not fit to show: %q", got.Message)
			}
		})
	}
}

// Azure's errors have a code. An answer without one is not in their form, and
// nobody knows who has sent it: a proxy, a gateway in trouble, a network that
// wants a sign-in first. So its message does not say that it was Azure, and
// has nothing of what came back, which a stranger can have made up: no words,
// no code from inside it and no address. What the window offers goes by the
// reason, and the reason of such an answer goes by its status alone. That is
// never a role that the user lacks or a firewall's no, whatever a page or JSON
// without a code says, so nobody is offered a change to a vault for a proxy's
// no. If Azure itself sends an error without words, the message says that it
// was Azure.
func TestAnAnswerThatIsNotInTheFormOfAzuresErrors(t *testing.T) {
	const page = `<html><body><h1>Access denied by PROXY-7</h1><p>Client address: 203.0.113.7</p><a href="https://example.com/ForbiddenByRbac">Sign in</a></body></html>`
	const onTheWay = "something on the way, such as a proxy, answered "
	for name, tt := range map[string]struct {
		status int
		kind   string // what the answer says that it is, if it does
		body   string
		want   Problem
	}{
		"a no without any words":             {403, "", ``, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a no with a page":                   {403, "", page, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a no with a page in plain text":     {403, "text/plain", page, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a no in a form that is not Azure's": {403, "application/json", `{"code":"Forbidden","message":"Blocked by PROXY-7"}`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a no with a web page":               {403, "text/html", page, Problem{Reason: Intercepted, Message: "something answered instead of myvault.vault.azure.net: a web page came back"}},
		"a gateway in trouble":               {502, "", page, Problem{Reason: Other, Message: onTheWay + "502 Bad Gateway"}},
		"a gateway with a web page":          {502, "text/html", page, Problem{Reason: Other, Message: onTheWay + "502 Bad Gateway"}},
		"a gateway that is busy":             {503, "text/html", page, Problem{Reason: Other, Message: onTheWay + "503 Service Unavailable"}},
		"a gateway that waits":               {504, "text/html", page, Problem{Reason: Other, Message: onTheWay + "504 Gateway Timeout"}},
		"a fault without any words":          {500, "", ``, Problem{Reason: Other, Message: onTheWay + "500 Internal Server Error"}},
		"too much, as a proxy says it":       {429, "text/plain", page, Problem{Reason: Throttled, Message: onTheWay + "429 Too Many Requests"}},
		"Azure's no without words":           {403, "application/json", `{"error":{"code":"Forbidden"}}`, Problem{Reason: Other, Message: "Azure answered 403 Forbidden"}},
		"Azure's fault without words":        {503, "application/json", `{"error":{"code":"ServiceUnavailable"}}`, Problem{Reason: Other, Message: "Azure answered 503 Service Unavailable"}},
		// JSON that looks like an error of Azure's and has no code is not one either.
		"words without a code":                {403, "application/json", `{"error":{"message":"Blocked by PROXY-7, call 555-0100"}}`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"an address without a code":           {403, "application/json", `{"error":{"message":"PROXY-7 says no. Client address: 198.51.100.66"}}`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"details without a code":              {403, "application/json", `{"error":{"details":[{"message":"Details by PROXY-7"}]}}`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a number for the code":               {403, "application/json", `{"error":{"code":403,"message":"Blocked by PROXY-7"}}`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"an empty code":                       {403, "application/json", `{"error":{"code":"","message":"Blocked by PROXY-7","innererror":{"code":"ForbiddenByRbac"}}}`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a role's code inside and none":       {403, "application/json", `{"error":{"innererror":{"code":"ForbiddenByRbac"}}}`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a policy's code inside and none":     {403, "application/json", `{"error":{"innererror":{"code":"AccessDenied"}}}`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a firewall's code inside and none":   {403, "application/json", `{"error":{"innererror":{"code":"ForbiddenByFirewall"}}}`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a deleted thing's code inside":       {409, "application/json", `{"error":{"innererror":{"code":"ObjectIsDeletedButRecoverable"}}}`, Problem{Reason: Other, Message: onTheWay + "409 Conflict"}},
		"another tenant's words without code": {401, "application/json", `{"error":{"message":"AKV10032: Invalid issuer."}}`, Problem{Reason: Other, Message: onTheWay + "401 Unauthorized"}},
		"Azure's no with its words":           {403, "application/json", `{"error":{"code":"Forbidden","message":"Caller is not authorized.\r\nClient address: 203.0.113.7","innererror":{"code":"ForbiddenByRbac"}}}`, Problem{Reason: NoRole, Message: "Caller is not authorized.\nClient address: 203.0.113.7", Address: "203.0.113.7", Public: true}},
	} {
		t.Run(name, func(t *testing.T) {
			az := fakeazure.New(vault("myvault"))
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("Authorization") == "" {
					return false // the vault says first how to sign in
				}
				if tt.kind != "" {
					w.Header().Set("Content-Type", tt.kind)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
				return true
			}
			client, _ := connect(az)
			client.options.Retry.RetryDelay = time.Millisecond
			var failed error
			for _, err := range pages(t.Context(), client, "myvault", Secret) {
				failed = err
			}
			if got := Explain(failed); got == nil || *got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// The SDK takes more for the code of an error than Azure's errors have: what a
// header calls it, and what XML or JSON in another form calls it. A proxy's
// page can name any code there. Only the code in Azure's own form counts, so
// such an answer is never taken for something that the user may not do.
func TestOnlyTheCodeInAzuresFormCounts(t *testing.T) {
	const onTheWay = "something on the way, such as a proxy, answered "
	for name, tt := range map[string]struct {
		status int
		header string // what the header x-ms-error-code calls the error, if the answer has it
		kind   string
		body   string
		want   Problem
	}{
		"XML in plain text":           {403, "", "text/plain", `<Error><Code>AuthorizationFailed</Code></Error>`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a gateway's web page":        {502, "", "text/html", `<html><code>AuthorizationFailed</code></html>`, Problem{Reason: Other, Message: onTheWay + "502 Bad Gateway"}},
		"a header and nothing else":   {403, "AuthorizationFailed", "", ``, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"a header and a page":         {403, "AuthorizationFailed", "text/plain", `no`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"JSON with the code on top":   {403, "", "application/json", `{"code":"AuthorizationFailed","message":"Blocked by PROXY-7"}`, Problem{Reason: Other, Message: onTheWay + "403 Forbidden"}},
		"Azure's no":                  {403, "", "application/json", `{"error":{"code":"AuthorizationFailed","message":"not you"}}`, Problem{Reason: NotAllowed, Message: "not you"}},
		"Azure's no with its header":  {403, "AuthorizationFailed", "application/json", `{"error":{"code":"AuthorizationFailed","message":"not you"}}`, Problem{Reason: NotAllowed, Message: "not you"}},
		"Azure's no to what is meant": {403, "", "application/json", `{"error":{"code":"LinkedAuthorizationFailed","message":"not that"}}`, Problem{Reason: NotAllowed, Message: "not that"}},
		"another no with that header": {403, "AuthorizationFailed", "application/json", `{"error":{"code":"Forbidden","message":"not so"}}`, Problem{Reason: Other, Message: "not so"}},
	} {
		t.Run(name, func(t *testing.T) {
			az := fakeazure.New(vault("myvault"))
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("Authorization") == "" {
					return false // the vault says first how to sign in
				}
				if tt.header != "" {
					w.Header().Set("x-ms-error-code", tt.header)
				}
				if tt.kind != "" {
					w.Header().Set("Content-Type", tt.kind)
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
				return true
			}
			client, _ := connect(az)
			client.options.Retry.RetryDelay = time.Millisecond
			var failed error
			for _, err := range pages(t.Context(), client, "myvault", Secret) {
				failed = err
			}
			if got := Explain(failed); got == nil || *got != tt.want {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// Go has no words for some statuses. What Strongroom says of such an answer
// ends with the number then, and not with a space after it.
func TestAStatusThatHasNoWords(t *testing.T) {
	for name, tt := range map[string]struct {
		body         string
		read, change string // what is said if it answers something that is read, and a change
	}{
		"of something on the way": {``, "something on the way, such as a proxy, answered 599", "the answer was 599"},
		"of Azure's":              {`{"error":{"code":"Odd"}}`, "Azure answered 599", "Azure answered 599"},
	} {
		az := fakeazure.New(vault("myvault"))
		changing := false
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || changing && !writes(r) {
				return false
			}
			w.WriteHeader(599)
			_, _ = w.Write([]byte(tt.body))
			return true
		}
		client, _ := connect(az)
		var failed error
		for _, err := range pages(t.Context(), client, "myvault", Secret) {
			failed = err
		}
		if got := Explain(failed); got == nil || got.Reason != Other || got.Message != tt.read {
			t.Errorf("%s, read: got %+v", name, got)
		}
		changing = true
		_, err := client.CreateSecret(t.Context(), "myvault", "b", "hunter2", Properties{Enabled: true})
		if got := Explain(err); got == nil || got.Reason != Unsure || got.Message != tt.change {
			t.Errorf("%s, changed: got %+v", name, got)
		}
	}
}

// Resource Graph puts what is wrong into the details.
// way counts how often a client has to take new connections.
type way struct {
	http.RoundTripper
	renewed int
}

func (w *way) CloseIdleConnections() { w.renewed++ }

// The window tells the user to connect to another network. The open connections
// would still lead around it.
func TestRefusalsForTheNetwork(t *testing.T) {
	for refusal, want := range map[string]int{fakeazure.Firewall: 1, fakeazure.PrivateOnly: 1, fakeazure.NoRole: 0, fakeazure.NoPolicy: 0, "SecretDisabled": 0} {
		v := vault("myvault")
		az := &way{RoundTripper: fakeazure.New(v)}
		client := New(&fakeCredential{}, egress.New(az))
		ask := func() *Problem {
			_, err := client.Versions(t.Context(), "myvault", Secret, "a")
			return Explain(err)
		}
		ask()
		v.Refuse = refusal
		before := az.renewed
		first, second := ask(), ask()
		if got := az.renewed - before; got != want || first == nil || second == nil || first.Reason != second.Reason {
			t.Errorf("%s: took new connections %d times, want %d; got %v, then %v", refusal, got, want, first, second)
		}
	}
}

func TestExplainResourceGraph(t *testing.T) {
	az := fakeazure.New()
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"BadRequest","message":"Please provide below info when asking for support: correlationId = 1.","details":[{"code":"InvalidQuery","message":"Query is invalid."},{"code":"Operator_FailedToResolveEntity","message":"Failed to resolve scalar expression named 'tags'"}]}}`))
		return true
	}
	client, _ := connect(az)
	_, err := client.Vaults(t.Context())
	if got, want := Explain(err), "Query is invalid.\nFailed to resolve scalar expression named 'tags'\nPlease provide below info when asking for support: correlationId = 1."; got.Message != want {
		t.Errorf("got %q, want %q", got.Message, want)
	}
}

// A session keeps what Vaults returns for every call that waits for the list,
// and each of them asks what went wrong. So an answer of Azure comes sorted,
// as Strongroom's own error, and not as the SDK's, which reads the answer
// again each time: many can ask it at once. It says what it said before. An
// error that tells who has to sign in stays what it is.
func TestTheListsErrorIsForManyReaders(t *testing.T) {
	for name, tt := range map[string]struct {
		status int
		body   string
		want   Problem
	}{
		"Azure's no":     {http.StatusForbidden, `{"error":{"code":"AuthorizationFailed","message":"not you"}}`, Problem{Reason: NotAllowed, Message: "not you"}},
		"Azure is busy":  {http.StatusTooManyRequests, `{"error":{"code":"RateLimiting","message":"later"}}`, Problem{Reason: Throttled, Message: "later"}},
		"a proxy's page": {http.StatusBadGateway, `<html>`, Problem{Reason: Other, Message: "something on the way, such as a proxy, answered 502 Bad Gateway"}},
	} {
		az := fakeazure.New(vault("myvault"))
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.Contains(r.URL.Path, "ResourceGraph") {
				return false
			}
			w.WriteHeader(tt.status)
			_, _ = w.Write([]byte(tt.body))
			return true
		}
		client, _ := connect(az)
		_, err := client.Vaults(t.Context())
		if err == nil || errors.As(err, new(*azcore.ResponseError)) {
			t.Errorf("%s: got the SDK's error: %T", name, err)
		}
		var readers sync.WaitGroup
		for range 20 {
			readers.Go(func() {
				if got := Explain(err); got == nil || *got != tt.want {
					t.Errorf("%s: got %+v, want %+v", name, got, tt.want)
				}
			})
		}
		readers.Wait()
	}

	need := &auth.SignInRequiredError{Err: errors.New("your sign-in has expired")}
	client, cred := connect(fakeazure.New())
	cred.err = need
	if _, err := client.Vaults(t.Context()); !errors.Is(err, need) {
		t.Errorf("who has to sign in: got %v", err)
	}
}

// Whatever keeps the list of vaults from coming, a change that has waited for
// it was not sent, and hears that with the reason. The reason stays what it
// was, because the window goes by it. An error that tells who has to sign in,
// or what has become of the Azure CLI, goes back as it is: the window goes by
// what it is. Without a change nothing is added.
func TestAChangeHearsThatItWasNotSent(t *testing.T) {
	const notSent = "Azure's list of your vaults did not come, so the change was not sent: "
	for name, tt := range map[string]struct {
		err  error
		want Problem
	}{
		"Azure's no":            {&retold{Problem{Reason: NotAllowed, Message: "not you"}}, Problem{Reason: NotAllowed, Message: notSent + "not you"}},
		"no way to Azure":       {&net.OpError{Op: "dial", Err: errors.New("no route to host")}, Problem{Reason: Unreachable, Message: notSent + "dial: no route to host"}},
		"something on the way":  {&egress.InterceptedError{Host: "management.azure.com", Err: errors.New("a page that asks who you are")}, Problem{Reason: Intercepted}},
		"something else":        {errors.New("the session is over"), Problem{Reason: Other, Message: notSent + "the session is over"}},
		"no answer in time":     {errNoAnswer, Problem{Reason: Unreachable, Message: "Azure did not answer in time, so the change was not sent"}},
		"a list that is a part": {errPart, Problem{Reason: Other, Message: errPart.message + ", so the change was not sent"}},
	} {
		got := Explain(Unsent(ForChange(t.Context()), tt.err))
		if tt.want.Message == "" {
			tt.want.Message = notSent + tt.err.Error()
		}
		if got == nil || *got != tt.want {
			t.Errorf("%s: got %+v, want %+v", name, got, tt.want)
		}
		if got := Unsent(t.Context(), tt.err); got != tt.err {
			t.Errorf("%s, without a change: got %v", name, got)
		}
	}
	for name, err := range map[string]error{
		"who has to sign in":      fmt.Errorf("no token: %w", &auth.SignInRequiredError{Err: errors.New("your sign-in has expired")}),
		"another user of the CLI": fmt.Errorf("no token: %w", &auth.OtherUserError{Name: "bob@contoso.com"}),
		"the Azure CLI is gone":   fmt.Errorf("no token: %w", auth.ErrNoCLI),
		"nothing has gone wrong":  nil,
	} {
		if got := Unsent(ForChange(t.Context()), err); got != err {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestExplainALostConnection(t *testing.T) {
	if got := Explain(fmt.Errorf("reading the answer: %w", io.ErrUnexpectedEOF)); got.Reason != Unreachable {
		t.Errorf("got %+v", got)
	}
}

// Go says of every error of the system whether it is a timeout, as it does of
// those of the network. A full disk or a program that may not run is not
// Azure being out of reach.
func TestExplainTheComputersOwnTrouble(t *testing.T) {
	for name, err := range map[string]error{
		"a full disk":                    syscall.ENOSPC,
		"a folder that cannot be made":   &os.PathError{Op: "mkdir", Path: "/home/ada/tmp/x", Err: syscall.ENOSPC},
		"a file that may not be read":    fmt.Errorf("the file cannot be read: %w", syscall.EACCES),
		"a file that takes too long":     &os.PathError{Op: "read", Path: "/mnt/share/secrets.csv", Err: syscall.ETIMEDOUT},
		"a program that may not run":     fmt.Errorf("could not start it: %w", &os.PathError{Op: "fork/exec", Path: "/home/ada/bin/kitty", Err: syscall.EACCES}),
		"a program that is not there":    &exec.Error{Name: "kitty", Err: exec.ErrNotFound},
		"a program whose file is gone":   &exec.Error{Name: "/usr/bin/kitty", Err: &os.PathError{Op: "stat", Path: "/usr/bin/kitty", Err: syscall.ENOENT}},
		"a call that the system refuses": os.NewSyscallError("pipe", syscall.EMFILE),
	} {
		if got := Explain(err); got.Reason != Other || got.Message != err.Error() {
			t.Errorf("%s: got %+v", name, got)
		}
	}
	// What the network refuses has such an error inside, and stays what it was.
	_, late := (&net.Dialer{Deadline: time.Now().Add(-time.Second)}).Dial("tcp", "192.0.2.1:443") // nothing is sent: it is too late before it starts
	_, nowhere := net.Dial("tcp", "127.0.0.1:0")                                                  // no program can be at this port
	for name, err := range map[string]error{
		"nobody is there":              &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
		"no way there":                 fmt.Errorf("asking Azure: %w", &url.Error{Op: "Get", URL: "https://myvault.vault.azure.net/", Err: &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ENETUNREACH)}}),
		"a name that nobody knows":     &url.Error{Op: "Get", URL: "https://gone.vault.azure.net/", Err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "gone.vault.azure.net", IsNotFound: true}}},
		"no answer in time":            &url.Error{Op: "Get", URL: "https://myvault.vault.azure.net/", Err: context.DeadlineExceeded},
		"too late to connect":          late,
		"a port where nothing listens": nowhere,
	} {
		if got := Explain(err); err == nil || got.Reason != Unreachable {
			t.Errorf("%s: %v is %+v", name, err, got)
		}
	}
}

func TestExplainKeepsOtherErrors(t *testing.T) {
	if Explain(nil) != nil {
		t.Error("nil is not a problem")
	}
	if got := Explain(errors.New("odd")); got.Reason != Other || got.Message != "odd" {
		t.Errorf("got %+v", got)
	}
}

func TestMissingItem(t *testing.T) {
	client, _ := connect(fakeazure.New(vault("myvault")))
	_, err := client.SecretValue(t.Context(), "myvault", "gone", "")
	if got := Explain(err); got == nil || got.Reason != NotFound {
		t.Errorf("got %+v, want NotFound", got)
	}
}

func TestCancelled(t *testing.T) {
	client, _ := connect(fakeazure.New(vault("myvault")))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.Vaults(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	for _, err := range pages(ctx, client, "myvault", Secret) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("got %v", err)
		}
	}
}
