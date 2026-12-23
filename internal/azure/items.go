package azure

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
)

type Kind string

const (
	Secret      Kind = "secret"
	Key         Kind = "key"
	Certificate Kind = "certificate"
)

// Item is what Key Vault tells about a secret, key or certificate without
// giving away its content.
type Item struct {
	Kind        Kind              `json:"kind"`
	Name        string            `json:"name"`
	Version     string            `json:"version"` // only set in lists of versions
	Enabled     bool              `json:"enabled"`
	Created     time.Time         `json:"created"`
	Updated     time.Time         `json:"updated"`
	Expires     *time.Time        `json:"expires"`
	NotBefore   *time.Time        `json:"notBefore"`
	ContentType string            `json:"contentType"`
	Tags        map[string]string `json:"tags"`
	Managed     bool              `json:"managed"` // a certificate's secret or key

	recovery  Recovery // only read of secrets and keys
	purgeable bool     // whether somebody could purge it once it is deleted. Only read of keys
}

// List hands out a vault's items a page at a time. Key Vault returns only 25
// per page, so the first ones are usable long before the last ones arrive.
type List struct {
	more func() bool
	next func(context.Context) ([]Item, error)
}

func (l *List) More() bool { return l.more() }

// Next gets the next page. An error ends the list: to try again, start over.
// With a context from ForChange the page has two minutes.
func (l *List) Next(ctx context.Context) ([]Item, error) { return l.next(ctx) }

func list[P any](path string, pager *runtime.Pager[P], items func(P) []Item) *List {
	return &List{more: pager.More, next: func(ctx context.Context) ([]Item, error) {
		page, err := inTime(context.WithValue(ctx, pathKey{}, path), pager.NextPage)
		if err != nil {
			return nil, err
		}
		return items(page), nil
	}}
}

// List lists everything of one kind in the vault.
func (c *Client) List(vault string, kind Kind) (*List, error) {
	v, err := c.open(vault)
	if err != nil {
		return nil, err
	}
	path := "/" + string(kind) + "s"
	switch kind {
	case Secret:
		return list(path, v.secrets.NewListSecretPropertiesPager(nil), func(p azsecrets.ListSecretPropertiesResponse) []Item { return convert(p.Value, secretItem) }), nil
	case Key:
		return list(path, v.keys.NewListKeyPropertiesPager(nil), func(p azkeys.ListKeyPropertiesResponse) []Item { return convert(p.Value, keyItem) }), nil
	case Certificate:
		return list(path, v.certificates.NewListCertificatePropertiesPager(nil), func(p azcertificates.ListCertificatePropertiesResponse) []Item {
			return convert(p.Value, certificateItem)
		}), nil
	}
	return nil, fmt.Errorf("unknown kind %q", kind)
}

// Azure sends 25 secrets to a page, so this many pages are a million secrets,
// which no vault has that somebody changes by hand. The number only keeps a
// list that goes on and on from keeping the change that waits for it.
const maxSecretPages = 40000

// Secrets lists all secrets of a vault, for what is about to change some of
// them. Nobody can give up on that, so each page has two minutes, as
// everything has that is read before a change: an answer that has begun can
// stall, and nothing else would end that. The list has maxSecretPages pages
// at most, and it ends with the session, as inSession says.
//
// What changes goes by what the vault has and what it does not have. A page
// without a list, or with an entry that says nothing, does not tell that, so
// it is an error, as it is before a new key.
func (c *Client) Secrets(ctx context.Context, vault string) ([]Item, error) {
	v, err := c.open(vault)
	if err != nil {
		return nil, err
	}
	ctx, leave := c.inSession(ctx)
	defer leave()
	unread := false
	pages := list("/secrets", v.secrets.NewListSecretPropertiesPager(nil), func(p azsecrets.ListSecretPropertiesResponse) []Item {
		items := convert(p.Value, secretItem)
		unread = p.Value == nil || len(items) != len(p.Value)
		return items
	})
	var all []Item
	for n := 0; pages.More(); n++ {
		if n == maxSecretPages {
			return nil, fmt.Errorf("the list of the secrets of %s did not end, so nothing was changed", vault)
		}
		page, cancel := context.WithTimeout(ctx, patience)
		items, err := pages.Next(page)
		err = late(page, err)
		cancel()
		if err != nil {
			return nil, err
		}
		if unread {
			return nil, &finding{Intercepted, "what came back for the secrets of " + vault + " is not a list as Azure sends it, so nothing was changed"}
		}
		all = append(all, items...)
	}
	return all, nil
}

// Versions lists every version of an item, newest first.
func (c *Client) Versions(ctx context.Context, vault string, kind Kind, name string) ([]Item, error) {
	versions, _, err := c.readVersions(ctx, vault, kind, name)
	return versions, err
}

// allVersions is Versions for what is about to change an item or to delete
// it. That goes by the versions that the item has and by those that it does
// not have: one that is missing can be the current one, or the one that says
// that the item belongs to a certificate. Azure's answer is a list, and each
// entry says which version it is about. The SDK also takes an answer without
// a list, and an entry that says nothing. Neither tells what the item has, so
// it is an error, as it is before a new secret, and not an item without
// versions.
//
// The window gives up on few of those changes, so each page of the list has
// two minutes, as a page of the lists of ForChange has: after them nothing is
// sent. They are for a page and not for the list, because an item can have
// many versions and Azure can be slow or busy over each page. Such a list
// would never be read in time, however often somebody tried. All its pages
// have ten minutes together, as look says, so that pages that keep coming do
// not keep the change.
func (c *Client) allVersions(ctx context.Context, vault string, kind Kind, name string) ([]Item, error) {
	looking, cancel := c.look(ctx)
	defer cancel()
	versions, unread, err := c.readVersions(looking, vault, kind, name)
	if err == nil && unread {
		return nil, &finding{Intercepted, "what came back for the versions of " + name + " is not a list as Azure sends it, so nothing was changed"}
	}
	return versions, err
}

// Azure sends 25 versions to a page, so this many pages are a million of
// them: a new version every minute for two years. The number only keeps a
// list that goes on and on from keeping whoever reads it, and a change that
// waits for it.
const maxVersionPages = 40000

// readVersions lists every version of an item, newest first. unread tells that
// a page had no list, or an entry that says nothing. The list has
// maxVersionPages pages at most.
func (c *Client) readVersions(ctx context.Context, vault string, kind Kind, name string) (versions []Item, unread bool, err error) {
	l, err := c.versions(vault, kind, name, &unread)
	if err != nil {
		return nil, false, err
	}
	versions = []Item{}
	for n := 0; l.More(); n++ {
		if n == maxVersionPages {
			said := "the list of the versions of " + name + " did not end"
			if ctx.Value(forChangeKey{}) != nil {
				said += ", so nothing was changed"
			}
			return nil, false, errors.New(said)
		}
		page, err := l.Next(ctx)
		if err != nil {
			return nil, false, err
		}
		versions = append(versions, page...)
	}
	slices.SortStableFunc(versions, func(a, b Item) int { return b.Created.Compare(a.Created) })
	return versions, unread, nil
}

// versions lists the versions of an item a page at a time, and notes in unread
// if a page has no list, or an entry that says nothing.
func (c *Client) versions(vault string, kind Kind, name string, unread *bool) (*List, error) {
	v, err := c.open(vault)
	if err != nil {
		return nil, err
	}
	if err := CheckItem(name, ""); err != nil {
		return nil, err
	}
	path := "/" + string(kind) + "s/" + name + "/versions"
	switch kind {
	case Secret:
		return list(path, v.secrets.NewListSecretPropertiesVersionsPager(name, nil), func(p azsecrets.ListSecretPropertiesVersionsResponse) []Item {
			return whole(p.Value, secretItem, unread)
		}), nil
	case Key:
		return list(path, v.keys.NewListKeyPropertiesVersionsPager(name, nil), func(p azkeys.ListKeyPropertiesVersionsResponse) []Item { return whole(p.Value, keyItem, unread) }), nil
	case Certificate:
		return list(path, v.certificates.NewListCertificatePropertiesVersionsPager(name, nil), func(p azcertificates.ListCertificatePropertiesVersionsResponse) []Item {
			return whole(p.Value, certificateItem, unread)
		}), nil
	}
	return nil, fmt.Errorf("unknown kind %q", kind)
}

// whole is convert, and notes in unread if there is no list, or an entry in
// it that convert has left out.
func whole[P any](from []*P, item func(*P) Item, unread *bool) []Item {
	items := convert(from, item)
	*unread = *unread || from == nil || len(items) != len(from)
	return items
}

func convert[P any](from []*P, item func(*P) Item) []Item {
	items := make([]Item, 0, len(from))
	for _, p := range from {
		if p == nil {
			continue
		}
		if i := item(p); i.Name != "" {
			items = append(items, i)
		}
	}
	return items
}

func secretItem(p *azsecrets.SecretProperties) Item {
	i := newItem(Secret, (*string)(p.ID), p.Tags)
	i.ContentType, i.Managed = value(p.ContentType), value(p.Managed)
	if a := p.Attributes; a != nil {
		i.Enabled, i.Created, i.Updated, i.Expires, i.NotBefore = value(a.Enabled), value(a.Created), value(a.Updated), utc(a.Expires), utc(a.NotBefore)
		i.recovery = recovery(a.RecoveryLevel, a.RecoverableDays)
	}
	return i
}

func keyItem(p *azkeys.KeyProperties) Item {
	i := newItem(Key, (*string)(p.KID), p.Tags)
	i.Managed = value(p.Managed)
	if a := p.Attributes; a != nil {
		i.Enabled, i.Created, i.Updated, i.Expires, i.NotBefore = value(a.Enabled), value(a.Created), value(a.Updated), utc(a.Expires), utc(a.NotBefore)
		i.recovery, i.purgeable = recovery(a.RecoveryLevel, a.RecoverableDays), !protected(a.RecoveryLevel)
	}
	return i
}

func certificateItem(p *azcertificates.CertificateProperties) Item {
	i := newItem(Certificate, (*string)(p.ID), p.Tags)
	if a := p.Attributes; a != nil {
		i.Enabled, i.Created, i.Updated, i.Expires, i.NotBefore = value(a.Enabled), value(a.Created), value(a.Updated), utc(a.Expires), utc(a.NotBefore)
	}
	return i
}

// newItem takes the name and version from an ID such as
// https://myvault.vault.azure.net/secrets/name/version.
func newItem(kind Kind, id *string, tags map[string]*string) Item {
	i := Item{Kind: kind, Tags: map[string]string{}}
	if parts := strings.Split(value(id), "/"); len(parts) >= 5 {
		i.Name = parts[4]
		if len(parts) > 5 {
			i.Version = parts[5]
		}
	}
	for k, v := range tags {
		i.Tags[k] = value(v)
	}
	return i
}

// utc is a date that Azure has told, as the window can take it. Go writes no
// year after 9999 as JSON, and east of Greenwich the last second of 9999, which
// people write for "never", is in the year 10000.
func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return new(t.UTC())
}

func value[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// Value is a secret. However it is printed, logged or encoded, it does not
// show. Only Reveal returns it.
//
// It is a function because fmt prints the fields of a struct that holds a Value
// without asking Format if it cannot reach it.
type Value struct{ reveal func() string }

func newValue(text string) Value { return Value{func() string { return text }} }

func (v Value) Reveal() string {
	if v.reveal == nil {
		return ""
	}
	return v.reveal()
}

func (Value) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte("(secret)")) }

func (Value) MarshalJSON() ([]byte, error) {
	return nil, errors.New("a secret has to be revealed before it can be sent")
}

// SecretValue gets a secret. An empty version means the current one.
func (c *Client) SecretValue(ctx context.Context, vault, name, version string) (Value, error) {
	secret, _, err := c.TypedSecret(ctx, vault, name, version)
	return secret, err
}

// TypedSecret also gets what Azure says about this version as it gives out
// its value, such as the content type and whether it belongs to a certificate.
// A list can be older than that.
func (c *Client) TypedSecret(ctx context.Context, vault, name, version string) (Value, Item, error) {
	v, err := c.open(vault)
	if err != nil {
		return Value{}, Item{}, err
	}
	if err := CheckItem(name, version); err != nil {
		return Value{}, Item{}, err
	}
	secret, about, err := v.read(ctx, name, version)
	if err != nil {
		return Value{}, Item{}, err
	}
	return newValue(secret), about, nil
}

// yesKey is where the reading of a secret keeps whether a yes has come back
// for it as a whole.
type yesKey struct{}

// read gets the value of a version of a secret, and what Azure says about the
// version with it. An empty version means the current one.
//
// A yes to that holds the value, or what somebody has put in its place. The
// SDK quotes a yes that it does not expect as a whole, and of one that it
// cannot read it names the character at which it gave up. So after a yes, an
// error says none of it.
//
// Azure's yes has the value, and says which version of which secret it is. The
// SDK also takes a yes that has neither, or nothing at all. That is no answer:
// it would be shown, copied and compared as a secret without a value.
func (v *vaultClient) read(ctx context.Context, name, version string) (string, Item, error) {
	yes := new(bool)
	got, err := v.secrets.GetSecret(context.WithValue(ctx, yesKey{}, yes), name, version, nil)
	if err != nil && !*yes {
		return "", Item{}, err
	}
	about := secretItem(&azsecrets.SecretProperties{ID: got.ID, ContentType: got.ContentType, Attributes: got.Attributes, Tags: got.Tags, Managed: got.Managed})
	if err != nil || got.Value == nil || !strings.EqualFold(about.Name, name) || version != "" && about.Version != version {
		return "", Item{}, &finding{Intercepted, "what came back for " + name + " is not a secret as Azure sends it"}
	}
	return *got.Value, about, nil
}

type KeyInfo struct {
	Type       string   `json:"type"`
	Operations []string `json:"operations"`
	PublicKey  string   `json:"publicKey"` // PEM; empty for symmetric keys
}

// KeyDetails gets a key's public part. Key Vault never gives out the rest.
func (c *Client) KeyDetails(ctx context.Context, vault, name, version string) (KeyInfo, error) {
	v, err := c.open(vault)
	if err != nil {
		return KeyInfo{}, err
	}
	if err := CheckItem(name, version); err != nil {
		return KeyInfo{}, err
	}
	got, err := v.keys.GetKey(ctx, name, version, nil)
	if err != nil {
		return KeyInfo{}, err
	}
	k := value(got.Key)
	info := KeyInfo{Type: string(value(k.Kty)), Operations: []string{}}
	for _, op := range k.KeyOps {
		info.Operations = append(info.Operations, string(value(op)))
	}
	var public any
	switch strings.TrimSuffix(info.Type, "-HSM") {
	case "RSA":
		exponent := new(big.Int).SetBytes(k.E)
		if exponent.Sign() == 0 || !exponent.IsInt64() {
			return KeyInfo{}, errors.New("could not read the public key: its exponent is missing or too large")
		}
		public = &rsa.PublicKey{N: new(big.Int).SetBytes(k.N), E: int(exponent.Int64())}
		info.Type += fmt.Sprintf(" %d", len(k.N)*8)
	case "EC":
		info.Type += " " + string(value(k.Crv))
		curve := map[azkeys.CurveName]elliptic.Curve{azkeys.CurveNameP256: elliptic.P256(), azkeys.CurveNameP384: elliptic.P384(), azkeys.CurveNameP521: elliptic.P521()}[value(k.Crv)]
		if curve == nil { // secp256k1, which Go cannot encode
			return info, nil
		}
		// Points that are not on the curve are refused below.
		//lint:ignore SA1019 the newer function wants all leading zeros
		public = &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(k.X), Y: new(big.Int).SetBytes(k.Y)}
	default:
		return info, nil
	}
	der, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		return KeyInfo{}, fmt.Errorf("could not read the public key: %w", err)
	}
	info.PublicKey = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	return info, nil
}

type CertificateInfo struct {
	Subject     string    `json:"subject"`
	Issuer      string    `json:"issuer"` // may be empty, like Serial
	Names       []string  `json:"names"`
	Serial      string    `json:"serial"`
	Thumbprint  string    `json:"thumbprint"` // SHA-1, as Azure and Windows show it
	NotBefore   time.Time `json:"notBefore"`
	NotAfter    time.Time `json:"notAfter"`
	ContentType string    `json:"contentType"` // format of the private part
	Exportable  bool      `json:"exportable"`  // whether Key Vault gives out the private part
	PEM         string    `json:"pem"`
}

// CertificateDetails gets the public part of a certificate.
func (c *Client) CertificateDetails(ctx context.Context, vault, name, version string) (CertificateInfo, error) {
	v, err := c.open(vault)
	if err != nil {
		return CertificateInfo{}, err
	}
	if err := CheckItem(name, version); err != nil {
		return CertificateInfo{}, err
	}
	got, err := v.certificate(ctx, name, version)
	if err != nil {
		return CertificateInfo{}, err
	}
	info := CertificateInfo{
		Names: []string{}, Thumbprint: strings.ToUpper(hex.EncodeToString(got.X509Thumbprint)),
		PEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: got.CER})),
	}
	policy := value(got.Policy)
	info.ContentType, info.Exportable = value(value(policy.SecretProperties).ContentType), exportable(got.Policy)
	x, err := x509.ParseCertificate(got.CER)
	if err != nil {
		// Go does not know every kind of key, such as secp256k1. Key Vault can
		// tell the most important parts.
		a, props := value(got.Attributes), value(policy.X509CertificateProperties)
		info.Subject, info.NotBefore, info.NotAfter = value(props.Subject), value(a.NotBefore).UTC(), value(a.Expires).UTC()
		for _, name := range value(props.SubjectAlternativeNames).DNSNames {
			info.Names = append(info.Names, value(name))
		}
		return info, nil
	}
	info.Subject, info.Issuer, info.Serial = x.Subject.String(), x.Issuer.String(), hex.EncodeToString(x.SerialNumber.Bytes())
	info.NotBefore, info.NotAfter = x.NotBefore, x.NotAfter
	info.Names = append(info.Names, x.DNSNames...)
	for _, ip := range x.IPAddresses {
		info.Names = append(info.Names, ip.String())
	}
	info.Names = append(info.Names, x.EmailAddresses...)
	for _, u := range x.URIs {
		info.Names = append(info.Names, u.String())
	}
	return info, nil
}
