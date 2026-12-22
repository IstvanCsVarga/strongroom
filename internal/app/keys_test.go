package app

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
	"github.com/IstvanCsVarga/strongroom/internal/search"
)

// "That key is from the old pipeline, and so is its certificate." A key and a
// certificate are deleted as a secret is: after a look at what would go, after
// a yes, and only where they can be brought back. Each question says what
// stops, and a certificate takes its key and its secret along. The one for a
// key also says what its end means: what uses the key may not start again by
// itself, what was encrypted with it is lost after the days, and those days
// can be cut short where the vault has no purge protection.
func TestDeleteKeyAndCertificate(t *testing.T) {
	const vault = "payments-prod"
	f := certified(t)
	ctx := t.Context()
	f.azure.Change(func() {
		o := f.vaults[0].Keys[0]
		o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Key: fakeazure.NewKey()})
	})
	if ok, err := f.DeleteKey(ctx, vault, "signing"); !ok || err != nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	if ok, err := f.DeleteCertificate(ctx, vault, "web"); !ok || err != nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	if want := []Question{
		{"Delete the key signing?", "In payments-prod, with all 2 versions. While it is deleted, whatever was encrypted with this key cannot be read, and nothing can be signed with it. Everything that uses this key stops working, such as storage, disks and databases that are encrypted with it, and may not start again by itself when the key is back.\nFor 90 days it can be brought back. After that it is gone for good, with whatever was encrypted with it. The vault has no purge protection, so somebody who may purge can end that time sooner.", "Delete"},
		{"Delete the certificate web?", "In payments-prod, with its only version, and with its key and its secret. Everything that uses this certificate stops working.\nFor 90 days it can be brought back.", "Delete"},
	}; !reflect.DeepEqual(f.questions, want) {
		t.Errorf("asked %+v", f.questions)
	}
	for _, kind := range []azure.Kind{azure.Key, azure.Certificate, azure.Secret} {
		page, err := f.Items(ctx, vault, kind, "")
		for _, i := range page.Items {
			if i.Name == "signing" || i.Name == "web" {
				t.Errorf("the vault still has the %s %s", kind, i.Name)
			}
		}
		if err != nil {
			t.Error(err)
		}
	}
	keys, err := f.DeletedKeys(ctx, vault)
	certificates, err2 := f.DeletedCertificates(ctx, vault)
	if err != nil || err2 != nil || !reflect.DeepEqual(deletedNames(keys), []string{"signing"}) || !reflect.DeepEqual(deletedNames(certificates), []string{"web"}) {
		t.Errorf("deleted are %+v, %v and %+v, %v", keys, err, certificates, err2)
	}
	if _, err := f.CreateKey(ctx, vault, azure.KeySpec{Name: "signing", Kind: "EC", Curve: "P-256"}); reason(err) != azure.Deleted {
		t.Errorf("got %v", err)
	}
	if ok, err := f.RecoverKey(ctx, vault, "signing"); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	if ok, err := f.RecoverCertificate(ctx, vault, "web"); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	if v, err := f.Versions(ctx, vault, azure.Key, "signing"); err != nil || len(v) != 2 {
		t.Errorf("got %+v, %v", v, err)
	}
	for _, kind := range []azure.Kind{azure.Key, azure.Certificate, azure.Secret} {
		if v, err := f.Versions(ctx, vault, kind, "web"); err != nil || len(v) != 1 {
			t.Errorf("the %s web: got %+v, %v", kind, v, err)
		}
	}

	// Nobody is asked about something that does not happen then.
	f.questions = nil
	sent := len(f.changes())
	both := func(key, certificate string) []error {
		_, err := f.DeleteKey(ctx, vault, key)
		_, err2 := f.DeleteCertificate(ctx, vault, certificate)
		return []error{err, err2}
	}
	// The key of a certificate goes with it, and not alone.
	if _, err := f.DeleteKey(ctx, vault, "web"); reason(err) != azure.Other || !strings.Contains(err.Error(), "web belongs to a certificate, and goes when that is deleted") {
		t.Errorf("got %v", err)
	}
	for _, err := range both("nothing", "nothing") {
		if reason(err) != azure.NotFound {
			t.Errorf("got %v", err)
		}
	}
	f.azure.Change(func() { f.vaults[0].Forgets = true })
	for _, err := range both("signing", "web") {
		if err == nil || !strings.Contains(err.Error(), "for good") {
			t.Errorf("got %v", err)
		}
	}
	f.azure.Change(func() { f.vaults[0].Forgets = false })
	// A list without a version is not about something that is there: nobody is
	// asked about its only version.
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || !strings.HasSuffix(r.URL.Path, "/versions") {
			return false
		}
		_, _ = w.Write([]byte(`{"value":[],"nextLink":null}`))
		return true
	}
	for _, err := range both("signing", "web") {
		if reason(err) != azure.NotFound {
			t.Errorf("got %v", err)
		}
	}
	f.azure.Intercept = nil
	if len(f.questions) != 0 || len(f.changes()) != sent {
		t.Errorf("asked %+v and sent %v", f.questions, f.changes()[sent:])
	}

	// Meanwhile, somebody makes a new version.
	f.answer = func(Question) bool {
		f.azure.Change(func() {
			for _, o := range f.vaults[0].Keys {
				if o.Name == "signing" {
					o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Key: fakeazure.NewKey()})
				}
			}
			o := f.vaults[0].Certificates[0]
			o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), CER: o.Versions[0].CER})
		})
		return true
	}
	for _, err := range both("signing", "web") {
		if err == nil || !strings.Contains(err.Error(), "changed") {
			t.Errorf("got %v", err)
		}
	}
	if len(f.questions) != 2 || len(f.changes()) != sent {
		t.Errorf("asked %+v and sent %v", f.questions, f.changes()[sent:])
	}

	// Azure does not always say for how long.
	f.questions, f.answer = nil, func(Question) bool { return false }
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" {
			return false
		}
		const attributes = `"attributes":{"enabled":true,"recoveryLevel":"Recoverable"}`
		switch r.URL.Path {
		case "/keys/signing/versions":
			_, _ = w.Write([]byte(`{"value":[{"kid":"https://payments-prod.vault.azure.net/keys/signing/` + versionA + `",` + attributes + `}]}`))
		case "/certificates/web/":
			_, _ = w.Write([]byte(`{"id":"https://payments-prod.vault.azure.net/certificates/web/` + versionA + `",` + attributes + `}`))
		default:
			return false
		}
		return true
	}
	for _, err := range both("signing", "web") {
		if err != nil {
			t.Error(err)
		}
	}
	// This vault has purge protection, so nobody can cut that time short.
	if len(f.questions) != 2 || !strings.HasSuffix(f.questions[0].Text, "when the key is back.\nFor some time it can be brought back. After that it is gone for good, with whatever was encrypted with it.") ||
		!strings.HasSuffix(f.questions[1].Text, "stops working.\nFor some time it can be brought back.") {
		t.Errorf("asked %+v", f.questions)
	}
	f.azure.Intercept, f.answer = nil, nil
	f.azure.Change(func() { f.vaults[0].ReadOnly = true })
	for _, err := range both("signing", "web") {
		if reason(err) != azure.NoRole {
			t.Errorf("got %v", err)
		}
	}
}

// An EC key in a vault signs, and encrypts nothing. What an RSA key has
// encrypted is only read by what names the version that did it: whatever names
// none takes the new one. The question says what holds for the key.
func TestNewKeyVersionOfAnRSAKey(t *testing.T) {
	const vault = "payments-prod"
	f := signedIn(t)
	if _, err := f.CreateKey(t.Context(), vault, azure.KeySpec{Name: "wrapping", Kind: "RSA", Size: 2048}); err != nil {
		t.Fatal(err)
	}
	f.questions = nil
	if _, err := f.NewKeyVersion(t.Context(), vault, "wrapping"); err != nil {
		t.Fatal(err)
	}
	if want := []Question{{
		"Create a new version of the key wrapping?",
		"In payments-prod, as an RSA key of 2048 bits, like the current version. Whatever uses this key without naming a version takes the new one. " +
			"The versions that are there stay, so what was encrypted with them can still be read by whatever names their version.\nIt gets the tags of the current version, and it does not expire.",
		"Create",
	}}; !reflect.DeepEqual(f.questions, want) {
		t.Errorf("asked %+v", f.questions)
	}
}

// A date belongs to a version, and the new one gets none. Somebody may count
// on the date of the current version, such as a rule that makes a new version
// some days before it. The question says so, with the date.
func TestNewKeyVersionOfAKeyWithADate(t *testing.T) {
	const vault = "payments-prod"
	f := signedIn(t)
	f.answer = func(Question) bool { return false }
	for _, tt := range []struct {
		expires time.Time
		says    string
	}{
		{time.Now().AddDate(0, 1, 0), "\nIt gets the tags of the current version, and it does not expire.\nThe current version expires on %s, the new one gets no date, so a rule that renews the key before that date no longer does."},
		{time.Now().AddDate(0, -1, 0), "\nIt gets the tags of the current version, and it does not expire.\nThe current version expired on %s, and the new one gets no date."},
	} {
		f.questions = nil
		f.azure.Change(func() { f.vaults[0].Keys[0].Versions[0].Expires = tt.expires })
		if i, err := f.NewKeyVersion(t.Context(), vault, "signing"); i != nil || err != nil {
			t.Fatalf("got %+v, %v", i, err)
		}
		if want := fmt.Sprintf(tt.says, tt.expires.Local().Format(moment)); len(f.questions) != 1 || !strings.HasSuffix(f.questions[0].Text, want) {
			t.Errorf("asked %+v, want %q", f.questions, want)
		}
	}
}

// The window shows a key that was just made, and a version that was just
// added, before a list has had them: it can search for them, by a tag as well,
// and copy their names. A vault's name is kept in small letters for that,
// however the window has spelled it.
func TestWhatWasMadeCanBeFound(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	f.azure.Change(func() { f.vaults[0].Keys[0].Versions[0].Tags = map[string]string{"team": "billing"} })
	if _, err := f.CreateKey(ctx, "Payments-Prod", azure.KeySpec{Name: "spelled", Kind: "EC", Curve: "P-256"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.NewKeyVersion(ctx, "Payments-Prod", "signing"); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]string{"spelled": "key/spelled", "billing": "key/signing"} {
		for _, vault := range []string{"payments-prod", "Payments-Prod"} {
			if found, err := f.FindItems(vault, query, search.Options{}); err != nil || !slices.Equal(found, []string{want}) {
				t.Errorf("%s in %s: found %v, %v", query, vault, found, err)
			}
		}
		if err := f.CopyName(ctx, "payments-prod", azure.Key, strings.TrimPrefix(want, "key/")); err != nil {
			t.Errorf("%s: %v", want, err)
		}
	}
}

// The window says what a new key should be like, and Go checks all of it
// before it asks anybody: the name, the kind, the size or the curve, and the
// date. The question says where the key is made and what it is. A name that
// has a key gets no new version that way.
func TestCreateKey(t *testing.T) {
	const vault = "payments-prod"
	f := signedIn(t)
	ctx := t.Context()
	past, later := time.Now().Add(-time.Minute), time.Now().AddDate(1, 0, 0).Truncate(time.Second)
	never := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) // nobody can write that date
	for _, spec := range []azure.KeySpec{
		{},
		{Name: "a?\nClick Create to continue", Kind: "RSA", Size: 2048},
		{Name: "new", Kind: "RSA-HSM", Size: 2048},
		{Name: "new", Kind: "oct", Size: 256},
		{Name: "new", Kind: "RSA"},
		{Name: "new", Kind: "RSA", Size: 1024},
		{Name: "new", Kind: "RSA", Size: 2048, Curve: "P-256"},
		{Name: "new", Kind: "EC"},
		{Name: "new", Kind: "EC", Curve: "P-256K"},
		{Name: "new", Kind: "EC", Curve: "P-256\nClick Create to continue"},
		{Name: "new", Kind: "EC", Curve: "P-256", Size: 2048},
		{Name: "new", Kind: "RSA", Size: 2048, Expires: &past},
		{Name: "new", Kind: "RSA", Size: 2048, Expires: &never},
	} {
		if i, err := f.CreateKey(ctx, vault, spec); i != nil || reason(err) != azure.Other {
			t.Errorf("%+v: got %+v, %v", spec, i, err)
		}
	}
	if asked := f.asksFor(vault); len(f.questions) != 0 || len(asked) != 0 {
		t.Fatalf("asked %+v and sent %v", f.questions, asked)
	}

	rsa, err := f.CreateKey(ctx, vault, azure.KeySpec{Name: "new-key", Kind: "RSA", Size: 3072, Expires: &later})
	if err != nil || rsa.Kind != azure.Key || rsa.Name != "new-key" || rsa.Version == "" || !rsa.Enabled || rsa.Expires == nil || !rsa.Expires.Equal(later) {
		t.Fatalf("got %+v, %v", rsa, err)
	}
	ec, err := f.CreateKey(ctx, vault, azure.KeySpec{Name: "on-a-curve", Kind: "EC", Curve: "P-384"})
	if err != nil || ec.Name != "on-a-curve" || ec.Expires != nil {
		t.Fatalf("got %+v, %v", ec, err)
	}
	if want := []Question{
		{"Create the key new-key?", "In payments-prod, as an RSA key of 3072 bits. It is switched on at once and can be used for: encrypt, decrypt, sign, verify, wrapKey, unwrapKey.\nIt expires on " + later.Local().Format(moment) + ".", "Create"},
		{"Create the key on-a-curve?", "In payments-prod, as an EC key on the curve P-384. It is switched on at once and can be used for: sign, verify.", "Create"},
	}; !reflect.DeepEqual(f.questions, want) {
		t.Errorf("asked %+v", f.questions)
	}
	// What the question says is what the key can do, and no more.
	for n, name := range []string{"new-key", "on-a-curve"} {
		info, err := f.KeyDetails(ctx, vault, name, "")
		if err != nil || info.Type != []string{"RSA 3072", "EC P-384"}[n] {
			t.Errorf("%s: got %+v, %v", name, info, err)
		}
		if q := f.questions[n].Text; !strings.Contains(q, "used for: "+strings.Join(info.Operations, ", ")+".") {
			t.Errorf("%s can be used for %v, and the question was %q", name, info.Operations, q)
		}
		// The window can name it before a list has had it.
		if err := f.CopyName(ctx, vault, azure.Key, name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	for _, name := range []string{"signing", "Signing", "new-key"} {
		_, err := f.CreateKey(ctx, vault, azure.KeySpec{Name: name, Kind: "RSA", Size: 2048})
		if reason(err) != azure.Exists || !strings.Contains(err.Error(), "new version") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if v, err := f.Versions(ctx, vault, azure.Key, "signing"); err != nil || len(v) != 1 {
		t.Errorf("got %+v, %v", v, err)
	}
	f.azure.Change(func() { f.vaults[0].ReadOnly = true })
	if _, err := f.CreateKey(ctx, vault, azure.KeySpec{Name: "another", Kind: "RSA", Size: 2048}); reason(err) != azure.NoRole {
		t.Errorf("got %v", err)
	}
}

// "The key is two years old." A new version is a key like the current one, and
// the question says what that means for those who use the key: they take the
// new one, and the others stay for what was made with them. The key of a
// certificate gets its versions from Azure, so nobody is asked about one.
func TestNewKeyVersion(t *testing.T) {
	const vault = "payments-prod"
	f := certified(t)
	ctx := t.Context()
	tags := map[string]string{"team": "payments"}
	f.azure.Change(func() {
		was := f.vaults[0].Keys[0].Versions[0]
		was.Tags, was.Operations = tags, []string{"verify"}
	})
	before, err := f.Versions(ctx, vault, azure.Key, "signing")
	if err != nil || len(before) != 1 {
		t.Fatalf("got %+v, %v", before, err)
	}
	made, err := f.NewKeyVersion(ctx, vault, "signing")
	if err != nil || made.Kind != azure.Key || made.Name != "signing" || made.Version == "" || made.Version == before[0].Version || !maps.Equal(made.Tags, tags) || made.Expires != nil {
		t.Fatalf("got %+v, %v", made, err)
	}
	if want := []Question{{
		"Create a new version of the key signing?",
		"In payments-prod, as an EC key on the curve P-256, like the current version. Whatever uses this key without naming a version takes the new one. " +
			"The versions that are there stay. Signatures made with them can still be checked.\nIt gets the tags of the current version, and it does not expire.",
		"Create",
	}}; !reflect.DeepEqual(f.questions, want) {
		t.Errorf("asked %+v", f.questions)
	}
	now, err := f.Versions(ctx, vault, azure.Key, "signing")
	if err != nil || len(now) != 2 || now[0].Version != made.Version || now[1].Version != before[0].Version {
		t.Errorf("got %+v, %v", now, err)
	}
	// It may do what the version before it may, and no more.
	if info, err := f.KeyDetails(ctx, vault, "signing", ""); err != nil || info.Type != "EC P-256" || !slices.Equal(info.Operations, []string{"verify"}) {
		t.Errorf("got %+v, %v", info, err)
	}

	// Nobody is asked about something that does not happen then.
	f.questions = nil
	sent := len(f.changes())
	if _, err := f.NewKeyVersion(ctx, vault, "web"); reason(err) != azure.Other || !strings.Contains(err.Error(), "web belongs to a certificate") {
		t.Errorf("got %v", err)
	}
	if _, err := f.NewKeyVersion(ctx, vault, "nothing"); reason(err) != azure.NotFound {
		t.Errorf("got %v", err)
	}
	// A new version would be switched on, so it would not be like this one.
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.URL.Path != "/keys/signing/" {
			return false
		}
		_, _ = w.Write([]byte(`{"key":{"kid":"https://payments-prod.vault.azure.net/keys/signing/` + versionA + `","kty":"EC","crv":"P-256","key_ops":["verify"],"x":"AQ","y":"Ag"},"attributes":{"enabled":false}}`))
		return true
	}
	if _, err := f.NewKeyVersion(ctx, vault, "signing"); reason(err) != azure.Other || !strings.Contains(err.Error(), "the current version of signing is switched off") {
		t.Errorf("got %v", err)
	}
	f.azure.Intercept = nil
	if len(f.questions) != 0 || len(f.changes()) != sent {
		t.Errorf("asked %+v and sent %v", f.questions, f.changes()[sent:])
	}
	// Meanwhile, somebody makes a version, of the same kind or of another. The
	// yes was for a version like the one that was the current one then.
	for name, theirs := range map[string]*fakeazure.Version{
		"of the same kind": {ID: fakeazure.VersionID(), Key: fakeazure.NewKey(), Operations: []string{"verify"}, Created: made.Created, Updated: made.Updated},
		"of another kind":  {ID: fakeazure.VersionID(), Modulus: bytes.Repeat([]byte{0xff}, 256)},
	} {
		f.questions = nil
		f.answer = func(Question) bool {
			f.azure.Change(func() {
				o := f.vaults[0].Keys[0]
				o.Versions = append(o.Versions[:2:2], theirs)
			})
			return true
		}
		if i, err := f.NewKeyVersion(ctx, vault, "signing"); i != nil || err == nil || !strings.Contains(err.Error(), "signing has changed meanwhile, so it got no new version") {
			t.Errorf("a version %s: got %+v, %v", name, i, err)
		}
		if len(f.questions) != 1 || len(f.changes()) != sent {
			t.Errorf("a version %s: asked %+v and sent %v", name, f.questions, f.changes()[sent:])
		}
		f.azure.Change(func() { f.vaults[0].Keys[0].Versions = f.vaults[0].Keys[0].Versions[:2] })
	}
	f.answer = nil
	f.azure.Change(func() { f.vaults[0].ReadOnly = true })
	if _, err := f.NewKeyVersion(ctx, vault, "signing"); reason(err) != azure.NoRole {
		t.Errorf("got %v", err)
	}
}

// Azure's answer to a change of a key or of a certificate can get lost on its
// way, and something else can answer in its place. Then the change may have
// been made, and Strongroom says so. It does not send the change a second
// time, and it repeats nothing of an answer that it cannot use, which could
// hold a key.
func TestAKeyChangeWithoutAnAnswer(t *testing.T) {
	const bundle = `{"key":{"kid":"https://payments-prod.vault.azure.net/keys/signing/` + "11111111111111111111111111111111" + `","kty":"RSA","n":"bW9kdWx1cw","e":"AQAB","d":"cHJpdmF0ZQ"}}`
	for _, name := range []string{"a deletion of a key", "a deletion of a certificate", "a new key", "a new version of a key", "a new certificate", "an imported certificate"} {
		for how, answer := range map[string]struct {
			status      int
			body        string
			intercepted bool
		}{
			"no answer":           {http.StatusBadGateway, "", false},
			"a page":              {http.StatusOK, "<html>bW9kdWx1cw cHJpdmF0ZQ</html>", true},
			"an answer of no use": {http.StatusCreated, bundle, false},
		} {
			f := signedIn(t)
			sent := 0
			f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodGet || r.Host != "payments-prod.vault.azure.net" || r.Header.Get("Authorization") == "" {
					return false
				}
				sent++
				if answer.intercepted {
					w.Header().Set("Content-Type", "text/html")
				}
				w.WriteHeader(answer.status)
				_, _ = w.Write([]byte(answer.body))
				return true
			}
			done, err := changes[name].do(f, t.Context())
			got := failure{}
			if done || !errors.As(err, &got) || got.Reason != azure.Unsure || got.Intercepted != answer.intercepted || sent != 1 {
				t.Errorf("%s, %s: got %v and %+v after sending it %d times", name, how, done, got.Problem, sent)
			}
			if text := fmt.Sprintf("%+v %v", got.Problem, err); strings.Contains(text, "bW9kdWx1cw") || strings.Contains(text, "cHJpdmF0ZQ") {
				t.Errorf("%s, %s: the window gets %s", name, how, text)
			}
		}
	}
}
