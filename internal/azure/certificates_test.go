package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"

	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

// wanted is a certificate as somebody wants it made, with what change does to it.
func wanted(change func(*CertificateSpec)) CertificateSpec {
	spec := CertificateSpec{Name: "new", CommonName: "new.example", Months: 12, Kind: "EC", Curve: "P-256"}
	if change != nil {
		change(&spec)
	}
	return spec
}

// looks counts how often Azure was asked how far it is with a certificate.
func looks(az *fakeazure.Azure, name string) int {
	n := 0
	for _, r := range az.Requests() {
		if r == "GET myvault /certificates/"+name+"/pending" {
			n++
		}
	}
	return n
}

// A new certificate signs itself and is as the user was asked: for whom and
// for which names, for how long, with which kind of key. Nothing else about it
// is left to Azure either. Its private key can leave the vault, as a PKCS #12
// file, so that it can be exported. Azure renews it when four fifths of its
// time are over, as the portal has it, with a new key. And its key is for what
// such a key can do: an EC key encrypts no other key.
func TestCreateCertificate(t *testing.T) {
	for _, tt := range []struct {
		spec  CertificateSpec
		kind  string
		key   map[string]any
		usage []any
		makes bool // whether the made-up Azure is left to make it. A large RSA key takes it seconds
	}{
		{CertificateSpec{Name: "a", CommonName: "a.example", Names: []string{"a.example", "*.a.example"}, Months: 12, Kind: "RSA", Size: 2048}, "RSA 2048", map[string]any{"kty": "RSA", "key_size": 2048.0}, []any{"digitalSignature", "keyEncipherment"}, true},
		{CertificateSpec{Name: "b", CommonName: "Build agents (West)", Months: 1, Kind: "RSA", Size: 3072}, "RSA 3072", map[string]any{"kty": "RSA", "key_size": 3072.0}, []any{"digitalSignature", "keyEncipherment"}, false},
		{CertificateSpec{Name: "c", CommonName: "c.example", Months: 120, Kind: "RSA", Size: 4096}, "RSA 4096", map[string]any{"kty": "RSA", "key_size": 4096.0}, []any{"digitalSignature", "keyEncipherment"}, false},
		{CertificateSpec{Name: "d", CommonName: "d.example", Names: []string{"d.example"}, Months: 12, Kind: "EC", Curve: "P-256"}, "EC P-256", map[string]any{"kty": "EC", "crv": "P-256"}, []any{"digitalSignature"}, true},
		{CertificateSpec{Name: "e", CommonName: "e.example", Months: 24, Kind: "EC", Curve: "P-384"}, "EC P-384", map[string]any{"kty": "EC", "crv": "P-384"}, []any{"digitalSignature"}, true},
		{CertificateSpec{Name: "f", CommonName: "f.example", Months: 3, Kind: "EC", Curve: "P-521"}, "EC P-521", map[string]any{"kty": "EC", "crv": "P-521"}, []any{"digitalSignature"}, true},
	} {
		tt.key["exportable"], tt.key["reuse_key"] = true, false
		x509 := map[string]any{
			"subject": "CN=" + tt.spec.CommonName, "validity_months": float64(tt.spec.Months), "key_usage": tt.usage,
			"ekus": []any{"1.3.6.1.5.5.7.3.1", "1.3.6.1.5.5.7.3.2"},
		}
		if len(tt.spec.Names) > 0 {
			names := []any{}
			for _, name := range tt.spec.Names {
				names = append(names, name)
			}
			x509["sans"] = map[string]any{"dns_names": names}
		}
		want := map[string]any{
			"attributes": map[string]any{"enabled": true},
			"policy": map[string]any{
				"issuer": map[string]any{"name": "Self"}, "key_props": tt.key, "x509_props": x509,
				"secret_props":     map[string]any{"contentType": "application/x-pkcs12"},
				"lifetime_actions": []any{map[string]any{"trigger": map[string]any{"lifetime_percentage": 80.0}, "action": map[string]any{"action_type": "AutoRenew"}}},
			},
		}
		usage := []string{}
		for _, u := range tt.usage {
			usage = append(usage, u.(string))
		}
		if got := KeyUsage(tt.spec.Kind); !slices.Equal(got, usage) {
			t.Errorf("%s: the key of a new certificate is for %v", tt.kind, got)
		}
		v := vault("myvault")
		v.Keys = []*fakeazure.Object{key("other")}
		az := fakeazure.New(v)
		var asked []byte
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !writes(r) {
				return false
			}
			asked, _ = io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(asked)))
			if !tt.makes {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":"BadParameter","message":"not now"}}`))
			}
			return !tt.makes
		}
		client, _ := connect(az)
		before := time.Now().UTC().Truncate(time.Second) // Azure counts the months in UTC
		made, err := client.CreateCertificate(t.Context(), "myvault", tt.spec)
		var asks map[string]any
		if err := json.Unmarshal(asked, &asks); err != nil || !reflect.DeepEqual(asks, want) {
			t.Errorf("%s: asked for %s, %v", tt.kind, asked, err)
		}
		if c := changes(az); !slices.Equal(c, []string{"POST myvault /certificates/" + tt.spec.Name + "/create"}) {
			t.Errorf("%s: sent %v", tt.kind, c)
		}
		if !tt.makes {
			if p := Explain(err); p == nil || p.Reason != Other || p.Message != "not now" {
				t.Errorf("%s: got %+v", tt.kind, p)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", tt.kind, err)
		}
		i := made.Item
		ends := i.Expires != nil && !i.Expires.Before(before.AddDate(0, tt.spec.Months, 0)) && !i.Expires.After(time.Now().UTC().AddDate(0, tt.spec.Months, 0))
		if made.State != Made || made.Why != "" || i.Kind != Certificate || i.Name != tt.spec.Name || i.Version == "" || !i.Enabled || i.Created.IsZero() || !ends || len(i.Tags) != 0 {
			t.Errorf("%s: got %+v", tt.kind, made)
		}
		info, err := client.CertificateDetails(t.Context(), "myvault", tt.spec.Name, "")
		if err != nil || info.Subject != "CN="+tt.spec.CommonName || info.Issuer != info.Subject || !slices.Equal(info.Names, append([]string{}, tt.spec.Names...)) ||
			!info.Exportable || info.ContentType != "application/x-pkcs12" || !info.NotAfter.Equal(info.NotBefore.AddDate(0, tt.spec.Months, 0)) {
			t.Errorf("%s: the vault has %+v, %v", tt.kind, info, err)
		}
		// Azure makes a key and a secret for it, and the secret has the private key.
		if k, err := client.KeyDetails(t.Context(), "myvault", tt.spec.Name, ""); err != nil || k.Type != tt.kind {
			t.Errorf("%s: its key is %+v, %v", tt.kind, k, err)
		}
		if file, password, err := client.PrivateCertificate(t.Context(), "myvault", tt.spec.Name, ""); err != nil || len(file) == 0 || password.Reveal() == "" {
			t.Errorf("%s: it cannot be exported: %v", tt.kind, err)
		}
		if got := names(all(t, client, "myvault", Certificate)); !slices.Equal(got, []string{tt.spec.Name}) {
			t.Errorf("%s: the vault has %v", tt.kind, got)
		}
	}
}

// The window is not trusted with what a certificate is to be like. Nothing is
// asked of Azure for one that Strongroom does not make, and the error says
// what to change. Whom it is for is a name and no more: what could add
// something to the subject of a certificate, or cannot be seen, is not in it.
func TestCreateCertificateChecksWhatIsAskedFor(t *testing.T) {
	az := fakeazure.New(vault("myvault"))
	client, cred := connect(az)
	good := []CertificateSpec{
		wanted(nil),
		wanted(func(s *CertificateSpec) { s.Kind, s.Curve, s.Size = "RSA", "", 4096 }),
		wanted(func(s *CertificateSpec) { s.CommonName = "Zoë's build agents (West) - 2_a*b@c.d" }),
		wanted(func(s *CertificateSpec) { s.CommonName = strings.Repeat("a", 64) }),
		wanted(func(s *CertificateSpec) { s.Months = 1 }),
		wanted(func(s *CertificateSpec) { s.Months = 120 }),
		wanted(func(s *CertificateSpec) {
			s.Names = []string{"localhost", "a.example", "*.a.example", "xn--bcher-kva.example", "A-1.B-2.example", "1.example", strings.Repeat("a", 63) + ".example", "a.b.c.d.e.f", "g", "h"}
		}),
		wanted(func(s *CertificateSpec) {
			s.Names = []string{"192.0.2.example", "7.a", "a.7b", "a.b7", "*.7.example", "*.a.b", "0x7.example", "a.0x7g", "a.x07", "a.0y7"}
		}),
	}
	for _, spec := range good {
		if err := CheckCertificate(spec); err != nil {
			t.Errorf("%+v: %v", spec, err)
		}
	}
	bad := map[string][]CertificateSpec{
		"not a name":              {},
		"RSA or EC":               {wanted(func(s *CertificateSpec) { s.Kind = "rsa" }), wanted(func(s *CertificateSpec) { s.Kind = "" }), wanted(func(s *CertificateSpec) { s.Kind = "EC-HSM" })},
		"2048, 3072 or 4096 bits": {wanted(func(s *CertificateSpec) { s.Kind, s.Curve, s.Size = "RSA", "", 1024 })},
		"no curve":                {wanted(func(s *CertificateSpec) { s.Kind, s.Size = "RSA", 2048 })},
		"P-256, P-384 or P-521":   {wanted(func(s *CertificateSpec) { s.Curve = "P-256K" })},
		"no size":                 {wanted(func(s *CertificateSpec) { s.Size = 2048 })},
		"common name":             {},
		"host name":               {},
		// An address is no host name, and neither is what ends as one does:
		// some programs read such a name as an address, also where its last
		// part is a number as programmers write one, with 0x in front. A star
		// in front of one part is for every name of that ending.
		"ends in a number":       {},
		"After the star, a host": {},
		"up to 10 names": {wanted(func(s *CertificateSpec) {
			for i := range 11 {
				s.Names = append(s.Names, fmt.Sprintf("n%d.example", i))
			}
		})},
		"1 to 120 months": {wanted(func(s *CertificateSpec) { s.Months = 0 }), wanted(func(s *CertificateSpec) { s.Months = -12 }), wanted(func(s *CertificateSpec) { s.Months = 121 })},
	}
	for _, name := range []string{"", ".", "a/b", "a?b", "a b", "a_b", strings.Repeat("a", 128), "a\n", "a/pending"} {
		bad["not a name"] = append(bad["not a name"], wanted(func(s *CertificateSpec) { s.Name = name }))
	}
	for _, cn := range []string{
		"", " ", " a", "a ", "a,O=Evil", "a, b", "a+b", `a"b`, `a\b`, "a;b", "a=b", "a<b", "a>b", "#a", "a/b", strings.Repeat("a", 65),
		"a\nb", "a\tb", "a\x00b", "a\u202eb", "a\u200bb", "a\ufe0fb", "a\u2800b", "a\xffb", "\U00013441",
	} {
		bad["common name"] = append(bad["common name"], wanted(func(s *CertificateSpec) { s.CommonName = cn }))
	}
	for _, name := range []string{
		"", " ", "a b.example", "-a.example", "a-.example", "a..example", ".example", "a.example.", "*", "*.", "*.*.example", "a.*.example", "*a.example",
		"http://a.example", "a.example/b", "a_b.example", "a.example:443", "a@b.example", "ex\u0430mple.com", "a.example\n", "a,b.example",
		strings.Repeat("a", 64) + ".example", strings.Repeat("a.", 127) + "example",
	} {
		bad["host name"] = append(bad["host name"], wanted(func(s *CertificateSpec) { s.Names = []string{"fine.example", name} }))
	}
	for _, name := range []string{"192.0.2.7", "127.1", "1", "0", "a.7", "*.7", "*.a.7", "a.example.123", "0x7f000001", "127.0.0.0x1", "0X7F000001", "a.0x7", "*.0x1", "a.0xDeadBeef", "a.0x", "a.0x" + strings.Repeat("f", 61)} {
		bad["ends in a number"] = append(bad["ends in a number"], wanted(func(s *CertificateSpec) { s.Names = []string{"fine.example", name} }))
	}
	for _, name := range []string{"*.com", "*.localhost", "*.a", "*.xn--p1ai"} {
		bad["After the star, a host"] = append(bad["After the star, a host"], wanted(func(s *CertificateSpec) { s.Names = []string{name, "fine.example"} }))
	}
	for words, specs := range bad {
		if len(specs) == 0 {
			t.Errorf("nothing is tried for %q", words)
		}
		for _, spec := range specs {
			_, err := client.CreateCertificate(t.Context(), "myvault", spec)
			if check := CheckCertificate(spec); err == nil || check == nil || !strings.Contains(err.Error(), words) || !strings.Contains(check.Error(), words) {
				t.Errorf("%+v: got %v and %v, want something about %q", spec, err, check, words)
			}
		}
	}
	if _, err := client.CreateCertificate(t.Context(), "evil.example/", wanted(nil)); err == nil {
		t.Error("made a certificate in a vault that cannot be")
	}
	if n := len(az.Requests()); n != 0 || len(cred.asked) != 0 {
		t.Errorf("%d requests and %d tokens for certificates that Strongroom does not make", n, len(cred.asked))
	}
}

// The window can send megabytes where a name is wanted, and an error goes to
// the window and into the log. So an error quotes no more of what the window
// has named for a certificate than such a thing can have, and says that this
// is how it begins.
func TestAnErrorQuotesNoMoreThanANameCanHave(t *testing.T) {
	long := strings.Repeat("a.", 4<<20) + "b"
	for what, tt := range map[string]struct {
		err  error
		want string
	}{
		"a host name":   {CheckCertificate(wanted(func(s *CertificateSpec) { s.Names = []string{long} })), "what begins with " + strconv.Quote(long[:253]) + " is not a host name, such as www.example.com or *.example.com"},
		"a name":        {CheckCertificate(wanted(func(s *CertificateSpec) { s.Name = long })), "what begins with " + strconv.Quote(long[:127]) + " is not a name Key Vault allows"},
		"a vault":       {CheckVault(long), "what begins with " + strconv.Quote(long[:24]) + " is not a Key Vault name"},
		"a common name": {CheckCertificate(wanted(func(s *CertificateSpec) { s.CommonName = long })), "the common name says whom the certificate is for, such as a host name. It has up to 64 letters, digits, spaces and . - _ * @ ( ) '"},
		// What is as long as such a thing can be is quoted as it is.
		"a host name that is not too long": {CheckCertificate(wanted(func(s *CertificateSpec) { s.Names = []string{long[:252] + "_"} })), strconv.Quote(long[:252]+"_") + " is not a host name, such as www.example.com or *.example.com"},
		"a name that is not too long":      {CheckItem(long[:127], ""), strconv.Quote(long[:127]) + " is not a name Key Vault allows"},
		"a vault that is not too long":     {CheckVault(long[:24]), strconv.Quote(long[:24]) + " is not a Key Vault name"},
	} {
		if tt.err == nil || tt.err.Error() != tt.want {
			t.Errorf("%s: got %.400v", what, tt.err)
		}
	}
}

// Key Vault would add a version to a certificate that is there already, and
// whatever uses the certificate without a version would get the new one. A
// name that only a key or a secret has is Azure's to refuse.
func TestCreateCertificateLeavesOthersAlone(t *testing.T) {
	v := stocked()
	v.Secrets = append(v.Secrets, secret("s"))
	az := fakeazure.New(v)
	client, _ := connect(az)
	for _, name := range []string{"cert", "CERT"} {
		_, err := client.CreateCertificate(t.Context(), "myvault", wanted(func(s *CertificateSpec) { s.Name = name }))
		if p := Explain(err); p == nil || p.Reason != Exists || !strings.Contains(p.Message, "a certificate named "+name) {
			t.Errorf("%s: got %+v", name, p)
		}
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
	for _, name := range []string{"k", "s"} {
		_, err := client.CreateCertificate(t.Context(), "myvault", wanted(func(s *CertificateSpec) { s.Name = name }))
		if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, "already") {
			t.Errorf("%s: got %+v", name, p)
		}
	}
	if len(v.Certificates) != 1 || len(v.Certificates[0].Versions) != 1 || len(v.Keys) != 2 || len(v.Secrets) != 2 {
		t.Errorf("the vault has %d certificates, %d keys and %d secrets", len(v.Certificates), len(v.Keys), len(v.Secrets))
	}
}

// As for a new key: only a list says that a name is free, on whichever page
// of it, and an answer without a list, or with an entry that nobody can read,
// does not say so. Something on the way that does not know the vault does not
// say it either.
func TestCreateCertificateNeedsAListToKnowThatTheNameIsFree(t *testing.T) {
	taken := wanted(func(s *CertificateSpec) { s.Name = "cert" })
	for _, body := range []string{``, `{}`, `null`, `[]`, `{"value":null}`, `{"value":{}}`, `{"value":[null]}`, `{"value":[{}]}`, `{"value":[{"attributes":{"enabled":true}}]}`, `{"value":[{"id":"cert"}]}`, `{"nextLink":null}`} {
		v := stocked()
		az := fakeazure.New(v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != "/certificates/cert/versions" {
				return false
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
			return true
		}
		client, _ := connect(az)
		_, err := client.CreateCertificate(t.Context(), "myvault", taken)
		if p := Explain(err); p == nil || p.Reason == Exists || p.Reason == Unsure {
			t.Errorf("%s: got %+v", body, p)
		}
		if c := changes(az); len(c) != 0 || len(v.Certificates[0].Versions) != 1 {
			t.Errorf("%s: sent %v", body, c)
		}
	}

	az := fakeazure.New(stocked())
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.URL.Query().Has("$skiptoken") || r.URL.Path != "/certificates/cert/versions" {
			return false
		}
		_, _ = w.Write([]byte(`{"value":[],"nextLink":"https://myvault.vault.azure.net:443/certificates/cert/versions?api-version=2025-07-01&$skiptoken=0"}`))
		return true
	}
	client, _ := connect(az)
	_, err := client.CreateCertificate(t.Context(), "myvault", taken)
	if p := Explain(err); p == nil || p.Reason != Exists || len(changes(az)) != 0 {
		t.Errorf("an empty page first: got %+v, sent %v", p, changes(az))
	}

	for kind, want := range map[string]bool{"application/json": true, "text/plain": false} {
		az := fakeazure.New(stocked())
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != "/certificates/new/versions" {
				return false
			}
			w.Header().Set("Content-Type", kind)
			w.WriteHeader(http.StatusNotFound)
			if want {
				_, _ = w.Write([]byte(`{"error":{"code":"CertificateNotFound","message":"not here"}}`))
			} else {
				_, _ = w.Write([]byte("no such page"))
			}
			return true
		}
		client, _ := connect(az)
		if _, err := client.CreateCertificate(t.Context(), "myvault", wanted(nil)); (err == nil) != want || (len(changes(az)) == 1) != want {
			t.Errorf("a 404 as %s: got %v, sent %v", kind, err, changes(az))
		}
	}
}

// Azure keeps the name of a deleted certificate for as long as it can come
// back, and a new certificate needs its name for a key and a secret as well.
func TestCreateCertificateWithADeletedName(t *testing.T) {
	v := bin()
	client, _ := connect(fakeazure.New(v))
	for _, name := range []string{"old-cert", "old-key", "old-secret"} {
		_, err := client.CreateCertificate(t.Context(), "myvault", wanted(func(s *CertificateSpec) { s.Name = name }))
		if p := Explain(err); p == nil || p.Reason != Deleted || !strings.Contains(p.Message, "deleted but recoverable") {
			t.Errorf("%s: got %+v", name, p)
		}
	}
	if len(v.Certificates) != 0 {
		t.Errorf("the vault has %d certificates", len(v.Certificates))
	}
}

// Azure makes a certificate in the background: its yes to the request says
// that it has begun. So Strongroom looks until Azure says how that has ended,
// but not for good, and tells which of it is true: the certificate is there,
// Azure could not make it, somebody has stopped it, or Azure is still at it.
// None of these is an error, and the last one does not say that the
// certificate may have been made: Azure has said that it is making it. The
// request is sent once, however it goes on.
func TestACertificateIsMadeInTheBackground(t *testing.T) {
	for name, tt := range map[string]struct {
		looks int
		ends  string
		want  Making
		after time.Duration
		asked int // how often Azure was asked how far it is
	}{
		"at the first look":  {1, "", Made, 0, 1},
		"at the fourth look": {4, "", Made, 6 * time.Second, 4},
		"it fails":           {2, fakeazure.Fails, Failed, 2 * time.Second, 2},
		"somebody stops it":  {3, fakeazure.Stopped, Cancelled, 4 * time.Second, 3},
		"it does not end":    {1, fakeazure.Stalls, InProgress, time.Minute, 30},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v := vault("myvault")
				az := fakeazure.New(v)
				az.Looks, az.Ends = tt.looks, tt.ends
				client, _ := connect(az)
				start := time.Now()
				got, err := client.CreateCertificate(t.Context(), "myvault", wanted(nil))
				if err != nil || got.State != tt.want || (got.State == Made) != (got.Item.Name == "new") || (got.State == Failed) != (got.Why != "") {
					t.Errorf("got %+v, %v", got, err)
				}
				if took := time.Since(start); took != tt.after {
					t.Errorf("it took %v, want %v", took, tt.after)
				}
				if n := looks(az, "new"); n != tt.asked || len(changes(az)) != 1 {
					t.Errorf("looked %d times and sent %v", n, changes(az))
				}
				if there := len(v.Certificates) == 1; there != (tt.want == Made) {
					t.Errorf("the vault has %d certificates", len(v.Certificates))
				}
			})
		})
	}
}

// Why Azure could not make a certificate is in its words. Whoever answers in
// its place can write anything there, so they are told as a text on one line
// that has an end, without what nobody can see or what turns a text around.
func TestWhyACertificateWasNotMade(t *testing.T) {
	id := `"id":"https://myvault.vault.azure.net/certificates/new/pending","request_id":"` + fakeazure.RequestID(1) + `"`
	for name, tt := range map[string]struct {
		answer string
		want   string
	}{
		"an error":           {`{` + id + `,"status":"failed","error":{"code":"BadParameter","message":"The subject is not valid."},"status_details":"It failed."}`, "The subject is not valid."},
		"only the details":   {`{` + id + `,"status":"failed","status_details":"The issuer is not there."}`, "The issuer is not there."},
		"an error of no use": {`{` + id + `,"status":"failed","error":{"code":"X"},"status_details":"It failed."}`, "It failed."},
		"not a word":         {`{` + id + `,"status":"failed"}`, ""},
		"several lines":      {`{` + id + `,"status":"failed","error":{"code":"X","message":" one\r\n\ttwo  three\n"}}`, "one two three"},
		"markup":             {`{` + id + `,"status":"failed","error":{"code":"X","message":"<b onclick=\"x()\">no</b>"}}`, `<b onclick="x()">no</b>`},
		"what nobody sees":   {`{` + id + `,"status":"failed","error":{"code":"X","message":"a\u202eb\u200bc\ufe0fd\u2800e\u0000f\u001bg"}}`, "abcdefg"},
		"too many words":     {`{` + id + `,"status":"failed","error":{"code":"X","message":"` + strings.Repeat("é", 5000) + `"}}`, strings.Repeat("é", 300) + "…"},
		"other capitals":     {`{` + id + `,"status":"Failed","status_details":"It failed."}`, "It failed."},
	} {
		az := fakeazure.New(vault("myvault"))
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != "/certificates/new/pending" {
				return false
			}
			_, _ = w.Write([]byte(tt.answer))
			return true
		}
		client, _ := connect(az)
		got, err := client.CreateCertificate(t.Context(), "myvault", wanted(nil))
		if err != nil || got.State != Failed || got.Why != tt.want || !utf8.ValidString(got.Why) {
			t.Errorf("%s: got %+v, %v", name, got, err)
		}
	}
}

// A look can go wrong without saying anything about the certificate. A busy
// Azure is asked again, and so is one that does not know of the request yet.
// A look that says something about another certificate, or does not say what
// it is about, is not Azure's word about this one. Neither is a look at
// another request for a certificate of this name: Azure numbers each request,
// and its yes has said the number of this one. After a no that will stay
// the same nobody looks again. Azure has taken the request, so none of that
// is an error. But only Azure can say that it is still making the certificate.
// If the last look has not said how far Azure is, nobody has seen how it
// went, and the outcome says that and not more.
func TestLooksAtACertificateThatIsBeingMade(t *testing.T) {
	no := func(status int, code string) string {
		return fmt.Sprintf(`%d {"error":{"code":%q,"message":"not now"}}`, status, code)
	}
	mine, theirs := `"request_id":"`+fakeazure.RequestID(1)+`"`, `"request_id":"`+fakeazure.RequestID(2)+`"`
	for name, tt := range map[string]struct {
		first []string // what the first looks get: a status and a body
		want  Making
		asked int
	}{
		"a busy Azure":                 {[]string{no(http.StatusServiceUnavailable, "ServiceUnavailable"), no(http.StatusTooManyRequests, "Throttled")}, Made, 3},
		"not known yet":                {[]string{no(http.StatusNotFound, "PendingCertificateNotFound")}, Made, 2},
		"about another certificate":    {[]string{`200 {"id":"https://myvault.vault.azure.net/certificates/other/pending","status":"failed","status_details":"no"}`}, Made, 2},
		"about another vault":          {[]string{`200 {"id":"https://other.vault.azure.net/certificates/new/pending","status":"cancelled"}`}, Made, 2},
		"about the certificate":        {[]string{`200 {"id":"https://myvault.vault.azure.net/certificates/new","status":"completed"}`}, Made, 2},
		"about nothing":                {[]string{`200 {"status":"completed"}`, `200 {}`, `200 null`}, Made, 4},
		"a state that nobody knows":    {[]string{`200 {"id":"https://myvault.vault.azure.net/certificates/new/pending","status":"waiting",` + mine + `}`}, Made, 2},
		"no state":                     {[]string{`200 {"id":"https://myvault.vault.azure.net/certificates/new/pending",` + mine + `}`}, Made, 2},
		"stopped, with one l":          {[]string{`200 {"id":"https://myvault.vault.azure.net/certificates/new/pending","status":"canceled",` + mine + `}`}, Cancelled, 1},
		"about another request":        {[]string{`200 {"id":"https://myvault.vault.azure.net/certificates/new/pending","status":"failed","status_details":"from before",` + theirs + `}`}, Made, 2},
		"about a request of no number": {[]string{`200 {"id":"https://myvault.vault.azure.net/certificates/new/pending","status":"cancelled"}`, `200 {"id":"https://myvault.vault.azure.net/certificates/new/pending","status":"completed","request_id":""}`}, Made, 3},
		"a no to who asks":             {[]string{no(http.StatusForbidden, "Forbidden")}, Unseen, 1},
		"a page in place of the look":  {[]string{`200 <html>hunter2</html>`}, Unseen, 1},
		"still at it, and then a no":   {[]string{`200 {"id":"https://myvault.vault.azure.net/certificates/new/pending","status":"inProgress",` + mine + `}`, no(http.StatusForbidden, "Forbidden")}, Unseen, 2},
		"a no, and then still at it":   {[]string{no(http.StatusServiceUnavailable, "ServiceUnavailable"), `200 {"id":"https://myvault.vault.azure.net/certificates/new/pending","status":"InProgress",` + mine + `}`}, Made, 3},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				az := fakeazure.New(vault("myvault"))
				n := 0
				az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if r.Header.Get("Authorization") == "" || r.URL.Path != "/certificates/new/pending" || n >= len(tt.first) {
						return false
					}
					status, body, _ := strings.Cut(tt.first[n], " ")
					n++
					if strings.HasPrefix(body, "<") {
						w.Header().Set("Content-Type", "text/html")
					}
					w.WriteHeader(map[string]int{"200": 200, "403": 403, "404": 404, "429": 429, "503": 503}[status])
					_, _ = w.Write([]byte(body))
					return true
				}
				client, _ := connect(az)
				client.options.Retry.MaxRetries = -1 // each look counts
				got, err := client.CreateCertificate(t.Context(), "myvault", wanted(nil))
				if err != nil || got.State != tt.want || got.Why != "" {
					t.Errorf("got %+v, %v", got, err)
				}
				if n := looks(az, "new"); n != tt.asked || len(changes(az)) != 1 {
					t.Errorf("looked %d times and sent %v", n, changes(az))
				}
			})
		})
	}
}

// Whoever gives up on the call ends the looks. Azure goes on making the
// certificate, and the last look has said so.
func TestGivingUpOnACertificateThatIsBeingMade(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := vault("myvault")
		az := fakeazure.New(v)
		az.Looks = 20
		client, _ := connect(az)
		ctx, giveUp := context.WithCancel(t.Context())
		time.AfterFunc(5*time.Second, giveUp)
		start := time.Now()
		got, err := client.CreateCertificate(ctx, "myvault", wanted(nil))
		if err != nil || got.State != InProgress || time.Since(start) != 5*time.Second {
			t.Errorf("got %+v, %v after %v", got, err, time.Since(start))
		}
	})
	// Whoever gives up while a look is on its way has not heard what it says.
	synctest.Test(t, func(t *testing.T) {
		made := fakeazure.New(vault("myvault"))
		made.Looks = 20
		az := slowly{made, func(r *http.Request) time.Duration {
			if strings.HasSuffix(r.URL.Path, "/pending") && looks(made, "new") > 1 {
				return time.Minute
			}
			return 0
		}}
		ctx, giveUp := context.WithCancel(t.Context())
		time.AfterFunc(5*time.Second, giveUp)
		got, err := New(&fakeCredential{}, egress.New(az)).CreateCertificate(ctx, "myvault", wanted(nil))
		if err != nil || got.State != Unseen {
			t.Errorf("got %+v, %v", got, err)
		}
	})
}

// The looks have an end of their own as well, however slow each of them is:
// whoever has said yes does not wait for good.
func TestSlowLooksAtACertificateHaveAnEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		made := fakeazure.New(vault("myvault"))
		made.Looks = 20
		az := slowly{made, func(r *http.Request) time.Duration {
			if strings.HasSuffix(r.URL.Path, "/pending") {
				return 50 * time.Second
			}
			return 0
		}}
		start := time.Now()
		got, err := New(&fakeCredential{}, egress.New(az)).CreateCertificate(t.Context(), "myvault", wanted(nil))
		// The last look had no answer, so nobody has seen how far Azure is.
		if err != nil || got.State != Unseen || time.Since(start) != 2*time.Minute {
			t.Errorf("got %+v, %v after %v", got, err, time.Since(start))
		}
		if n := looks(made, "new"); n != 3 || len(changes(made)) != 1 {
			t.Errorf("looked %d times and sent %v", n, changes(made))
		}
	})
}

// Azure's yes to a new certificate names what it is making: the request for
// this certificate in this vault. A yes about another one is not a yes to what
// was asked, and nobody looks how it goes on.
func TestAYesToANewCertificateSaysWhichOne(t *testing.T) {
	for how, tt := range map[string]struct {
		id  string
		yes bool
	}{
		"another name":            {"https://myvault.vault.azure.net/certificates/other/pending", false},
		"a name that begins so":   {"https://myvault.vault.azure.net/certificates/new2/pending", false},
		"another vault":           {"https://other.vault.azure.net/certificates/new/pending", false},
		"a vault that begins so":  {"https://myvault.vault.azure.net.example/certificates/new/pending", false},
		"another host in front":   {"https://myvault.vault.azure.net@other.example/certificates/new/pending", false},
		"another kind":            {"https://myvault.vault.azure.net/keys/new/pending", false},
		"a deleted one":           {"https://myvault.vault.azure.net/deletedcertificates/new/pending", false},
		"the certificate":         {"https://myvault.vault.azure.net/certificates/new", false},
		"a version of it":         {"https://myvault.vault.azure.net/certificates/new/11111111111111111111111111111111", false},
		"something below it":      {"https://myvault.vault.azure.net/certificates/new/pending/more", false},
		"below a version of it":   {"https://myvault.vault.azure.net/certificates/new/11111111111111111111111111111111/pending", false},
		"no address":              {"x", false},
		"nothing":                 {"", false},
		"an address nobody reads": {"https://myvault.vault.azure.net/certificates/new\n/pending", false},
		"other capitals":          {"https://MyVault.vault.azure.net/certificates/NEW/pending", true},
		"with the port of HTTPS":  {"https://myvault.vault.azure.net:443/certificates/new/pending", true},
		"as Azure writes it":      {"https://myvault.vault.azure.net/certificates/new/pending", true},
	} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				az := fakeazure.New(vault("myvault"))
				sent := 0
				az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if !writes(r) {
						return false
					}
					sent++
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(map[string]any{"id": tt.id, "status": "inProgress"})
					return true
				}
				client, _ := connect(az)
				start := time.Now()
				got, err := client.CreateCertificate(t.Context(), "myvault", wanted(nil))
				if p := Explain(err); tt.yes != (p == nil) || p != nil && (p.Reason != Unsure || strings.Contains(err.Error(), "other") || time.Since(start) > time.Second) {
					t.Errorf("got %+v, %+v after %v", got, p, time.Since(start))
				}
				// Nothing is there to look at, so nobody has seen how it went.
				if tt.yes != (looks(az, "new") > 0) || tt.yes && (got.State != Unseen || looks(az, "new") != 30) || sent != 1 {
					t.Errorf("got %+v, looked %d times and sent %d changes", got, looks(az, "new"), sent)
				}
			})
		})
	}
}

// Azure can say that a certificate is made and not show it, or show another
// one. Then it is made all the same. That is no error, which would say that
// it has failed: it is Unshown, without the certificate, and nobody should
// make it again.
func TestACertificateThatIsMadeAndNotShown(t *testing.T) {
	for name, answer := range map[string]string{
		"a no":            `403 {"error":{"code":"Forbidden","message":"not now"}}`,
		"another one":     `200 {"id":"https://myvault.vault.azure.net/certificates/other/11111111111111111111111111111111","attributes":{"enabled":true}}`,
		"nothing":         `200 {}`,
		"without version": `200 {"id":"https://myvault.vault.azure.net/certificates/new","attributes":{"enabled":true}}`,
	} {
		v := vault("myvault")
		az := fakeazure.New(v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.URL.Path != "/certificates/new/" {
				return false
			}
			status, body, _ := strings.Cut(answer, " ")
			w.WriteHeader(map[string]int{"200": 200, "403": 403}[status])
			_, _ = w.Write([]byte(body))
			return true
		}
		client, _ := connect(az)
		got, err := client.CreateCertificate(t.Context(), "myvault", wanted(nil))
		if err != nil || got.State != Unshown || !reflect.DeepEqual(got.Item, Item{}) || got.Why != "" || len(v.Certificates) != 1 {
			t.Errorf("%s: got %+v, %v", name, got, err)
		}
	}
}

// Whatever Azure refuses about a certificate is its clear no, and is told in
// its words. The made-up one refuses what Strongroom never asks for.
func TestAzureRefusesACertificate(t *testing.T) {
	az := fakeazure.New(stocked())
	client, _ := connect(az)
	for name, change := range map[string]func(*azcertificates.CertificatePolicy){
		"an issuer that is not the vault": func(p *azcertificates.CertificatePolicy) { p.IssuerParameters.Name = new("DigiCert") },
		"no issuer":                       func(p *azcertificates.CertificatePolicy) { p.IssuerParameters = nil },
		"an EC key that encrypts keys": func(p *azcertificates.CertificatePolicy) {
			p.X509CertificateProperties.KeyUsage = []*azcertificates.KeyUsageType{new(azcertificates.KeyUsageTypeKeyEncipherment)}
		},
		"a subject that is more than a name": func(p *azcertificates.CertificatePolicy) { p.X509CertificateProperties.Subject = new("CN=a,O=b") },
		"no subject":                         func(p *azcertificates.CertificatePolicy) { p.X509CertificateProperties.Subject = nil },
		"no months":                          func(p *azcertificates.CertificatePolicy) { p.X509CertificateProperties.ValidityInMonths = nil },
		"a curve that is not one": func(p *azcertificates.CertificatePolicy) {
			p.KeyProperties.Curve = new(azcertificates.CurveName("P-1"))
		},
		"a size and a curve": func(p *azcertificates.CertificatePolicy) { p.KeyProperties.KeySize = new(int32(2048)) },
		"a kind that is not one": func(p *azcertificates.CertificatePolicy) {
			p.KeyProperties.KeyType = new(azcertificates.KeyType("DSA"))
		},
	} {
		p := policyFor(wanted(nil))
		change(p.CertificatePolicy)
		_, err := client.begin(t.Context(), "myvault", "new", p)
		var refused *azcore.ResponseError
		if got := Explain(err); !errors.As(err, &refused) || refused.StatusCode != http.StatusBadRequest || refused.ErrorCode != "BadParameter" || got.Reason != Other {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if got := names(all(t, client, "myvault", Certificate)); len(got) != 1 {
		t.Errorf("the vault has %v", got)
	}
}

// While Azure makes a certificate, it takes no other request for its name.
// Whoever has heard that Azure is still at it, and asks once more, hears that.
func TestOneCertificateOfANameIsMadeAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := vault("myvault")
		az := fakeazure.New(v)
		az.Ends = fakeazure.Stalls
		client, _ := connect(az)
		if got, err := client.CreateCertificate(t.Context(), "myvault", wanted(nil)); err != nil || got.State != InProgress {
			t.Fatalf("got %+v, %v", got, err)
		}
		_, err := client.CreateCertificate(t.Context(), "myvault", wanted(nil))
		if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, "pending") || len(changes(az)) != 2 {
			t.Errorf("got %+v, and sent %v", p, changes(az))
		}
	})
}
