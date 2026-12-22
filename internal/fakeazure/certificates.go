package fakeazure

import (
	"cmp"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

// How the making of a certificate can end without a certificate, as Azure
// calls it. Microsoft writes the second one with one l as well.
const (
	Fails   = "failed"
	Stopped = "cancelled"
	Stalls  = "inProgress"
)

// RequestID is what the fake calls the nth request for a certificate that a
// vault has taken, from 1 on. The real one makes up a number of that length
// for each.
func RequestID(n int) string { return fmt.Sprintf("%032x", n) }

// making is a certificate that a vault was asked to make. It stays after the
// certificate is there, as in the real one: whoever asks hears how it ended.
type making struct {
	name   string
	id     string // of the request, as RequestID has it
	policy wish
	raw    map[string]any // the policy as it was asked for
	looks  int
	status string
}

// wish is what the fake reads of the policy of a certificate.
type wish struct {
	Issuer *struct {
		Name string `json:"name"`
	} `json:"issuer"`
	Key struct {
		Kind  string `json:"kty"`
		Size  int    `json:"key_size"`
		Curve string `json:"crv"`
	} `json:"key_props"`
	Secret struct {
		ContentType string `json:"contentType"`
	} `json:"secret_props"`
	X509 struct {
		Subject string `json:"subject"`
		Names   struct {
			DNS []string `json:"dns_names"`
		} `json:"sans"`
		Months int      `json:"validity_months"`
		Usage  []string `json:"key_usage"`
		For    []string `json:"ekus"`
	} `json:"x509_props"`
}

// taken answers a request for a new certificate whose name the vault does not
// give away, and says whether it has answered. Microsoft says that a request
// for a name which is in use fails with a 409, and that none is taken while
// Azure makes a certificate of that name, in the words that are here. The
// words for the name of a deleted certificate are those that Azure has for a
// deleted secret. A certificate needs its name for a key and a secret as well.
// So it is a guess that the name of a deleted key or secret is refused in the
// same way, and the words for a key or a secret that is there are made up.
func (v *Vault) taken(w http.ResponseWriter, name string) bool {
	same := func(o *Object) bool { return strings.EqualFold(o.Name, name) }
	switch {
	case slices.ContainsFunc(with("certificates"), func(kind string) bool { return v.deleted(kind, name) >= 0 }):
		fail(w, http.StatusConflict, "Conflict", "Certificate "+name+" is currently in a deleted but recoverable state, and its name cannot be reused; in this state, the certificate can only be recovered or purged.", "ObjectIsDeletedButRecoverable")
	case slices.ContainsFunc(v.making, func(m *making) bool { return strings.EqualFold(m.name, name) && m.status == Stalls }):
		fail(w, http.StatusConflict, "Forbidden", "A new key vault certificate can not be created or imported while a pending key vault certificate's status is inProgress.", "")
	case !slices.ContainsFunc(v.Certificates, same) && (slices.ContainsFunc(v.Keys, same) || slices.ContainsFunc(v.Secrets, same)):
		fail(w, http.StatusConflict, "Conflict", "The name "+name+" is already in use by a key or a secret of this key vault.", "")
	default:
		return false
	}
	return true
}

// createCertificate takes the request for a certificate that the vault signs
// itself, and makes it later: when somebody has looked often enough. Microsoft
// says what a request holds and that the yes to it is a 202 which names what
// is pending. It does not say how the real one refuses a policy. So these are
// guesses: that an issuer other than Self, a subject that is not one name, a
// time that is no number of months, a key that the fake does not make, and an
// EC key that is to encrypt keys are each a 400 with the code BadParameter.
func (a *Azure) createCertificate(w http.ResponseWriter, r *http.Request) {
	v, _ := a.find(r, "certificates")
	name := r.PathValue("name")
	if v.taken(w, name) {
		return
	}
	var body struct {
		Policy json.RawMessage `json:"policy"`
	}
	m := &making{name: name, status: Stalls}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || json.Unmarshal(body.Policy, &m.policy) != nil || json.Unmarshal(body.Policy, &m.raw) != nil {
		fail(w, http.StatusBadRequest, "BadParameter", "Property policy is required.", "")
		return
	}
	p := m.policy
	cn, named := strings.CutPrefix(p.X509.Subject, "CN=")
	curves := []string{"P-256", "P-384", "P-521"}
	switch {
	case p.Issuer == nil || p.Issuer.Name != "Self":
		fail(w, http.StatusBadRequest, "BadParameter", "The fake only makes certificates that sign themselves.", "")
	case !named || cn == "" || strings.ContainsAny(cn, `,+"\<>;=`):
		fail(w, http.StatusBadRequest, "BadParameter", "The fake only reads a subject that is one common name.", "")
	case p.X509.Months < 1:
		fail(w, http.StatusBadRequest, "BadParameter", "Property validity_months is required.", "")
	case !(p.Key.Kind == "RSA" && p.Key.Curve == "" && slices.Contains([]int{0, 2048, 3072, 4096}, p.Key.Size)) && !(p.Key.Kind == "EC" && p.Key.Size == 0 && (p.Key.Curve == "" || slices.Contains(curves, p.Key.Curve))):
		fail(w, http.StatusBadRequest, "BadParameter", "The fake only makes RSA keys of 2048, 3072 or 4096 bits and EC keys on P-256, P-384 or P-521.", "")
	case p.Key.Kind == "EC" && slices.Contains(p.X509.Usage, "keyEncipherment"):
		fail(w, http.StatusBadRequest, "BadParameter", "An EC key cannot be used for keyEncipherment.", "")
	default:
		v.asked++
		m.id = RequestID(v.asked)
		v.making = append(slices.DeleteFunc(v.making, func(old *making) bool { return strings.EqualFold(old.name, name) }), m)
		reply(w, http.StatusAccepted, m.describe(v))
	}
}

// describe is what Azure says about a certificate that it was asked to make.
// Microsoft shows it for one that is in progress and for one that is there.
// What a failed one and a stopped one say is a guess.
func (m *making) describe(v *Vault) map[string]any {
	at := "https://" + v.Name + ".vault.azure.net/certificates/" + m.name
	answer := map[string]any{"id": at + "/pending", "issuer": map[string]any{"name": "Self"}, "cancellation_requested": m.status == Stopped, "status": m.status, "request_id": m.id}
	switch m.status {
	case Stalls:
		answer["status_details"] = "Pending certificate created. Certificate request is in progress. This may take some time based on the issuer provider. Please check again later."
	case Fails:
		answer["status_details"] = "The certificate could not be created."
		answer["error"] = map[string]any{"code": "CertificateOperationFailed", "message": "The issuer could not sign the certificate."}
	case "completed":
		answer["target"] = at
	}
	return answer
}

// pendingCertificate tells how far a certificate is, and makes it once
// somebody has looked as often as Looks says.
func (a *Azure) pendingCertificate(w http.ResponseWriter, r *http.Request) {
	v, _ := a.find(r, "certificates")
	i := slices.IndexFunc(v.making, func(m *making) bool { return strings.EqualFold(m.name, r.PathValue("name")) })
	if i < 0 {
		fail(w, http.StatusNotFound, "PendingCertificateNotFound", "Pending certificate not found: "+r.PathValue("name"), "")
		return
	}
	m := v.making[i]
	if m.looks++; m.status == Stalls && m.looks >= a.Looks {
		if m.status = a.Ends; m.status == "" {
			m.status = "completed"
			v.issue(m)
		}
	}
	reply(w, http.StatusOK, m.describe(v))
}

// lasts says from when to when a certificate is valid that is made at now for
// so many months. Azure counts them in UTC, whatever the zone of the machine.
func lasts(now time.Time, months int) (from, to time.Time) {
	from = now.UTC().Truncate(time.Second)
	return from, from.AddDate(0, months, 0)
}

// issue makes the certificate that was asked for, signed with its own key.
func (v *Vault) issue(m *making) {
	var key crypto.Signer
	var err error
	if p := m.policy.Key; p.Kind == "RSA" {
		key, err = rsa.GenerateKey(rand.Reader, cmp.Or(p.Size, 2048))
	} else {
		curve := map[string]elliptic.Curve{"P-384": elliptic.P384(), "P-521": elliptic.P521()}[p.Curve]
		key, err = ecdsa.GenerateKey(cmp.Or(curve, elliptic.P256()), rand.Reader)
	}
	if err != nil {
		panic(err)
	}
	from, to := lasts(time.Now(), m.policy.X509.Months)
	t := &x509.Certificate{
		SerialNumber: big.NewInt(from.UnixNano()), Subject: pkix.Name{CommonName: strings.TrimPrefix(m.policy.X509.Subject, "CN=")},
		DNSNames: m.policy.X509.Names.DNS, NotBefore: from, NotAfter: to,
	}
	if slices.Contains(m.policy.X509.Usage, "digitalSignature") {
		t.KeyUsage |= x509.KeyUsageDigitalSignature
	}
	if slices.Contains(m.policy.X509.Usage, "keyEncipherment") {
		t.KeyUsage |= x509.KeyUsageKeyEncipherment
	}
	for _, id := range m.policy.X509.For {
		// The two that the portal gives a certificate. The fake knows no other.
		if use, ok := map[string]x509.ExtKeyUsage{"1.3.6.1.5.5.7.3.1": x509.ExtKeyUsageServerAuth, "1.3.6.1.5.5.7.3.2": x509.ExtKeyUsageClientAuth}[id]; ok {
			t.ExtKeyUsage = append(t.ExtKeyUsage, use)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	if err != nil {
		panic(err)
	}
	made, err := x509.ParseCertificate(der)
	if err != nil {
		panic(err)
	}
	v.keep(m.name, key, []*x509.Certificate{made}, false).Policy = m.raw
}

// keep gives a vault a certificate with the key and the secret that Key Vault
// makes for it, or a version of each if the name has a certificate. The secret
// holds the private key and all the certificates, the one of the key first:
// as a PKCS #12 file without a password, or as PEM.
func (v *Vault) keep(name string, key crypto.Signer, chain []*x509.Certificate, asPEM bool) *Object {
	leaf := chain[0]
	var value string
	contentType := "application/x-pkcs12"
	if asPEM {
		contentType = "application/x-pem-file"
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			panic(err)
		}
		text := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
		for _, c := range chain {
			text = append(text, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})...)
		}
		value = string(text)
	} else {
		file, err := pkcs12.LegacyDES.Encode(key, leaf, chain[1:], "")
		if err != nil {
			panic(err)
		}
		value = base64.StdEncoding.EncodeToString(file)
	}
	id, now := VersionID(), time.Now().Truncate(time.Second) // the same for all three
	var made *Object
	for _, kind := range with("certificates") {
		x := &Version{ID: id, Created: now, Updated: now, NotBefore: leaf.NotBefore, Expires: leaf.NotAfter}
		switch kind {
		case "certificates":
			x.CER, x.ContentType = leaf.Raw, contentType
		case "keys":
			x.Managed = true
			if public, ok := key.Public().(*ecdsa.PublicKey); ok {
				x.Key = public
			} else {
				x.Modulus = key.Public().(*rsa.PublicKey).N.Bytes()
			}
		case "secrets":
			x.Value, x.ContentType, x.Managed = value, contentType, true
		}
		live := v.live(kind)
		i := slices.IndexFunc(*live, func(o *Object) bool { return strings.EqualFold(o.Name, name) })
		if i < 0 {
			*live = append(*live, &Object{Name: name})
			i = len(*live) - 1
		}
		o := (*live)[i]
		o.Versions = append(o.Versions, x)
		if kind == "certificates" {
			made = o
		}
	}
	return made
}

// importCertificate takes a certificate with its private key: a PKCS #12 file
// in base64 that opens with the password, or PEM as it is, if the policy says
// that it is PEM. Microsoft says what a request and the yes to it hold, that a
// PEM file has the certificates and an unencrypted key in PKCS #8, and that
// Azure does not take a certificate which has ended. It does not say in which
// words the real one refuses a file. Those for a PEM file are from its page of
// questions, the others are guesses, and so is that each of them is a 400
// with the code BadParameter.
func (a *Azure) importCertificate(w http.ResponseWriter, r *http.Request) {
	v, _ := a.find(r, "certificates")
	name := r.PathValue("name")
	if v.taken(w, name) {
		return
	}
	var body struct {
		Value    string `json:"value"`
		Password string `json:"pwd"`
		Policy   wish   `json:"policy"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Value == "" {
		fail(w, http.StatusBadRequest, "BadParameter", "Property value is required.", "")
		return
	}
	var key crypto.PrivateKey
	var chain []*x509.Certificate
	asPEM := body.Policy.Secret.ContentType == "application/x-pem-file"
	if asPEM {
		ok := !strings.Contains(body.Value, "\r")
		for block, rest := pem.Decode([]byte(body.Value)); ok && block != nil; block, rest = pem.Decode(rest) {
			var err error
			switch {
			case len(block.Headers) > 0:
				ok = false
			case block.Type == "CERTIFICATE":
				var c *x509.Certificate
				c, err = x509.ParseCertificate(block.Bytes)
				chain = append(chain, c)
			case block.Type == "PRIVATE KEY" && key == nil:
				key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
			default:
				ok = false
			}
			ok = ok && err == nil
		}
		if !ok || key == nil || len(chain) == 0 {
			fail(w, http.StatusBadRequest, "BadParameter", "The specified PEM X.509 certificate content is in an unexpected format. Check if certificate is in valid PEM format.", "")
			return
		}
	} else {
		raw, err := base64.StdEncoding.DecodeString(body.Value)
		var first *x509.Certificate
		var others []*x509.Certificate
		if err == nil {
			key, first, others, err = pkcs12.DecodeChain(raw, body.Password)
		}
		if err != nil {
			fail(w, http.StatusBadRequest, "BadParameter", "The specified PKCS#12 X.509 certificate content can not be read. Please check if certificate is in valid PKCS#12 format.", "")
			return
		}
		chain = append([]*x509.Certificate{first}, others...)
	}
	// The certificate that the key is for comes first.
	signer, _ := key.(crypto.Signer)
	i := slices.IndexFunc(chain, func(c *x509.Certificate) bool {
		public, ok := c.PublicKey.(interface{ Equal(crypto.PublicKey) bool })
		return signer != nil && ok && public.Equal(signer.Public())
	})
	switch {
	case i < 0:
		fail(w, http.StatusBadRequest, "BadParameter", "The private key does not match any certificate in the content.", "")
		return
	case chain[i].NotAfter.Before(time.Now()):
		fail(w, http.StatusBadRequest, "BadParameter", "The certificate has expired and cannot be imported.", "")
		return
	}
	chain = append([]*x509.Certificate{chain[i]}, slices.Concat(chain[:i], chain[i+1:])...)
	o := v.keep(name, signer, chain, asPEM)
	answer := whole(v, "certificates", o, o.Versions[len(o.Versions)-1])
	answer["policy"] = policyOf(o)
	reply(w, http.StatusOK, answer)
}

// NewCertificateFile returns a certificate that signs itself, with its private
// key, as a PKCS #12 file that opens with the password.
func NewCertificateFile(name string, from, to time.Time, password string) []byte {
	der, k := newCertificate(name, from, to)
	c, err := x509.ParseCertificate(der)
	if err != nil {
		panic(err)
	}
	file, err := pkcs12.Modern.Encode(k, c, nil, password)
	if err != nil {
		panic(err)
	}
	return file
}
