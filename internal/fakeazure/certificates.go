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

// making is a certificate that a vault was asked to make. It stays after the
// certificate is there, as in the real one: whoever asks hears how it ended.
type making struct {
	name   string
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
		v.making = append(slices.DeleteFunc(v.making, func(old *making) bool { return strings.EqualFold(old.name, name) }), m)
		reply(w, http.StatusAccepted, m.describe(v))
	}
}

// describe is what Azure says about a certificate that it was asked to make.
// Microsoft shows it for one that is in progress and for one that is there.
// What a failed one and a stopped one say is a guess.
func (m *making) describe(v *Vault) map[string]any {
	at := "https://" + v.Name + ".vault.azure.net/certificates/" + m.name
	answer := map[string]any{"id": at + "/pending", "issuer": map[string]any{"name": "Self"}, "cancellation_requested": m.status == Stopped, "status": m.status, "request_id": "9b1b1b8f1b0a4f0e8d2c5a6b7c8d9e0f"}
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
	now := time.Now().Truncate(time.Second)
	t := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: strings.TrimPrefix(m.policy.X509.Subject, "CN=")},
		DNSNames: m.policy.X509.Names.DNS, NotBefore: now, NotAfter: now.AddDate(0, m.policy.X509.Months, 0),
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
	v.keep(m.name, key, made).Policy = m.raw
}

// keep gives a vault a certificate with the key and the secret that Key Vault
// makes for it, or a version of each if the name has a certificate. The secret
// holds the private key and the certificate as a PKCS #12 file without a
// password.
func (v *Vault) keep(name string, key crypto.Signer, c *x509.Certificate) *Object {
	file, err := pkcs12.LegacyDES.Encode(key, c, nil, "")
	if err != nil {
		panic(err)
	}
	id, now := VersionID(), time.Now().Truncate(time.Second) // the same for all three
	var made *Object
	for _, kind := range with("certificates") {
		x := &Version{ID: id, Created: now, Updated: now, NotBefore: c.NotBefore, Expires: c.NotAfter}
		switch kind {
		case "certificates":
			x.CER, x.ContentType = c.Raw, "application/x-pkcs12"
		case "keys":
			x.Managed = true
			if public, ok := key.Public().(*ecdsa.PublicKey); ok {
				x.Key = public
			} else {
				x.Modulus = key.Public().(*rsa.PublicKey).N.Bytes()
			}
		case "secrets":
			x.Value, x.ContentType, x.Managed = base64.StdEncoding.EncodeToString(file), "application/x-pkcs12", true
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
