package azure

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"
	"software.sslmate.com/src/go-pkcs12"
)

// CertificateFileSize is how large a file with a certificate for an import
// can be. A certificate with its key and its chain takes a few thousand
// bytes.
const CertificateFileSize = 1 << 20

// mostCertificates is how many certificates such a file can hold: the one
// with the key and those that have signed it, with room to spare.
const mostCertificates = 10

// opening is how long a file may take to open. A PKCS #12 file says how often
// its password is to be stirred before it opens, and the library goes by what
// the file says, however much that is. What other programs ask for takes a
// fraction of a second. PEM can take as long too: an RSA key that fills the
// megabyte of a file takes twenty seconds to read.
var opening = 10 * time.Second

// oneFile is taken while a file is being opened: one at a time. What a file
// asks for cannot be stopped, so a file that asks for too much goes on after
// OpenCertificate has given up on it. Like this it keeps one processor busy,
// however often somebody tries.
var oneFile = make(chan struct{}, 1)

// openPFX opens a PKCS #12 file. The tests can make it stumble.
var openPFX = pkcs12.DecodeChain

// Importable is a certificate with its private key, as OpenCertificate has
// read them from a file and ImportCertificate sends them. Whoever made the
// file has made up what the certificate says about itself: Subject and Names
// are that text as it is, of any length, and with whatever characters.
type Importable struct {
	PEM        bool     // the file is PEM, and a PKCS #12 file if not
	Subject    string   // all of it, with every common name that it has
	Names      []string // the names that it is for: hosts, addresses, mail, URIs
	Unread     int      // how many more names it is for, of kinds that Strongroom does not read
	NotBefore  time.Time
	NotAfter   time.Time
	Thumbprint string // SHA-256 of the certificate, in hex
	Others     int    // how many other certificates come along

	cer      []byte // the certificate
	content  Value  // what Azure gets: what was read, as a PKCS #12 file in base64 or as PEM
	password Value  // of a PKCS #12 file
}

var (
	// Strongroom does not read every PFX file that there is, so this does not
	// say what the file is.
	errNoFile  = &finding{Other, "Strongroom cannot read the file as a PFX file with a certificate and its private key, nor as PEM"}
	errTooSlow = &finding{Other, "the file takes too long to open, so Strongroom has given up on it"}
)

// OpenCertificate reads a file that holds a certificate with its private key:
// a PKCS #12 file, which opens with its password, or PEM with a key that is
// not encrypted. A password that does not open the file is a problem of its
// own, WrongPassword, and so is one that is missing.
//
// A file can be made up by anybody. So it has a size, opening it has an end,
// and what it holds is checked: one private key, of a kind that Key Vault
// takes, one certificate that belongs to it, and no more certificates than a
// chain has. The errors say what is wrong with the file in Strongroom's
// words, and nothing of the password. Of what the file says they have one
// thing: what a part of PEM is called that Strongroom does not take, if that
// can be shown.
func OpenCertificate(ctx context.Context, file []byte, password string) (Importable, error) {
	if len(file) > CertificateFileSize {
		return Importable{}, &finding{Other, "the file is larger than 1 MiB, which is more than a certificate with its key takes"}
	}
	limit := time.NewTimer(opening)
	defer limit.Stop()
	select {
	case oneFile <- struct{}{}:
	case <-limit.C:
		return Importable{}, &finding{Other, "Strongroom is still at a file that took too long to open. Try again in a while, or quit Strongroom to end that"}
	case <-ctx.Done():
		return Importable{}, ctx.Err()
	}
	type result struct {
		file Importable
		err  error
	}
	done := make(chan result, 1)
	go func() {
		defer func() { <-oneFile }()
		defer func() {
			if recover() != nil {
				done <- result{err: errNoFile}
			}
		}()
		got, err := read(file, password)
		done <- result{got, err}
	}()
	select {
	case r := <-done:
		return r.file, r.err
	case <-limit.C:
		return Importable{}, errTooSlow
	case <-ctx.Done():
		return Importable{}, ctx.Err()
	}
}

// read is OpenCertificate without its end.
func read(file []byte, password string) (Importable, error) {
	var key crypto.PrivateKey
	var certs []*x509.Certificate
	var err error
	isPEM := bytes.Contains(file, []byte("-----BEGIN "))
	switch {
	case isPEM:
		key, certs, err = readPEM(file)
	// A PKCS #12 file wants its password in a form that has a place for the
	// first 65,536 characters of Unicode and for no other. What opens the
	// file stops at any other before it has looked at the file.
	case strings.ContainsFunc(password, func(r rune) bool { return r > 0xFFFF }):
		return Importable{}, &finding{WrongPassword, "the password has a character, such as an emoji, that Strongroom cannot open a file with. If it is the right password, the file needs another one before Strongroom can import it"}
	default:
		var first *x509.Certificate
		key, first, certs, err = openPFX(file, password)
		certs = append([]*x509.Certificate{first}, certs...)
	}
	var unknown pkcs12.NotImplementedError
	switch {
	case errors.Is(err, pkcs12.ErrIncorrectPassword) && password == "":
		return Importable{}, &finding{WrongPassword, "the file needs its password"}
	case errors.Is(err, pkcs12.ErrIncorrectPassword):
		return Importable{}, &finding{WrongPassword, "the password does not open the file"}
	case errors.As(err, &unknown):
		return Importable{}, &finding{Other, "the file is protected in a way that Strongroom does not know, so it cannot open it"}
	case !isPEM && err != nil:
		return Importable{}, errNoFile
	case err != nil:
		return Importable{}, err
	case len(certs) > mostCertificates:
		return Importable{}, &finding{Other, "the file has more than 10 certificates, which no chain needs"}
	}
	// Microsoft's page about keys names the ones that a vault keeps. Azure
	// would refuse another one, and that after the question. Of the curves,
	// Strongroom cannot read a key on P-256K.
	const takes = ". Key Vault takes an RSA key of 2048, 3072 or 4096 bits, and an EC key on the curve P-256, P-384, P-521 or P-256K"
	switch k := key.(type) {
	case *rsa.PrivateKey:
		if bits := k.N.BitLen(); bits < 2048 {
			return Importable{}, &finding{Other, "the private key in the file is an RSA key of " + strconv.Itoa(bits) + " bits" + takes}
		}
	case *ecdsa.PrivateKey:
		if !slices.Contains([]elliptic.Curve{elliptic.P256(), elliptic.P384(), elliptic.P521()}, k.Curve) {
			return Importable{}, &finding{Other, "the private key in the file is an EC key on the curve " + k.Curve.Params().Name + takes}
		}
	default:
		return Importable{}, &finding{Other, "the private key in the file is neither an RSA nor an EC key, and Key Vault imports no other"}
	}
	fits := -1
	for i, c := range certs {
		switch {
		case !belongs(key, c):
		case fits >= 0:
			return Importable{}, &finding{Other, "more than one certificate in the file belongs to its private key, so nobody knows which one to import"}
		default:
			fits = i
		}
	}
	if fits < 0 {
		return Importable{}, &finding{Other, "no certificate in the file belongs to its private key"}
	}
	leaf := certs[fits]
	subject, unread, ok := told(leaf)
	if !ok {
		return Importable{}, &finding{Other, "Strongroom cannot read everything that the certificate in the file is for"}
	}
	sum := sha256.Sum256(leaf.Raw)
	got := Importable{
		PEM: isPEM, Subject: subject, Names: namesOf(leaf), Unread: unread, NotBefore: leaf.NotBefore, NotAfter: leaf.NotAfter,
		Thumbprint: strings.ToUpper(hex.EncodeToString(sum[:])), Others: len(certs) - 1, cer: leaf.Raw,
	}
	others := slices.Concat(certs[:fits], certs[fits+1:])
	if !isPEM {
		// A PKCS #12 file can hold more than what was read here, and can say
		// that its key belongs to another certificate than the one that it
		// fits. So Azure gets what was read, written anew, and not the file. It
		// needs the password to open that. The file is locked with Triple DES
		// and SHA-1, as Windows has long written such files: Microsoft says
		// that its services read that best, and that some of them do not read
		// the stronger lock of today. A weak lock costs nothing here, because
		// the password goes to Azure with the file.
		again, err := pkcs12.LegacyDES.Encode(key, leaf, others, password)
		if err != nil {
			return Importable{}, &finding{Other, "the private key in the file cannot be read"}
		}
		got.content, got.password = newValue(base64.StdEncoding.EncodeToString(again)), newValue(password)
		return got, nil
	}
	// Key Vault wants the key in PKCS #8, and nothing in the file but the key
	// and the certificates. So it gets what was read, and none of the words
	// that a file can have around that. Microsoft's pages show such a file
	// with the certificate first and the key after it, and none of them shows
	// one with a chain. So the certificates come first, the one of the key in
	// front, and the key comes last.
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return Importable{}, &finding{Other, "the private key in the file cannot be read"}
	}
	text := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})
	for _, c := range others {
		text = append(text, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
	}
	text = append(text, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})...)
	got.content = newValue(string(text))
	return got, nil
}

// readPEM reads the private key and the certificates of a PEM file, and
// leaves out the words that it has around them. A key can be in any of the
// forms that OpenSSL writes. One that is encrypted is not opened: such a file
// has its own old ways of keeping a password, and a PKCS #12 file does that
// better.
//
// Nothing that looks like a part of the file is left out in silence. What
// reads PEM skips a part that is damaged, and one that does not begin at the
// start of a line, so the file is refused if it has more beginnings than
// parts that were read. A part that is neither a certificate nor a private
// key is refused as well, by what it is called.
func readPEM(file []byte) (crypto.PrivateKey, []*x509.Certificate, error) {
	// Some editors put a byte order mark in front of a text, and then the
	// first part does not begin at the start of a line.
	file = bytes.TrimPrefix(file, []byte("\xef\xbb\xbf"))
	var blocks []*pem.Block
	for block, rest := pem.Decode(file); block != nil; block, rest = pem.Decode(rest) {
		blocks = append(blocks, block)
	}
	if bytes.Count(file, []byte("-----BEGIN ")) > len(blocks) {
		return nil, nil, &finding{Other, "the file has a part that Strongroom cannot read. It begins as a certificate or a key does, and is damaged or is not PEM"}
	}
	var key crypto.PrivateKey
	var certs []*x509.Certificate
	for _, block := range blocks {
		_, locked := block.Headers["DEK-Info"]
		var err error
		var found crypto.PrivateKey
		switch {
		case block.Type == "CERTIFICATE", block.Type == "X509 CERTIFICATE":
			c, bad := x509.ParseCertificate(block.Bytes)
			if bad != nil {
				return nil, nil, &finding{Other, "a certificate in the file cannot be read"}
			}
			certs = append(certs, c)
			continue
		case block.Type == "ENCRYPTED PRIVATE KEY", locked && strings.HasSuffix(block.Type, "PRIVATE KEY"):
			return nil, nil, &finding{Other, "the private key in the file is encrypted. Strongroom opens a key with a password only in a PFX file"}
		case block.Type == "PRIVATE KEY":
			found, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		case block.Type == "RSA PRIVATE KEY":
			found, err = x509.ParsePKCS1PrivateKey(block.Bytes)
		case block.Type == "EC PRIVATE KEY":
			found, err = x509.ParseECPrivateKey(block.Bytes)
		case block.Type == "EC PARAMETERS":
			// OpenSSL writes the curve of an EC key in front of it. The key
			// says it once more.
			continue
		default:
			const only = ". Strongroom imports a file with certificates and one private key, and with nothing else"
			if !Shown(block.Type, 40) {
				return nil, nil, &finding{Other, "the file has a part with a name that cannot be shown here" + only}
			}
			return nil, nil, &finding{Other, "the file has a part that is called " + strconv.Quote(block.Type) + only}
		}
		switch {
		case err != nil:
			return nil, nil, &finding{Other, "the private key in the file cannot be read"}
		case key != nil:
			return nil, nil, &finding{Other, "the file has more than one private key"}
		}
		key = found
	}
	switch {
	case len(certs) == 0:
		return nil, nil, &finding{Other, "the file has no certificate"}
	case key == nil:
		return nil, nil, &finding{Other, "the file has no private key, and Key Vault imports a certificate only with its key"}
	}
	return key, certs, nil
}

// told is what a certificate says that it is for, where Go says less than the
// certificate does: its subject, and how many names it has that namesOf does
// not list. It is false if Strongroom cannot read either of them.
//
// Of a subject with several common names Go keeps the last, and another
// program may show the first. So the subject is written from the certificate
// itself, as Go writes one, with all that it has.
//
// Go reads the names that are hosts, addresses, mail and URIs, and passes
// over the others: a user of a domain, a name in a directory. It reads one
// name or none of each entry in the list, so what the list has more than Go
// has read is what it has passed over. Go leaves what comes after the list,
// and here that is not read at all.
func told(c *x509.Certificate) (subject string, unread int, ok bool) {
	var parts pkix.RDNSequence
	if rest, err := asn1.Unmarshal(c.RawSubject, &parts); err != nil || len(rest) != 0 {
		return "", 0, false
	}
	for _, e := range c.Extensions {
		if !e.Id.Equal(asn1.ObjectIdentifier{2, 5, 29, 17}) {
			continue
		}
		var names []asn1.RawValue
		if rest, err := asn1.Unmarshal(e.Value, &names); err != nil || len(rest) != 0 {
			return "", 0, false
		}
		unread += len(names)
	}
	unread -= len(c.DNSNames) + len(c.IPAddresses) + len(c.EmailAddresses) + len(c.URIs)
	return parts.String(), unread, true
}

// withoutPassword is the error of an import, unless it says the password of
// the file. Azure gets the password, and what it answers can repeat what it
// was sent: its no to a secret names the property that it does not like. Such
// an answer is not passed on, neither in Azure's words nor as the error of
// the SDK, which holds all of the answer. What is left of it is what it was:
// Azure's no, or an answer that leaves open whether the change was made.
func withoutPassword(err error, password Value) error {
	secret := password.Reveal()
	p := Explain(err)
	// The error of the SDK has the answer as it came, and the message has what
	// JSON makes of it.
	if secret == "" || !strings.Contains(err.Error(), secret) && !strings.Contains(p.Message, secret) {
		return err
	}
	if p.Reason != Unsure {
		return &finding{Other, "Azure refused the file. Its words are not shown here, because they repeat the password of the file"}
	}
	kept := &finding{Unsure, "the change was sent, and the answer to it is not shown here, because it repeats the password of the file"}
	if p.Intercepted {
		return errors.Join(kept, errNotAzure)
	}
	return kept
}

// namesOf lists what a certificate is for, as CertificateDetails does.
func namesOf(c *x509.Certificate) []string {
	names := append([]string{}, c.DNSNames...)
	for _, ip := range c.IPAddresses {
		names = append(names, ip.String())
	}
	names = append(names, c.EmailAddresses...)
	for _, u := range c.URIs {
		names = append(names, u.String())
	}
	return names
}

// ImportCertificate sends a certificate with its private key to a vault,
// under a name that has no certificate: as a new certificate, it does not
// become a version of one that is there. The certificate is switched on.
//
// It is sent once. Azure's yes has to name this certificate in this vault,
// and to hold the certificate that file is about. Without a clear answer
// within two minutes nobody knows whether Azure has it, and the error says so.
func (c *Client) ImportCertificate(ctx context.Context, vault, name string, file Importable) (Item, error) {
	v, err := c.open(vault)
	if err != nil {
		return Item{}, err
	}
	if err := CheckItem(name, ""); err != nil {
		return Item{}, err
	}
	if len(file.cer) == 0 {
		return Item{}, errors.New("there is no file to import")
	}
	if err := v.free(ctx, vault, name, "imported"); err != nil {
		return Item{}, err
	}
	p := azcertificates.ImportCertificateParameters{
		Base64EncodedCertificate: new(file.content.Reveal()),
		CertificateAttributes:    &azcertificates.CertificateAttributes{Enabled: new(true)},
	}
	switch {
	case file.PEM:
		// Azure takes a file for a PKCS #12 file unless it is told otherwise.
		p.CertificatePolicy = &azcertificates.CertificatePolicy{SecretProperties: &azcertificates.SecretProperties{ContentType: new("application/x-pem-file")}}
	case file.password.Reveal() != "":
		p.Password = new(file.password.Reveal())
	}
	change, cancel := context.WithTimeout(once(ctx), patience)
	defer cancel()
	got, err := v.certificates.ImportCertificate(change, name, p, nil)
	if err != nil {
		return Item{}, withoutPassword(unsure(change, err), file.password)
	}
	if err := about(vault, Certificate, name, string(value(got.ID))); err != nil {
		return Item{}, err
	}
	if !bytes.Equal(got.CER, file.cer) {
		return Item{}, &finding{Unsure, "the answer was a yes that is not about the certificate in the file"}
	}
	return certificateItem(&azcertificates.CertificateProperties{ID: got.ID, Attributes: got.Attributes, Tags: got.Tags}), nil
}
