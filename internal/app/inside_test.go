package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
	"github.com/IstvanCsVarga/strongroom/internal/search"
)

// listed makes a vault that Azure lists in the usual tenant.
func listed(name string, secrets ...string) *fakeazure.Vault {
	v := &fakeazure.Vault{Name: name, SubscriptionID: "00000000-0000-0000-0000-00000000000a", ResourceGroup: "rg"}
	for _, secret := range secrets {
		v.Secrets = append(v.Secrets, made(secret, "hunter2"))
	}
	return v
}

// refusing makes one that does not let the user in.
func refusing(name, why string) *fakeazure.Vault {
	v := listed(name, "stripe-api-key")
	v.Refuse = why
	return v
}

// watched notes how many vaults are asked at the same moment, and how many
// requests one of them has under way.
type watched struct {
	http.RoundTripper
	// before runs ahead of every request to a vault, and list ahead of every
	// one for the list of the vaults.
	before func(vault string, r *http.Request)
	list   func()

	mu       sync.Mutex
	underWay map[string]int
	vaults   int // the most at the same moment
	each     int // the most that one vault had
}

func (w *watched) RoundTrip(r *http.Request) (*http.Response, error) {
	vault, _, isVault := strings.Cut(r.URL.Hostname(), ".vault.azure.net")
	if !isVault {
		if w.list != nil && strings.Contains(r.URL.Path, "ResourceGraph") {
			w.list()
		}
		return w.RoundTripper.RoundTrip(r)
	}
	if w.before != nil {
		w.before(vault, r)
	}
	w.mu.Lock()
	w.underWay[vault]++
	w.vaults, w.each = max(w.vaults, len(w.underWay)), max(w.each, w.underWay[vault])
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.underWay[vault]--; w.underWay[vault] == 0 {
			delete(w.underWay, vault)
		}
	}()
	return w.RoundTripper.RoundTrip(r)
}

// many makes an app whose user has twelve more vaults, vault-00 to vault-11,
// with a secret in each. Every answer takes a moment.
func many(t *testing.T) (*fixture, *watched) {
	t.Helper()
	f := start(t, "")
	w := &watched{RoundTripper: f.azure, underWay: map[string]int{}}
	f.o.HTTP = egress.New(w)
	if s := f.Start(t.Context()); !s.SignedIn {
		t.Fatalf("not signed in: %+v", s)
	}
	for i := range 12 {
		f.azure.Add(listed(fmt.Sprintf("vault-%02d", i), fmt.Sprintf("secret-%02d", i)))
	}
	f.azure.Change(func() { f.azure.Delay = 20 * time.Millisecond })
	return f, w
}

// contacted lists the vaults that got a request.
func (f *fixture) contacted() []string {
	var vaults []string
	for _, r := range f.azure.Requests() {
		if host := strings.Fields(r)[1]; host != "management" && !slices.Contains(vaults, host) {
			vaults = append(vaults, host)
		}
	}
	return vaults
}

// looks has every listed vault asked what it holds, if there are as many as the
// user was told, and returns what has come of it.
func (f *fixture) looks(ctx context.Context, vaults int) (Look, error) {
	now, err := f.LookInside(ctx, vaults)
	if err == nil && now != vaults {
		err = fmt.Errorf("Azure lists %d vaults, not %d", now, vaults)
	}
	return f.Looked(), err
}

func names(m Matches) []string {
	found := []string{}
	for _, i := range m.Items {
		found = append(found, i.Vault+" "+string(i.Kind)+" "+i.Name)
	}
	return found
}

// company gives the user more vaults than the usual two: some with something
// to find, some that refuse, each for its own reason, and two that Azure does
// not list here.
func company(t *testing.T) *fixture {
	t.Helper()
	f := signedIn(t)
	// The window has the list from before the others were made.
	if _, err := f.Vaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	web := listed("web-prod", "session-key", "stripe-api-key")
	web.AddCertificate("www", "www.contoso.example", time.Unix(1, 0), time.Unix(2, 0))
	hidden, elsewhere := listed("build-agents", "stripe-api-key"), listed("fabrikam-shop", "stripe-api-key")
	hidden.Unlisted, elsewhere.Tenant = true, string(other)
	for _, v := range []*fakeazure.Vault{
		web, listed("web-stg", "stripe-api-key"), hidden, elsewhere,
		refusing("people-prod", fakeazure.NoRole), refusing("billing-old", fakeazure.NoPolicy), refusing("finance-prod", fakeazure.Firewall), refusing("core-network", fakeazure.PrivateOnly),
	} {
		f.azure.Add(v)
	}
	f.azure.Change(func() {
		f.vaults[0].Secrets = append(f.vaults[0].Secrets, made("stripe-api-key", "hunter2"))
		// In web-stg the user may only see the secrets.
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.URL.Hostname() != "web-stg.vault.azure.net" || r.URL.Path == "/secrets" {
				return false
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"Forbidden","message":"Caller is not authorized to perform action on resource.","innererror":{"code":"ForbiddenByRbac"}}}`))
			return true
		}
	})
	return f
}

// One look asks every vault that Azure lists what it holds, and nothing else.
// A vault that refuses is named with the reason, and does not keep the others
// from answering.
func TestLookInside(t *testing.T) {
	f := company(t)
	f.azure.Add(refusing("reports-2019", fakeazure.Gone)) // which takes a while to find out
	// The user has opened one that Azure does not list. It is still not asked.
	if ok, err := f.AllowVault(t.Context(), "build-agents"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := f.SetPinned("build-agents", true); err != nil {
		t.Fatal(err)
	}
	before := len(f.azure.Requests())

	look, err := f.looks(t.Context(), 9)
	if err != nil || look.Running || look.Vaults != 9 || look.Asked != 9 || look.At == nil || time.Since(*look.At) > time.Minute {
		t.Fatalf("got %+v, %v", look, err)
	}

	want := map[string]azure.Reason{}
	for vault, why := range map[string]azure.Reason{
		"people-prod": azure.NoRole, "billing-old": azure.NoPolicy, "finance-prod": azure.Firewall, "core-network": azure.PrivateOnly, "reports-2019": azure.Unreachable,
	} {
		for _, kind := range kinds {
			want[vault+" "+string(kind)] = why
		}
	}
	want["web-stg key"], want["web-stg certificate"] = azure.NoRole, azure.NoRole
	got := map[string]azure.Reason{}
	for _, r := range look.Refused {
		got[r.Vault+" "+string(r.Kind)] = r.Problem.Reason
		if r.Problem.Message == "" {
			t.Errorf("%s gave no reason: %+v", r.Vault, r.Problem)
		}
	}
	if !maps.Equal(got, want) || len(look.Refused) != len(want) {
		t.Errorf("refused:\n%v, want\n%v", got, want)
	}
	if !slices.IsSortedFunc(look.Refused, func(a, b Refusal) int { return strings.Compare(a.Vault, b.Vault) }) {
		t.Errorf("the vaults that refused are in no order: %+v", look.Refused)
	}

	// Lists only: no value, no version, and nothing of a vault that is not listed.
	asked := map[string][]string{}
	for _, r := range f.azure.Requests()[before:] {
		part := strings.Fields(r)
		if part[1] == "management" {
			continue
		}
		if part[0] != "GET" || !slices.Contains([]string{"/secrets", "/keys", "/certificates"}, part[2]) {
			t.Errorf("a look sent %q", r)
		}
		if !slices.Contains(asked[part[1]], part[2]) {
			asked[part[1]] = append(asked[part[1]], part[2])
		}
	}
	everything := []string{"/secrets", "/keys", "/certificates"}
	for vault, lists := range map[string][]string{
		"payments-prod": everything, "payments-dev": everything, "web-prod": everything, "web-stg": everything,
		// Each kind has its own role, and its own permission in a policy.
		"people-prod": everything, "billing-old": everything,
		// What keeps the whole vault away would only do so again.
		"finance-prod": {"/secrets"}, "core-network": {"/secrets"}, "reports-2019": {"/secrets"},
		"build-agents": nil, "fabrikam-shop": nil,
	} {
		if !slices.Equal(asked[vault], lists) {
			t.Errorf("%s was asked for %v, want %v", vault, asked[vault], lists)
		}
	}
}

// What a look has found answers every search after it, without Azure.
func TestFindInside(t *testing.T) {
	f := company(t)
	big := listed("data-prod")
	for i := range 230 {
		big.Secrets = append(big.Secrets, made(fmt.Sprintf("item-%03d", i), "hunter2"))
	}
	f.azure.Add(big)
	if found, err := f.FindInside("stripe", search.Options{}, ""); err != nil || len(found.Items) != 0 || found.Total != 0 {
		t.Errorf("before any look: %+v, %v", found, err)
	}
	if look := f.Looked(); look.Running || look.At != nil || look.Asked != 0 {
		t.Errorf("before any look: %+v", look)
	}
	if _, err := f.looks(t.Context(), 9); err != nil {
		t.Fatal(err)
	}
	before := len(f.azure.Requests())

	everywhere := []string{"payments-prod secret stripe-api-key", "web-prod secret stripe-api-key", "web-stg secret stripe-api-key"}
	for _, tt := range []struct {
		query string
		o     search.Options
		want  []string
	}{
		{"stripe-api-key", search.Options{}, everywhere},
		{"API stripe", search.Options{}, everywhere},
		{"strpe", search.Options{}, everywhere}, // a typo
		{"STRIPE", search.Options{CaseSensitive: true}, []string{}},
		{"^(session|signing)", search.Options{Regex: true}, []string{"web-prod secret session-key", "payments-prod key signing"}},
		{"-0[12]$", search.Options{Regex: true}, []string{"payments-prod secret api-key-01", "payments-prod secret api-key-02"}},
		// Not the secret and the key that Azure keeps for a certificate.
		{"www", search.Options{}, []string{"web-prod certificate www"}},
		{"web", search.Options{}, []string{"payments-prod certificate web"}}, // the name of a vault is not that of an item
		{"nothing like it", search.Options{}, []string{}},
	} {
		found, err := f.FindInside(tt.query, tt.o, "")
		if err != nil || !slices.Equal(names(found), tt.want) || found.Total != len(tt.want) {
			t.Errorf("%q: got %v of %d, %v; want %v", tt.query, names(found), found.Total, err, tt.want)
		}
	}
	// Nobody reads thousands of lines, and the window would be slow with them.
	found, err := f.FindInside("item", search.Options{}, "")
	if err != nil || len(found.Items) != 200 || found.Total != 230 || found.Items[0].Name != "item-000" || found.Items[199].Name != "item-199" {
		t.Errorf("got %d of %d, %v", len(found.Items), found.Total, err)
	}
	if _, err := f.FindInside("(", search.Options{Regex: true}, ""); err == nil || !strings.Contains(err.Error(), "missing closing )") || reason(err) != azure.Other {
		t.Errorf("got %v", err)
	}
	if after := f.azure.Requests()[before:]; len(after) != 0 {
		t.Errorf("searching sent %v", after)
	}

	// The next look starts from nothing: what is gone since is not found again.
	f.azure.Change(func() { f.vaults[0].Secrets, big.Unlisted = f.vaults[0].Secrets[:30], true })
	if _, err := f.looks(t.Context(), 8); err != nil {
		t.Fatal(err)
	}
	if found, err := f.FindInside("stripe-api-key", search.Options{}, ""); err != nil || !slices.Equal(names(found), everywhere[1:]) {
		t.Errorf("after another look: %v, %v", names(found), err)
	}
	if found, err := f.FindInside("item", search.Options{}, ""); err != nil || found.Total != 0 {
		t.Errorf("after another look, from a vault that is not listed any more: %v, %v", names(found), err)
	}
}

// expiring makes a secret that expires then.
func expiring(name string, at time.Time) *fakeazure.Object {
	o := made(name, "hunter2")
	o.Versions[1].Expires = at
	return o
}

// "The audit says that some secrets never expire." One search lists what has
// expired, another what will soon, a third what has no date at all, each from
// all vaults. Go decides which is which, from the dates that the lists have,
// and the window gets nothing else of them.
func TestFindInsideByExpiry(t *testing.T) {
	f := signedIn(t)
	const day = 24 * time.Hour
	in := func(d time.Duration) time.Time { return time.Now().Add(d) }
	off := func(o *fakeazure.Object) *fakeazure.Object {
		o.Versions[1].Disabled = true
		return o
	}
	nine := in(9 * day)
	web := listed("web-prod", "session-key")
	web.Secrets = append(web.Secrets,
		expiring("api-token", nine),
		expiring("old-token", in(-12*day)),
		expiring("renewed", in(200*day)),
		expiring("just-expired", in(-time.Minute)),
		expiring("nearly", in(time.Hour)),
		// Soon is within 30 days. A vault's list in the window warns of the same
		// days: validity in frontend/src/format.ts, with a test of its own.
		expiring("just-soon", in(30*day-time.Minute)),
		expiring("not-yet", in(30*day+time.Minute)),
		// An audit wants to see what is switched off as well.
		off(expiring("retired", in(-400*day))),
		off(made("unused", "hunter2")),
	)
	// Azure keeps a key and a secret for each certificate, with its dates.
	web.AddCertificate("www", "www.contoso.example", in(-340*day), in(25*day))
	stg := listed("web-stg")
	stg.Secrets = append(stg.Secrets, expiring("api-token", nine), expiring("another-token", nine))
	// Should those two ever be listed without the dates, they are still not
	// something that never expires.
	stg.AddCertificate("api", "api.contoso.example", in(-10*day), in(355*day))
	stg.Keys[0].Versions[0].Expires, stg.Secrets[2].Versions[0].Expires = time.Time{}, time.Time{}
	f.azure.Add(web)
	f.azure.Add(stg)
	if _, err := f.looks(t.Context(), 4); err != nil {
		t.Fatal(err)
	}
	before := len(f.azure.Requests())

	// What is nearest to now comes first: that is what somebody has to see to.
	expired := []string{"web-prod secret just-expired", "web-prod secret old-token", "web-prod secret retired"}
	soonest := []string{
		"web-prod secret nearly",
		// On the same day: by name and vault, as every list.
		"web-stg secret another-token", "web-prod secret api-token", "web-stg secret api-token",
		// Once, and not its key and its secret as well.
		"web-prod certificate www", "web-prod secret just-soon",
	}
	var never []string
	for i := range 30 {
		never = append(never, fmt.Sprintf("payments-prod secret api-key-%02d", i))
	}
	never = append(never, "web-prod secret session-key", "payments-prod key signing", "web-prod secret unused", "payments-prod certificate web")
	for _, tt := range []struct {
		query  string
		o      search.Options
		expiry Expiry
		want   []string
	}{
		{"", search.Options{}, Expired, expired},
		{"", search.Options{}, ExpiresSoon, soonest},
		{"", search.Options{}, NoExpiry, never},
		// What is typed has to match as well.
		{"token", search.Options{}, Expired, []string{"web-prod secret old-token"}},
		{"token", search.Options{}, ExpiresSoon, []string{"web-stg secret another-token", "web-prod secret api-token", "web-stg secret api-token"}},
		{"^API", search.Options{Regex: true}, ExpiresSoon, []string{"web-prod secret api-token", "web-stg secret api-token"}},
		{"^API", search.Options{Regex: true, CaseSensitive: true}, ExpiresSoon, []string{}},
		{"web", search.Options{}, NoExpiry, []string{"payments-prod certificate web"}},
		{"token", search.Options{}, NoExpiry, []string{}},
		{"renewed", search.Options{}, "", []string{"web-prod secret renewed"}},
	} {
		found, err := f.FindInside(tt.query, tt.o, tt.expiry)
		if err != nil || !slices.Equal(names(found), tt.want) || found.Total != len(tt.want) {
			t.Errorf("%q, %q: got %v of %d, %v; want %v", tt.query, tt.expiry, names(found), found.Total, err, tt.want)
		}
	}

	// Without a choice it is everything, as before, each with its date and
	// whether it is enabled.
	all, err := f.FindInside("", search.Options{}, "")
	if err != nil || all.Total != 46 || len(all.Items) != 46 {
		t.Fatalf("got %v of %d, %v", names(all), all.Total, err)
	}
	got := map[string]Found{}
	for _, i := range all.Items {
		got[i.Vault+" "+string(i.Kind)+" "+i.Name] = i
	}
	if i := got["web-prod secret api-token"]; i.Expires == nil || i.Expires.Unix() != nine.Unix() || !i.Enabled {
		t.Errorf("api-token: %+v", i)
	}
	if i := got["web-prod secret retired"]; i.Expires == nil || i.Enabled {
		t.Errorf("retired: %+v", i)
	}
	if i := got["web-prod secret unused"]; i.Expires != nil || i.Enabled {
		t.Errorf("unused: %+v", i)
	}
	if i := got["web-prod secret session-key"]; i.Expires != nil || !i.Enabled {
		t.Errorf("session-key: %+v", i)
	}
	// Nothing else that the lists have goes to the window, such as tags.
	sent, err := json.Marshal(all.Items[0])
	var fields map[string]any
	if err := cmp.Or(err, json.Unmarshal(sent, &fields)); err != nil {
		t.Fatal(err)
	}
	if has := slices.Sorted(maps.Keys(fields)); !slices.Equal(has, []string{"enabled", "expires", "kind", "name", "vault"}) {
		t.Errorf("the window gets %s", sent)
	}

	// The window is not trusted with what there is to choose from.
	for _, expiry := range []Expiry{"all", "Expired", "soon ", "none\x00"} {
		if found, err := f.FindInside("", search.Options{}, expiry); reason(err) != azure.Other || !strings.Contains(err.Error(), "no choice") || found.Items != nil || found.Total != 0 {
			t.Errorf("%q: got %d, %v", expiry, found.Total, err)
		}
	}
	if after := f.azure.Requests()[before:]; len(after) != 0 {
		t.Errorf("searching sent %v", after)
	}

	// Of more than the window shows, it gets what has expired last, which is not
	// what a vault lists first. And however much has expired, it does not hide
	// what will.
	big := listed("data-prod")
	for i := range 230 {
		big.Secrets = append(big.Secrets, expiring(fmt.Sprintf("item-%03d", i), in(-1000*day+time.Duration(i)*time.Hour)))
	}
	f.azure.Add(big)
	if _, err := f.looks(t.Context(), 5); err != nil {
		t.Fatal(err)
	}
	found, err := f.FindInside("", search.Options{}, Expired)
	if err != nil || len(found.Items) != 200 || found.Total != 233 || !slices.Equal(names(found)[:3], expired) || found.Items[3].Name != "item-229" || found.Items[199].Name != "item-033" {
		t.Errorf("got %d of %d, %v: %v", len(found.Items), found.Total, err, names(found))
	}
	if found, err := f.FindInside("", search.Options{}, ExpiresSoon); err != nil || !slices.Equal(names(found), soonest) {
		t.Errorf("got %v, %v; want %v", names(found), err, soonest)
	}
}

// Azure keeps a secret and a key for each certificate, under its name and with
// its dates. Whatever a vault lets the user list of the three, the certificate
// is found once: as itself, or else as its secret, or else as its key.
func TestACertificateIsFoundOnce(t *testing.T) {
	const day = 24 * time.Hour
	for _, tt := range []struct {
		refused []string // the lists that the vault keeps to itself
		want    string
	}{
		{nil, "web-prod certificate www"},
		{[]string{"/secrets"}, "web-prod certificate www"},
		{[]string{"/keys"}, "web-prod certificate www"},
		{[]string{"/certificates"}, "web-prod secret www"},
		{[]string{"/certificates", "/secrets"}, "web-prod key www"},
	} {
		f := signedIn(t)
		web := listed("web-prod")
		web.AddCertificate("www", "www.contoso.example", time.Now().Add(-300*day), time.Now().Add(10*day))
		web.Keys = append(web.Keys, &fakeazure.Object{Name: "signing", Versions: []*fakeazure.Version{{ID: fakeazure.VersionID(), Key: fakeazure.NewKey()}}})
		f.azure.Add(web)
		f.azure.Change(func() {
			f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Hostname() != "web-prod.vault.azure.net" || !slices.Contains(tt.refused, r.URL.Path) {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"code":"Forbidden","message":"Caller is not authorized to perform action on resource.","innererror":{"code":"ForbiddenByRbac"}}}`))
				return true
			}
		})
		if look, err := f.looks(t.Context(), 3); err != nil || len(look.Refused) != len(tt.refused) {
			t.Fatalf("without %v: %+v, %v", tt.refused, look, err)
		}
		for _, expiry := range []Expiry{"", ExpiresSoon} {
			if found, err := f.FindInside("www", search.Options{}, expiry); err != nil || !slices.Equal(names(found), []string{tt.want}) {
				t.Errorf("without %v, %q: got %v, %v; want %s", tt.refused, expiry, names(found), err, tt.want)
			}
		}
		// It is never something without a date, and no key of the user's own goes
		// missing for it.
		if found, err := f.FindInside("www", search.Options{}, NoExpiry); err != nil || found.Total != 0 {
			t.Errorf("without %v: no expiry has %v, %v", tt.refused, names(found), err)
		}
		own := []string{"payments-prod key signing"}
		if !slices.Contains(tt.refused, "/keys") {
			own = append(own, "web-prod key signing")
		}
		if found, err := f.FindInside("signing", search.Options{}, ""); err != nil || !slices.Equal(names(found), own) {
			t.Errorf("without %v: got %v, %v; want %v", tt.refused, names(found), err, own)
		}
	}
}

// Some companies watch how often their vaults are read.
func TestLookInsideAsksFewVaultsAtATime(t *testing.T) {
	f, w := many(t)
	f.azure.Change(func() {
		for i := range 60 { // so that it has four pages of them
			f.vaults[0].Secrets = append(f.vaults[0].Secrets, made(fmt.Sprintf("more-%02d", i), "hunter2"))
		}
	})
	var once sync.Once
	var meanwhile Look
	var so Matches
	w.before = func(vault string, _ *http.Request) {
		if vault == "vault-09" {
			once.Do(func() {
				meanwhile = f.Looked()
				so, _ = f.FindInside("secret", search.Options{}, "")
			})
		}
	}
	look, err := f.looks(t.Context(), 14)
	if err != nil || look.Asked != 14 || look.Vaults != 14 || len(look.Refused) != 0 {
		t.Fatalf("got %+v, %v", look, err)
	}
	if w.vaults != 4 || w.each != 1 {
		t.Errorf("asked %d vaults at the same moment, and one of them %d things; want 4 and 1", w.vaults, w.each)
	}
	// The window can show how far it is, and what there is so far.
	if !meanwhile.Running || meanwhile.Vaults != 14 || meanwhile.Asked < 8 || meanwhile.Asked > 11 || meanwhile.At != nil {
		t.Errorf("on the way it said %+v", meanwhile)
	}
	if so.Total < 6 || so.Total > 9 {
		t.Errorf("on the way it had found %v", names(so))
	}
}

// The window is not trusted with how often Azure is asked.
func TestOneLookAtATime(t *testing.T) {
	f, _ := many(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	done, refused := 0, 0
	for range 100 {
		wg.Go(func() {
			now, err := f.LookInside(t.Context(), 14)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil && now == 14:
				done++
			case reason(err) == azure.Other && strings.Contains(err.Error(), "already"):
				refused++
			default:
				t.Errorf("got %d, %v", now, err)
			}
		})
	}
	wg.Wait()
	sent := strings.Join(f.azure.Requests(), "\n")
	// A vault's first request comes twice, because it has to ask how to sign in.
	if lists, secrets := strings.Count(sent, "ResourceGraph"), strings.Count(sent, "GET vault-00 /secrets"); done != 1 || refused != 99 || lists != 1 || secrets != 2 {
		t.Errorf("%d looks went through and %d were refused. The list of vaults was asked for %d times, and one vault for its secrets %d times", done, refused, lists, secrets)
	}
	if look, err := f.looks(t.Context(), 14); err != nil || look.Asked != 14 {
		t.Errorf("the next one: %+v, %v", look, err)
	}
}

func TestALookCanBeStopped(t *testing.T) {
	f, w := many(t)
	ctx, stop := context.WithCancel(t.Context())
	var once sync.Once
	gaveUp := make(chan bool, 1)
	w.before = func(vault string, r *http.Request) {
		if vault == "vault-05" {
			once.Do(func() {
				stop()
				select {
				case <-r.Context().Done():
					gaveUp <- true
				case <-time.After(3 * time.Second):
					gaveUp <- false
				}
			})
		}
	}
	look, err := f.looks(ctx, 14)
	if err != nil || look.Running || look.Vaults != 14 || look.Asked < 4 || look.Asked > 7 || look.At == nil {
		t.Fatalf("got %+v, %v", look, err)
	}
	if !<-gaveUp {
		t.Error("it waited for the answer that was on its way")
	}
	// Whoever was not asked has not refused.
	if len(look.Refused) != 0 {
		t.Errorf("refused: %+v", look.Refused[0])
	}
	requests := len(f.azure.Requests())
	time.Sleep(100 * time.Millisecond)
	if after := f.azure.Requests()[requests:]; len(after) != 0 {
		t.Errorf("it went on with %v", after)
	}
	if slices.Contains(f.contacted(), "vault-11") {
		t.Error("it got to the last vault")
	}
	// What it has found by then is there.
	if found, err := f.FindInside("secret-0", search.Options{}, ""); err != nil || found.Total < 2 || found.Total > 5 {
		t.Errorf("found %v, %v", names(found), err)
	}
	if look, err := f.looks(t.Context(), 14); err != nil || look.Asked != 14 {
		t.Errorf("once more: %+v, %v", look, err)
	}
	if found, err := f.FindInside("secret", search.Options{}, ""); err != nil || found.Total != 12 {
		t.Errorf("found %v, %v", names(found), err)
	}
}

// Whoever signs out does not want their vaults asked any longer.
func TestSigningOutEndsALook(t *testing.T) {
	f, w := many(t)
	var once sync.Once
	w.before = func(string, *http.Request) { once.Do(func() { f.SignOut(t.Context()) }) }
	look, err := f.looks(t.Context(), 14)
	if err == nil || look.Running || look.Asked != 0 || look.At != nil {
		t.Errorf("got %+v, %v", look, err)
	}
	if asked := f.contacted(); len(asked) > 4 {
		t.Errorf("it went on to ask %v", asked)
	}
	if _, err := f.FindInside("secret", search.Options{}, ""); reason(err) != azure.SignIn {
		t.Errorf("got %v", err)
	}
}

// A look needs the list of the vaults. Without it, what the last one found stays.
func TestALookThatCannotStart(t *testing.T) {
	f := company(t)
	first, err := f.looks(t.Context(), 8)
	if err != nil {
		t.Fatal(err)
	}
	f.login.needs[string(home)] = true
	before := len(f.azure.Requests())
	if now, err := f.LookInside(t.Context(), 8); reason(err) != azure.SignIn || now != 0 {
		t.Errorf("got %d, %v", now, err)
	}
	if after := f.azure.Requests()[before:]; len(after) != 0 {
		t.Errorf("it sent %v", after)
	}
	if now := f.Looked(); now.Running || now.Asked != first.Asked || !now.At.Equal(*first.At) {
		t.Errorf("now it says %+v", now)
	}
	if found, err := f.FindInside("stripe", search.Options{}, ""); err != nil || found.Total != 3 {
		t.Errorf("found %v, %v", names(found), err)
	}
}

// The names of what people keep in their vaults are nobody else's business:
// not the next account's, and not that of whoever gets at the disk.
func TestWhatALookFindsGoesWithTheSession(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*fixture) (State, error)
		want   int
	}{
		{"signed in again", func(f *fixture) (State, error) { return f.SignIn(t.Context(), "") }, 3},
		{"another tenant", func(f *fixture) (State, error) { return f.SwitchTenant(t.Context(), string(other)) }, 0},
		{"another user", func(f *fixture) (State, error) { f.login.user = "grace@contoso.com"; return f.SignIn(t.Context(), "") }, 0},
		{"signed out in between", func(f *fixture) (State, error) { f.SignOut(t.Context()); return f.SignIn(t.Context(), "") }, 0},
	} {
		f := company(t)
		if _, err := f.looks(t.Context(), 8); err != nil {
			t.Fatal(err)
		}
		files, err := os.ReadDir(filepath.Dir(f.settings))
		if err != nil || len(files) != 1 || strings.Contains(f.saved(t), "stripe") || strings.Contains(f.saved(t), "api-key") {
			t.Errorf("%s: there are %d files, %v, and the settings are %s", tt.name, len(files), err, f.saved(t))
		}
		if s, err := tt.change(f); err != nil || !s.SignedIn {
			t.Fatalf("%s: %+v, %v", tt.name, s, err)
		}
		found, err := f.FindInside("stripe", search.Options{}, "")
		if err != nil || found.Total != tt.want {
			t.Errorf("%s: found %v, %v", tt.name, names(found), err)
		}
		if look := f.Looked(); (look.At != nil) != (tt.want > 0) || (look.Asked == 8) != (tt.want > 0) || (len(look.Refused) > 0) != (tt.want > 0) {
			t.Errorf("%s: it says %+v", tt.name, look)
		}
	}

	f := company(t)
	if _, err := f.looks(t.Context(), 8); err != nil {
		t.Fatal(err)
	}
	f.SignOut(t.Context())
	if look := f.Looked(); look.At != nil || look.Asked != 0 || look.Vaults != 0 || look.Refused != nil {
		t.Errorf("signed out: it says %+v", look)
	}
	if _, err := f.LookInside(t.Context(), 8); reason(err) != azure.SignIn {
		t.Errorf("signed out: got %v", err)
	}
}

// A look that is still under way belongs to the session that has started it.
func TestALookDoesNotOutliveItsSession(t *testing.T) {
	f, w := many(t)
	var once sync.Once
	w.before = func(vault string, _ *http.Request) {
		if vault == "vault-05" {
			once.Do(func() {
				if _, err := f.SignIn(t.Context(), ""); err != nil {
					t.Error(err)
				}
			})
		}
	}
	look, err := f.looks(t.Context(), 14)
	if err == nil || look.Running || look.At != nil || look.Asked != 0 {
		t.Errorf("got %+v, %v", look, err)
	}
	if found, err := f.FindInside("secret", search.Options{}, ""); err != nil || found.Total != 0 {
		t.Errorf("found %v, %v", names(found), err)
	}
	if slices.Contains(f.contacted(), "vault-11") {
		t.Error("it got to the last vault")
	}
}

// The window tells the user how many vaults a look will ask. If Azure lists
// another number by then, none is asked before the user has heard of it.
func TestALookAsksAsManyVaultsAsTheUserWasTold(t *testing.T) {
	f := company(t)
	before := len(f.azure.Requests())
	for _, told := range []int{7, 9, 0, -1, 54} {
		if now, err := f.LookInside(t.Context(), told); err != nil || now != 8 {
			t.Errorf("told of %d: got %d, %v", told, now, err)
		}
	}
	for _, r := range f.azure.Requests()[before:] {
		if strings.Fields(r)[1] != "management" {
			t.Errorf("it sent %q", r)
		}
	}
	if look := f.Looked(); look.Running || look.At != nil || look.Vaults != 0 || look.Asked != 0 {
		t.Errorf("it says %+v", look)
	}
	first, err := f.looks(t.Context(), 8)
	if err != nil || first.Asked != 8 {
		t.Fatalf("got %+v, %v", first, err)
	}
	// That goes for every look after the first as well.
	f.azure.Add(listed("web-dev", "stripe-api-key"))
	if now, err := f.LookInside(t.Context(), 8); err != nil || now != 9 {
		t.Errorf("got %d, %v", now, err)
	}
	if now := f.Looked(); now.Running || now.Asked != 8 || now.Vaults != 8 || !now.At.Equal(*first.At) {
		t.Errorf("now it says %+v", now)
	}
	if found, err := f.FindInside("stripe", search.Options{}, ""); err != nil || found.Total != 3 {
		t.Errorf("found %v, %v", names(found), err)
	}
	if slices.Contains(f.contacted(), "web-dev") {
		t.Error("the new vault was asked before the user was told of it")
	}
	if look, err := f.looks(t.Context(), 9); err != nil || look.Asked != 9 {
		t.Errorf("got %+v, %v", look, err)
	}
	if found, err := f.FindInside("stripe", search.Options{}, ""); err != nil || found.Total != 4 {
		t.Errorf("found %v, %v", names(found), err)
	}
}

// A vault that has refused gets a new chance with every look.
func TestTheNextLookForgetsWhoHasRefused(t *testing.T) {
	f := signedIn(t)
	closed := refusing("people-prod", fakeazure.NoRole)
	f.azure.Add(closed)
	if look, err := f.looks(t.Context(), 3); err != nil || len(look.Refused) != 3 {
		t.Fatalf("got %+v, %v", look, err)
	}
	f.azure.Change(func() { closed.Refuse = "" })
	if look, err := f.looks(t.Context(), 3); err != nil || look.Asked != 3 || len(look.Refused) != 0 {
		t.Errorf("got %+v, %v", look, err)
	}
	if found, err := f.FindInside("stripe", search.Options{}, ""); err != nil || !slices.Equal(names(found), []string{"people-prod secret stripe-api-key"}) {
		t.Errorf("found %v, %v", names(found), err)
	}
}

// Whoever signs in again while a look begins has the last look with its own
// time, and is not told that there was another.
func TestALookSaysSoIfItsSessionIsGone(t *testing.T) {
	f, w := many(t)
	first, err := f.looks(t.Context(), 14)
	if err != nil {
		t.Fatal(err)
	}
	asked := len(f.azure.Requests())
	var again atomic.Bool
	w.list = func() {
		if again.Swap(true) {
			return
		}
		if _, err := f.SignIn(t.Context(), ""); err != nil {
			t.Error(err)
		}
	}
	if now, err := f.LookInside(t.Context(), 14); reason(err) != azure.Other || err.Error() != "you have signed in again or signed out since, so this look has ended" {
		t.Errorf("got %d, %v", now, err)
	}
	for _, r := range f.azure.Requests()[asked:] {
		if strings.Fields(r)[1] != "management" {
			t.Errorf("it sent %q", r)
		}
	}
	if now := f.Looked(); now.Running || now.Asked != 14 || !now.At.Equal(*first.At) {
		t.Errorf("now it says %+v, and before %+v", now, first)
	}
	if found, err := f.FindInside("secret", search.Options{}, ""); err != nil || found.Total != 12 {
		t.Errorf("found %v, %v", names(found), err)
	}
}
