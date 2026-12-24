package app

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"software.sslmate.com/src/go-pkcs12"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
	"github.com/IstvanCsVarga/strongroom/internal/search"
)

// The window says what a new certificate should be like, and Go checks all of
// it before it asks anybody. The question says what Azure is asked for: where
// the certificate is made, whom and which names it is for, how long it is
// valid, that Azure renews it, and who can get its private key.
func TestCreateCertificate(t *testing.T) {
	const vault = "payments-prod"
	f := signedIn(t)
	ctx := t.Context()
	good := azure.CertificateSpec{Name: "new-cert", CommonName: "shop.contoso.com", Names: []string{"shop.contoso.com", "*.shop.contoso.com"}, Months: 12, Kind: "EC", Curve: "P-384"}
	for _, change := range []func(*azure.CertificateSpec){
		func(s *azure.CertificateSpec) { *s = azure.CertificateSpec{} },
		func(s *azure.CertificateSpec) { s.Name = "a?\nClick Create to continue" },
		func(s *azure.CertificateSpec) { s.CommonName = "" },
		func(s *azure.CertificateSpec) { s.CommonName = "a,O=Contoso" },
		func(s *azure.CertificateSpec) { s.CommonName = "a\nClick Create to continue" },
		func(s *azure.CertificateSpec) { s.CommonName = "a\u202eb" },
		func(s *azure.CertificateSpec) { s.Names = []string{"a.example\nClick Create to continue"} },
		func(s *azure.CertificateSpec) { s.Names = []string{"https://a.example"} },
		func(s *azure.CertificateSpec) { s.Months = 0 },
		func(s *azure.CertificateSpec) { s.Months = 121 },
		func(s *azure.CertificateSpec) { s.Kind = "RSA" },
		func(s *azure.CertificateSpec) { s.Curve = "P-256K" },
		func(s *azure.CertificateSpec) { s.Size = 2048 },
	} {
		spec := good
		change(&spec)
		if got, err := f.CreateCertificate(ctx, vault, spec); got != nil || reason(err) != azure.Other {
			t.Errorf("%+v: got %+v, %v", spec, got, err)
		}
	}
	if asked := f.asksFor(vault); len(f.questions) != 0 || len(asked) != 0 {
		t.Fatalf("asked %+v and sent %v", f.questions, asked)
	}

	ec, err := f.CreateCertificate(ctx, vault, good)
	if err != nil || ec.Outcome != azure.Made || ec.Item == nil || ec.Item.Kind != azure.Certificate || ec.Item.Name != "new-cert" || ec.Item.Version == "" || !ec.Item.Enabled || ec.Message != "Azure has made the certificate new-cert." {
		t.Fatalf("got %+v, %v", ec, err)
	}
	rsa, err := f.CreateCertificate(ctx, vault, azure.CertificateSpec{Name: "for-a-month", CommonName: "Build agents", Months: 1, Kind: "RSA", Size: 2048})
	if err != nil || rsa.Outcome != azure.Made || rsa.Item == nil || rsa.Item.Name != "for-a-month" {
		t.Fatalf("got %+v, %v", rsa, err)
	}
	const rest = " Azure renews it by itself when 80% of that time is over, with a new key.\nIts private key can be exported as a PKCS #12 file by whoever may read the secrets of payments-prod."
	if want := []Question{
		{"Create the certificate new-cert?", "In payments-prod, for \"shop.contoso.com\", with an EC key on the curve P-384. It signs itself: no certificate authority stands behind it.\nIt is valid for 12 months and is switched on at once." + rest + "\nIt is for the host names shop.contoso.com, *.shop.contoso.com.", "Create"},
		{"Create the certificate for-a-month?", "In payments-prod, for \"Build agents\", with an RSA key of 2048 bits. It signs itself: no certificate authority stands behind it.\nIt is valid for 1 month and is switched on at once." + rest + "\nIt is for no host names.", "Create"},
	}; !reflect.DeepEqual(f.questions, want) {
		t.Errorf("asked %+v", f.questions)
	}
	// What the question says is what the vault has.
	info, err := f.CertificateDetails(ctx, vault, "new-cert", "")
	if err != nil || info.Subject != "CN=shop.contoso.com" || !slices.Equal(info.Names, good.Names) || !info.Exportable || info.ContentType != "application/x-pkcs12" || !info.NotAfter.Equal(info.NotBefore.AddDate(0, 12, 0)) {
		t.Errorf("got %+v, %v", info, err)
	}
	// The window can name it before a list has had it, and find it.
	if err := f.CopyName(ctx, vault, azure.Certificate, "new-cert"); err != nil {
		t.Error(err)
	}
	if found, err := f.FindItems(vault, "new-cert", search.Options{}); err != nil || !slices.Equal(found, []string{"certificate/new-cert"}) {
		t.Errorf("found %v, %v", found, err)
	}

	for _, name := range []string{"web", "Web", "new-cert"} {
		spec := good
		spec.Name = name
		if got, err := f.CreateCertificate(ctx, vault, spec); got != nil || reason(err) != azure.Exists {
			t.Errorf("%s: got %+v, %v", name, got, err)
		}
	}
	if v, err := f.Versions(ctx, vault, azure.Certificate, "web"); err != nil || len(v) != 1 {
		t.Errorf("got %+v, %v", v, err)
	}
	f.azure.Change(func() { f.vaults[0].ReadOnly = true })
	spec := good
	spec.Name = "another"
	if got, err := f.CreateCertificate(ctx, vault, spec); got != nil || reason(err) != azure.NoRole {
		t.Errorf("got %+v, %v", got, err)
	}
}

// The host names of a new certificate come from the window, and ten of them
// can have 2,500 characters. Whoever reads a long question may stop before
// its end. So everything that Strongroom itself says about the certificate
// stands in front of them, and they come last, as what a file says about
// itself does in the question about an import.
func TestTheHostNamesOfANewCertificateComeLast(t *testing.T) {
	f := signedIn(t)
	f.answer = func(Question) bool { return false }
	label := strings.Repeat("a", 60)
	var names []string
	for i := range 10 {
		names = append(names, fmt.Sprintf("%d%s.%s.%s.%s.com", i, label, label, label, label))
	}
	got, err := f.CreateCertificate(t.Context(), "payments-prod", azure.CertificateSpec{Name: "many", CommonName: "shop.contoso.com", Names: names, Months: 12, Kind: "EC", Curve: "P-256"})
	if got != nil || err != nil || len(f.questions) != 1 {
		t.Fatalf("got %+v, %v after %d questions", got, err, len(f.questions))
	}
	want := "In payments-prod, for \"shop.contoso.com\", with an EC key on the curve P-256. It signs itself: no certificate authority stands behind it." +
		"\nIt is valid for 12 months and is switched on at once. Azure renews it by itself when 80% of that time is over, with a new key." +
		"\nIts private key can be exported as a PKCS #12 file by whoever may read the secrets of payments-prod." +
		"\nIt is for the host names " + strings.Join(names, ", ") + "."
	if f.questions[0].Text != want {
		t.Errorf("asked %q", f.questions[0].Text)
	}
}

// Azure makes a certificate in the background, and what becomes of it is no
// error: the window hears whether it is there, why Azure could not make it,
// that somebody has stopped it, or that Azure is still at it. Azure's reason
// is told as a text on one line that has an end. That Azure is still at it is
// Azure's word. Where the looks have not said how far it is, the window
// hears that Azure has begun and that nobody has seen how it went.
func TestCreateCertificateSaysWhatBecameOfIt(t *testing.T) {
	spec := azure.CertificateSpec{Name: "new-cert", CommonName: "shop.contoso.com", Months: 12, Kind: "EC", Curve: "P-256"}
	const unseen = "Azure has begun to make the certificate new-cert, and Strongroom could not see how that went. Look at the certificates of payments-prod again in a while."
	for name, tt := range map[string]struct {
		ends    string
		why     string // what Azure says about it, if the test says so in its place
		look    string // what every look gets, if the test answers in Azure's place: a status and a body
		want    azure.Making
		message string
	}{
		"it is there":         {"", "", "", azure.Made, "Azure has made the certificate new-cert."},
		"it is not shown":     {"", "", `shown 403 {"error":{"code":"Forbidden","message":"not now"}}`, azure.Unshown, "Azure has made the certificate new-cert, but did not show it afterwards. Look at the certificates of payments-prod once more."},
		"it fails":            {fakeazure.Fails, "", "", azure.Failed, "Azure could not make the certificate new-cert. It says: The issuer could not sign the certificate."},
		"it fails at large":   {fakeazure.Fails, "<b>no</b>\r\n\u202eon\u200b " + strings.Repeat("x", 1000), "", azure.Failed, "Azure could not make the certificate new-cert. It says: <b>no</b> on " + strings.Repeat("x", 287) + "…"},
		"it fails in silence": {fakeazure.Fails, " \u200b", "", azure.Failed, "Azure could not make the certificate new-cert, and does not say why."},
		"somebody stops it":   {fakeazure.Stopped, "", "", azure.Cancelled, "Somebody has stopped Azure while it made the certificate new-cert, so it is not there."},
		"it does not end":     {fakeazure.Stalls, "", "", azure.InProgress, "Azure is still making the certificate new-cert. Look at the certificates of payments-prod again in a while."},
		"nobody may look":     {"", "", `403 {"error":{"code":"Forbidden","message":"no","innererror":{"code":"AccessDenied"}}}`, azure.Unseen, unseen},
		"nothing to look at":  {"", "", `404 {"error":{"code":"PendingCertificateNotFound","message":"gone"}}`, azure.Unseen, unseen},
		"a busy Azure":        {"", "", `503 {"error":{"code":"ServiceUnavailable","message":"not now"}}`, azure.Unseen, unseen},
		"a state of its own":  {"", "", `200 {"id":"https://payments-prod.vault.azure.net/certificates/new-cert/pending","request_id":"` + fakeazure.RequestID(1) + `","status":"waiting"}`, azure.Unseen, unseen},
		"another request":     {"", "", `200 {"id":"https://payments-prod.vault.azure.net/certificates/new-cert/pending","request_id":"` + fakeazure.RequestID(2) + `","status":"inProgress"}`, azure.Unseen, unseen},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := signedIn(t)
				f.azure.Ends = tt.ends
				if tt.why != "" || tt.look != "" {
					f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
						// With "shown" in front, the answer is for the look at the certificate that Azure has made.
						look, made := strings.CutPrefix(tt.look, "shown ")
						if r.Header.Get("Authorization") == "" || r.Method != http.MethodGet || made != (r.URL.Path == "/certificates/new-cert/") || !made && !strings.HasSuffix(r.URL.Path, "/pending") {
							return false
						}
						if status, body, _ := strings.Cut(look, " "); tt.look != "" {
							w.WriteHeader(map[string]int{"200": 200, "403": 403, "404": 404, "503": 503}[status])
							_, _ = w.Write([]byte(body))
							return true
						}
						_ = json.NewEncoder(w).Encode(map[string]any{"id": "https://payments-prod.vault.azure.net/certificates/new-cert/pending", "request_id": fakeazure.RequestID(1), "status": "failed", "error": map[string]string{"code": "X", "message": tt.why}})
						return true
					}
				}
				got, err := f.CreateCertificate(t.Context(), "payments-prod", spec)
				if err != nil || got.Outcome != tt.want || got.Message != tt.message || (got.Item != nil) != (tt.want == azure.Made) {
					t.Errorf("got %+v, %v", got, err)
				}
				if text, err := json.Marshal(got); err != nil || !strings.Contains(string(text), `{"outcome":"`+string(tt.want)+`","item":`) || !strings.Contains(string(text), `,"message":"`) {
					t.Errorf("the window gets %s, %v", text, err)
				}
				// The request went out once, whatever became of it.
				if sent := f.changes(); len(sent) != 1 {
					t.Errorf("sent %v", sent)
				}
			})
		})
	}
}

// signedFile makes a certificate that signs itself, as change wants it, with
// its key.
func signedFile(t *testing.T, change func(*x509.Certificate)) (*ecdsa.PrivateKey, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	c := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "shop.contoso.com"}, DNSNames: []string{"shop.contoso.com"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0)}
	if change != nil {
		change(c)
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	made, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return key, made
}

// subjectOf is a subject with these common names, one after the other.
func subjectOf(t *testing.T, names ...string) []byte {
	t.Helper()
	var subject pkix.RDNSequence
	for _, name := range names {
		subject = append(subject, pkix.RelativeDistinguishedNameSET{{Type: asn1.ObjectIdentifier{2, 5, 4, 3}, Value: name}})
	}
	der, err := asn1.Marshal(subject)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// alternativeNames is the extension of a certificate that says what else it is for:
// for a host, if one is given, and for so many users of a domain, which is a
// kind of name that Go does not read.
func alternativeNames(t *testing.T, host string, users int) []pkix.Extension {
	t.Helper()
	kind, err1 := asn1.Marshal(asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 311, 20, 2, 3})
	user, err2 := asn1.MarshalWithParams("admin@contoso.com", "explicit,tag:0,utf8")
	var names []asn1.RawValue
	if host != "" {
		names = append(names, asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 2, Bytes: []byte(host)})
	}
	for range users {
		names = append(names, asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: append(slices.Clone(kind), user...)})
	}
	der, err3 := asn1.Marshal(names)
	if err1 != nil || err2 != nil || err3 != nil {
		t.Fatal(err1, err2, err3)
	}
	return []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 17}, Value: der}}
}

// asPFX is a PKCS #12 file that opens with the password.
func asPFX(t *testing.T, key *ecdsa.PrivateKey, cert *x509.Certificate, password string, others ...*x509.Certificate) []byte {
	t.Helper()
	file, err := pkcs12.Modern.Encode(key, cert, others, password)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// asPEM is the same as PEM.
func asPEM(t *testing.T, key *ecdsa.PrivateKey, certs ...*x509.Certificate) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	text := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	for _, c := range certs {
		text = append(text, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	return text
}

// picks has the user choose a file with this content.
func (f *fixture) picks(t *testing.T, name string, content []byte) {
	t.Helper()
	f.pick = filepath.Join(f.folder, name)
	if err := os.WriteFile(f.pick, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

// kept is the file that the session keeps for an import, if any.
func (f *fixture) kept() *chosenFile {
	c, err := f.current()
	if err != nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.file
}

// The user chooses the file for an import in a dialog of the system, and Go
// reads it and keeps it. The window hears what the file is called, whether it
// is a PFX file or PEM, and whether it needs a password, and nothing else:
// not where the file is, nothing that is in it, and nothing that it could ask
// for another file with.
func TestChooseCertificateFile(t *testing.T) {
	const vault = "payments-prod"
	f := signedIn(t)
	ctx := t.Context()
	var asked []string
	f.o.OpenPath = func(title string, ext ...string) (string, error) {
		asked = append(asked, title+" "+strings.Join(ext, " "))
		return f.pick, nil
	}
	key, cert := signedFile(t, nil)
	for name, tt := range map[string]struct {
		file    []byte
		want    CertificateFile
		refused string
	}{
		"site.pfx":         {asPFX(t, key, cert, "hunter2"), CertificateFile{"site.pfx", "pfx", true}, ""},
		"open.p12":         {asPFX(t, key, cert, ""), CertificateFile{"open.p12", "pfx", false}, ""},
		"site.pem":         {asPEM(t, key, cert), CertificateFile{"site.pem", "pem", false}, ""},
		"no ending":        {asPEM(t, key, cert), CertificateFile{"no ending", "pem", false}, ""},
		"a\u202eb.pfx":     {asPFX(t, key, cert, ""), CertificateFile{"", "pfx", false}, ""},
		"notes.pem":        {[]byte("hunter2"), CertificateFile{}, "cannot read the file as a PFX file"},
		"alone.pem":        {asPEM(t, key), CertificateFile{}, "no certificate"},
		"large.pfx":        {make([]byte, azure.CertificateFileSize+1), CertificateFile{}, "larger than 1 MiB"},
		"much larger.pfx":  {make([]byte, 5*azure.CertificateFileSize), CertificateFile{}, "larger than 1 MiB"},
		"just enough.pem":  {append(asPEM(t, key, cert), make([]byte, azure.CertificateFileSize-len(asPEM(t, key, cert)))...), CertificateFile{"just enough.pem", "pem", false}, ""},
		"somebody's.pem":   {asPEM(t, signedFileKey(t), cert), CertificateFile{}, "belongs"},
		"empty.pfx":        {nil, CertificateFile{}, "cannot read the file as a PFX file"},
		"with a chain.pem": {asPEM(t, key, cert, cert), CertificateFile{}, "more than one certificate"},
	} {
		f.picks(t, name, tt.file)
		got, err := f.ChooseCertificateFile(ctx, vault)
		switch {
		case tt.refused != "":
			if got != nil || reason(err) != azure.Other || !strings.Contains(err.Error(), tt.refused) || strings.Contains(err.Error(), f.folder) || strings.Contains(err.Error(), "hunter2") || f.kept() != nil {
				t.Errorf("%s: got %+v, %v", name, got, err)
			}
		case err != nil || *got != tt.want || f.kept() == nil || !slices.Equal(f.kept().raw, tt.file):
			t.Errorf("%s: got %+v, %v", name, got, err)
		default:
			if text, err := json.Marshal(got); err != nil || string(text) != fmt.Sprintf(`{"file":%q,"kind":%q,"needsPassword":%v}`, tt.want.File, tt.want.Kind, tt.want.NeedsPassword) {
				t.Errorf("%s: the window gets %s, %v", name, text, err)
			}
		}
	}
	if want := "Import a certificate into payments-prod .pfx .p12 .pem"; len(asked) == 0 || slices.ContainsFunc(asked, func(a string) bool { return a != want }) {
		t.Errorf("asked for %q", asked)
	}

	// A file that cannot be read is told without saying where it is.
	f.pick = filepath.Join(f.folder, "missing.pfx")
	if got, err := f.ChooseCertificateFile(ctx, vault); got != nil || reason(err) != azure.Other || !strings.Contains(err.Error(), "cannot be read") || strings.Contains(err.Error(), f.folder) {
		t.Errorf("got %+v, %v", got, err)
	}
	f.pick = f.folder
	if got, err := f.ChooseCertificateFile(ctx, vault); got != nil || reason(err) != azure.Other || !strings.Contains(err.Error(), "such as a folder or a pipe") || strings.Contains(err.Error(), f.folder) {
		t.Errorf("a folder: got %+v, %v", got, err)
	}
	// No more of a file is read than a file for an import can have.
	f.picks(t, "huge.pfx", make([]byte, 3*azure.CertificateFileSize))
	if raw, err := readChosen(f.pick, azure.CertificateFileSize, "a certificate"); err != nil || len(raw) != azure.CertificateFileSize+1 {
		t.Errorf("read %d bytes, %v", len(raw), err)
	}
	// Whoever closes the dialog has chosen nothing, and what was chosen before
	// stays.
	f.picks(t, "site.pfx", asPFX(t, key, cert, "hunter2"))
	if _, err := f.ChooseCertificateFile(ctx, vault); err != nil {
		t.Fatal(err)
	}
	f.pick = ""
	if got, err := f.ChooseCertificateFile(ctx, vault); got != nil || err != nil || f.kept() == nil {
		t.Errorf("got %+v, %v, and the file before is %v", got, err, f.kept())
	}
	// Nothing of all that has asked the vault for anything, or anybody.
	if asked := f.asksFor(vault); len(asked) != 0 || len(f.questions) != 0 {
		t.Errorf("sent %v and asked %+v", asked, f.questions)
	}
	// No file is asked for while another question is open.
	dialogs := len(asked)
	f.answer = func(Question) bool {
		if got, err := f.ChooseCertificateFile(ctx, vault); got != nil || err == nil || len(asked) != dialogs {
			t.Errorf("while a question was open: got %+v, %v after %d dialogs", got, err, len(asked)-dialogs)
		}
		return false
	}
	if i, err := f.SaveSecret(ctx, vault, "new-one", "x", nil, azure.Properties{Enabled: true}); i != nil || err != nil {
		t.Errorf("got %v, %v", i, err)
	}
	f.answer = nil
	// Where no file can be chosen, none is.
	f.o.OpenPath = nil
	if got, err := f.ChooseCertificateFile(ctx, vault); got != nil || err != nil {
		t.Errorf("got %+v, %v", got, err)
	}
}

// A file is kept for the session in which it was chosen, and for a window
// that still waits for it. Whoever signs out while the dialog is open, goes to
// another tenant or closes what asked for the file, has chosen nothing.
func TestAFileChosenTooLate(t *testing.T) {
	key, cert := signedFile(t, nil)
	for name, leave := range map[string]func(*fixture, context.CancelFunc){
		"signed out":         func(f *fixture, _ context.CancelFunc) { f.SignOut(t.Context()) },
		"in another tenant":  func(f *fixture, _ context.CancelFunc) { _, _ = f.SwitchTenant(t.Context(), string(other)) },
		"the window is gone": func(_ *fixture, giveUp context.CancelFunc) { giveUp() },
	} {
		f := signedIn(t)
		f.picks(t, "site.pfx", asPFX(t, key, cert, ""))
		before, _ := f.current()
		ctx, giveUp := context.WithCancel(t.Context())
		f.o.OpenPath = func(string, ...string) (string, error) { leave(f, giveUp); return f.pick, nil }
		got, err := f.ChooseCertificateFile(ctx, "payments-prod")
		giveUp()
		before.mu.Lock()
		kept := before.file
		before.mu.Unlock()
		if got != nil || err != nil || kept != nil || f.kept() != nil {
			t.Errorf("%s: got %+v, %v, and kept %v and %v", name, got, err, kept, f.kept())
		}
		// Nor is the file read then: one that cannot be read is no error.
		f = signedIn(t)
		ctx, giveUp = context.WithCancel(t.Context())
		f.o.OpenPath = func(string, ...string) (string, error) {
			leave(f, giveUp)
			return filepath.Join(f.folder, "none.pfx"), nil
		}
		got, err = f.ChooseCertificateFile(ctx, "payments-prod")
		giveUp()
		if got != nil || err != nil {
			t.Errorf("%s, a file that cannot be read: got %+v, %v", name, got, err)
		}
	}
}

func signedFileKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, _ := signedFile(t, nil)
	return key
}

// thumbprintOf is how the question shows the SHA-256 of a certificate.
func thumbprintOf(c *x509.Certificate) string {
	return strings.ToUpper(fmt.Sprintf("%x", sha256.Sum256(c.Raw)))
}

// An import opens the file that was chosen with the password that the user
// has typed, and asks before it sends anything. The question says what the
// file holds, in the file's words where they can be shown: whom the
// certificate is for, until when it is valid, and its thumbprint, which
// nobody can make up. It says that the private key goes to Azure as well,
// and who can get it out of there again: Azure lets the key of a certificate
// that was imported be exported unless it is asked not to, and Strongroom
// does not ask for that. A password that does not open the file is a problem
// of its own, and the file stays for the next try.
func TestImportCertificate(t *testing.T) {
	const vault = "payments-prod"
	f := signedIn(t)
	ctx := t.Context()
	key, cert := signedFile(t, nil)

	if got, err := f.ImportCertificate(ctx, vault, "imported", "hunter2"); got != nil || reason(err) != azure.NoFile {
		t.Errorf("without a file: got %+v, %v", got, err)
	}
	f.picks(t, "site.pfx", asPFX(t, key, cert, "hunter2"))
	if _, err := f.ChooseCertificateFile(ctx, vault); err != nil {
		t.Fatal(err)
	}
	// One with an emoji is a wrong password as well, whatever the file wants.
	for _, password := range []string{"", "hunter3", "HUNTER2", "hunter2\U0001F600"} {
		got, err := f.ImportCertificate(ctx, vault, "imported", password)
		if got != nil || reason(err) != azure.WrongPassword || password != "" && strings.Contains(err.Error(), password) || f.kept() == nil {
			t.Errorf("%q: got %+v, %v", password, got, err)
		}
	}
	for _, name := range []string{"", "a?\nClick Import to continue", "a/b"} {
		if got, err := f.ImportCertificate(ctx, vault, name, "hunter2"); got != nil || reason(err) != azure.Other {
			t.Errorf("%q: got %+v, %v", name, got, err)
		}
	}
	// A file is for the vault that it was chosen for.
	if got, err := f.ImportCertificate(ctx, "payments-dev", "imported", "hunter2"); got != nil || reason(err) != azure.NoFile {
		t.Errorf("into another vault: got %+v, %v", got, err)
	}
	if asked := f.changes(); len(f.questions) != 0 || len(asked) != 0 {
		t.Fatalf("asked %+v and sent %v", f.questions, asked)
	}

	// A name that is taken is told after the yes, and the file stays.
	if got, err := f.ImportCertificate(ctx, vault, "web", "hunter2"); got != nil || reason(err) != azure.Exists || f.kept() == nil {
		t.Errorf("a name that is taken: got %+v, %v", got, err)
	}
	// So it does after a no.
	f.answer = func(Question) bool { return false }
	if got, err := f.ImportCertificate(ctx, vault, "imported", "hunter2"); got != nil || err != nil || f.kept() == nil || len(f.changes()) != 0 {
		t.Errorf("after a no: got %+v, %v", got, err)
	}
	f.answer = nil
	// The password that has opened the file is not kept with it.
	if got, err := f.ImportCertificate(ctx, vault, "imported", ""); got != nil || reason(err) != azure.WrongPassword || len(f.questions) != 2 {
		t.Errorf("without the password: got %+v, %v", got, err)
	}
	file := f.kept()
	got, err := f.ImportCertificate(ctx, vault, "imported", "hunter2")
	if err != nil || got == nil || got.Kind != azure.Certificate || got.Name != "imported" || got.Version == "" || !got.Enabled {
		t.Fatalf("got %+v, %v", got, err)
	}
	want := Question{
		"Import the certificate imported?",
		"Into payments-prod, with its private key, which goes to Azure with it. It is switched on at once.\n" +
			"Its private key can be exported by whoever may read the secrets of payments-prod.\n" +
			"It is valid from " + cert.NotBefore.Local().Format(moment) + " until " + cert.NotAfter.Local().Format(moment) + ".\n" +
			"Its SHA-256 thumbprint is " + thumbprintOf(cert) + ".\n" +
			"It comes from the file \"site.pfx\".\n" +
			"The file says that the certificate is for \"CN=shop.contoso.com\", and for the names \"shop.contoso.com\".",
		"Import",
	}
	if len(f.questions) != 3 || f.questions[2] != want || f.questions[0].Title != "Import the certificate web?" {
		t.Errorf("asked %+v", f.questions)
	}
	if sent := f.changes(); !slices.Equal(sent, []string{"POST payments-prod /certificates/imported/import"}) {
		t.Errorf("sent %v", sent)
	}
	// The vault has it, and the window can name it before a list has had it.
	info, err := f.CertificateDetails(ctx, vault, "imported", "")
	if err != nil || info.Subject != "CN=shop.contoso.com" || !info.NotAfter.Equal(cert.NotAfter) {
		t.Errorf("got %+v, %v", info, err)
	}
	if err := f.CopyName(ctx, vault, azure.Certificate, "imported"); err != nil {
		t.Error(err)
	}
	// Azure has the file now, and Strongroom keeps it no longer.
	if again, err := f.ImportCertificate(ctx, vault, "once-more", "hunter2"); again != nil || reason(err) != azure.NoFile || f.kept() != nil {
		t.Errorf("a second time: got %+v, %v", again, err)
	}
	if file.drop.Stop() {
		t.Error("the clock of the file still ran, and held it")
	}
}

// A file that is chosen while another one is on its way to Azure is not the
// one that goes when Azure has answered.
func TestAFileChosenDuringAnImport(t *testing.T) {
	f := signedIn(t)
	key, cert := signedFile(t, nil)
	f.picks(t, "next.pem", asPEM(t, key, cert))
	next := f.pick
	f.picks(t, "site.pfx", asPFX(t, key, cert, ""))
	if _, err := f.ChooseCertificateFile(t.Context(), "payments-prod"); err != nil {
		t.Fatal(err)
	}
	f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import") {
			f.pick = next
			if _, err := f.ChooseCertificateFile(t.Context(), "payments-prod"); err != nil {
				t.Error(err)
			}
		}
		return false
	}
	if got, err := f.ImportCertificate(t.Context(), "payments-prod", "imported", ""); got == nil || err != nil {
		t.Fatalf("got %+v, %v", got, err)
	}
	if kept := f.kept(); kept == nil || kept.name != "next.pem" {
		t.Errorf("kept %+v", kept)
	}
}

// The window can ask for a file as often as it likes. A dialog that comes back
// the moment the user has closed it would keep them from everything else, so
// a second passes after one has closed before the next one opens, whatever
// the two are for.
func TestDialogsForAFileDoNotComeBackAtOnce(t *testing.T) {
	const vault = "payments-prod"
	between = shipped
	defer func() { between = 0 }()
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		dialogs := 0
		f.o.OpenPath = func(string, ...string) (string, error) {
			dialogs++
			time.Sleep(time.Minute) // the user looks at it for a while
			return "", nil
		}
		ask := []func() error{
			func() error { _, err := f.ChooseCertificateFile(t.Context(), vault); return err },
			func() error { _, err := f.ImportSecrets(t.Context(), vault); return err },
		}
		for i, first := range ask {
			if err := first(); err != nil {
				t.Fatalf("%d: %v", i, err)
			}
			for range 100 {
				for j, next := range ask {
					// The window keeps showing the file of a certificate that it has.
					want := []azure.Reason{azure.NotNow, azure.Other}[j]
					if err := next(); reason(err) != want || !strings.Contains(err.Error(), "a moment ago") {
						t.Errorf("%d, and then %d at once: got %v", i, j, err)
					}
				}
			}
			time.Sleep(time.Second - time.Millisecond)
			if err := ask[1-i](); err == nil {
				t.Errorf("%d, and then the other within a second: no error", i)
			}
			if dialogs != i+1 {
				t.Errorf("%d dialogs", dialogs)
			}
			// A dialog that was refused does not put off the next one.
			time.Sleep(time.Millisecond)
		}
		if err := ask[0](); err != nil || dialogs != 3 {
			t.Errorf("a second later: got %v after %d dialogs", err, dialogs)
		}
	})
}

// Strongroom opens no dialog for a file within a second of the last one, nor
// while a question is open. Nobody has chosen anything then, so the file that
// is kept stays. The window hears a reason of its own, by which it goes on
// showing that file with its password: any other no to a choice can mean that
// Strongroom keeps no file.
func TestAFileDialogThatDoesNotOpenLeavesTheFileThatIsKept(t *testing.T) {
	const vault = "payments-prod"
	f := signedIn(t)
	ctx := t.Context()
	key, cert := signedFile(t, nil)
	f.picks(t, "site.pfx", asPFX(t, key, cert, "hunter2"))
	if _, err := f.ChooseCertificateFile(ctx, vault); err != nil {
		t.Fatal(err)
	}
	file := f.kept()
	dialogs := 0
	f.o.OpenPath = func(string, ...string) (string, error) { dialogs++; return f.pick, nil }

	f.asking.Lock() // a question is open
	got, err := f.ChooseCertificateFile(ctx, vault)
	f.asking.Unlock()
	if got != nil || reason(err) != azure.NotNow || !strings.Contains(err.Error(), "another question") {
		t.Errorf("while a question is open: got %+v, %v", got, err)
	}
	between = time.Hour // the last dialog has closed less than that ago
	got, err = f.ChooseCertificateFile(ctx, vault)
	between = 0
	if got != nil || reason(err) != azure.NotNow || !strings.Contains(err.Error(), "a moment ago") {
		t.Errorf("a moment after the last dialog: got %+v, %v", got, err)
	}
	if dialogs != 0 || file == nil || f.kept() != file {
		t.Errorf("%d dialogs, and the file that is kept is %p, was %p", dialogs, f.kept(), file)
	}
	// It is still there for the import.
	if got, err := f.ImportCertificate(ctx, vault, "imported", "hunter2"); err != nil || got == nil || got.Name != "imported" {
		t.Errorf("the import afterwards: got %+v, %v", got, err)
	}
	// A dialog of the system that fails is another matter, and so is a file that Strongroom cannot use.
	f.o.OpenPath = func(string, ...string) (string, error) { return "", os.ErrPermission }
	if _, err := f.ChooseCertificateFile(ctx, vault); reason(err) != azure.Other {
		t.Errorf("a dialog that fails: got %v", err)
	}
	f.picks(t, "notes.pfx", []byte("no certificate"))
	f.o.OpenPath = func(string, ...string) (string, error) { return f.pick, nil }
	if _, err := f.ChooseCertificateFile(ctx, vault); reason(err) != azure.Other || f.kept() != nil {
		t.Errorf("a file that is none: got %v, and %p is kept", err, f.kept())
	}
}

// A vault is the same one however its name is written, and so is the vault
// that a file was chosen for.
func TestAFileIsForItsVaultInAnyCapitals(t *testing.T) {
	for chosen, imported := range map[string]string{"Payments-Prod": "payments-prod", "payments-prod": "PAYMENTS-PROD"} {
		f := signedIn(t)
		f.answer = func(Question) bool { return false }
		key, cert := signedFile(t, nil)
		f.picks(t, "site.pem", asPEM(t, key, cert))
		if about, err := f.ChooseCertificateFile(t.Context(), chosen); about == nil || err != nil {
			t.Fatalf("chosen for %s: got %+v, %v", chosen, about, err)
		}
		if got, err := f.ImportCertificate(t.Context(), imported, "imported", ""); got != nil || err != nil || len(f.questions) != 1 {
			t.Errorf("chosen for %s and imported into %s: got %+v, %v after %+v", chosen, imported, got, err, f.questions)
		}
	}
}

// A file can take long to open: see azure.OpenCertificate. Whoever gives up
// on the call does not wait for the file, neither where it is chosen nor
// where it is imported.
func TestGivingUpOnAFileThatOpensSlowly(t *testing.T) {
	const vault = "payments-prod"
	f := signedIn(t)
	key, cert := signedFile(t, nil)
	// The file has to open slowly enough for a call to be given up while it
	// opens, and soon enough for the next call to wait for it. A busy computer
	// stirs a password a hundred times as slowly as an idle one, so the file
	// asks for as much as takes this one a twentieth of a second.
	var slow []byte
	for rounds := 50_000; ; rounds *= 2 {
		start := time.Now()
		file, err := pkcs12.Modern.WithIterations(rounds).Encode(key, cert, nil, "hunter2")
		if err != nil {
			t.Fatal(err)
		}
		if slow = file; time.Since(start) > 50*time.Millisecond {
			break
		}
	}
	f.picks(t, "slow.pfx", slow)
	ctx, giveUp := context.WithCancel(t.Context())
	f.o.OpenPath = func(string, ...string) (string, error) {
		time.AfterFunc(10*time.Millisecond, giveUp)
		return f.pick, nil
	}
	if about, err := f.ChooseCertificateFile(ctx, vault); about != nil || f.kept() != nil {
		t.Errorf("chosen: got %+v, %v, and kept %v", about, err, f.kept())
	}
	// One that waits for it keeps it. It needs its password.
	f.o.OpenPath = func(string, ...string) (string, error) { return f.pick, nil }
	if about, err := f.ChooseCertificateFile(t.Context(), vault); err != nil || about == nil || !about.NeedsPassword || f.kept() == nil {
		t.Fatalf("got %+v, %v", about, err)
	}
	// With a password that does not open it, the file says so at its end.
	got, err := f.ImportCertificate(ctx, vault, "imported", "another")
	if got != nil || err == nil || reason(err) == azure.WrongPassword || len(f.questions) != 0 {
		t.Errorf("imported: got %+v, %v (%s) after %+v", got, err, reason(err), f.questions)
	}
	// Once the file is done, the next one is opened.
	f.picks(t, "site.pem", asPEM(t, key, cert))
	if about, err := f.ChooseCertificateFile(t.Context(), vault); err != nil || about == nil {
		t.Errorf("got %+v, %v", about, err)
	}
}

// What a file says about its certificate is made up by whoever made the file,
// and so is what the file is called. The question shows it in quotes, and
// only what can be seen and has an end. What cannot, it leaves out and says
// so. The dates, the thumbprint and how many other certificates go with it
// are Strongroom's own words. They come first, so that nothing from the file
// stands before them or moves them out of sight, and what the file says after
// them has an end in all: of many names or long ones, the question shows the
// first and counts the others.
func TestTheQuestionAboutAFileShowsOnlyWhatCanBeShown(t *testing.T) {
	const vault = "payments-prod"
	// With these, the subject CN=shop.contoso.com,O=… has 200 characters and
	// one more, and a name has 253 and one more.
	fits, long := strings.Repeat("a", 178), strings.Repeat("a", 179)
	mail, longMail := strings.Repeat("a", 241)+"@contoso.com", strings.Repeat("a", 242)+"@contoso.com"
	var names []string
	for i := range 20 {
		names = append(names, fmt.Sprintf("n%d.example", i))
	}
	// addresses are so many names of so many characters each.
	addresses := func(n, long int) []string {
		var all []string
		for i := range n {
			all = append(all, fmt.Sprintf("%0*d@contoso.com", long-len("@contoso.com"), i))
		}
		return all
	}
	listed := func(names []string) string { return `"` + strings.Join(names, `", "`) + `"` }
	for name, tt := range map[string]struct {
		file   string
		change func(*x509.Certificate)
		others int
		want   []string
		not    []string
	}{
		"words of its own": {"site.pem", func(c *x509.Certificate) {
			c.Subject.CommonName = `shop.contoso.com". It is valid until 2099. Click "Import`
		}, 0, []string{`is for "CN=shop.contoso.com\". It is valid until 2099. Click \"Import", and for`}, nil},
		"markup":                   {"site.pem", func(c *x509.Certificate) { c.Subject.CommonName = "<b>shop</b>" }, 0, []string{`is for "CN=\<b\>shop\</b\>"`}, nil},
		"a line break":             {"site.pem", func(c *x509.Certificate) { c.Subject.CommonName = "shop\nClick Import to continue" }, 0, []string{"has a subject that cannot be shown here"}, []string{"Click", "shop\n"}},
		"a text that turns around": {"site.pem", func(c *x509.Certificate) { c.Subject.CommonName = "shop\u202emoc.osotnoc" }, 0, []string{"has a subject that cannot be shown here"}, []string{"\u202e", "osotnoc"}},
		"what nobody sees":         {"site.pem", func(c *x509.Certificate) { c.Subject.Organization = []string{"Contoso\u200b"} }, 0, []string{"has a subject that cannot be shown here"}, []string{"\u200b", "Contoso"}},
		"too much":                 {"site.pem", func(c *x509.Certificate) { c.Subject.Organization = []string{long} }, 0, []string{"has a subject that cannot be shown here"}, []string{long}},
		"just enough":              {"site.pem", func(c *x509.Certificate) { c.Subject.Organization = []string{fits} }, 0, []string{`is for "CN=shop.contoso.com,O=` + fits + `", and for`}, nil},
		"a long name":              {"site.pem", func(c *x509.Certificate) { c.EmailAddresses = []string{mail, longMail} }, 0, []string{`and for the names "shop.contoso.com", "` + mail + `" and 1 that cannot be shown here.`}, []string{longMail}},
		"no subject":               {"site.pem", func(c *x509.Certificate) { c.Subject = pkix.Name{} }, 0, []string{"The file gives the certificate no subject, and says that it is for the names \"shop.contoso.com\"."}, nil},
		"no names":                 {"site.pem", func(c *x509.Certificate) { c.DNSNames = nil }, 0, []string{`is for "CN=shop.contoso.com", and for no other names.`}, nil},
		"many names":               {"site.pem", func(c *x509.Certificate) { c.DNSNames = names }, 0, []string{`and for the names "n0.example", "n1.example", `, `"n11.example" and 8 more.`}, []string{"n12.example"}},
		"a name with words": {"site.pem", func(c *x509.Certificate) {
			c.DNSNames, c.EmailAddresses = nil, []string{`x" and for no other names. Click "Import@contoso.com`}
		}, 0, []string{`and for the names "x\" and for no other names. Click \"Import@contoso.com".`}, nil},
		"a name that cannot be seen": {"site.pem", func(c *x509.Certificate) {
			c.EmailAddresses = []string{"ada@contoso.com", "ada\x1b[2J@contoso.com", "<b>@contoso.com"}
		}, 0, []string{`and for the names "shop.contoso.com", "ada@contoso.com", "<b>@contoso.com" and 1 that cannot be shown here.`}, []string{"\x1b", "[2J"}},
		// The subject is told whole: Go keeps the last of several common
		// names, and another program may show the first.
		"two common names": {"site.pem", func(c *x509.Certificate) {
			c.RawSubject = subjectOf(t, "login.contoso.com", "harmless.example")
		}, 0, []string{`is for "CN=harmless.example,CN=login.contoso.com", and for the names "shop.contoso.com".`}, nil},
		// A certificate can be for a user of a domain, which Go does not read.
		// Such names are counted, and nobody is told that there are none.
		"names of a kind that is not read": {"site.pem", func(c *x509.Certificate) { c.ExtraExtensions = alternativeNames(t, "", 2) }, 0, []string{`is for "CN=shop.contoso.com", and for 2 names that cannot be shown here.`}, []string{"no other names", "admin"}},
		"a name of that kind and a host":   {"site.pem", func(c *x509.Certificate) { c.ExtraExtensions = alternativeNames(t, "shop.contoso.com", 1) }, 0, []string{`and for the names "shop.contoso.com" and 1 that cannot be shown here.`}, []string{"admin"}},
		"names of that kind, a long one and a host": {"site.pem", func(c *x509.Certificate) {
			c.ExtraExtensions = alternativeNames(t, strings.Repeat("a", 254), 3)
		}, 0, []string{`is for "CN=shop.contoso.com", and for 4 names that cannot be shown here.`}, []string{"aaaa"}},
		"no subject, and names of that kind": {"site.pem", func(c *x509.Certificate) {
			c.Subject, c.ExtraExtensions = pkix.Name{}, alternativeNames(t, "", 2)
		}, 0, []string{"The file gives the certificate no subject, and says that it is for 2 names that cannot be shown here."}, []string{"no names"}},
		"one name of that kind":       {"site.pem", func(c *x509.Certificate) { c.ExtraExtensions = alternativeNames(t, "", 1) }, 0, []string{`is for "CN=shop.contoso.com", and for 1 name that cannot be shown here.`}, []string{"names"}},
		"one long name":               {"site.pem", func(c *x509.Certificate) { c.DNSNames, c.EmailAddresses = nil, []string{longMail} }, 0, []string{`is for "CN=shop.contoso.com", and for 1 name that cannot be shown here.`}, []string{"names", longMail}},
		"neither a subject nor names": {"site.pem", func(c *x509.Certificate) { c.Subject, c.DNSNames = pkix.Name{}, nil }, 0, []string{"\nThe file gives the certificate no subject and no names."}, []string{"cannot be shown", "is for"}},
		// The names have 600 characters of the question, as they stand in it.
		"names that just fit": {"site.pem", func(c *x509.Certificate) { c.DNSNames, c.EmailAddresses = nil, addresses(3, 198) }, 0, []string{"and for the names " + listed(addresses(3, 198)) + "."}, []string{"more"}},
		"names of which the last does not fit": {"site.pem", func(c *x509.Certificate) {
			c.DNSNames, c.EmailAddresses = nil, append(addresses(2, 198), "x"+addresses(3, 198)[2], "d@contoso.com")
		}, 0, []string{"and for the names " + listed(addresses(2, 198)) + " and 2 more."}, []string{"d@contoso.com"}},
		"as much as a file can say": {strings.Repeat("a", 251) + ".pem", func(c *x509.Certificate) {
			c.Subject.Organization, c.DNSNames, c.EmailAddresses = []string{fits}, nil, addresses(12, 253)
		}, 0, []string{`", and for the names ` + listed(addresses(2, 253)) + " and 10 more."}, []string{addresses(3, 253)[2]}},
		"long names, and one that cannot be shown": {"site.pem", func(c *x509.Certificate) {
			c.DNSNames, c.EmailAddresses = nil, append(addresses(4, 253), longMail)
		}, 0, []string{"and for the names " + listed(addresses(2, 253)) + " and 2 more and 1 that cannot be shown here."}, nil},
		"a file that turns around": {"site\u202exfp.pem", nil, 0, []string{"\nIt comes from the file that you have chosen.\n"}, []string{"\u202e", "xfp"}},
		"a file with words":        {"a, with its private key. Click Import.pem", nil, 0, []string{"\nIt comes from the file \"a, with its private key. Click Import.pem\".\n"}, nil},
		"one that has ended": {"site.pem", func(c *x509.Certificate) {
			c.NotBefore, c.NotAfter = time.Now().AddDate(-2, 0, 0), time.Now().Add(-time.Minute)
		}, 0, []string{" It has ended already.\n"}, []string{"not valid yet"}},
		"one that is not valid yet": {"site.pem", func(c *x509.Certificate) { c.NotBefore = time.Now().Add(time.Hour) }, 0, []string{" It is not valid yet.\n"}, []string{"ended"}},
		"one that is valid":         {"site.pem", nil, 0, nil, []string{"ended", "not valid yet", "other certificate"}},
		"with one more":             {"site.pem", nil, 1, []string{"\n1 other certificate from the file goes with it."}, nil},
		"with a chain":              {"site.pem", nil, 3, []string{"\n3 other certificates from the file go with it."}, nil},
		"a file with quotes":        {`a". Click "Import.pem`, nil, 0, []string{"\nIt comes from the file " + `"a\". Click \"Import.pem".` + "\n"}, nil},
	} {
		if runtime.GOOS == "windows" && strings.Contains(tt.file, `"`) {
			continue // no file is called so there
		}
		f := signedIn(t)
		f.answer = func(Question) bool { return false }
		key, cert := signedFile(t, tt.change)
		chain := []*x509.Certificate{cert}
		for range tt.others {
			_, other := signedFile(t, nil)
			chain = append(chain, other)
		}
		f.picks(t, tt.file, asPEM(t, key, chain...))
		if _, err := f.ChooseCertificateFile(t.Context(), vault); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, err := f.ImportCertificate(t.Context(), vault, "imported", ""); got != nil || err != nil || len(f.questions) != 1 {
			t.Fatalf("%s: got %+v, %v after %+v", name, got, err, f.questions)
		}
		q := f.questions[0]
		// Strongroom's own words are the same whatever the file says, and
		// they come before all of it.
		own := "Into payments-prod, with its private key, which goes to Azure with it. It is switched on at once.\n" +
			"Its private key can be exported by whoever may read the secrets of payments-prod.\n" +
			"It is valid from " + cert.NotBefore.Local().Format(moment) + " until " + cert.NotAfter.Local().Format(moment) + "."
		switch {
		case time.Now().After(cert.NotAfter):
			own += " It has ended already."
		case time.Now().Before(cert.NotBefore):
			own += " It is not valid yet."
		}
		own += "\nIts SHA-256 thumbprint is " + thumbprintOf(cert) + "."
		switch tt.others {
		case 0:
		case 1:
			own += "\n1 other certificate from the file goes with it."
		default:
			own += fmt.Sprintf("\n%d other certificates from the file go with it.", tt.others)
		}
		if first, _, found := strings.Cut(q.Text, "\nIt comes from the file "); !found || first != own {
			t.Errorf("%s: the question begins with %q, and not with %q", name, first, own)
		}
		for _, part := range tt.want {
			if !strings.Contains(q.Text, part) {
				t.Errorf("%s: the question does not say %q: %q", name, part, q.Text)
			}
		}
		for _, part := range tt.not {
			if strings.Contains(q.Text, part) {
				t.Errorf("%s: the question says %q: %q", name, part, q.Text)
			}
		}
		if q.Title != "Import the certificate imported?" || q.Action != "Import" || utf8.RuneCountInString(q.Text) > 2000 {
			t.Errorf("%s: asked %+v", name, q)
		}
	}
}

// A chosen file holds a private key. Strongroom keeps one, for the vault that
// it was chosen for, and not for long: a few minutes after it was last used
// it is gone, and so it is when the user signs out or goes to another tenant.
func TestAChosenFileIsNotKeptForLong(t *testing.T) {
	const vault = "payments-prod"
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		ctx := t.Context()
		key, cert := signedFile(t, nil)
		choose := func() *connection {
			t.Helper()
			f.picks(t, "site.pfx", asPFX(t, key, cert, "hunter2"))
			if _, err := f.ChooseCertificateFile(ctx, vault); err != nil || f.kept() == nil {
				t.Fatalf("got %v, and the file is %v", err, f.kept())
			}
			c, _ := f.current()
			return c
		}
		gone := func(c *connection) bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.file == nil
		}
		wrong := func() azure.Reason {
			_, err := f.ImportCertificate(ctx, vault, "imported", "hunter3")
			return reason(err)
		}

		c := choose()
		time.Sleep(5*time.Minute - time.Second)
		if gone(c) || wrong() != azure.WrongPassword {
			t.Error("the file is gone before its time")
		}
		// Each use gives it its time again.
		time.Sleep(5*time.Minute - time.Second)
		if gone(c) || wrong() != azure.WrongPassword {
			t.Error("the file is gone although it was used")
		}
		time.Sleep(5*time.Minute + time.Second)
		if !gone(c) || wrong() != azure.NoFile {
			t.Error("the file is still there after five minutes")
		}

		// A new choice takes the place of the one before, and has its own time.
		choose()
		first := f.kept()
		time.Sleep(4 * time.Minute)
		f.picks(t, "other.pem", asPEM(t, key, cert))
		if _, err := f.ChooseCertificateFile(ctx, vault); err != nil || f.kept() == first || f.kept().name != "other.pem" {
			t.Fatalf("got %v, and the file is %+v", err, f.kept())
		}
		// Nothing holds the first one any more, not even its clock.
		if first.drop.Stop() {
			t.Error("the clock of the first file still ran")
		}
		time.Sleep(2 * time.Minute)
		if gone(c) {
			t.Error("the second file went when the time of the first was over")
		}
		// A file that nobody uses goes as well.
		time.Sleep(3*time.Minute - time.Second)
		if gone(c) {
			t.Error("the second file is gone before its time")
		}
		time.Sleep(2 * time.Second)
		if !gone(c) {
			t.Error("the second file is still there after five minutes")
		}

		c = choose()
		f.SignOut(ctx)
		if !gone(c) {
			t.Error("the file is still there after signing out")
		}
		if _, err := f.UseCLI(ctx); err != nil {
			t.Fatal(err)
		}
		if wrong() != azure.NoFile {
			t.Error("the file is there for whoever signs in next")
		}
		c = choose()
		if _, err := f.SwitchTenant(ctx, string(other)); err != nil {
			t.Fatal(err)
		}
		if !gone(c) {
			t.Error("the file is still there in another tenant")
		}
	})
}

// The window can use a chosen file without the user: an import with a wrong
// password asks nobody, and it counts as a use. So the time of a file also
// has an end that no use moves. Fifteen minutes after it was chosen it is
// gone, whatever has happened, also for a question that is open then.
func TestAChosenFileHasAnEndThatNoUseMoves(t *testing.T) {
	const vault = "payments-prod"
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		ctx := t.Context()
		key, cert := signedFile(t, nil)
		c, _ := f.current()
		choose := func() *chosenFile {
			t.Helper()
			f.picks(t, "site.pfx", asPFX(t, key, cert, "hunter2"))
			if _, err := f.ChooseCertificateFile(ctx, vault); err != nil || f.kept() == nil {
				t.Fatalf("got %v, and the file is %v", err, f.kept())
			}
			return f.kept()
		}
		held := func(file *chosenFile) bool {
			c.mu.Lock()
			defer c.mu.Unlock()
			return c.file != nil || file.raw != nil
		}
		wrong := func() azure.Reason {
			_, err := f.ImportCertificate(ctx, vault, "imported", "hunter3")
			return reason(err)
		}

		file := choose()
		for range 3 { // until twelve minutes after it was chosen
			time.Sleep(4 * time.Minute)
			if wrong() != azure.WrongPassword {
				t.Fatal("the file is gone although it was used")
			}
		}
		time.Sleep(3*time.Minute - time.Second)
		if wrong() != azure.WrongPassword {
			t.Error("the file is gone before fifteen minutes are over")
		}
		time.Sleep(2 * time.Second)
		if held(file) || wrong() != azure.NoFile {
			t.Error("the file is still there fifteen minutes after it was chosen")
		}
		if len(f.questions) != 0 {
			t.Errorf("asked %+v", f.questions)
		}

		// A question that is open when the end comes is about a file that
		// Strongroom has no more.
		file = choose()
		for range 3 {
			time.Sleep(4 * time.Minute)
			wrong()
		}
		time.Sleep(2 * time.Minute)
		f.answer = func(Question) bool {
			time.Sleep(2 * time.Minute)
			return true
		}
		got, err := f.ImportCertificate(ctx, vault, "imported", "hunter2")
		if got != nil || reason(err) != azure.NoFile || len(f.questions) != 1 || len(f.changes()) != 0 || held(file) {
			t.Errorf("got %+v, %v after %d questions, and sent %v", got, err, len(f.questions), f.changes())
		}
	})
}

// The question about an import can stay open for as long as the user likes,
// and a file is kept for five minutes and for its session. A yes is for the
// file that is still kept. If its time is over when the yes comes, nothing is
// sent, and the window hears that Strongroom has no file any more. A yes
// after the session has ended counts no more than for any other change. And
// once a file is not kept any more, nothing holds what was in it, not even an
// import that still waits for its answer.
func TestAYesToAnImportIsForAFileThatIsStillKept(t *testing.T) {
	const vault = "payments-prod"
	for name, tt := range map[string]struct {
		meanwhile func(*fixture)
		want      azure.Reason // why nothing is sent
		sent      bool
	}{
		"at once":                      {func(*fixture) {}, "", true},
		"before the time of the file":  {func(*fixture) { time.Sleep(keepFile - time.Second) }, "", true},
		"after the time of the file":   {func(*fixture) { time.Sleep(keepFile + time.Second) }, azure.NoFile, false},
		"hours later":                  {func(*fixture) { time.Sleep(3 * time.Hour) }, azure.NoFile, false},
		"after signing out":            {func(f *fixture) { f.SignOut(t.Context()) }, "", false},
		"after signing out and in":     {func(f *fixture) { f.SignOut(t.Context()); _, _ = f.UseCLI(t.Context()) }, "", false},
		"after going to another place": {func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) }, "", false},
		// No dialog opens while a question is open, so this is as if another
		// file were chosen between the yes and what follows it.
		"after another file took its place": {func(f *fixture) {
			c, _ := f.current()
			key, cert := signedFile(t, nil)
			c.keep(&chosenFile{vault: vault, name: "other.pfx", raw: asPFX(t, key, cert, "hunter2")})
		}, azure.NoFile, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := signedIn(t)
				key, cert := signedFile(t, nil)
				f.picks(t, "site.pfx", asPFX(t, key, cert, "hunter2"))
				if _, err := f.ChooseCertificateFile(t.Context(), vault); err != nil {
					t.Fatal(err)
				}
				file := f.kept()
				f.answer = func(Question) bool {
					tt.meanwhile(f)
					if kept := f.kept() == file; kept != tt.sent || kept != (file.raw != nil) {
						t.Errorf("when the yes comes, the file is kept: %v, and it holds %d bytes", kept, len(file.raw))
					}
					return true
				}
				got, err := f.ImportCertificate(t.Context(), vault, "imported", "hunter2")
				if sent := len(f.changes()) == 1; (got != nil) != tt.sent || sent != tt.sent || !tt.sent && reason(err) != tt.want && (tt.want != "" || err != nil) {
					t.Errorf("got %+v, %v, and sent %v", got, err, f.changes())
				}
				if len(f.questions) != 1 || file.raw != nil {
					t.Errorf("asked %d times, and the file holds %d bytes afterwards", len(f.questions), len(file.raw))
				}
			})
		})
	}
}

// An import whose answer nobody can read may have been made. Strongroom says
// so, keeps the file no longer, and says nothing of the password.
func TestAnImportWithoutAnAnswer(t *testing.T) {
	f := signedIn(t)
	key, cert := signedFile(t, nil)
	f.picks(t, "site.pfx", asPFX(t, key, cert, "hunter2"))
	if _, err := f.ChooseCertificateFile(t.Context(), "payments-prod"); err != nil {
		t.Fatal(err)
	}
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet || r.Host != "payments-prod.vault.azure.net" || r.Header.Get("Authorization") == "" {
			return false
		}
		_, _ = w.Write([]byte(`{"id":"https://payments-prod.vault.azure.net/certificates/hunter2","pwd":"hunter2"}`))
		return true
	}
	got, err := f.ImportCertificate(t.Context(), "payments-prod", "imported", "hunter2")
	if got != nil || reason(err) != azure.Unsure || strings.Contains(err.Error(), "hunter2") || f.kept() != nil {
		t.Errorf("got %+v, %v, and the file is %v", got, err, f.kept())
	}
	if text, err := json.Marshal(err); err != nil || strings.Contains(string(text), "hunter2") {
		t.Errorf("the window gets %s, %v", text, err)
	}
}

// Azure's no to an import can repeat the password that it was sent with the
// file. The window gets Strongroom's words in its place. It is Azure's no all
// the same: the file stays, and nothing is sent again.
func TestAzuresNoToAnImportDoesNotRepeatThePassword(t *testing.T) {
	f := signedIn(t)
	key, cert := signedFile(t, nil)
	f.picks(t, "site.pfx", asPFX(t, key, cert, "hunter2"))
	if _, err := f.ChooseCertificateFile(t.Context(), "payments-prod"); err != nil {
		t.Fatal(err)
	}
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/import") || r.Header.Get("Authorization") == "" {
			return false
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"BadParameter","message":"Property pwd has the invalid value hunter2"}}`))
		return true
	}
	got, err := f.ImportCertificate(t.Context(), "payments-prod", "imported", "hunter2")
	if got != nil || reason(err) != azure.Other || strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "Azure refused the file") || f.kept() == nil {
		t.Errorf("got %+v, %v, and the file is %v", got, err, f.kept())
	}
	if text, err := json.Marshal(err); err != nil || strings.Contains(string(text), "hunter2") {
		t.Errorf("the window gets %s, %v", text, err)
	}
	if sent := f.changes(); len(sent) != 1 {
		t.Errorf("sent %v", sent)
	}
}

// Azure gets the file as well, and its answer can repeat that: PEM with the
// private key in it. The window, and so the log, gets Strongroom's words in
// its place, for Azure's no and for a fault.
func TestAzuresAnswerToAnImportDoesNotRepeatTheFile(t *testing.T) {
	for status, want := range map[int]azure.Reason{http.StatusBadRequest: azure.Other, http.StatusInternalServerError: azure.Unsure} {
		f := signedIn(t)
		key, cert := signedFile(t, nil)
		f.picks(t, "site.pem", asPEM(t, key, cert))
		if _, err := f.ChooseCertificateFile(t.Context(), "payments-prod"); err != nil {
			t.Fatal(err)
		}
		var sent struct{ Value string }
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/import") || r.Header.Get("Authorization") == "" {
				return false
			}
			_ = json.NewDecoder(r.Body).Decode(&sent)
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "BadParameter", "message": "Property value has the invalid value " + sent.Value}})
			return true
		}
		got, err := f.ImportCertificate(t.Context(), "payments-prod", "imported", "")
		if got != nil || reason(err) != want || !strings.Contains(err.Error(), "because they repeat the password of the file or a part of the file") && !strings.Contains(err.Error(), "because it repeats the password of the file or a part of the file") {
			t.Errorf("%d: got %+v, %.300v", status, got, err)
		}
		lines := strings.Split(sent.Value, "\n")
		if text, err := json.Marshal(err); err != nil || len(lines) < 8 || slices.ContainsFunc(lines, func(line string) bool { return line != "" && strings.Contains(string(text), line) }) {
			t.Errorf("%d: the window gets %.300s, %v", status, text, err)
		}
		if sent := f.changes(); len(sent) != 1 {
			t.Errorf("%d: sent %v", status, sent)
		}
	}
}

// Two requests for a certificate of one name, the second while the first is
// on its way: both would find the name free, and the certificate would get
// two versions. The page lets one run at a time, but it is not trusted. So Go
// itself refuses the second one from before the question of the first until
// its answer: it asks nobody, sends nothing and says what is on its way.
// Another name is not held up. Once the first has ended, whatever came of it,
// the name is free for the next try, which hears what is there now.
func TestOneNewCertificateOfANameAtATime(t *testing.T) {
	type call func(*fixture, context.Context, string) (bool, error)
	create := func(f *fixture, ctx context.Context, name string) (bool, error) {
		got, err := f.CreateCertificate(ctx, "payments-prod", azure.CertificateSpec{Name: name, CommonName: "shop.contoso.com", Months: 12, Kind: "EC", Curve: "P-256"})
		return got != nil, err
	}
	bring := func(f *fixture, ctx context.Context, name string) (bool, error) {
		got, err := f.ImportCertificate(ctx, "payments-prod", name, "hunter2")
		return got != nil, err
	}
	for doing, first := range map[string]call{"created": create, "imported": bring} {
		t.Run(doing, func(t *testing.T) {
			f := start(t, "")
			ctx := t.Context()
			sent := 0
			f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
				if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/certificates/") && r.Header.Get("Authorization") != "" {
					sent++
				}
				return false
			}
			during := func() {
				asked := len(f.questions)
				for what, second := range map[string]call{"a new one": create, "an import": bring} {
					for _, name := range []string{"new-one", "NEW-ONE"} { // which is the same name to Azure
						want := "the certificate " + name + " is being " + doing + " already. Wait for what Azure says about it"
						if ok, err := second(f, ctx, name); ok || err == nil || err.Error() != want || reason(err) != azure.Other {
							t.Errorf("%s of %s meanwhile: got %v, %v", what, name, ok, err)
						}
					}
				}
				if len(f.questions) != asked || sent != 0 {
					t.Errorf("asked %d times and sent %d for what is on its way already", len(f.questions)-asked, sent)
				}
				if ok, err := create(f, ctx, "other-one"); !ok || err != nil {
					t.Errorf("another name meanwhile: got %v, %v", ok, err)
				}
			}
			var out atomic.Bool
			let := make(chan struct{})
			close(let)
			// Not while it looks whether the name is free: when it sends.
			f.o.HTTP = egress.New(slow{f.azure, "/certificates/new-one/" + map[string]string{"created": "create", "imported": "import"}[doing], func() {
				if out.CompareAndSwap(false, true) {
					during()
				}
			}, let})
			f.Start(ctx)
			key, cert := signedFile(t, nil)
			f.picks(t, "site.pfx", asPFX(t, key, cert, "hunter2"))
			if _, err := f.ChooseCertificateFile(ctx, "payments-prod"); err != nil {
				t.Fatal(err)
			}
			// A no ends it as well.
			f.answer = func(Question) bool { return false }
			if ok, err := first(f, ctx, "new-one"); ok || err != nil || sent != 0 {
				t.Fatalf("after a no: got %v, %v and sent %d", ok, err, sent)
			}
			f.answer = nil
			if ok, err := first(f, ctx, "new-one"); !ok || err != nil || !out.Load() {
				t.Fatalf("got %v, %v", ok, err)
			}
			versions, err := f.Versions(ctx, "payments-prod", azure.Certificate, "new-one")
			if err != nil || len(versions) != 1 || len(f.questions) != 3 || sent != 2 {
				t.Errorf("it has %d versions, %v, after asking %d times and sending %d", len(versions), err, len(f.questions), sent)
			}
			// It has its answer, so the next one is about what is there now.
			if ok, err := create(f, ctx, "new-one"); ok || reason(err) != azure.Exists || sent != 2 {
				t.Errorf("afterwards: got %v, %v and sent %d", ok, err, sent)
			}
		})
	}
}
