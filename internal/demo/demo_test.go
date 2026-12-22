package demo_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/app"
	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/demo"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
	"github.com/IstvanCsVarga/strongroom/internal/search"
	"github.com/IstvanCsVarga/strongroom/internal/store"
)

// Whoever tries the demo should see what a look inside all vaults is good for:
// the same name in several vaults, and vaults that keep it from looking.
func TestALookInsideTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true})
	if state := s.Start(t.Context()); !state.SignedIn {
		t.Fatalf("not signed in: %+v", state)
	}
	listed, err := s.LookInside(t.Context(), 16)
	look := s.Looked()
	if err != nil || listed != 16 || look.Asked != 16 {
		t.Fatalf("got %d and %+v, %v", listed, look, err)
	}
	found, err := s.FindInside("stripe-api-key", search.Options{}, "")
	var vaults []string
	for _, i := range found.Items {
		vaults = append(vaults, i.Vault)
	}
	if want := []string{"payments-dev", "payments-prod", "payments-stg"}; err != nil || !slices.Equal(vaults, want) {
		t.Errorf("stripe-api-key is in %v, %v; want %v", vaults, err, want)
	}
	why := map[string]azure.Reason{}
	for _, r := range look.Refused {
		why[r.Vault] = r.Problem.Reason
	}
	for vault, reason := range map[string]azure.Reason{
		"people-prod": azure.NoRole, "billing-legacy": azure.NoPolicy, "invoices-legacy": azure.NoPolicy, "finance-prod": azure.Firewall, "core-network-prod": azure.PrivateOnly, "reports-2019": azure.Unreachable,
	} {
		if why[vault] != reason {
			t.Errorf("%s refused with %q, want %q", vault, why[vault], reason)
		}
	}
	if len(why) != 6 {
		t.Errorf("refused: %v", why)
	}
}

// "The audit says that some secrets never expire." Whoever tries the demo sees
// the lists that a look has for it: what has expired and what expires soon,
// from all vaults, and what has no expiry date at all, with what is disabled
// among it.
func TestWhatExpiresInTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true})
	if state := s.Start(t.Context()); !state.SignedIn {
		t.Fatalf("not signed in: %+v", state)
	}
	if listed, err := s.LookInside(t.Context(), 16); err != nil || listed != 16 {
		t.Fatalf("got %d, %v", listed, err)
	}
	list := func(pattern string, expiry app.Expiry) []string {
		found, err := s.FindInside(pattern, search.Options{Regex: true}, expiry)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, i := range found.Items {
			line := i.Vault + " " + string(i.Kind) + " " + i.Name
			if !i.Enabled {
				line += ", disabled"
			}
			lines = append(lines, line)
		}
		return lines
	}
	payments, web := []string{"payments-dev", "payments-prod", "payments-stg"}, []string{"identity-prod", "shared-with-partner", "web-dev", "web-prod", "web-stg"}
	in := func(vaults []string, what string) (lines []string) {
		for _, v := range vaults {
			lines = append(lines, v+" "+what)
		}
		return lines
	}

	// Each certificate once, without its key and its secret, and nothing that
	// has months to go. What is nearest to today comes first.
	const some = "^(www-contoso-example|pay-contoso-example|paypal-client-secret|stripe-api-key|bank-sftp-password|bank-mutual-tls|receipt-signing)$"
	got := list(some, app.Expired)
	want := slices.Concat(
		in(payments, "secret paypal-client-secret"), // 12 days ago
		in(web, "certificate www-contoso-example"),  // 35 days ago
	)
	if !slices.Equal(got, want) {
		t.Errorf("expired:\n%v, want\n%v", got, want)
	}
	got = list(some, app.ExpiresSoon)
	want = slices.Concat(
		in([]string{"payments-dev", "payments-prod"}, "secret stripe-api-key"), // in 9 days; staging's has longer
		in(payments, "certificate pay-contoso-example"),
	)
	if !slices.Equal(got, want) {
		t.Errorf("soon:\n%v, want\n%v", got, want)
	}
	// Nine vaults answer and are not empty.
	for expiry, vaults := range map[app.Expiry]int{app.Expired: 9, app.ExpiresSoon: 4} {
		found, err := s.FindInside("", search.Options{}, expiry)
		from := map[string]bool{}
		for _, i := range found.Items {
			from[i.Vault] = true
		}
		if err != nil || len(from) != vaults || found.Total != len(found.Items) {
			t.Errorf("%s: %d of %d from %v, %v", expiry, len(found.Items), found.Total, from, err)
		}
	}

	got = list("^(card-data-encryption|maps-api-key|orders-db-password-old|pay-contoso-example|stripe-api-key)$", app.NoExpiry)
	// Staging has switched its old password on again.
	want = slices.Concat(
		in(payments, "key card-data-encryption"), in(web, "secret maps-api-key, disabled"),
		in([]string{"payments-dev", "payments-prod"}, "secret orders-db-password-old, disabled"), []string{"payments-stg secret orders-db-password-old"},
	)
	if !slices.Equal(got, want) {
		t.Errorf("no expiry:\n%v, want\n%v", got, want)
	}
	// The vault that everybody has somewhere has more of them than anybody reads.
	if never, err := s.FindInside("", search.Options{}, app.NoExpiry); err != nil || len(never.Items) != 200 || never.Total < 1000 {
		t.Errorf("no expiry: %d of %d, %v", len(never.Items), never.Total, err)
	}
}

// "The web shop of development can go." Whoever tries the demo can switch
// several secrets off and delete them, and sees what stays as it is and why.
func TestSeveralChangesInTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	var asked []app.Question
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(q app.Question) bool {
		asked = append(asked, q)
		return true
	}})
	if state := s.Start(t.Context()); !state.SignedIn {
		t.Fatalf("not signed in: %+v", state)
	}
	all := func(vault string) (names []string) {
		t.Helper()
		page, err := s.Items(t.Context(), vault, azure.Secret, "")
		if err != nil || page.Next != "" {
			t.Fatalf("got %+v, %v", page, err)
		}
		for _, i := range page.Items {
			names = append(names, i.Name)
		}
		return names
	}
	names := all("web-dev")
	got, err := s.EnableSecrets(t.Context(), "web-dev", names, false)
	if err != nil || len(got.Done) != 5 || !slices.Equal(got.Already, []string{"maps-api-key"}) || !slices.Equal(got.Managed, []string{"www-contoso-example"}) || got.Failed != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(asked) != 1 || asked[0].Title != "Switch off 5 secrets?" || !strings.Contains(asked[0].Text, "Already switched off, and left as they are: 1 (maps-api-key).") || !strings.Contains(asked[0].Text, "belong to a certificate: 1 (www-contoso-example).") {
		t.Errorf("asked %+v", asked)
	}
	if _, err := s.Reveal(t.Context(), "web-dev", "cdn-purge-token", ""); err == nil {
		t.Error("a secret that is switched off gives out its value")
	}
	got, err = s.EnableSecrets(t.Context(), "web-dev", got.Done, true)
	if err != nil || len(got.Done) != 5 || len(asked) != 2 || asked[1].Title != "Switch on 5 secrets?" {
		t.Fatalf("got %+v, %v after %+v", got, err, asked)
	}

	got, err = s.DeleteSecrets(t.Context(), "web-dev", names)
	if err != nil || len(got.Done) != 6 || !slices.Equal(got.Managed, []string{"www-contoso-example"}) || got.Failed != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(asked) != 3 || asked[2].Title != "Delete 6 secrets?" || !strings.Contains(asked[2].Text, "For 90 days they can be brought back.") || !strings.Contains(asked[2].Text, "belong to a certificate: 1 (www-contoso-example).") {
		t.Errorf("asked %+v", asked)
	}
	if left := all("web-dev"); !slices.Equal(left, []string{"www-contoso-example"}) {
		t.Errorf("the vault has %q", left)
	}
	if gone, err := s.DeletedSecrets(t.Context(), "web-dev"); err != nil || len(gone) != 6 {
		t.Errorf("deleted are %+v, %v", gone, err)
	}

	// The vault for staging can only be read. It says so at the first secret,
	// and no other one is tried.
	names = all("payments-stg")
	got, err = s.DeleteSecrets(t.Context(), "payments-stg", names[:3])
	if err != nil || len(got.Done) != 0 || got.Failed != names[0] || !slices.Equal(got.Rest, names[1:3]) || got.Problem == nil || got.Problem.Reason != azure.NoRole {
		t.Errorf("got %+v, %v", got, err)
	}
}

// "The new region needs the same secrets." Whoever tries the demo can copy what
// one vault shows into the empty one, and sees what stays behind and why.
func TestACopyInTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	var asked []app.Question
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(q app.Question) bool {
		asked = append(asked, q)
		return true
	}})
	if state := s.Start(t.Context()); !state.SignedIn {
		t.Fatalf("not signed in: %+v", state)
	}
	// As the window does it: all secrets in the list that are not a certificate's.
	page, err := s.Items(t.Context(), "payments-prod", azure.Secret, "")
	if err != nil || page.Next != "" {
		t.Fatalf("got %+v, %v", page, err)
	}
	var names []string
	for _, i := range page.Items {
		if !i.Managed {
			names = append(names, i.Name)
		}
	}
	got, err := s.CopySecrets(t.Context(), "payments-prod", names, "sandbox", "")
	if err != nil || len(got.Created) != 15 || !slices.Equal(got.Left, []string{"orders-db-password-old"}) || got.Failed != "" {
		t.Fatalf("got %+v, %v", got, err)
	}
	if len(asked) != 1 || asked[0].Title != "Copy 15 secrets to sandbox?" || !strings.Contains(asked[0].Text, "disabled or belong to a certificate: 1 (orders-db-password-old).") {
		t.Errorf("asked %+v", asked)
	}
	// One of them ends with a line break, and that is a part of it.
	was, err1 := s.Reveal(t.Context(), "payments-prod", "fraud-api-token", "")
	is, err2 := s.Reveal(t.Context(), "sandbox", "fraud-api-token", "")
	if err1 != nil || err2 != nil || is != was || !strings.HasSuffix(is, "\n") {
		t.Errorf("the copy is not the same: %v, %v", err1, err2)
	}

	// The vault for development has all of these names, and keeps what it has.
	got, err = s.CopySecrets(t.Context(), "payments-prod", names, "payments-dev", "")
	if err != nil || len(got.Created) != 0 || len(got.Skipped) != 15 || len(asked) != 1 {
		t.Errorf("got %+v, %v after %+v", got, err, asked)
	}
	// Under another name, a copy can stay where it is.
	got, err = s.CopySecrets(t.Context(), "sandbox", []string{"smtp-password"}, "sandbox", "smtp-password-2")
	if err != nil || !slices.Equal(got.Created, []string{"smtp-password-2"}) || len(asked) != 2 || asked[1].Title != "Copy smtp-password to sandbox as smtp-password-2?" {
		t.Errorf("got %+v, %v after %+v", got, err, asked)
	}
}

// "Staging works and production does not." Whoever tries the demo can put the
// two side by side, and finds every kind of difference that there is.
func TestAComparisonInTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	var asked []app.Question
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(q app.Question) bool {
		asked = append(asked, q)
		return true
	}})
	if state := s.Start(t.Context()); !state.SignedIn {
		t.Fatalf("not signed in: %+v", state)
	}
	type row struct {
		there   string // which of the two has it
		differs app.Differing
		values  app.Verdict
	}
	rows := func(c app.Comparison) map[string]row {
		got := map[string]row{}
		for _, r := range c.Rows {
			there := "both"
			if r.Other == nil {
				there = "payments-stg"
			} else if r.One == nil {
				there = "payments-prod"
			}
			got[r.Name] = row{there, r.Differs, r.Values}
		}
		return got
	}
	lists, err := s.Compare(t.Context(), "payments-stg", "payments-prod")
	if err != nil || lists.Problem != nil || len(lists.Rows) != 19 || len(asked) != 0 {
		t.Fatalf("got %+v, %v after %+v", lists, err, asked)
	}
	want := map[string]row{
		"fraud-api-url":          {there: "payments-stg"},
		"ledger-signing-seed":    {there: "payments-prod"},
		"stripe-api-key":         {there: "both", differs: app.Differing{Expires: true}},
		"orders-db-password-old": {there: "both", differs: app.Differing{Enabled: true}},
		"ledger-service-account": {there: "both", differs: app.Differing{ContentType: true}},
		"stripe-webhook-secret":  {there: "both", differs: app.Differing{Tags: true}},
		"kafka-sasl-username":    {there: "both"},
		"pay-contoso-example":    {there: "both"},
	}
	got := rows(lists)
	for name, row := range want {
		if got[name] != row {
			t.Errorf("%s: got %+v, want %+v", name, got[name], row)
		}
	}

	values, err := s.CompareValues(t.Context(), "payments-stg", "payments-prod")
	if err != nil || values == nil || values.Problem != nil {
		t.Fatalf("got %+v, %v", values, err)
	}
	if len(asked) != 1 || asked[0].Title != "Compare the values of 14 secrets?" || !strings.Contains(asked[0].Text, "disabled or belong to a certificate: 3 (") {
		t.Errorf("asked %+v", asked)
	}
	got = rows(*values)
	for name, verdict := range map[string]app.Verdict{
		"kafka-sasl-username": app.Same, "stripe-api-key": app.Different, "orders-db-password": app.Different,
		"orders-db-password-old": app.Off, "pay-contoso-example": app.Private, "bank-mutual-tls": app.Private,
		"fraud-api-url": "", "ledger-signing-seed": "",
	} {
		if got[name].values != verdict {
			t.Errorf("%s: the values are %q, want %q", name, got[name].values, verdict)
		}
	}
	same := 0
	for _, r := range got {
		if r.values == app.Same {
			same++
		}
	}
	if same != 1 {
		t.Errorf("%d pairs have the same value, want 1", same)
	}

	// What production lacks can come over from staging.
	copied, err := s.CopySecrets(t.Context(), "payments-stg", []string{"fraud-api-url"}, "payments-prod", "")
	if err != nil || !slices.Equal(copied.Created, []string{"fraud-api-url"}) || len(asked) != 2 {
		t.Fatalf("got %+v, %v after %+v", copied, err, asked)
	}
	values, err = s.CompareValues(t.Context(), "payments-stg", "payments-prod")
	if err != nil || values == nil || rows(*values)["fraud-api-url"] != (row{there: "both", values: app.Same}) {
		t.Errorf("after the copy: %+v, %v", values, err)
	}
}

// "My list of vaults is too long." Whoever tries the demo can fold subscriptions
// away: three of them have more than one vault, and Go keeps each one.
func TestFoldingInTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true})
	state := s.Start(t.Context())
	vaults, err := s.Vaults(t.Context())
	if err != nil {
		t.Fatalf("no vaults for %+v: %v", state, err)
	}
	in := map[string]int{}
	for _, v := range vaults {
		in[v.SubscriptionID]++
	}
	several := 0
	for subscription, vaults := range in {
		if vaults < 2 {
			continue
		}
		several++
		if err := s.SetFolded(subscription, true); err != nil {
			t.Errorf("a subscription with %d vaults stays open: %v", vaults, err)
		}
	}
	if folded := s.Settings().Folded[string(state.Tenant)]; several < 3 || len(folded) != several {
		t.Errorf("%d subscriptions have more than one vault, and %d are folded away: %v", several, len(folded), in)
	}
}

// "Which vaults do we have in the north?" Whoever tries the demo can filter the
// list by region and see it change: development is in another one than the rest.
func TestRegionsInTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true})
	state := s.Start(t.Context())
	vaults, err := s.Vaults(t.Context())
	if err != nil {
		t.Fatalf("no vaults for %+v: %v", state, err)
	}
	in := map[string][]string{}
	for _, v := range vaults {
		in[v.Location] = append(in[v.Location], v.Name)
		if north := v.Subscription == "Contoso Development"; north != (v.Location == "northeurope") {
			t.Errorf("%s of %s is in %s", v.Name, v.Subscription, v.Location)
		}
	}
	slices.Sort(in["northeurope"])
	if len(in) != 2 || !slices.Equal(in["northeurope"], []string{"payments-dev", "sandbox", "web-dev"}) || len(in["westeurope"]) != len(vaults)-3 {
		t.Errorf("the vaults are in %v", in)
	}
}

// "A deleted secret has the name that I need." Whoever tries the demo can purge
// one where a vault lets them, and sees why not where it has purge protection,
// as production has, and where they may not change anything.
func TestAPurgeInTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	var asked []app.Question
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(q app.Question) bool {
		asked = append(asked, q)
		return true
	}})
	if state := s.Start(t.Context()); !state.SignedIn {
		t.Fatalf("not signed in: %+v", state)
	}
	const name = "fraud-api-token-test"
	for vault, protected := range map[string]bool{"payments-prod": true, "payments-stg": false, "payments-dev": false} {
		deleted, err := s.DeletedSecrets(t.Context(), vault)
		if err != nil || len(deleted) != 2 || deleted[0].Protected != protected || deleted[1].Protected != protected {
			t.Errorf("%s: got %+v, %v", vault, deleted, err)
		}
	}
	if ok, err := s.PurgeSecret(t.Context(), "payments-prod", name); ok || err == nil || !strings.Contains(err.Error(), "purge protection") || len(asked) != 0 {
		t.Errorf("with purge protection: got %v, %v after %+v", ok, err, asked)
	}
	if ok, err := s.PurgeSecret(t.Context(), "payments-stg", name); ok || err == nil || !strings.Contains(err.Error(), "not authorized") || len(asked) != 1 {
		t.Errorf("without the right: got %v, %v after %+v", ok, err, asked)
	}
	if ok, err := s.PurgeSecret(t.Context(), "payments-dev", name); !ok || err != nil || len(asked) != 2 || asked[1].Title != "Purge "+name+"?" {
		t.Errorf("got %v, %v after %+v", ok, err, asked)
	}
	if deleted, err := s.DeletedSecrets(t.Context(), "payments-dev"); err != nil || len(deleted) != 1 || deleted[0].Name == name {
		t.Errorf("got %+v, %v", deleted, err)
	}
	// Its name is free at once.
	if _, err := s.SaveSecret(t.Context(), "payments-dev", name, "x", nil, azure.Properties{Enabled: true}); err != nil {
		t.Errorf("its name is not free: %v", err)
	}
}

// "What have we deleted there?" Whoever tries the demo finds a deleted secret,
// a deleted key and a deleted certificate in one vault, can bring each back and
// purge it, and sees that production keeps all three until their day.
func TestWhatIsDeletedInTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(app.Question) bool { return true }})
	if state := s.Start(t.Context()); !state.SignedIn {
		t.Fatalf("not signed in: %+v", state)
	}
	const key, certificate = "receipt-signing-2022", "pay-contoso-example-2024"
	for vault, protected := range map[string]bool{"payments-prod": true, "payments-dev": false} {
		secrets, err1 := s.DeletedSecrets(t.Context(), vault)
		keys, err2 := s.DeletedKeys(t.Context(), vault)
		certificates, err3 := s.DeletedCertificates(t.Context(), vault)
		if err1 != nil || err2 != nil || err3 != nil || len(secrets) != 2 || len(keys) != 1 || len(certificates) != 1 {
			t.Fatalf("%s: got %+v, %+v and %+v; %v, %v, %v", vault, secrets, keys, certificates, err1, err2, err3)
		}
		if keys[0].Name != key || certificates[0].Name != certificate || keys[0].Protected != protected || certificates[0].Protected != protected {
			t.Errorf("%s: got %+v and %+v", vault, keys, certificates)
		}
	}
	if ok, err := s.PurgeKey(t.Context(), "payments-prod", key); ok || err == nil || !strings.Contains(err.Error(), "purge protection") {
		t.Errorf("with purge protection: got %v, %v", ok, err)
	}
	// The certificate brings its key and its secret back with it.
	if ok, err := s.RecoverCertificate(t.Context(), "payments-dev", certificate); !ok || err != nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	for _, kind := range []azure.Kind{azure.Certificate, azure.Key, azure.Secret} {
		page, err := s.Items(t.Context(), "payments-dev", kind, "")
		if err != nil || !slices.ContainsFunc(page.Items, func(i azure.Item) bool { return i.Name == certificate }) {
			t.Errorf("its %s is not back: %v", kind, err)
		}
	}
	if ok, err := s.PurgeKey(t.Context(), "payments-dev", key); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	keys, err1 := s.DeletedKeys(t.Context(), "payments-dev")
	certificates, err2 := s.DeletedCertificates(t.Context(), "payments-dev")
	if err1 != nil || err2 != nil || len(keys) != 0 || len(certificates) != 0 {
		t.Errorf("got %+v and %+v; %v, %v", keys, certificates, err1, err2)
	}
}

// "The signing key is two years old, and nothing uses that certificate any
// more." Whoever tries the demo can make a key, give one a new version and
// delete a key and a certificate where they may change things, and sees why
// not where they may not, and for the key of a certificate.
func TestKeysAndCertificatesInTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	var asked []string
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(q app.Question) bool {
		asked = append(asked, q.Title)
		return true
	}})
	if state := s.Start(t.Context()); !state.SignedIn {
		t.Fatalf("not signed in: %+v", state)
	}
	ctx := t.Context()
	const vault, key, old, certificate = "payments-dev", "receipt-signing", "card-data-encryption", "bank-mutual-tls"
	kind := func(name string) string {
		info, err := s.KeyDetails(ctx, vault, name, "")
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		return info.Type
	}

	for spec, want := range map[azure.KeySpec]string{
		{Name: "invoice-signing", Kind: "RSA", Size: 3072}:   "RSA 3072",
		{Name: "ledger-signing", Kind: "EC", Curve: "P-384"}: "EC P-384",
	} {
		if i, err := s.CreateKey(ctx, vault, spec); err != nil || i == nil || i.Name != spec.Name || kind(spec.Name) != want {
			t.Errorf("%s: got %+v, %v, a key of the kind %q", spec.Name, i, err, kind(spec.Name))
		}
	}
	// A key that is there only gets a version if that is what somebody asks for.
	if _, err := s.CreateKey(ctx, vault, azure.KeySpec{Name: key, Kind: "RSA", Size: 2048}); err == nil || !strings.Contains(err.Error(), "new version") {
		t.Errorf("got %v", err)
	}
	before, err := s.Versions(ctx, vault, azure.Key, key)
	if err != nil || len(before) != 1 {
		t.Fatalf("got %+v, %v", before, err)
	}
	was := kind(key)
	added, err := s.NewKeyVersion(ctx, vault, key)
	after, err2 := s.Versions(ctx, vault, azure.Key, key)
	if err != nil || err2 != nil || len(after) != 2 || after[0].Version != added.Version || after[1].Version != before[0].Version || kind(key) != was || was != "EC P-256" {
		t.Errorf("got %+v, %v and then %+v, %v, a key of the kind %q", added, err, after, err2, kind(key))
	}

	if ok, err := s.DeleteKey(ctx, vault, old); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	if ok, err := s.DeleteCertificate(ctx, vault, certificate); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	keys, err := s.DeletedKeys(ctx, vault)
	certificates, err2 := s.DeletedCertificates(ctx, vault)
	named := func(name string) func(azure.DeletedItem) bool {
		return func(d azure.DeletedItem) bool { return d.Name == name }
	}
	if err != nil || err2 != nil || !slices.ContainsFunc(keys, named(old)) || !slices.ContainsFunc(certificates, named(certificate)) {
		t.Errorf("deleted are %+v, %v and %+v, %v", keys, err, certificates, err2)
	}
	// The certificate has taken its key and its secret along.
	for _, kind := range []azure.Kind{azure.Certificate, azure.Key, azure.Secret} {
		page, err := s.Items(ctx, vault, kind, "")
		if err != nil || slices.ContainsFunc(page.Items, func(i azure.Item) bool { return i.Name == certificate || i.Name == old }) {
			t.Errorf("the vault still has it among its %ss: %v", kind, err)
		}
	}
	if want := []string{
		"Create the key invoice-signing?", "Create the key ledger-signing?", "Create the key " + key + "?", "Create a new version of the key " + key + "?",
		"Delete the key " + old + "?", "Delete the certificate " + certificate + "?",
	}; !slices.Equal(slices.Sorted(slices.Values(asked)), slices.Sorted(slices.Values(want))) {
		t.Errorf("asked %q", asked)
	}

	// The key of a certificate is Azure's to renew, and goes with the certificate.
	asked = nil
	_, err = s.NewKeyVersion(ctx, vault, "pay-contoso-example")
	_, err2 = s.DeleteKey(ctx, vault, "pay-contoso-example")
	if err == nil || err2 == nil || !strings.Contains(err.Error(), "belongs to a certificate") || !strings.Contains(err2.Error(), "belongs to a certificate") || len(asked) != 0 {
		t.Errorf("got %v and %v after %q", err, err2, asked)
	}
	// Staging is for looking.
	_, err1 := s.CreateKey(ctx, "payments-stg", azure.KeySpec{Name: "invoice-signing", Kind: "RSA", Size: 3072})
	_, err2 = s.NewKeyVersion(ctx, "payments-stg", key)
	_, err3 := s.DeleteKey(ctx, "payments-stg", old)
	_, err4 := s.DeleteCertificate(ctx, "payments-stg", certificate)
	for i, err := range []error{err1, err2, err3, err4} {
		if err == nil || !strings.Contains(err.Error(), "not authorized") {
			t.Errorf("%d, without the right: got %v", i+1, err)
		}
	}
	if len(asked) != 4 {
		t.Errorf("asked %q", asked)
	}
}

// "We need a certificate for the new shop, and the one from the old host has
// to move over." Whoever tries the demo can have Azure make a certificate that
// signs itself and import one from a file, where they may change things, and
// finds both among the certificates of the vault afterwards.
func TestNewCertificatesInTheDemo(t *testing.T) {
	settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	made := demo.Azure()
	made.Delay = 0
	var asked []string
	// The demo in a browser chooses a file like this one by itself.
	file := filepath.Join(t.TempDir(), "shop.pfx")
	if err := os.WriteFile(file, fakeazure.NewCertificateFile("shop.contoso.example", time.Now().Add(-time.Hour), time.Now().AddDate(1, 0, 0), "demo"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(q app.Question) bool {
		asked = append(asked, q.Title)
		return true
	}, OpenPath: func(string, ...string) (string, error) { return file, nil }})
	if state := s.Start(t.Context()); !state.SignedIn {
		t.Fatalf("not signed in: %+v", state)
	}
	ctx := t.Context()
	const vault = "payments-dev"

	got, err := s.CreateCertificate(ctx, vault, azure.CertificateSpec{Name: "shop-contoso-example", CommonName: "shop.contoso.example", Names: []string{"shop.contoso.example"}, Months: 12, Kind: "RSA", Size: 2048})
	if err != nil || got == nil || got.Outcome != azure.Made || got.Item == nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	about, err := s.ChooseCertificateFile(ctx, vault)
	if err != nil || about == nil || about.File != "shop.pfx" || about.Kind != "pfx" || !about.NeedsPassword {
		t.Fatalf("got %+v, %v", about, err)
	}
	if _, err := s.ImportCertificate(ctx, vault, "old-shop", "wrong"); err == nil || !strings.Contains(err.Error(), "password") {
		t.Errorf("got %v", err)
	}
	if i, err := s.ImportCertificate(ctx, vault, "old-shop", "demo"); err != nil || i == nil || i.Name != "old-shop" {
		t.Fatalf("got %+v, %v", i, err)
	}
	page, err := s.Items(ctx, vault, azure.Certificate, "")
	for _, name := range []string{"shop-contoso-example", "old-shop"} {
		if err != nil || !slices.ContainsFunc(page.Items, func(i azure.Item) bool { return i.Name == name }) {
			t.Errorf("%s is not among the certificates of the vault: %v", name, err)
		}
		if info, err := s.CertificateDetails(ctx, vault, name, ""); err != nil || info.Subject != "CN=shop.contoso.example" || !info.Exportable {
			t.Errorf("%s: got %+v, %v", name, info, err)
		}
	}
	// A name that is taken stays as it is.
	if _, err := s.CreateCertificate(ctx, vault, azure.CertificateSpec{Name: "bank-mutual-tls", CommonName: "bank", Months: 12, Kind: "EC", Curve: "P-256"}); err == nil || !strings.Contains(err.Error(), "no new version") {
		t.Errorf("got %v", err)
	}
	// Staging is for looking.
	if _, err := s.CreateCertificate(ctx, "payments-stg", azure.CertificateSpec{Name: "shop-contoso-example", CommonName: "shop.contoso.example", Months: 12, Kind: "RSA", Size: 2048}); err == nil || !strings.Contains(err.Error(), "not authorized") {
		t.Errorf("without the right: got %v", err)
	}
	if want := []string{"Create the certificate shop-contoso-example?", "Import the certificate old-shop?", "Create the certificate bank-mutual-tls?", "Create the certificate shop-contoso-example?"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q", asked)
	}
}

// "The vault refuses me until I have activated my role." Whoever tries the demo
// finds a vault like that, with a role for its resource group that wants a
// reason and is not given for a whole day's work, and a wider one that somebody
// has to approve. Once the first is active, the vault opens its secrets after a
// while, as in Azure. Its keys and certificates take the wider role.
func TestARoleForATimeInTheDemo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		made := demo.Azure()
		made.Delay = 0
		var asked []app.Question
		s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(q app.Question) bool {
			asked = append(asked, q)
			return true
		}})
		if state := s.Start(t.Context()); !state.SignedIn {
			t.Fatalf("not signed in: %+v", state)
		}
		shut := func() bool {
			_, err := s.Items(t.Context(), "people-prod", azure.Secret, "")
			return err != nil
		}
		found, err := s.EligibleRoles(t.Context(), "people-prod")
		if err != nil || found.Problem != nil || len(found.Roles) != 3 || !shut() {
			t.Fatalf("got %+v, %v", found, err)
		}
		names, narrow, wide := found.Roles[0], found.Roles[1], found.Roles[2]
		if names.Name != "Key Vault Reader" || names.Where != "this vault" || narrow.Name != "Key Vault Secrets User" || narrow.Where != "the whole resource group rg-people" || wide.Name != "Key Vault Administrator" || wide.Where != "the whole subscription Contoso Production" || wide.Until == nil {
			t.Errorf("got %+v", found.Roles)
		}
		// The narrow one opens a part of the vault only, and says so. The one for the vault alone lists all and reads no value.
		all := []azure.Kind{azure.Secret, azure.Key, azure.Certificate}
		if !slices.Equal(narrow.Reads, []azure.Kind{azure.Secret}) || !slices.Equal(wide.Reads, all) || !slices.Equal(names.Reads, all) {
			t.Errorf("they read %q, %q and %q", narrow.Reads, wide.Reads, names.Reads)
		}
		if names.Values || !narrow.Values || !wide.Values {
			t.Errorf("values: %v, %v and %v", names.Values, narrow.Values, wide.Values)
		}
		for _, tt := range []struct {
			handle  string
			minutes int
			why     string
			outcome azure.Outcome
			refusal azure.Refusal
		}{
			{narrow.Handle, 60, "", azure.Refused, azure.NeedsReason},
			{narrow.Handle, 480, "on call", azure.Refused, azure.TooLong},
			{wide.Handle, 60, "on call", azure.Waiting, ""},
			{narrow.Handle, 60, "on call", azure.Active, ""},
		} {
			got, err := s.ActivateRole(t.Context(), "people-prod", tt.handle, tt.minutes, tt.why)
			if err != nil || got == nil || got.Outcome != tt.outcome || got.Refusal != tt.refusal {
				t.Errorf("%d minutes, %q: got %+v, %v", tt.minutes, tt.why, got, err)
			}
		}
		if len(asked) != 4 || !strings.Contains(asked[3].Text, `on the resource group "rg-people"`) || !strings.Contains(asked[2].Text, `on all of that subscription`) {
			t.Errorf("asked %+v", asked)
		}
		if !shut() {
			t.Error("the vault has opened at once, which Azure never does")
		}
		time.Sleep(time.Minute)
		if page, err := s.Items(t.Context(), "people-prod", azure.Secret, ""); err != nil || len(page.Items) == 0 {
			t.Errorf("the vault has stayed shut: %+v, %v", page, err)
		}
		// The role reads secrets and nothing else, so the rest stays shut.
		for _, kind := range []azure.Kind{azure.Key, azure.Certificate} {
			if page, err := s.Items(t.Context(), "people-prod", kind, ""); err == nil || !strings.Contains(err.Error(), "not authorized") {
				t.Errorf("%s: got %+v, %v", kind, page, err)
			}
		}
		// The two that are left would open them.
		if found, err := s.EligibleRoles(t.Context(), "people-prod"); err != nil || len(found.Roles) != 2 || found.Roles[0].Name != names.Name || found.Roles[1].Name != wide.Name || len(found.Roles[1].Reads) != 3 {
			t.Errorf("got %+v, %v", found, err)
		}
	})
}

// "I have given myself access, and the vault is still shut." Azure takes a
// while to act on roles that somebody was given, and on a new rule of a vault's
// firewall. The demo takes a while too, so whoever tries it sees the vault wait
// and then open by itself.
func TestAccessTakesAWhileInTheDemo(t *testing.T) {
	for vault, change := range map[string]func(*app.Service, context.Context, string) (bool, error){
		"people-prod":  (*app.Service).GrantAccess,
		"finance-prod": (*app.Service).AllowAddress,
	} {
		t.Run(vault, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
				if err != nil {
					t.Fatal(err)
				}
				made := demo.Azure()
				made.Delay = 0
				s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(app.Question) bool { return true }})
				if state := s.Start(t.Context()); !state.SignedIn {
					t.Fatalf("not signed in: %+v", state)
				}
				shut := func() bool {
					_, err := s.Items(t.Context(), vault, azure.Secret, "")
					return err != nil
				}
				if !shut() {
					t.Fatal("the vault is open before anything was done about it")
				}
				if ok, err := change(s, t.Context(), vault); !ok || err != nil {
					t.Fatalf("got %v, %v", ok, err)
				}
				if !shut() {
					t.Error("the vault has opened at once, which Azure never does")
				}
				time.Sleep(time.Minute)
				if shut() {
					t.Error("the vault has stayed shut")
				}
			})
		})
	}
}

// "The old vault refuses me, and roles do nothing there." Whoever tries the
// demo finds a vault that still uses access policies and has none for them.
// They may change the vault, so they can give themselves a policy for what
// they tick. The vault opens after a moment, for that and for nothing else,
// and what it tells about the others' access is as it was.
func TestAnAccessPolicyInTheDemo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		made := demo.Azure()
		made.Delay = 0
		var asked []app.Question
		s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(q app.Question) bool {
			asked = append(asked, q)
			return true
		}})
		if state := s.Start(t.Context()); !state.SignedIn {
			t.Fatalf("not signed in: %+v", state)
		}
		const vault = "invoices-legacy"
		shut := func(kind azure.Kind) bool {
			_, err := s.Items(t.Context(), vault, kind, "")
			return err != nil
		}
		if !shut(azure.Secret) {
			t.Fatal("the vault is open before anybody has a policy")
		}
		got, err := s.AllowMe(t.Context(), vault, []azure.Want{{Kind: azure.Secret, Level: azure.Read}, {Kind: azure.Certificate, Level: azure.Read}})
		if err != nil || got == nil || !got.Changed {
			t.Fatalf("got %+v, %v", got, err)
		}
		want := "ada@contoso.com gets an access policy on this vault. It allows:\nSecrets: read (get, list).\nCertificates: read (get, list).\n" +
			"Reading secrets also opens the private key of each certificate that can be exported, because Key Vault keeps it as a secret.\n" +
			"Whoever manages the vault can see the policy, and can change or remove it."
		if len(asked) != 1 || asked[0].Title != "Give yourself an access policy on invoices-legacy?" || asked[0].Text != want {
			t.Errorf("asked %+v", asked)
		}
		if !shut(azure.Secret) {
			t.Error("the vault has opened at once")
		}
		time.Sleep(time.Minute)
		if page, err := s.Items(t.Context(), vault, azure.Secret, ""); err != nil || len(page.Items) == 0 {
			t.Errorf("the vault has stayed shut: %+v, %v", page, err)
		}
		if shut(azure.Certificate) || !shut(azure.Key) {
			t.Error("the vault lets the user see something else than what they ticked")
		}
		// Asking for the same once more changes nothing, and asks nothing.
		if got, err := s.AllowMe(t.Context(), vault, []azure.Want{{Kind: azure.Secret, Level: azure.Read}}); err != nil || got == nil || got.Changed || len(asked) != 1 {
			t.Errorf("got %+v, %v after asking %+v", got, err, asked[1:])
		}
		// A policy that gets more goes on allowing what it allowed, also while
		// the vault does not go by the new one yet. What is new comes later.
		if got, err := s.AllowMe(t.Context(), vault, []azure.Want{{Kind: azure.Key, Level: azure.Read}}); err != nil || got == nil || !got.Changed {
			t.Fatalf("got %+v, %v", got, err)
		}
		if shut(azure.Secret) || shut(azure.Certificate) {
			t.Error("the vault has shut what the policy allowed before it got more")
		}
		if !shut(azure.Key) {
			t.Error("the vault goes by the new policy at once")
		}
		time.Sleep(time.Minute)
		if shut(azure.Secret) || shut(azure.Certificate) || shut(azure.Key) {
			t.Error("the vault does not go by the new policy after a while")
		}
	})
}

// One of the roles in the demo shows what is in the vault and reads no
// secret's value, as Key Vault Reader does in Azure.
func TestARoleThatShowsNamesInTheDemo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		made := demo.Azure()
		made.Delay = 0
		s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(app.Question) bool { return true }})
		if state := s.Start(t.Context()); !state.SignedIn {
			t.Fatalf("not signed in: %+v", state)
		}
		found, err := s.EligibleRoles(t.Context(), "people-prod")
		if err != nil || len(found.Roles) == 0 || found.Roles[0].Name != "Key Vault Reader" || found.Roles[0].Values {
			t.Fatalf("got %+v, %v", found, err)
		}
		if got, err := s.ActivateRole(t.Context(), "people-prod", found.Roles[0].Handle, 60, ""); err != nil || got == nil || got.Outcome != azure.Active {
			t.Fatalf("got %+v, %v", got, err)
		}
		time.Sleep(time.Minute)
		for _, kind := range []azure.Kind{azure.Secret, azure.Key, azure.Certificate} {
			if page, err := s.Items(t.Context(), "people-prod", kind, ""); err != nil {
				t.Errorf("%s: got %+v, %v", kind, page, err)
			}
		}
		page, err := s.Items(t.Context(), "people-prod", azure.Secret, "")
		if err != nil || len(page.Items) == 0 {
			t.Fatalf("got %+v, %v", page, err)
		}
		if value, err := s.Reveal(t.Context(), "people-prod", page.Items[0].Name, ""); err == nil || value != "" || !strings.Contains(err.Error(), "not authorized") {
			t.Errorf("the value: got %v", err)
		}
	})
}

// "I see the secrets, and not what is in them." Whoever has activated the role
// that shows names finds the two that read values, although the vault does not
// refuse any more. The narrow one gives a value out after a while, when
// somebody asks for it again. What the first role has opened stays open
// meanwhile: a role that is on its way takes nothing away.
func TestARoleThatReadsValuesInTheDemo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings, err := store.Open(filepath.Join(t.TempDir(), "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		made := demo.Azure()
		made.Delay = 0
		s := app.New(app.Options{Auth: &demo.Auth{}, HTTP: egress.New(made), Store: settings, Demo: true, Confirm: func(app.Question) bool { return true }})
		if state := s.Start(t.Context()); !state.SignedIn {
			t.Fatalf("not signed in: %+v", state)
		}
		found, err := s.EligibleRoles(t.Context(), "people-prod")
		if err != nil || len(found.Roles) == 0 || found.Roles[0].Name != "Key Vault Reader" {
			t.Fatalf("got %+v, %v", found, err)
		}
		if got, err := s.ActivateRole(t.Context(), "people-prod", found.Roles[0].Handle, 60, ""); err != nil || got == nil || got.Outcome != azure.Active {
			t.Fatalf("got %+v, %v", got, err)
		}
		time.Sleep(time.Minute)
		page, err := s.Items(t.Context(), "people-prod", azure.Secret, "")
		if err != nil || len(page.Items) == 0 {
			t.Fatalf("got %+v, %v", page, err)
		}
		// What the window gets of a refusal is its JSON, and it offers a role for this reason only.
		refused := func() bool {
			value, err := s.Reveal(t.Context(), "people-prod", page.Items[0].Name, "")
			text, _ := json.Marshal(err)
			if err != nil && (value != "" || !strings.Contains(string(text), `"reason":"no-role"`)) {
				t.Errorf("the value: got %s", text)
			}
			return err != nil
		}
		if !refused() {
			t.Fatal("the role that shows names has read a value")
		}
		// The vault is open, and Go finds the roles for it all the same: those that are not active yet.
		found, err = s.EligibleRoles(t.Context(), "people-prod")
		if err != nil || found.Problem != nil || len(found.Roles) != 2 {
			t.Fatalf("got %+v, %v", found, err)
		}
		narrow, wide := found.Roles[0], found.Roles[1]
		if narrow.Name != "Key Vault Secrets User" || !slices.Equal(narrow.Reads, []azure.Kind{azure.Secret}) || !narrow.Values || wide.Name != "Key Vault Administrator" || !wide.Values {
			t.Errorf("got %+v", found.Roles)
		}
		if got, err := s.ActivateRole(t.Context(), "people-prod", narrow.Handle, 60, "on call"); err != nil || got == nil || got.Outcome != azure.Active {
			t.Fatalf("got %+v, %v", got, err)
		}
		for _, kind := range []azure.Kind{azure.Secret, azure.Key, azure.Certificate} {
			if _, err := s.Items(t.Context(), "people-prod", kind, ""); err != nil {
				t.Errorf("%s have closed while the second role is on its way: %v", kind, err)
			}
		}
		if !refused() {
			t.Error("the value has come at once, which Azure never does")
		}
		time.Sleep(time.Minute)
		if refused() {
			t.Error("the value has stayed closed")
		}
	})
}
