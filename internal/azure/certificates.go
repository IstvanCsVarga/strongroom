package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"
)

// CertificateSpec is a certificate as somebody wants it made: one that signs
// itself. Strongroom makes no other. What is not in here is the same for all
// of them: see policyFor.
type CertificateSpec struct {
	Name       string   `json:"name"`
	CommonName string   `json:"commonName"` // whom it is for. Strongroom makes the subject of it
	Names      []string `json:"names"`      // the host names that it is for, if any
	Months     int      `json:"months"`     // how long it is valid
	Kind       string   `json:"kind"`       // of its key, as in a KeySpec: RSA or EC
	Size       int      `json:"size"`
	Curve      string   `json:"curve"`
}

// Key is the key that such a certificate gets.
func (s CertificateSpec) Key() KeySpec {
	return KeySpec{Name: s.Name, Kind: s.Kind, Size: s.Size, Curve: s.Curve}
}

// hostName is a name as DNS has it, which can begin with a star for all names
// below it. CheckCertificate takes less: an address is written like this too.
var hostName = regexp.MustCompile(`^(\*\.)?([0-9A-Za-z]([0-9A-Za-z-]{0,61}[0-9A-Za-z])?\.)*[0-9A-Za-z]([0-9A-Za-z-]{0,61}[0-9A-Za-z])?$`)

// CheckCertificate has an error for a certificate that Strongroom does not
// make, which says what to change. Its key is checked as CheckKey does it.
//
// The common name becomes the subject, and Azure reads a subject as a list of
// parts. So it has none of the characters that begin, end or join such a part:
// whatever it says, it stays one name, and the subject is the one that the
// user was asked about.
func CheckCertificate(spec CertificateSpec) error {
	if err := CheckKey(spec.Key()); err != nil {
		return err
	}
	cn := spec.CommonName
	if !Shown(cn, 64) || strings.TrimSpace(cn) != cn || strings.ContainsFunc(cn, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" .-_*@()'", r)
	}) {
		return errors.New("the common name says whom the certificate is for, such as a host name. It has up to 64 letters, digits, spaces and . - _ * @ ( ) '")
	}
	if len(spec.Names) > 10 {
		return errors.New("a certificate that Strongroom makes is for up to 10 names")
	}
	for _, name := range spec.Names {
		if len(name) > 253 || !hostName.MatchString(name) {
			return fmt.Errorf("%s is not a host name, such as www.example.com or *.example.com", quoted(name, 253))
		}
		// An address is written as a host name is, and some programs read
		// every name that ends in a number as one, also in a number as
		// programmers write it: 0x and the digits of sixteen. No host name
		// ends so.
		last := strings.ToLower(name[strings.LastIndexByte(name, '.')+1:])
		if strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "" {
			return fmt.Errorf("%q ends in a number, as an address does. Strongroom makes a certificate for host names, such as www.example.com", name)
		}
		// A star in front of one part is for all that ends so, such as every
		// name in com.
		if strings.HasPrefix(name, "*.") && strings.Count(name, ".") == 1 {
			return fmt.Errorf("%q would be for every host name that ends in %s. After the star, a host name has two parts or more, as *.example.com has", name, name[1:])
		}
	}
	if spec.Months < 1 || spec.Months > 120 {
		return errors.New("a certificate is valid for 1 to 120 months")
	}
	return nil
}

// KeyUsage is what the key of a new certificate is for. An RSA key signs and
// encrypts the keys of a connection, which is what Azure gives a certificate
// that names nothing. An EC key only signs.
func KeyUsage(kind string) []string {
	if kind == "RSA" {
		return []string{"digitalSignature", "keyEncipherment"}
	}
	return []string{"digitalSignature"}
}

// policyFor is what Azure is asked for a certificate that CheckCertificate
// lets through. The vault signs it itself. Its private key can leave the vault
// as a PKCS #12 file, so that Strongroom can export it. Azure renews it when
// four fifths of its time are over, which is what the portal chooses, and
// with a new key. It is for servers and clients to show who they are, as the
// portal has it. And it is switched on. All of that is named, so that nothing
// is left to what Azure does if nobody says.
func policyFor(spec CertificateSpec) azcertificates.CreateCertificateParameters {
	key := &azcertificates.KeyProperties{KeyType: new(azcertificates.KeyType(spec.Kind)), Exportable: new(true), ReuseKey: new(false)}
	if spec.Kind == "RSA" {
		key.KeySize = new(int32(spec.Size))
	} else {
		key.Curve = new(azcertificates.CurveName(spec.Curve))
	}
	x := &azcertificates.X509CertificateProperties{
		Subject: new("CN=" + spec.CommonName), ValidityInMonths: new(int32(spec.Months)),
		EnhancedKeyUsage: []*string{new("1.3.6.1.5.5.7.3.1"), new("1.3.6.1.5.5.7.3.2")},
	}
	for _, usage := range KeyUsage(spec.Kind) {
		x.KeyUsage = append(x.KeyUsage, new(azcertificates.KeyUsageType(usage)))
	}
	if len(spec.Names) > 0 {
		x.SubjectAlternativeNames = &azcertificates.SubjectAlternativeNames{}
		for _, name := range spec.Names {
			x.SubjectAlternativeNames.DNSNames = append(x.SubjectAlternativeNames.DNSNames, &name)
		}
	}
	return azcertificates.CreateCertificateParameters{
		CertificateAttributes: &azcertificates.CertificateAttributes{Enabled: new(true)},
		CertificatePolicy: &azcertificates.CertificatePolicy{
			IssuerParameters: &azcertificates.IssuerParameters{Name: new("Self")},
			KeyProperties:    key, X509CertificateProperties: x,
			SecretProperties: &azcertificates.SecretProperties{ContentType: new("application/x-pkcs12")},
			LifetimeActions: []*azcertificates.LifetimeAction{{
				Trigger: &azcertificates.LifetimeActionTrigger{LifetimePercentage: new(int32(80))},
				Action:  &azcertificates.LifetimeActionType{ActionType: new(azcertificates.CertificatePolicyActionAutoRenew)},
			}},
		},
	}
}

// Making is how far Azure is with a certificate that it was asked to make.
type Making string

const (
	Made       Making = "made"        // the certificate is there
	Failed     Making = "failed"      // Azure could not make it
	Cancelled  Making = "cancelled"   // somebody has stopped the making of it
	InProgress Making = "in-progress" // Azure has said that it is still at it
	Unseen     Making = "unseen"      // Azure has begun, and nobody has seen how far it is
	Unshown    Making = "unshown"     // Azure has said that it is made, and has not shown it
)

// Creation is what has become of a certificate that Azure has said it makes.
type Creation struct {
	State Making
	Item  Item   // for Made
	Why   string // for Failed: Azure's words, as plain leaves them, if it has any
}

// CreateCertificate asks Azure for a new certificate that signs itself, and
// tells what has become of it. If the name is taken, it changes nothing: Key
// Vault itself would add a version to the certificate that is there.
//
// Azure makes a certificate in the background, and its yes to the request
// says that it has begun. The request is sent once. If no clear answer to it
// comes within two minutes, nobody knows whether Azure makes the certificate,
// and the error says so. After a yes, CreateCertificate looks how Azure gets
// on until it says how that has ended, but not for good: see follow. Whatever
// the looks say is a Creation and no error, also that nobody has seen how it
// went, or that Azure has made the certificate and has not shown it, and none
// of them sends the request again.
func (c *Client) CreateCertificate(ctx context.Context, vault string, spec CertificateSpec) (Creation, error) {
	if err := CheckCertificate(spec); err != nil {
		return Creation{}, err
	}
	v, err := c.open(vault)
	if err != nil {
		return Creation{}, err
	}
	if err := c.free(ctx, v, vault, spec.Name, "made"); err != nil {
		return Creation{}, err
	}
	request, err := c.begin(ctx, vault, spec.Name, policyFor(spec))
	if err != nil {
		return Creation{}, err
	}
	return v.follow(ctx, vault, spec.Name, request), nil
}

// free has an error if the vault has a certificate of that name, and if Azure
// does not say. As for a new key, its answer about the versions of the name
// is a list, an empty one where the name is free, and each entry says which
// certificate it is about. An answer without a list, or with an entry that
// says nothing, does not tell that the name is free, so nothing is sent then,
// and done says what was not: made or imported. The look has an end, as
// everything has that is read before a change: each page has two minutes,
// and all of them ten together, as look says.
func (c *Client) free(ctx context.Context, v *vaultClient, vault, name, done string) error {
	unread := false
	versions := list("/certificates/"+name+"/versions", v.certificates.NewListCertificatePropertiesVersionsPager(name, nil), func(p azcertificates.ListCertificatePropertiesVersionsResponse) []Item {
		items := convert(p.Value, certificateItem)
		unread = p.Value == nil || len(items) != len(p.Value)
		return items
	})
	reading, cancel := c.look(ctx)
	defer cancel()
	for versions.More() {
		page, err := versions.Next(reading)
		if p := Explain(err); p != nil && p.Reason == NotFound {
			break
		}
		if err != nil {
			return err
		}
		if unread {
			return &finding{Intercepted, "what came back for the versions of " + name + " is not a list as Azure sends it, so the certificate was not " + done}
		}
		if len(page) > 0 {
			return &finding{Exists, fmt.Sprintf("%s already has a certificate named %s, and Strongroom gives a certificate no new version. Choose another name", vault, name)}
		}
	}
	return nil
}

// begin sends the request for a new certificate, once. Azure's yes names the
// request that it has taken, as pending says, and has a number for it, which
// begin returns. CheckCertificate has checked the name.
func (c *Client) begin(ctx context.Context, vault, name string, p azcertificates.CreateCertificateParameters) (string, error) {
	v, err := c.open(vault)
	if err != nil {
		return "", err
	}
	change, cancel := context.WithTimeout(once(ctx), patience)
	defer cancel()
	taken, err := v.certificates.CreateCertificate(change, name, p, nil)
	if err != nil {
		return "", unsure(change, err)
	}
	return value(taken.RequestID), pending(vault, name, string(value(taken.ID)))
}

// pending is for the ID in what Azure says about a certificate that it makes.
// It names the certificate as about wants it, and ends where Azure keeps what
// it is still making: https://myvault.vault.azure.net/certificates/name/pending.
func pending(vault, name, id string) error {
	if err := about(vault, Certificate, name, id); err != nil {
		return err
	}
	if u, err := url.Parse(id); err != nil || len(strings.Split(u.Path, "/")) != 4 || !strings.HasSuffix(u.Path, "/pending") {
		return &finding{Unsure, "the answer was a yes that is not about the making of " + name}
	}
	return nil
}

// follow looks how Azure gets on with a certificate that it has said it
// makes, until Azure says how that has ended. It waits as settle does, and no
// longer than two minutes, however slow the looks are. Azure has taken the
// request, so whatever the looks say is no error. What follow tells is what
// the last look has said. If that was nothing about this request, because
// Azure refused the look, did not know the request or gave no answer, nobody
// has seen how far Azure is: it is Unseen, and not InProgress, which only
// Azure can say.
//
// A busy Azure is asked again, and so is one that does not know the request
// yet. A look that names another certificate, or none, is not Azure's word
// about this one. Neither is a look that has another number than request,
// which is the one of Azure's yes: it is about a request that somebody else
// has made for a certificate of this name, before or after. After any other
// answer nobody looks again: it would stay the same.
//
// Once Azure says that the certificate is made, follow reads it. If Azure
// does not show it then, or shows another one, it is Unshown.
func (v *vaultClient) follow(ctx context.Context, vault, name, request string) Creation {
	waiting, stop := context.WithTimeout(ctx, patience)
	defer stop()
	var now Creation
	settle(waiting, func() bool {
		now.State = Unseen // until this look says something: what the one before has said is over
		op, err := v.certificates.GetCertificateOperation(waiting, name, nil)
		if p := Explain(err); p != nil {
			return p.Reason != NotFound && !busy(err)
		}
		if pending(vault, name, string(value(op.ID))) != nil || value(op.RequestID) != request {
			return false
		}
		// Microsoft writes the state of one that was stopped in both ways.
		switch strings.ToLower(value(op.Status)) {
		case "completed":
			now.State = Made
		case "failed":
			now.State, now.Why = Failed, why(op.CertificateOperation)
		case "cancelled", "canceled":
			now.State = Cancelled
		case "inprogress":
			now.State = InProgress
		}
		return now.State != InProgress && now.State != Unseen
	})
	if now.State != Made {
		return now
	}
	got, err := v.certificates.GetCertificate(waiting, name, "", nil)
	now.Item = certificateItem(&azcertificates.CertificateProperties{ID: got.ID, Attributes: got.Attributes, Tags: got.Tags})
	if err != nil || about(vault, Certificate, name, string(value(got.ID))) != nil || now.Item.Version == "" {
		// It is there all the same, and nobody should ask for it once more.
		// An error would say that it has failed.
		return Creation{State: Unshown}
	}
	return now
}

// why is what Azure says about a certificate that it could not make: the
// message of its error, or else the details of the state. It is empty if
// Azure says neither.
func why(op azcertificates.CertificateOperation) string {
	var said struct {
		Message string `json:"message"`
	}
	if op.Error != nil {
		_ = json.Unmarshal([]byte(op.Error.Error()), &said) // the SDK keeps the error as it came
	}
	for _, text := range []string{said.Message, value(op.StatusDetails)} {
		if text = plain(text, 300); text != "" {
			return text
		}
	}
	return ""
}

// plain is a text that somebody else has written, for a sentence of
// Strongroom's: on one line, without what nobody sees and what turns a text
// around, and no longer than most characters.
func plain(text string, most int) string {
	text = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case hidden(r):
			return -1
		}
		return r
	}, text)), " ")
	if runes := []rune(text); len(runes) > most {
		return string(runes[:most]) + "…"
	}
	return text
}
