package azure

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"software.sslmate.com/src/go-pkcs12"

	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

// signed makes a certificate that signs itself, as change wants it.
func signed(key crypto.Signer, change func(*x509.Certificate)) *x509.Certificate {
	c := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "new.example"}, NotBefore: t0, NotAfter: t0.AddDate(50, 0, 0)}
	if change != nil {
		change(c)
	}
	return must(x509.ParseCertificate(must(x509.CreateCertificate(rand.Reader, c, c, key.Public(), key))))
}

// chosen is a file that somebody has chosen for an import and opened with its
// password: a certificate for new.example with its key.
var chosen = func() Importable {
	key := ecKey(elliptic.P256())
	return must(OpenCertificate(context.Background(), must(pkcs12.Modern.Encode(key, signed(key, nil), nil, "hunter2")), "hunter2"))
}()

// indefinite is a PKCS #12 file whose outermost part says where it ends, and
// not how long it is.
func indefinite(file []byte) []byte {
	var whole asn1.RawValue
	if rest, err := asn1.Unmarshal(file, &whole); err != nil || len(rest) != 0 {
		panic(err)
	}
	return slices.Concat([]byte{0x30, 0x80}, whole.Bytes, []byte{0, 0})
}

// part is one piece of DER: its tag, how long it is, and what is in it.
func part(tag byte, in ...[]byte) []byte {
	all := bytes.Join(in, nil)
	switch n := len(all); {
	case n < 1<<7:
		return append([]byte{tag, byte(n)}, all...)
	case n < 1<<8:
		return append([]byte{tag, 0x81, byte(n)}, all...)
	default:
		return append([]byte{tag, 0x82, byte(n >> 8), byte(n)}, all...)
	}
}

// oid is the DER of an object identifier.
func oid(numbers ...int) []byte { return must(asn1.Marshal(asn1.ObjectIdentifier(numbers))) }

// alternativeNames is the extension of a certificate that says what else it
// is for, with these names in it.
func alternativeNames(names ...[]byte) []pkix.Extension {
	return []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 17}, Value: part(0x30, names...)}}
}

// A certificate can be for a user of a domain, for a name in a directory and
// for a thing with a number, and Go reads none of those.
var (
	userOfADomain    = part(0xa0, oid(1, 3, 6, 1, 4, 1, 311, 20, 2, 3), part(0xa0, part(0x0c, []byte("admin@contoso.com"))))
	nameInADirectory = part(0xa4, must(asn1.Marshal(pkix.Name{CommonName: "Domain Admin"}.ToRDNSequence())))
	thingWithANumber = part(0x88, oid(1, 2, 3, 4)[2:])
)

// safeBag is one thing that a PKCS #12 file holds, of a kind, which can say
// by a number which key it belongs to.
func safeBag(kind int, value, keyID []byte) []byte {
	in := [][]byte{oid(1, 2, 840, 113549, 1, 12, 10, 1, kind), part(0xa0, value)}
	if keyID != nil {
		in = append(in, part(0x31, part(0x30, oid(1, 2, 840, 113549, 1, 9, 21), part(0x31, part(0x04, keyID)))))
	}
	return part(0x30, in...)
}

func certificateBag(c *x509.Certificate, keyID []byte) []byte {
	return safeBag(3, part(0x30, oid(1, 2, 840, 113549, 1, 9, 22, 1), part(0xa0, part(0x04, c.Raw))), keyID)
}

func keyBag(key crypto.Signer, keyID []byte) []byte {
	return safeBag(1, must(x509.MarshalPKCS8PrivateKey(key)), keyID)
}

// handMade is a PKCS #12 file that holds these things. Nothing in it is
// hidden, and it has no password.
func handMade(bags ...[]byte) []byte {
	data := oid(1, 2, 840, 113549, 1, 7, 1)
	safe := part(0x30, part(0x30, data, part(0xa0, part(0x04, part(0x30, bags...)))))
	return part(0x30, []byte{2, 1, 3}, part(0x30, data, part(0xa0, part(0x04, safe))))
}

// thumbprint is how Strongroom shows the SHA-256 of a certificate.
func thumbprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// A file for an import is a PKCS #12 file, old or new, with a password or
// without, or PEM. It has one private key and the certificate that belongs to
// it, and other certificates can come along, in any order. What Strongroom
// tells about it is what the certificate with the key says.
func TestOpenCertificate(t *testing.T) {
	root := issue(t, "root", ecKey(elliptic.P256()), nil)
	intermediate := issue(t, "intermediate", ecKey(elliptic.P384()), &root)
	leaf := issue(t, "shop.contoso.com", ecKey(elliptic.P256()), &intermediate)
	rsaKey := must(rsa.GenerateKey(rand.Reader, 2048))
	rsaLeaf := issue(t, "shop.contoso.com", rsaKey, &intermediate)
	chain := []*x509.Certificate{intermediate.cert, root.cert}
	wide, wider := issue(t, "shop.contoso.com", ecKey(elliptic.P384()), &intermediate), issue(t, "shop.contoso.com", ecKey(elliptic.P521()), &intermediate)
	long := issue(t, "shop.contoso.com", must(rsa.GenerateKey(rand.Reader, 3072)), &intermediate)
	block := func(kind string, der []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
	}
	says := func(c *x509.Certificate, isPEM bool, others int) Importable {
		return Importable{PEM: isPEM, Subject: "CN=shop.contoso.com", Names: []string{}, NotBefore: c.NotBefore, NotAfter: c.NotAfter, Thumbprint: thumbprint(c), Others: others}
	}
	for name, tt := range map[string]struct {
		file     []byte
		password string
		want     Importable
	}{
		"a PFX":                      {must(pkcs12.Modern.Encode(leaf.key, leaf.cert, chain, "hunter2")), "hunter2", says(leaf.cert, false, 2)},
		"a PFX as it was made once":  {must(pkcs12.LegacyRC2.Encode(leaf.key, leaf.cert, chain, "hunter2")), "hunter2", says(leaf.cert, false, 2)},
		"a PFX as Windows made them": {must(pkcs12.LegacyDES.Encode(leaf.key, leaf.cert, nil, "hunter2")), "hunter2", says(leaf.cert, false, 0)},
		"a PFX as it is made now":    {must(pkcs12.Modern2026.Encode(leaf.key, leaf.cert, chain, "hunter2")), "hunter2", says(leaf.cert, false, 2)},
		"a PFX without a password":   {must(pkcs12.Modern.Encode(leaf.key, leaf.cert, chain, "")), "", says(leaf.cert, false, 2)},
		"a PFX that hides nothing":   {must(pkcs12.Passwordless.Encode(leaf.key, leaf.cert, chain, "")), "", says(leaf.cert, false, 2)},
		"a PFX with an RSA key":      {must(pkcs12.Modern.Encode(rsaKey, rsaLeaf.cert, chain, "hunter2")), "hunter2", says(rsaLeaf.cert, false, 2)},
		"a PFX with its chain first": {must(pkcs12.Modern.Encode(leaf.key, root.cert, []*x509.Certificate{intermediate.cert, leaf.cert}, "hunter2")), "hunter2", says(leaf.cert, false, 2)},
		"PEM":                        {[]byte(asPEM(leaf.key, leaf.cert, intermediate.cert, root.cert)), "", says(leaf.cert, true, 2)},
		"PEM with the key last":      {[]byte(asPEM(nil, root.cert, intermediate.cert, leaf.cert) + asPEM(leaf.key)), "", says(leaf.cert, true, 2)},
		"PEM with an RSA key":        {[]byte(asPEM(rsaKey, rsaLeaf.cert)), "", says(rsaLeaf.cert, true, 0)},
		"PEM with a password given":  {[]byte(asPEM(leaf.key, leaf.cert)), "hunter2", says(leaf.cert, true, 0)},
		"PEM with a key as OpenSSL made them": {
			[]byte(block("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsaKey)) + asPEM(nil, rsaLeaf.cert)), "", says(rsaLeaf.cert, true, 0),
		},
		"PEM with an EC key as OpenSSL makes them": {
			[]byte(block("EC PARAMETERS", []byte{6, 8, 42, 134, 72, 206, 61, 3, 1, 7}) + block("EC PRIVATE KEY", must(x509.MarshalECPrivateKey(leaf.key.(*ecdsa.PrivateKey)))) + asPEM(nil, leaf.cert)), "", says(leaf.cert, true, 0),
		},
		"PEM with words around it": {
			[]byte("Bag Attributes\n    localKeyID: 01 00 00 00\nsubject=CN = shop.contoso.com\n" + asPEM(nil, leaf.cert) + "Bag Attributes\nKey Attributes: <No Attributes>\n" + asPEM(leaf.key) + "\nthat was all\n"), "", says(leaf.cert, true, 0),
		},
		"PEM as Windows writes lines": {[]byte(strings.ReplaceAll(asPEM(leaf.key, leaf.cert, intermediate.cert), "\n", "\r\n")), "", says(leaf.cert, true, 1)},
		// Notepad of Windows puts a mark in front of a text, and some programs
		// call a certificate an X509 certificate. Both are read all the same.
		"PEM with a byte order mark":             {[]byte("\xef\xbb\xbf" + asPEM(nil, leaf.cert, intermediate.cert) + asPEM(leaf.key)), "", says(leaf.cert, true, 1)},
		"PEM with a certificate by another name": {[]byte(asPEM(leaf.key, leaf.cert) + block("X509 CERTIFICATE", root.cert.Raw)), "", says(leaf.cert, true, 1)},
		// The other keys that Key Vault takes and that Strongroom can read.
		"PEM with a key on P-384":   {[]byte(asPEM(wide.key, wide.cert)), "", says(wide.cert, true, 0)},
		"a PFX with a key on P-521": {must(pkcs12.Modern.Encode(wider.key, wider.cert, nil, "hunter2")), "hunter2", says(wider.cert, false, 0)},
		"PEM with a long RSA key":   {[]byte(asPEM(long.key, long.cert)), "", says(long.cert, true, 0)},
	} {
		got, err := OpenCertificate(t.Context(), tt.file, tt.password)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got.cer, got.content, got.password = nil, Value{}, Value{}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: got %+v, want %+v", name, got, tt.want)
		}
	}

	// The names are those that the certificate is for, of every kind.
	key := ecKey(elliptic.P256())
	named := signed(key, func(c *x509.Certificate) {
		c.Subject = pkix.Name{CommonName: "shop.contoso.com", Organization: []string{"Contoso, Ltd."}, Country: []string{"HU"}}
		c.DNSNames, c.IPAddresses = []string{"shop.contoso.com", "*.contoso.com"}, []net.IP{net.ParseIP("192.0.2.7"), net.ParseIP("2001:db8::7")}
		c.EmailAddresses, c.URIs = []string{"ada@contoso.com"}, []*url.URL{must(url.Parse("spiffe://contoso.com/shop"))}
		c.NotBefore, c.NotAfter = t0.AddDate(-2, 0, 0), t0.AddDate(-1, 0, 0)
	})
	got, err := OpenCertificate(t.Context(), []byte(asPEM(key, named)), "")
	names := []string{"shop.contoso.com", "*.contoso.com", "192.0.2.7", "2001:db8::7", "ada@contoso.com", "spiffe://contoso.com/shop"}
	if err != nil || got.Subject != `CN=shop.contoso.com,O=Contoso\, Ltd.,C=HU` || !slices.Equal(got.Names, names) || got.Unread != 0 || !got.NotBefore.Equal(t0.AddDate(-2, 0, 0)) || !got.NotAfter.Equal(t0.AddDate(-1, 0, 0)) {
		t.Errorf("got %+v, %v", got, err)
	}

	// The subject is told whole. Go keeps the last of several common names,
	// and what shows a certificate elsewhere may show the first, so one of
	// them could say what the other hides.
	cn, o := asn1.ObjectIdentifier{2, 5, 4, 3}, asn1.ObjectIdentifier{2, 5, 4, 10}
	for want, subject := range map[string]pkix.RDNSequence{
		"CN=harmless.example,CN=login.contoso.com":       {{{Type: cn, Value: "login.contoso.com"}}, {{Type: cn, Value: "harmless.example"}}},
		"O=Contoso+CN=a.example+CN=b.example,O=Fabrikam": {{{Type: o, Value: "Fabrikam"}}, {{Type: cn, Value: "a.example"}, {Type: o, Value: "Contoso"}, {Type: cn, Value: "b.example"}}},
		"CN=\\,O=x,1.2.3.4=x,CN=\\ a":                    {{{Type: cn, Value: " a"}}, {{Type: asn1.ObjectIdentifier{1, 2, 3, 4}, Value: "x"}}, {{Type: cn, Value: ",O=x"}}},
		"":                                               {},
	} {
		c := signed(key, func(c *x509.Certificate) {
			c.RawSubject = must(asn1.Marshal(subject))
			c.DNSNames = []string{"shop.contoso.com"} // a certificate without a subject needs a name
		})
		if got, err := OpenCertificate(t.Context(), []byte(asPEM(key, c)), ""); err != nil || got.Subject != want {
			t.Errorf("got the subject %q, %v, want %q", got.Subject, err, want)
		}
	}

	// Go reads the names that are hosts, addresses, mail and URIs. A
	// certificate can be for others as well, and those are counted, so that
	// nobody is told that there are none.
	host := part(0x82, []byte("shop.contoso.com"))
	for name, tt := range map[string]struct {
		names  [][]byte
		read   []string
		unread int
	}{
		"a user of a domain":            {[][]byte{userOfADomain}, []string{}, 1},
		"a name in a directory":         {[][]byte{nameInADirectory}, []string{}, 1},
		"a thing with a number":         {[][]byte{thingWithANumber}, []string{}, 1},
		"all of them and a host":        {[][]byte{userOfADomain, host, nameInADirectory, thingWithANumber}, []string{"shop.contoso.com"}, 3},
		"a host in a form of its own":   {[][]byte{part(0xa2, []byte("shop.contoso.com"))}, []string{}, 1},
		"what is no name at all":        {[][]byte{part(0x0c, []byte("shop.contoso.com")), host}, []string{"shop.contoso.com"}, 1},
		"hosts alone":                   {[][]byte{host, part(0x82, []byte("*.contoso.com"))}, []string{"shop.contoso.com", "*.contoso.com"}, 0},
		"an address and a mail as well": {[][]byte{part(0x87, []byte{192, 0, 2, 7}), part(0x81, []byte("ada@contoso.com")), part(0x86, []byte("spiffe://contoso.com/shop"))}, []string{"192.0.2.7", "ada@contoso.com", "spiffe://contoso.com/shop"}, 0},
	} {
		c := signed(key, func(c *x509.Certificate) { c.ExtraExtensions = alternativeNames(tt.names...) })
		if got, err := OpenCertificate(t.Context(), []byte(asPEM(key, c)), ""); err != nil || !slices.Equal(got.Names, tt.read) || got.Unread != tt.unread {
			t.Errorf("%s: got the names %q and %d more, %v", name, got.Names, got.Unread, err)
		}
	}
	// A certificate without that extension has no names.
	if got, err := OpenCertificate(t.Context(), []byte(asPEM(key, signed(key, nil))), ""); err != nil || len(got.Names) != 0 || got.Unread != 0 {
		t.Errorf("got the names %q and %d more, %v", got.Names, got.Unread, err)
	}
}

// A file that needs its password, or another one, is told as that, so that
// somebody can type it once more. The error does not say what was typed.
func TestOpenCertificateWithTheWrongPassword(t *testing.T) {
	key := ecKey(elliptic.P256())
	cert := signed(key, nil)
	for name, encoder := range map[string]*pkcs12.Encoder{"new": pkcs12.Modern, "old": pkcs12.LegacyDES, "newest": pkcs12.Modern2026} {
		file := must(encoder.Encode(key, cert, nil, "hunter2"))
		for _, password := range []string{"", "hunter3", "Hunter2", "hunter2 ", strings.Repeat("hunter2", 1000)} {
			_, err := OpenCertificate(t.Context(), file, password)
			if p := Explain(err); p == nil || p.Reason != WrongPassword || password != "" && strings.Contains(err.Error(), password) || strings.Contains(err.Error(), "hunter") {
				t.Errorf("%s, %q: got %+v", name, password, p)
			}
		}
		if _, err := OpenCertificate(t.Context(), file, "hunter2"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A file without a password does not open with one.
	_, err := OpenCertificate(t.Context(), must(pkcs12.Modern.Encode(key, cert, nil, "")), "hunter2")
	if p := Explain(err); p == nil || p.Reason != WrongPassword || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %+v", p)
	}
	// A file wants its password in a form that has no place for a character
	// from beyond the first 65,536 of Unicode, such as an emoji, and what
	// opens the file stops at one before it has looked at the file. That is
	// told as what it is, and as a matter of the password: the file stays, and
	// somebody can type another one.
	file := must(pkcs12.Modern.Encode(key, cert, nil, "hunter2"))
	for _, password := range []string{"hunter2\U0001F600", "\U0001F600", "\U00020000", "a\U0010FFFFb"} {
		_, err := OpenCertificate(t.Context(), file, password)
		if p := Explain(err); p == nil || p.Reason != WrongPassword || !strings.Contains(p.Message, "such as an emoji") || strings.Contains(err.Error(), password) || strings.ContainsFunc(err.Error(), func(r rune) bool { return r > 0xFFFF }) {
			t.Errorf("%q: got %+v", password, p)
		}
	}
	// The last character that such a form has a place for is no trouble.
	if _, err := OpenCertificate(t.Context(), must(pkcs12.Modern.Encode(key, cert, nil, "hunter2\uFFFD")), "hunter2\uFFFD"); err != nil {
		t.Error(err)
	}
	// PEM has no password, so whatever is typed for it is not looked at.
	if _, err := OpenCertificate(t.Context(), []byte(asPEM(key, cert)), "hunter2\U0001F600"); err != nil {
		t.Error(err)
	}
}

// Whoever made a file can have put anything into it. Strongroom takes a file
// that has one private key of a kind that Key Vault takes, one certificate
// that belongs to that key, and no more than ten certificates in all, and that
// is no larger than a megabyte. Whatever else it is, the error says what is
// wrong with the file, in Strongroom's words. Of what the file says it has
// what a part of PEM is called that Strongroom does not take, in quotes and
// only if that can be shown, and nothing else.
func TestOpenCertificateRefuses(t *testing.T) {
	key, other := ecKey(elliptic.P256()), ecKey(elliptic.P256())
	cert := signed(key, func(c *x509.Certificate) { c.Subject.CommonName = "hunter2.example" })
	again := signed(key, func(c *x509.Certificate) { c.Subject.CommonName = "hunter2.example" })
	_, edKey, _ := ed25519.GenerateKey(rand.Reader)
	edCert := signed(edKey, func(c *x509.Certificate) { c.Subject.CommonName = "hunter2.example" })
	var many []*x509.Certificate
	for range 10 {
		many = append(many, signed(other, func(c *x509.Certificate) { c.Subject.CommonName = "hunter2.example" }))
	}
	short, small := must(rsa.GenerateKey(rand.Reader, 1024)), ecKey(elliptic.P224())
	shortCert := signed(short, func(c *x509.Certificate) { c.Subject.CommonName = "hunter2.example" })
	smallCert := signed(small, func(c *x509.Certificate) { c.Subject.CommonName = "hunter2.example" })
	block := func(kind string, der []byte, headers map[string]string) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der, Headers: headers}))
	}
	pkcs8 := must(x509.MarshalPKCS8PrivateKey(key))
	pfx := must(pkcs12.Modern.Encode(key, cert, nil, ""))
	for name, tt := range map[string]struct {
		file []byte
		want string
	}{
		"nothing":             {nil, "cannot read the file as a PFX file"},
		"something else":      {[]byte("hunter2 hunter2 hunter2"), "cannot read the file as a PFX file"},
		"a certificate alone": {cert.Raw, "cannot read the file as a PFX file"},
		"half a PFX":          {pfx[:len(pfx)/2], "cannot read the file as a PFX file"},
		"a PFX and more":      {append(slices.Clone(pfx), 0), "cannot read the file as a PFX file"},
		// Firefox writes a PFX file in a form that says where a part ends and
		// not how long it is, which Strongroom does not read. Such a file is a
		// PFX file all the same, and the error does not say that it is none.
		"a PFX as Firefox writes it": {indefinite(pfx), "cannot read the file as a PFX file"},
		"too much":                   {bytes.Repeat([]byte("hunter2 "), CertificateFileSize/8+1), "larger than 1 MiB"},
		"too much PEM":               {[]byte(asPEM(key, cert) + strings.Repeat("hunter2\n", CertificateFileSize/8)), "larger than 1 MiB"},

		"PEM without a key":              {[]byte(asPEM(nil, cert)), "no private key"},
		"PEM without a certificate":      {[]byte(asPEM(key)), "no certificate"},
		"PEM with two keys":              {[]byte(asPEM(key, cert) + asPEM(other)), "more than one private key"},
		"PEM with the same key twice":    {[]byte(asPEM(key, cert) + asPEM(key)), "more than one private key"},
		"PEM with a key that is locked":  {[]byte(block("ENCRYPTED PRIVATE KEY", pkcs8, nil) + asPEM(nil, cert)), "encrypted"},
		"PEM with a key locked as once":  {[]byte(block("RSA PRIVATE KEY", pkcs8, map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-256-CBC,00"}) + asPEM(nil, cert)), "encrypted"},
		"PEM with a locked key and one":  {[]byte(asPEM(key, cert) + block("ENCRYPTED PRIVATE KEY", pkcs8, nil)), "encrypted"},
		"PEM with an EC key locked so":   {[]byte(block("EC PRIVATE KEY", pkcs8, map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-256-CBC,00"}) + asPEM(nil, cert)), "encrypted"},
		"PEM with no key that is locked": {[]byte(block("DH PARAMETERS", []byte{1, 2, 3}, map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-256-CBC,00"}) + asPEM(key, cert)), `called "DH PARAMETERS"`},
		"PEM with half a key":            {[]byte(block("PRIVATE KEY", pkcs8[:len(pkcs8)/2], nil) + asPEM(nil, cert)), "private key in the file cannot be read"},
		"PEM with a key of another form": {[]byte(block("RSA PRIVATE KEY", pkcs8, nil) + asPEM(nil, cert)), "private key in the file cannot be read"},
		"PEM with half a certificate":    {[]byte(asPEM(key) + block("CERTIFICATE", cert.Raw[:len(cert.Raw)/2], nil)), "certificate in the file cannot be read"},
		"PEM with another one's key":     {[]byte(asPEM(other, cert)), "no certificate in the file belongs"},
		"PEM with two for the key":       {[]byte(asPEM(key, cert, again)), "more than one certificate in the file belongs"},
		"PEM with eleven certificates":   {[]byte(asPEM(key, append([]*x509.Certificate{cert}, many...)...)), "more than 10 certificates"},
		"PEM with a key of another kind": {[]byte(asPEM(edKey, edCert)), "neither an RSA nor an EC key"},
		// Key Vault takes no RSA key of fewer than 2048 bits, and no EC key on
		// a curve other than the ones that it names. Nobody is asked about a
		// file that Azure would refuse, and the error says which keys it takes.
		"PEM with a short RSA key":        {[]byte(asPEM(short, shortCert)), "an RSA key of 1024 bits. Key Vault takes an RSA key of 2048, 3072 or 4096 bits, and an EC key on the curve P-256, P-384, P-521 or P-256K"},
		"a PFX with a short RSA key":      {must(pkcs12.Modern.Encode(short, shortCert, nil, "")), "an RSA key of 1024 bits. Key Vault takes"},
		"PEM with a key on another curve": {[]byte(asPEM(small, smallCert)), "an EC key on the curve P-224. Key Vault takes an RSA key of 2048, 3072 or 4096 bits, and an EC key on the curve P-256, P-384, P-521 or P-256K"},
		"a PFX with a key on that curve":  {must(pkcs12.Modern.Encode(small, smallCert, nil, "")), "an EC key on the curve P-224. Key Vault takes"},
		// Go reads the names of a certificate up to where their list ends, and
		// leaves what comes after that. Strongroom does not count names that
		// it cannot be sure of.
		"PEM with names after their end": {[]byte(asPEM(key, signed(key, func(c *x509.Certificate) {
			c.ExtraExtensions = alternativeNames(part(0x82, []byte("shop.contoso.com")))
			c.ExtraExtensions[0].Value = append(c.ExtraExtensions[0].Value, part(0x30, userOfADomain)...)
		}))), "cannot read everything that the certificate in the file is for"},
		// What looks like a part and cannot be read is not left out in silence,
		// and neither is a part that is no certificate and no private key.
		"PEM with a damaged certificate":    {[]byte(asPEM(key, cert) + strings.Replace(asPEM(nil, many[0]), "\nM", "\n!", 1)), "a part that Strongroom cannot read"},
		"PEM with a part that is cut off":   {[]byte(asPEM(key, cert) + strings.Split(asPEM(nil, many[0]), "-----END")[0]), "a part that Strongroom cannot read"},
		"PEM with a part that is pushed in": {[]byte(asPEM(key, cert) + "  " + asPEM(nil, many[0])), "a part that Strongroom cannot read"},
		"PEM with a trusted certificate":    {[]byte(asPEM(key, cert) + block("TRUSTED CERTIFICATE", many[0].Raw, nil)), `called "TRUSTED CERTIFICATE"`},
		"PEM with something else":           {[]byte(block("DH PARAMETERS", []byte{1, 2, 3}, nil) + asPEM(key, cert)), `called "DH PARAMETERS"`},
		"PEM with a key that is not one":    {[]byte(asPEM(key, cert) + block("PUBLIC KEY", pkcs8, nil)), `called "PUBLIC KEY"`},
		"PEM with a part that has quotes":   {[]byte(asPEM(key, cert) + block(`A". Strongroom imports "B`, []byte{1}, nil)), `called "A\". Strongroom imports \"B"`},
		"PEM with a part that turns around": {[]byte(asPEM(key, cert) + block("A\u202eB", []byte{1}, nil)), "a name that cannot be shown here"},
		"PEM with a part of a long name":    {[]byte(asPEM(key, cert) + block(strings.Repeat("A", 41), []byte{1}, nil)), "a name that cannot be shown here"},
		"PEM with half an X509 certificate": {[]byte(asPEM(key, cert) + block("X509 CERTIFICATE", many[0].Raw[:len(many[0].Raw)/2], nil)), "certificate in the file cannot be read"},

		"a PFX with another one's key":     {must(pkcs12.Modern.Encode(other, cert, nil, "")), "no certificate in the file belongs"},
		"a PFX with two for the key":       {must(pkcs12.Modern.Encode(key, cert, []*x509.Certificate{again}, "")), "more than one certificate in the file belongs"},
		"a PFX with eleven certificates":   {must(pkcs12.Modern.Encode(key, cert, many, "")), "more than 10 certificates"},
		"a PFX with a key of another kind": {must(pkcs12.Modern.Encode(edKey, edCert, nil, "")), "neither an RSA nor an EC key"},
		"a PFX of certificates only":       {must(pkcs12.Modern.EncodeTrustStore([]*x509.Certificate{cert}, "")), "cannot read the file as a PFX file"},
	} {
		got, err := OpenCertificate(t.Context(), tt.file, "")
		if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, tt.want) || strings.Contains(err.Error(), "hunter2") || !reflect.DeepEqual(got, Importable{}) {
			t.Errorf("%s: got %+v, %+v, want something about %q", name, got, p, tt.want)
		}
	}
	// Neither does it for a PFX file that has nothing to check its password
	// with, and that somebody types a password for.
	_, err := OpenCertificate(t.Context(), must(pkcs12.Passwordless.Encode(key, cert, nil, "")), "hunter2")
	if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, "cannot read the file as a PFX file") || strings.Contains(p.Message, "hunter2") {
		t.Errorf("a PFX without a check for its password: got %+v", p)
	}
	// Go has read the subject of every certificate that it hands on. Should it
	// ever hand on one that Strongroom cannot read, that is no subject either.
	if subject, _, ok := told(&x509.Certificate{RawSubject: part(0x30, part(0x31, part(0x30, oid(2, 5, 4, 3))))}); ok {
		t.Errorf("a subject that cannot be read is told as %q", subject)
	}
	// Ten certificates are not too many.
	if got, err := OpenCertificate(t.Context(), []byte(asPEM(key, append([]*x509.Certificate{cert}, many[1:]...)...)), ""); err != nil || got.Others != 9 {
		t.Errorf("ten certificates: got %+v, %v", got, err)
	}
}

// What reads PEM takes a part by its first and its last line, to the letter,
// and passes over everything else. A line that is a little off hides its part
// from Strongroom: with four dashes, a space too many, other capitals, a tab,
// or the long dashes that an editor makes of two short ones. Another program
// may read the part all the same, and Azure would get a file that the
// question did not tell all of. So a file is refused if anything in it
// loosely looks like such a line and is not one of a part that was read.
func TestNoPartOfPEMIsLeftOutForALineThatIsALittleOff(t *testing.T) {
	key, other := ecKey(elliptic.P256()), ecKey(elliptic.P256())
	cert, chain := signed(key, nil), signed(other, nil)
	good, more := asPEM(key, cert), asPEM(nil, chain)
	whole, err := OpenCertificate(t.Context(), []byte(good+more), "")
	if err != nil || whole.Others != 1 {
		t.Fatalf("got %+v, %v", whole, err)
	}
	for name, file := range map[string]string{
		"four dashes":                   good + strings.Replace(more, "-----BEGIN", "----BEGIN", 1),
		"two dashes":                    good + strings.Replace(more, "-----BEGIN", "--BEGIN", 1),
		"a space before BEGIN":          good + strings.Replace(more, "-----BEGIN ", "----- BEGIN ", 1),
		"a no-break space before BEGIN": good + strings.Replace(more, "-----BEGIN ", "-----\u00a0BEGIN ", 1),
		"Begin":                         good + strings.Replace(more, "-----BEGIN ", "-----Begin ", 1),
		"begin":                         good + strings.Replace(more, "-----BEGIN ", "-----begin ", 1),
		"a tab after BEGIN":             good + strings.Replace(more, "-----BEGIN ", "-----BEGIN\t", 1),
		"a no-break space after BEGIN":  good + strings.Replace(more, "-----BEGIN ", "-----BEGIN\u00a0", 1),
		"nothing after BEGIN":           good + strings.Replace(more, "-----BEGIN ", "-----BEGIN", 1),
		"the long dashes of an editor":  good + strings.ReplaceAll(more, "-----", "\u2014\u2014-"),
		"shorter dashes of an editor":   good + strings.ReplaceAll(more, "-----", "\u2013\u2013-"),
		"minus signs":                   good + strings.ReplaceAll(more, "-----", "\u2212\u2212\u2212\u2212\u2212"),
		"the first line is gone":        good + more[strings.Index(more, "\n")+1:],
		"in front of the others":        strings.Replace(more, "-----BEGIN", "----BEGIN", 1) + good,
		"in a line with other words":    good + "see " + strings.Replace(more, "-----BEGIN", "----BEGIN", 1),
		"a second key":                  good + strings.Replace(asPEM(other), "-----BEGIN", "----BEGIN", 1),
		// These were refused before, and still are.
		"a last line with four dashes": good + strings.Replace(more, "-----END", "----END", 1),
		"the last line is gone":        good + strings.Split(more, "-----END")[0],
		"old line ends":                strings.ReplaceAll(good+more, "\n", "\r"),
	} {
		got, err := OpenCertificate(t.Context(), []byte(file), "")
		if p := Explain(err); p == nil || p.Reason != Other || p.Message != "the file has a part that Strongroom cannot read. It begins as a certificate or a key does, and is damaged or is not PEM" || !reflect.DeepEqual(got, Importable{}) {
			t.Errorf("%s: got %d others, %v", name, got.Others, err)
		}
	}
	// Words between the parts that look like neither line stay. openssl pkcs12
	// -nodes writes what it knows about each part in front of it.
	const id = "    localKeyID: 1A D2 7C 1E C4 88 68 A1 5E D2 E3 EC 03 B3 FE 7D D4 C2 69 17 \n"
	file := "Bag Attributes\n    friendlyName: shop\n" + id + "subject=/CN=new.example\nissuer=/CN=new.example\n" + asPEM(nil, cert) +
		"Bag Attributes: <Empty Attributes>\nsubject=CN = new.example\nissuer=CN = new.example\n" + more +
		"Bag Attributes\n" + id + "Key Attributes: <No Attributes>\n" + asPEM(key) + "\nThat is all - nothing begins or ends after this.\n"
	if got, err := OpenCertificate(t.Context(), []byte(file), ""); err != nil || got.Others != 1 || got.Thumbprint != whole.Thumbprint {
		t.Errorf("as openssl writes it: got %+v, %v", got, err)
	}
}

// A file says how often its password is to be stirred before it opens, and
// whoever made it can ask for more than anybody waits for. The library goes by
// what the file says. So opening has an end, and one file is opened at a time:
// a file that asks for too much keeps one processor busy and no more, until it
// is done or Strongroom quits.
func TestOpeningACertificateHasAnEnd(t *testing.T) {
	key := ecKey(elliptic.P256())
	cert := signed(key, nil)
	good := must(pkcs12.Modern.Encode(key, cert, nil, "hunter2"))
	slow := must(pkcs12.Modern.WithIterations(2_000_000).Encode(key, cert, nil, "hunter2"))
	defer func(was time.Duration) { opening = was }(opening)
	opening = 20 * time.Millisecond

	start := time.Now()
	_, err := OpenCertificate(t.Context(), slow, "hunter2")
	if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, "too long to open") || strings.Contains(err.Error(), "hunter2") || time.Since(start) > 5*time.Second {
		t.Fatalf("got %+v after %v", p, time.Since(start))
	}
	// Until it is done, no other file is opened.
	_, err = OpenCertificate(t.Context(), good, "hunter2")
	if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, "still") {
		t.Errorf("got %+v while a file is being opened", p)
	}
	// Whoever gives up does not wait for it either.
	ctx, giveUp := context.WithCancel(t.Context())
	giveUp()
	if _, err := OpenCertificate(ctx, good, "hunter2"); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Errorf("got %v from a call that was given up", err)
	}
	opening = time.Minute
	if _, err := OpenCertificate(t.Context(), good, "hunter2"); err != nil {
		t.Errorf("once the slow file is done: %v", err)
	}
	// A file that takes its time and no more opens.
	if got, err := OpenCertificate(t.Context(), slow, "hunter2"); err != nil || got.Thumbprint != thumbprint(cert) {
		t.Errorf("got %+v, %v", got, err)
	}
}

// Whoever gives up while a file is being opened does not wait for it: the
// call ends then, and not when the file is done or its time is over.
func TestGivingUpWhileACertificateOpens(t *testing.T) {
	key := ecKey(elliptic.P256())
	file := must(pkcs12.Modern.Encode(key, signed(key, nil), nil, ""))
	begun, done := make(chan struct{}), make(chan struct{})
	openPFX = func(file []byte, password string) (any, *x509.Certificate, []*x509.Certificate, error) {
		close(begun)
		<-done
		return pkcs12.DecodeChain(file, password)
	}
	ctx, giveUp := context.WithCancel(t.Context())
	go func() {
		<-begun
		giveUp()
	}()
	start := time.Now()
	_, err := OpenCertificate(ctx, file, "")
	if err != context.Canceled || time.Since(start) > 5*time.Second {
		t.Errorf("got %v after %v", err, time.Since(start))
	}
	close(done)
	openPFX = pkcs12.DecodeChain
	// The file that was given up on is done now, and the next one is opened.
	if _, err := OpenCertificate(t.Context(), file, ""); err != nil {
		t.Error(err)
	}
}

// What reads a file can stumble over what is in it. That ends the import, and
// not Strongroom.
func TestOpeningACertificateThatBreaksTheReader(t *testing.T) {
	file := must(pkcs12.Modern.Encode(ecKey(elliptic.P256()), must(x509.ParseCertificate(chosen.cer)), nil, ""))
	openPFX = func([]byte, string) (any, *x509.Certificate, []*x509.Certificate, error) { panic("hunter2") }
	_, err := OpenCertificate(t.Context(), file, "")
	openPFX = pkcs12.DecodeChain
	if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, "cannot read the file") || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %+v", p)
	}
	// And the next file is opened.
	if _, err := OpenCertificate(t.Context(), file, ""); err == nil || !strings.Contains(err.Error(), "belongs") {
		t.Errorf("got %v", err)
	}
}

// Neither the password nor the private key shows where an Importable is
// printed or sent.
func TestAnImportableDoesNotPrint(t *testing.T) {
	key := ecKey(elliptic.P256())
	cert := signed(key, nil)
	for name, file := range map[string][]byte{"a PFX": must(pkcs12.Modern.Encode(key, cert, nil, "hunter2")), "PEM": []byte(asPEM(key, cert))} {
		got, err := OpenCertificate(t.Context(), file, "hunter2")
		if err != nil {
			t.Fatal(err)
		}
		secret := base64.StdEncoding.EncodeToString(must(x509.MarshalPKCS8PrivateKey(key)))[:40]
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
			if text := fmt.Sprintf(verb, got); strings.Contains(text, "hunter2") || strings.Contains(text, secret) || strings.Contains(text, "PRIVATE KEY") {
				t.Errorf("%s: %s prints %s", name, verb, text)
			}
		}
		if text, err := json.Marshal(got); err != nil || strings.Contains(string(text), "hunter2") || strings.Contains(string(text), "PRIVATE") {
			t.Errorf("%s: as JSON it is %s, %v", name, text, err)
		}
	}
}

// An import sends what Strongroom has read of the file. Of a PKCS #12 file
// that is a PKCS #12 file again, with the password, because Azure needs it to
// open the file: see TestImportSendsWhatWasReadOfAPFX. Of a PEM file it is
// the certificate that belongs to the key, then the others, then the key in
// the form that Key Vault takes, and nothing else that the file says:
// Microsoft shows such a file with the certificate first and the key after
// it. Azure is told that such a file is PEM. The certificate is switched on.
func TestImportCertificate(t *testing.T) {
	root := issue(t, "root", ecKey(elliptic.P256()), nil)
	leaf := issue(t, "shop.contoso.com", ecKey(elliptic.P256()), &root)
	rsaKey := must(rsa.GenerateKey(rand.Reader, 2048))
	rsaLeaf := issue(t, "shop.contoso.com", rsaKey, &root)
	on := map[string]any{"enabled": true}
	asPFX := func(password string) map[string]any {
		body := map[string]any{"attributes": on}
		if password != "" {
			body["pwd"] = password
		}
		return body
	}
	isPEM := func(text string) map[string]any {
		return map[string]any{"value": text, "attributes": on, "policy": map[string]any{"secret_props": map[string]any{"contentType": "application/x-pem-file"}}}
	}
	withPassword := must(pkcs12.Modern.Encode(leaf.key, leaf.cert, []*x509.Certificate{root.cert}, "hunter2"))
	without := must(pkcs12.Modern.Encode(rsaKey, rsaLeaf.cert, nil, ""))
	chainFirst := must(pkcs12.LegacyDES.Encode(leaf.key, root.cert, []*x509.Certificate{leaf.cert}, "hunter2"))
	for name, tt := range map[string]struct {
		file     []byte
		password string
		cert     *x509.Certificate
		kind     string
		want     map[string]any
	}{
		"a PFX":                      {withPassword, "hunter2", leaf.cert, "EC P-256", asPFX("hunter2")},
		"a PFX without a password":   {without, "", rsaLeaf.cert, "RSA 2048", asPFX("")},
		"a PFX with its chain first": {chainFirst, "hunter2", leaf.cert, "EC P-256", asPFX("hunter2")},
		"PEM":                        {[]byte(asPEM(leaf.key, leaf.cert, root.cert)), "", leaf.cert, "EC P-256", isPEM(asPEM(nil, leaf.cert, root.cert) + asPEM(leaf.key))},
		"PEM in another order, with words, a key as OpenSSL made them, and lines as Windows writes them": {
			[]byte(strings.ReplaceAll("hunter3\n"+asPEM(nil, root.cert)+"subject=hunter3\n"+string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}))+asPEM(nil, rsaLeaf.cert), "\n", "\r\n")),
			"hunter3", rsaLeaf.cert, "RSA 2048", isPEM(asPEM(nil, rsaLeaf.cert, root.cert) + asPEM(rsaKey)),
		},
	} {
		file, err := OpenCertificate(t.Context(), tt.file, tt.password)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		v := vault("myvault")
		v.Keys = []*fakeazure.Object{key("other")}
		az := fakeazure.New(v)
		asked := asking(az)
		client, _ := connect(az)
		before := time.Now().Truncate(time.Second)
		i, err := client.ImportCertificate(t.Context(), "myvault", "new", file)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var asks map[string]any
		err = json.Unmarshal(*asked, &asks)
		if !file.PEM {
			// The file is written anew each time, so it is told by what it holds.
			sent, _ := asks["value"].(string)
			raw, _ := base64.StdEncoding.DecodeString(sent)
			if _, first, _, err := pkcs12.DecodeChain(raw, tt.password); err != nil || !first.Equal(tt.cert) {
				t.Errorf("%s: sent a file with %v, %v", name, first, err)
			}
			delete(asks, "value")
		}
		if err != nil || !reflect.DeepEqual(asks, tt.want) {
			t.Errorf("%s: asked for %s, %v", name, *asked, err)
		}
		if c := changes(az); !slices.Equal(c, []string{"POST myvault /certificates/new/import"}) {
			t.Errorf("%s: sent %v", name, c)
		}
		if i.Kind != Certificate || i.Name != "new" || i.Version == "" || !i.Enabled || i.Created.Before(before) || i.Expires == nil || !i.Expires.Equal(tt.cert.NotAfter) {
			t.Errorf("%s: got %+v", name, i)
		}
		// The vault has the certificate that the key is for, with its key.
		info, err := client.CertificateDetails(t.Context(), "myvault", "new", "")
		contentType := map[bool]string{false: "application/x-pkcs12", true: "application/x-pem-file"}[file.PEM]
		if err != nil || info.Subject != "CN=shop.contoso.com" || info.Issuer != "CN=root" || !info.Exportable || info.ContentType != contentType || !info.NotAfter.Equal(tt.cert.NotAfter) {
			t.Errorf("%s: the vault has %+v, %v", name, info, err)
		}
		if k, err := client.KeyDetails(t.Context(), "myvault", "new", ""); err != nil || k.Type != tt.kind {
			t.Errorf("%s: its key is %+v, %v", name, k, err)
		}
		exported, password, err := client.PrivateCertificate(t.Context(), "myvault", "new", "")
		if err != nil {
			t.Fatalf("%s: it cannot be exported: %v", name, err)
		}
		if _, first, others, err := pkcs12.DecodeChain(exported, password.Reveal()); err != nil || !first.Equal(tt.cert) || len(others) != file.Others {
			t.Errorf("%s: exported %v with %d others, %v", name, first.Subject, len(others), err)
		}
	}
}

// A PKCS #12 file can hold more than Strongroom reads of it, such as a key
// with its certificate inside another part, and it can say that its key
// belongs to another certificate than the one that it fits. What Azure makes
// of such a file, nobody here knows. So Azure does not get the file. It gets
// the key and the certificates that Strongroom has read, which are the ones
// that the question is about, written anew and to be opened with the password
// that was typed.
func TestImportSendsWhatWasReadOfAPFX(t *testing.T) {
	key, another := ecKey(elliptic.P256()), ecKey(elliptic.P256())
	cert := signed(key, func(c *x509.Certificate) { c.Subject.CommonName = "shown.example" })
	other := signed(another, func(c *x509.Certificate) { c.Subject.CommonName = "other.example" })
	for name, tt := range map[string]struct {
		file     []byte
		password string
		others   []*x509.Certificate
	}{
		"a file as it is made now":             {must(pkcs12.Modern.Encode(key, cert, []*x509.Certificate{other}, "hunter2")), "hunter2", []*x509.Certificate{other}},
		"one as Windows made them":             {must(pkcs12.LegacyDES.Encode(key, cert, nil, "hunter2")), "hunter2", nil},
		"one with its chain first":             {must(pkcs12.LegacyRC2.Encode(key, other, []*x509.Certificate{cert}, "hunter2")), "hunter2", []*x509.Certificate{other}},
		"one without a password":               {must(pkcs12.Modern.Encode(key, cert, nil, "")), "", nil},
		"one that hides nothing":               {must(pkcs12.Passwordless.Encode(key, cert, []*x509.Certificate{other}, "")), "", []*x509.Certificate{other}},
		"one with a key inside another part":   {handMade(safeBag(6, part(0x30, keyBag(another, []byte{2}), certificateBag(other, []byte{2})), nil), keyBag(key, []byte{1}), certificateBag(cert, []byte{1})), "", nil},
		"one whose key names another's number": {handMade(keyBag(key, []byte{2}), certificateBag(other, []byte{2}), certificateBag(cert, []byte{1})), "", []*x509.Certificate{other}},
	} {
		file, err := OpenCertificate(t.Context(), tt.file, tt.password)
		if err != nil || file.Thumbprint != thumbprint(cert) || file.Others != len(tt.others) {
			t.Errorf("%s: read %+v, %v", name, file, err)
			continue
		}
		az := fakeazure.New(vault("myvault"))
		asked := asking(az)
		client, _ := connect(az)
		if _, err := client.ImportCertificate(t.Context(), "myvault", "new", file); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var body struct {
			Value    string `json:"value"`
			Password string `json:"pwd"`
		}
		if err := json.Unmarshal(*asked, &body); err != nil || body.Password != tt.password {
			t.Errorf("%s: sent a file with another password, %v", name, err)
		}
		sent, err := base64.StdEncoding.DecodeString(body.Value)
		if err != nil || bytes.Equal(sent, tt.file) {
			t.Errorf("%s: sent the file as it was, %v", name, err)
			continue
		}
		// It opens with the password, and has the key and the certificate that
		// the question was about, with the others that were counted.
		got, first, others, err := pkcs12.DecodeChain(sent, tt.password)
		if err != nil || !belongs(got, cert) || thumbprint(first) != file.Thumbprint || !slices.EqualFunc(others, tt.others, (*x509.Certificate).Equal) {
			t.Errorf("%s: sent %v with %d others, %v", name, first, len(others), err)
		}
		// And it has nothing else: it is as long as a file with those alone.
		// That file is locked with Triple DES and SHA-1, as Windows has long
		// written such files, which is what Azure is sure to read. It is a
		// weak lock, and that costs nothing: the password goes with the file.
		if alone := must(pkcs12.LegacyDES.Encode(key, cert, tt.others, tt.password)); len(sent) != len(alone) {
			t.Errorf("%s: sent %d bytes, and a file with what was read has %d", name, len(sent), len(alone))
		}
	}
}

// As a new certificate, an imported one does not become a version of a
// certificate that is there, and only a list says that the name is free.
func TestImportCertificateOnlyWhereTheNameIsFree(t *testing.T) {
	v := stocked()
	v.Secrets = append(v.Secrets, secret("s"))
	az := fakeazure.New(v)
	client, _ := connect(az)
	for _, name := range []string{"cert", "CERT"} {
		_, err := client.ImportCertificate(t.Context(), "myvault", name, chosen)
		if p := Explain(err); p == nil || p.Reason != Exists || !strings.Contains(p.Message, "a certificate named "+name) {
			t.Errorf("%s: got %+v", name, p)
		}
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
	for _, name := range []string{"k", "s"} {
		_, err := client.ImportCertificate(t.Context(), "myvault", name, chosen)
		if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, "already") {
			t.Errorf("%s: got %+v", name, p)
		}
	}
	if len(v.Certificates) != 1 || len(v.Certificates[0].Versions) != 1 || len(v.Keys) != 2 || len(v.Secrets) != 2 {
		t.Errorf("the vault has %d certificates, %d keys and %d secrets", len(v.Certificates), len(v.Keys), len(v.Secrets))
	}

	for _, body := range []string{``, `{}`, `null`, `{"value":null}`, `{"value":[null]}`, `{"value":[{}]}`, `{"value":[{"id":"cert"}]}`} {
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
		_, err := client.ImportCertificate(t.Context(), "myvault", "cert", chosen)
		if p := Explain(err); p == nil || p.Reason == Exists || p.Reason == Unsure || !strings.Contains(p.Message, "not imported") {
			t.Errorf("%s: got %+v", body, p)
		}
		if c := changes(az); len(c) != 0 || len(v.Certificates[0].Versions) != 1 {
			t.Errorf("%s: sent %v", body, c)
		}
	}

	deleted := bin()
	client, _ = connect(fakeazure.New(deleted))
	for _, name := range []string{"old-cert", "old-key", "old-secret"} {
		_, err := client.ImportCertificate(t.Context(), "myvault", name, chosen)
		if p := Explain(err); p == nil || p.Reason != Deleted || !strings.Contains(p.Message, "deleted but recoverable") {
			t.Errorf("%s: got %+v", name, p)
		}
	}
	if len(deleted.Certificates) != 0 {
		t.Errorf("the vault has %d certificates", len(deleted.Certificates))
	}
}

// Nothing is imported that nobody has opened.
func TestImportCertificateNeedsAFile(t *testing.T) {
	az := fakeazure.New(vault("myvault"))
	client, _ := connect(az)
	if _, err := client.ImportCertificate(t.Context(), "myvault", "new", Importable{}); err == nil || len(az.Requests()) != 0 {
		t.Errorf("got %v after %v", err, az.Requests())
	}
}

// Azure's yes to an import names the certificate that it has made, in the
// vault that was asked, and holds the certificate. A yes that names another
// one, or holds another certificate than the one that the user was asked
// about, is not a yes to what was asked. The error says nothing of what came
// back.
func TestAYesToAnImportSaysWhichCertificate(t *testing.T) {
	const version = "/11111111111111111111111111111111"
	cer := base64.StdEncoding.EncodeToString(chosen.cer)
	another := base64.StdEncoding.EncodeToString(signed(ecKey(elliptic.P256()), nil).Raw)
	for how, tt := range map[string]struct {
		id, cer string
		yes     bool
	}{
		"another name":             {"https://myvault.vault.azure.net/certificates/hunter2" + version, cer, false},
		"a name that begins so":    {"https://myvault.vault.azure.net/certificates/new2" + version, cer, false},
		"another vault":            {"https://hunter2.vault.azure.net/certificates/new" + version, cer, false},
		"a vault that begins so":   {"https://myvault.vault.azure.net.example/certificates/new" + version, cer, false},
		"another kind":             {"https://myvault.vault.azure.net/secrets/new" + version, cer, false},
		"a deleted one":            {"https://myvault.vault.azure.net/deletedcertificates/new", cer, false},
		"no address":               {"hunter2", cer, false},
		"nothing":                  {"", cer, false},
		"another certificate":      {"https://myvault.vault.azure.net/certificates/new" + version, another, false},
		"no certificate":           {"https://myvault.vault.azure.net/certificates/new" + version, "", false},
		"half the certificate":     {"https://myvault.vault.azure.net/certificates/new" + version, base64.StdEncoding.EncodeToString(chosen.cer[:len(chosen.cer)/2]), false},
		"the certificate and more": {"https://myvault.vault.azure.net/certificates/new" + version, base64.StdEncoding.EncodeToString(append(slices.Clone(chosen.cer), 0)), false},
		"other capitals":           {"https://MyVault.vault.azure.net/certificates/NEW" + version, cer, true},
		"with the port of HTTPS":   {"https://myvault.vault.azure.net:443/certificates/new" + version, cer, true},
		"as Azure writes it":       {"https://myvault.vault.azure.net/certificates/new" + version, cer, true},
	} {
		az := fakeazure.New(vault("myvault"))
		sent := 0
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !writes(r) {
				return false
			}
			sent++
			_ = json.NewEncoder(w).Encode(map[string]any{"id": tt.id, "cer": tt.cer, "pwd": "hunter2", "attributes": map[string]any{"enabled": true}})
			return true
		}
		client, _ := connect(az)
		i, err := client.ImportCertificate(t.Context(), "myvault", "new", chosen)
		if p := Explain(err); tt.yes != (p == nil) || p != nil && (p.Reason != Unsure || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "new2") || i.Name != "") {
			t.Errorf("%s: got %+v, %+v", how, i, p)
		}
		if sent != 1 {
			t.Errorf("%s: sent %d changes", how, sent)
		}
	}
}

// Azure gets the password of a file, and its answer could repeat it, as it
// repeats a secret and as its no can quote what it was sent. No error does:
// neither what the window gets, nor what somebody could print of it. An
// answer that repeats the password is told in Strongroom's words, as the no
// or the unclear answer that it was.
func TestImportErrorsDoNotQuoteThePassword(t *testing.T) {
	quoted := chosen
	quoted.password = newValue(`hunter"2`)
	for name, answer := range map[string]struct {
		status int
		body   string
		file   Importable
		want   Reason
	}{
		"a yes that nobody expects":        {http.StatusCreated, `{"pwd":"hunter2","value":"hunter2"}`, chosen, Unsure},
		"a yes that is not one":            {http.StatusOK, `{"pwd":"hunter2","value":"hunter2"}`, chosen, Unsure},
		"a yes that nobody can read":       {http.StatusOK, `hunter2`, chosen, Unsure},
		"a no in a form that is not Azure": {http.StatusBadRequest, `{"code":"BadParameter","message":"hunter2 does not open it"}`, chosen, Unsure},
		"a fault":                          {http.StatusInternalServerError, `hunter2`, chosen, Unsure},
		"Azure's no":                       {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"Property pwd has the invalid value hunter2"}}`, chosen, Other},
		"Azure's no with more to it":       {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"The file cannot be read.","details":[{"message":"pwd was hunter2"}]}}`, chosen, Other},
		"Azure's no with it somewhere":     {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"The file cannot be read.","innererror":{"code":"hunter2"}}}`, chosen, Other},
		"Azure's no in the way of JSON":    {http.StatusBadRequest, `{"error":{"code":"BadParameter","message":"Property pwd has the invalid value hunter\u00222"}}`, quoted, Other},
		"Azure's no without the right":     {http.StatusForbidden, `{"error":{"code":"Forbidden","message":"hunter2 may not import","innererror":{"code":"ForbiddenByRbac"}}}`, chosen, NoRole},
		"a fault in Azure's words":         {http.StatusInternalServerError, `{"error":{"code":"InternalServerError","message":"hunter2 could not be used"}}`, chosen, Unsure},
		"a busy Azure in its words":        {http.StatusTooManyRequests, `{"error":{"code":"Throttled","message":"Too many requests with hunter2"}}`, chosen, Throttled},
	} {
		az := fakeazure.New(vault("myvault"))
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
		_, err := client.ImportCertificate(t.Context(), "myvault", "new", answer.file)
		if p := Explain(err); p == nil || p.Reason != answer.want || strings.Contains(err.Error(), "hunter") || strings.Contains(p.Message, "hunter") {
			t.Errorf("%s: got %v", name, err)
		}
		if strings.HasPrefix(name, "Azure's no") && err.Error() != "Azure refused the file. Its words are not shown here, because they repeat the password of the file or a part of the file" {
			t.Errorf("%s: got %v", name, err)
		}
		if len(changes(az)) != 1 {
			t.Errorf("%s: sent %v", name, changes(az))
		}
	}
	// A password can be a word that Strongroom has for an answer. Then that is
	// not shown either, and what else is known of the answer stays: here, that
	// it may not be Azure's.
	short := chosen
	short.password = newValue("Request")
	az := fakeazure.New(vault("myvault"))
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if writes(r) {
			w.WriteHeader(http.StatusBadRequest)
		}
		return writes(r)
	}
	client, _ := connect(az)
	_, err := client.ImportCertificate(t.Context(), "myvault", "new", short)
	if p := Explain(err); p == nil || p.Reason != Unsure || !p.Intercepted || strings.Contains(err.Error(), "Request") || p.Message != "the change was sent, and the answer to it is not shown here, because it repeats the password of the file or a part of the file" {
		t.Errorf("got %+v", p)
	}
}

// repeating answers an import with a status and, in the form of Azure's
// errors, with what say makes of what the request had.
func repeating(status int, say func(sent map[string]any) string) *fakeazure.Azure {
	az := fakeazure.New(vault("myvault"))
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if !writes(r) {
			return false
		}
		var sent map[string]any
		_ = json.NewDecoder(r.Body).Decode(&sent)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "BadParameter", "message": say(sent)}})
		return true
	}
	return az
}

// The file goes to Azure in the same request as its password: PEM as it is,
// with the private key in it, or the PKCS #12 file in base64. An answer can
// repeat that as well, all of it or a part, and no error does: neither what
// the window gets, nor what somebody could print of it. Such an answer is
// told in Strongroom's words, as the no or the unclear answer that it was.
func TestNoErrorRepeatsTheFileThatWasSent(t *testing.T) {
	key := ecKey(elliptic.P256())
	cert := signed(key, nil)
	fromPEM := must(OpenCertificate(t.Context(), []byte(asPEM(key, cert)), ""))
	fromPFX := must(OpenCertificate(t.Context(), must(pkcs12.Modern.Encode(key, cert, nil, "hunter2")), "hunter2"))
	keyAsPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: must(x509.MarshalPKCS8PrivateKey(key))}))
	line := strings.Split(keyAsPEM, "\n")[1]
	pfx := fromPFX.content.Reveal()
	for name, tt := range map[string]struct {
		file Importable
		says func(value string) string
	}{
		"all of PEM":                 {fromPEM, func(value string) string { return value }},
		"the private key of PEM":     {fromPEM, func(string) string { return keyAsPEM }},
		"a line of the private key":  {fromPEM, func(string) string { return line }},
		"all of a PFX":               {fromPFX, func(value string) string { return value }},
		"47 characters out of a PFX": {fromPFX, func(string) string { return pfx[len(pfx)/2:][:47] }},
	} {
		for status, want := range map[int]struct {
			reason  Reason
			message string
		}{
			http.StatusBadRequest:          {Other, "Azure refused the file. Its words are not shown here, because they repeat the password of the file or a part of the file"},
			http.StatusInternalServerError: {Unsure, "the change was sent, and the answer to it is not shown here, because it repeats the password of the file or a part of the file"},
		} {
			var said string
			az := repeating(status, func(sent map[string]any) string {
				said = tt.says(sent["value"].(string))
				return "Property value has the invalid value " + said
			})
			client, _ := connect(az)
			_, err := client.ImportCertificate(t.Context(), "myvault", "new", tt.file)
			p := Explain(err)
			if p == nil || p.Reason != want.reason || p.Message != want.message || err.Error() != want.message {
				t.Errorf("%s, %d: got %+v, %v", name, status, p, err)
				continue
			}
			// Nor does it have a part of what the answer has repeated.
			if told, _ := json.Marshal(p); len(said) < 47 || strings.Contains(string(told), said[10:34]) {
				t.Errorf("%s, %d: the answer said %q, and the window gets %s", name, status, said, told)
			}
			if len(changes(az)) != 1 {
				t.Errorf("%s, %d: sent %v", name, status, changes(az))
			}
		}
	}
	// An answer that repeats nothing of it is told as it was.
	client, _ := connect(repeating(http.StatusBadRequest, func(map[string]any) string { return "The file cannot be read." }))
	_, err := client.ImportCertificate(t.Context(), "myvault", "new", fromPEM)
	if p := Explain(err); p == nil || p.Reason != Other || p.Message != "The file cannot be read." {
		t.Errorf("got %v", err)
	}
}

// An answer can repeat the password in another writing than it was sent in:
// without the spaces at its ends, as JSON writes it inside a text, or as a URL
// writes it. That is not passed on either.
func TestNoErrorRepeatsThePasswordInAnotherWriting(t *testing.T) {
	key := ecKey(elliptic.P256())
	cert := signed(key, nil)
	for _, password := range []string{`correct"horse`, `correct\horse`, `correct&horse`, "correct horse", ` correct"horse `, "correct horse\n"} {
		file := must(OpenCertificate(t.Context(), must(pkcs12.Modern.Encode(key, cert, nil, password)), password))
		for writing, write := range map[string]func(string) string{
			"as it is":             func(p string) string { return p },
			"JSON in the text":     func(p string) string { return string(must(json.Marshal(map[string]string{"pwd": p}))) },
			"JSON as others write": func(p string) string { return strings.ReplaceAll(string(must(json.Marshal(p))), `\u0026`, "&") },
			"a URL":                url.QueryEscape,
			"a path of a URL":      url.PathEscape,
		} {
			client, _ := connect(repeating(http.StatusBadRequest, func(sent map[string]any) string {
				return "Property pwd has the invalid value " + write(sent["pwd"].(string))
			}))
			_, err := client.ImportCertificate(t.Context(), "myvault", "new", file)
			const want = "Azure refused the file. Its words are not shown here, because they repeat the password of the file or a part of the file"
			if p := Explain(err); p == nil || p.Reason != Other || p.Message != want || err.Error() != want {
				t.Errorf("%q, %s: got %v", password, writing, err)
			}
		}
	}
}

// A file can have a megabyte, and an answer can be as large. Looking for the
// one in the other takes as long as reading them does, and not that times the
// size of the file.
func TestALargeAnswerToALargeFileIsReadInTime(t *testing.T) {
	text := func() string {
		raw := make([]byte, CertificateFileSize)
		_, _ = rand.Read(raw)
		return base64.StdEncoding.EncodeToString(raw)[:CertificateFileSize]
	}
	file, said := text(), text()
	body := must(json.Marshal(map[string]any{"error": map[string]any{"code": "BadParameter", "message": said}}))
	raw := runtime.NewResponseError(&http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))})
	// Where the race detector reads along, everything takes several times as
	// long. Without a set of the pieces it would be minutes.
	most := time.Second
	if build, ok := debug.ReadBuildInfo(); ok && slices.Contains(build.Settings, debug.BuildSetting{Key: "-race", Value: "true"}) {
		most = 10 * time.Second
	}
	best := time.Hour
	for range 3 { // the computer may be busy with something else
		start := time.Now()
		if err := unsaid(raw, raw, "file", "the password of the file or a part of the file", "hunter2", file); err != raw {
			t.Fatalf("got %.200v", err)
		}
		best = min(best, time.Since(start))
	}
	if best > most {
		t.Errorf("it took %v", best)
	}
	// And it finds a part that is there, wherever it is.
	body = must(json.Marshal(map[string]any{"error": map[string]any{"code": "BadParameter", "message": said + file[len(file)-24:]}}))
	raw = runtime.NewResponseError(&http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body))})
	if err := unsaid(raw, raw, "file", "the password of the file or a part of the file", "hunter2", file); err == raw || strings.Contains(err.Error(), file[len(file)-24:]) {
		t.Errorf("got %.200v", err)
	}
}

// The SDK writes what Azure answers to the terminal for whoever starts a
// program with AZURE_SDK_GO_LOGGING set, before Strongroom has seen the
// answer, and Azure's no can repeat the password that it was sent. The SDK
// reads that variable as the program starts, so this test starts itself once
// more with it, and looks at what that writes.
func TestTheSDKWritesNoAnswerDown(t *testing.T) {
	if os.Getenv(startedAgain) == "" {
		again := exec.Command(os.Args[0], "-test.run=^TestTheSDKWritesNoAnswerDown$")
		again.Env = append(os.Environ(), "AZURE_SDK_GO_LOGGING=all", startedAgain+"=1")
		var wrote bytes.Buffer
		again.Stderr = &wrote
		if err := again.Run(); err != nil || wrote.Len() != 0 {
			t.Errorf("the SDK wrote %q, %v", wrote.String(), err)
		}
		return
	}
	az := fakeazure.New(vault("myvault"))
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if writes(r) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"BadParameter","message":"Property pwd has the invalid value hunter2"}}`))
		}
		return writes(r)
	}
	client, _ := connect(az)
	if _, err := client.ImportCertificate(t.Context(), "myvault", "new", chosen); err == nil || len(changes(az)) != 1 {
		t.Fatalf("got %v after %v", err, changes(az))
	}
}

// Go's own code for HTTP/2 writes down what it sends and gets for whoever
// starts a program with GODEBUG=http2debug set: every header, so the token,
// and where that is 2 the beginning of every body, which for an import has
// the password and the first of the file. It writes with the standard logger,
// and Strongroom lets that one write nothing. Go reads the variable as the
// program starts, so this test starts itself once more with it, sends an
// import through the transport that Strongroom uses, over HTTP/2, and looks at
// what that writes.
func TestGoWritesNoRequestDown(t *testing.T) {
	if os.Getenv(startedAgain) == "" {
		token := must(fakeazure.Credential{}.GetToken(t.Context(), policy.TokenRequestOptions{})).Token
		for _, level := range []string{"1", "2"} {
			again := exec.Command(os.Args[0], "-test.run=^TestGoWritesNoRequestDown$")
			again.Env = append(os.Environ(), "GODEBUG=http2debug="+level, startedAgain+"=1")
			var wrote bytes.Buffer
			again.Stderr = &wrote
			err := again.Run()
			for what, secret := range map[string]string{"the token": token, "the password": "hunter2", "the file": chosen.content.Reveal()[:40]} {
				if strings.Contains(wrote.String(), secret) {
					t.Errorf("http2debug=%s: Go wrote %s down, in %d bytes", level, what, wrote.Len())
				}
			}
			if err != nil {
				t.Errorf("http2debug=%s: %v: %.2000s", level, err, wrote.String())
			}
		}
		return
	}
	az := &losing{Azure: fakeazure.New(vault("myvault")), lost: func(*http.Request) bool { return false }}
	sent := 0
	az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if writes(r) && r.ProtoMajor == 2 {
			sent++
		}
		return false
	}
	// The server of the test has a certificate and an address of its own.
	server := wire(t, az).(*http.Transport)
	transport := egress.Transport()
	transport.Proxy, transport.DialContext = nil, server.DialContext
	transport.TLSClientConfig.RootCAs, transport.TLSClientConfig.ServerName = server.TLSClientConfig.RootCAs, server.TLSClientConfig.ServerName
	client := New(&fakeCredential{}, egress.New(transport))
	if _, err := client.ImportCertificate(t.Context(), "myvault", "new", chosen); err != nil || sent != 1 {
		t.Fatalf("got %v, and %d imports came over HTTP/2", err, sent)
	}
}

// startedAgain is set for a test that has started itself once more.
const startedAgain = "STRONGROOM_TEST_STARTED_AGAIN"

// Whatever Azure refuses about a file is its clear no, and is told in its
// words: a password that does not open the file, a certificate that has
// ended, a file that it cannot read.
func TestAzureRefusesAnImport(t *testing.T) {
	key := ecKey(elliptic.P256())
	ended := signed(key, func(c *x509.Certificate) { c.NotBefore, c.NotAfter = t0.AddDate(-2, 0, 0), t0.AddDate(-1, 0, 0) })
	open := func(file []byte, password string) Importable {
		return must(OpenCertificate(t.Context(), file, password))
	}
	wrong := chosen
	wrong.password = newValue("hunter3")
	garbled := chosen
	garbled.content = newValue("aHVudGVyMg==")
	asPEM1 := open([]byte(asPEM(key, signed(key, nil))), "")
	notPEM := asPEM1
	notPEM.PEM = false
	for name, tt := range map[string]struct {
		file Importable
		want string
	}{
		"a password that does not open it":   {wrong, "PKCS#12"},
		"a file that is not one":             {garbled, "PKCS#12"},
		"PEM that is not said to be PEM":     {notPEM, "PKCS#12"},
		"a certificate that has ended":       {open([]byte(asPEM(key, ended)), ""), "expired"},
		"a certificate that has ended, PFX":  {open(must(pkcs12.Modern.Encode(key, ended, nil, "")), ""), "expired"},
		"a PFX that is said to be PEM":       {Importable{PEM: true, cer: chosen.cer, content: chosen.content}, "PEM format"},
		"PEM with a line that Windows wrote": {Importable{PEM: true, cer: asPEM1.cer, content: newValue(strings.ReplaceAll(asPEM1.content.Reveal(), "\n", "\r\n"))}, "PEM format"},
	} {
		v := vault("myvault")
		az := fakeazure.New(v)
		client, _ := connect(az)
		_, err := client.ImportCertificate(t.Context(), "myvault", "new", tt.file)
		if p := Explain(err); p == nil || p.Reason != Other || !strings.Contains(p.Message, tt.want) || strings.Contains(err.Error(), "hunter") {
			t.Errorf("%s: got %+v", name, p)
		}
		if len(changes(az)) != 1 || len(v.Certificates)+len(v.Keys)+len(v.Secrets) != 0 {
			t.Errorf("%s: sent %v, and the vault has %d certificates", name, changes(az), len(v.Certificates))
		}
	}
}
