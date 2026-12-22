package azure

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

// key is a key with these versions, or with one.
func key(name string, versions ...*fakeazure.Version) *fakeazure.Object {
	if len(versions) == 0 {
		versions = []*fakeazure.Version{{}}
	}
	for _, v := range versions {
		v.Key = fakeazure.NewKey()
	}
	return secret(name, versions...)
}

// removal is how one kind of thing is looked at and deleted.
type removal struct {
	kind   Kind
	look   func(*Client, context.Context, string, string) (Deletable, error)
	delete func(*Client, context.Context, string, string, Deletable) error
	// vault returns a vault that has one such thing named a, with two versions.
	vault func() *fakeazure.Vault
	// answer is what Azure says where look reads whether the thing would be
	// kept, with these attributes, and asked is the path of that.
	asked, answer string
}

var removals = []removal{
	{Key, (*Client).DeletableKey, (*Client).DeleteKey, func() *fakeazure.Vault {
		v := vault("myvault")
		v.Keys = []*fakeazure.Object{key("a", &fakeazure.Version{Created: t0}, &fakeazure.Version{Created: t0.Add(time.Hour)})}
		return v
	}, "/keys/a/versions", `{"value":[{"kid":"https://myvault.vault.azure.net/keys/a/11111111111111111111111111111111","attributes":{%s}}]}`},
	{Certificate, (*Client).DeletableCertificate, (*Client).DeleteCertificate, func() *fakeazure.Vault {
		v := vault("myvault")
		v.AddCertificate("a", "a.example", t0, t0.AddDate(1, 0, 0))
		renewed := &fakeazure.Version{ID: fakeazure.VersionID(), Created: t0.Add(time.Hour), CER: fakeazure.NewCertificate("a.example", t0, t0.AddDate(2, 0, 0))}
		v.Certificates[0].Versions = append(v.Certificates[0].Versions, renewed)
		return v
	}, "/certificates/a/", `{"id":"https://myvault.vault.azure.net/certificates/a/11111111111111111111111111111111","attributes":{%s}}`},
}

// stock gives a vault what keyChanges are about.
func stock(v *fakeazure.Vault) *fakeazure.Vault {
	v.Keys = append(v.Keys, key("k"))
	v.AddCertificate("cert", "cert.example", t0, t0.AddDate(1, 0, 0))
	return v
}

func stocked() *fakeazure.Vault { return stock(vault("myvault")) }

// keyChanges are the changes to keys and certificates, each as if the user had
// said yes to it, with the right that Azure wants for it.
var keyChanges = map[string]struct {
	do    func(context.Context, *Client) error
	right string
}{
	"DeleteKey": {func(ctx context.Context, c *Client) error { return c.DeleteKey(ctx, "myvault", "k", Deletable{1, 90}) }, "keys/delete"},
	"DeleteCertificate": {func(ctx context.Context, c *Client) error {
		return c.DeleteCertificate(ctx, "myvault", "cert", Deletable{1, 90})
	}, "certificates/delete"},
}

// A change to a key or a certificate that Azure refuses is told as what the
// user can do about it, as with a secret: no role, no access policy, a
// firewall, a busy Azure.
func TestKeyChangesSayWhyNot(t *testing.T) {
	for name, change := range keyChanges {
		// The vault can say no to everything, and so to what is read first.
		for refuse, want := range map[string]Reason{fakeazure.NoRole: NoRole, fakeazure.NoPolicy: NoPolicy, fakeazure.Firewall: Firewall, fakeazure.PrivateOnly: PrivateOnly} {
			v := stocked()
			v.Refuse = refuse
			az := fakeazure.New(v)
			client, _ := connect(az)
			if p := Explain(change.do(t.Context(), client)); p == nil || p.Reason != want || len(changes(az)) != 0 {
				t.Errorf("%s, %s: got %+v, and sent %v", name, refuse, p, changes(az))
			}
		}
		// Or only to the change, and then it names the right that is missing.
		v := stocked()
		v.ReadOnly = true
		client, _ := connect(fakeazure.New(v))
		if p := Explain(change.do(t.Context(), client)); p == nil || p.Reason != NoRole || !strings.Contains(p.Message, "'Microsoft.KeyVault/vaults/"+change.right+"'") {
			t.Errorf("%s, where nothing may change: got %+v", name, p)
		}
		for how, tt := range map[string]struct {
			status         int
			inner, message string
			want           Reason
		}{
			"no access policy": {http.StatusForbidden, "AccessDenied", "The user does not have the permission on key vault 'myvault'.", NoPolicy},
			"a firewall":       {http.StatusForbidden, "ForbiddenByFirewall", "Client address is not authorized and caller is not a trusted service.\r\nClient address: 203.0.113.7", Firewall},
			"private only":     {http.StatusForbidden, "ForbiddenByConnection", "Public network access is disabled.", PrivateOnly},
			"a busy Azure":     {http.StatusTooManyRequests, "", "Too many requests.", Throttled},
		} {
			az := fakeazure.New(stocked())
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if !writes(r) {
					return false
				}
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprintf(w, `{"error":{"code":"Refused","message":%q,"innererror":{"code":%q}}}`, tt.message, tt.inner)
				return true
			}
			client, _ := connect(az)
			if p := Explain(change.do(t.Context(), client)); p == nil || p.Reason != tt.want || len(changes(az)) != 1 {
				t.Errorf("%s, %s: got %+v, and sent %v", name, how, p, changes(az))
			}
		}
	}
}

// A key is deleted as a secret is: with all its versions, and so that it can
// come back. So is a certificate, and its key and its secret go with it.
func TestDeleteKeysAndCertificates(t *testing.T) {
	for _, tt := range removals {
		v := tt.vault()
		v.Keys = append(v.Keys, key("other"))
		az := fakeazure.New(v)
		client, _ := connect(az)
		seen, err := tt.look(client, t.Context(), "myvault", "a")
		if err != nil || seen != (Deletable{Versions: 2, Days: 90}) {
			t.Errorf("%s: got %+v, %v", tt.kind, seen, err)
		}
		if len(changes(az)) != 0 {
			t.Errorf("%s: looking sent %v", tt.kind, changes(az))
		}
		if err := tt.delete(client, t.Context(), "myvault", "a", seen); err != nil {
			t.Fatal(err)
		}
		if c := changes(az); !slices.Equal(c, []string{"DELETE myvault /" + string(tt.kind) + "s/a"}) {
			t.Errorf("%s: sent %v", tt.kind, c)
		}
		if got := names(all(t, client, "myvault", tt.kind)); slices.Contains(got, "a") {
			t.Errorf("%s: the vault has %v", tt.kind, got)
		}
		if got := names(all(t, client, "myvault", Key)); !slices.Equal(got, []string{"other"}) {
			t.Errorf("%s: the vault has the keys %v", tt.kind, got)
		}
		gone, err := client.DeletedItems(t.Context(), "myvault", tt.kind)
		if err != nil || len(gone) != 1 || gone[0].Name != "a" || time.Since(gone[0].Deleted) > time.Minute || gone[0].Until == nil || gone[0].Until.Sub(gone[0].Deleted) < 89*24*time.Hour {
			t.Fatalf("%s: got %+v, %v", tt.kind, gone, err)
		}
		if tt.kind == Certificate && (len(v.Secrets) != 0 || len(v.Deleted) != 1 || len(v.DeletedKeys) != 1) {
			t.Errorf("the vault has %d secrets, and keeps %d deleted secrets and %d deleted keys", len(v.Secrets), len(v.Deleted), len(v.DeletedKeys))
		}
		if err := client.Recover(t.Context(), "myvault", tt.kind, "a"); err != nil {
			t.Fatal(err)
		}
		if versions, err := client.Versions(t.Context(), "myvault", tt.kind, "a"); err != nil || len(versions) != 2 {
			t.Errorf("%s: got %+v, %v", tt.kind, versions, err)
		}
	}
}

// Strongroom only deletes what can be brought back, and no word about that is
// not a yes. Where Azure does not say for how long, nobody knows.
func TestDeleteOnlyKeysAndCertificatesThatCanComeBack(t *testing.T) {
	for _, tt := range removals {
		for name, attributes := range map[string]string{
			"an old vault":      `"recoveryLevel":"Purgeable","recoverableDays":0`,
			"only days":         `"recoverableDays":90`,
			"nothing about it":  `"enabled":true`,
			"something unknown": `"recoveryLevel":"Purgeable+Something"`,
		} {
			az := fakeazure.New(tt.vault())
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("Authorization") == "" || r.URL.Path != tt.asked {
					return false
				}
				_, _ = fmt.Fprintf(w, tt.answer, attributes)
				return true
			}
			client, _ := connect(az)
			_, look := tt.look(client, t.Context(), "myvault", "a")
			for _, err := range []error{look, tt.delete(client, t.Context(), "myvault", "a", Deletable{1, 0})} {
				if err == nil || !strings.Contains(err.Error(), "for good") {
					t.Errorf("%s, %s: got %v", tt.kind, name, err)
				}
			}
			if c := changes(az); len(c) != 0 {
				t.Errorf("%s, %s: sent %v", tt.kind, name, c)
			}
		}
		v := tt.vault()
		v.Forgets = true
		az := fakeazure.New(v)
		client, _ := connect(az)
		if err := tt.delete(client, t.Context(), "myvault", "a", Deletable{2, 0}); err == nil || !strings.Contains(err.Error(), "for good") || len(changes(az)) != 0 {
			t.Errorf("%s: got %v, and sent %v", tt.kind, err, changes(az))
		}

		for attributes, want := range map[string]int{
			`"recoveryLevel":"CustomizedRecoverable+Purgeable","recoverableDays":7`: 7,
			`"recoveryLevel":"Recoverable+ProtectedSubscription"`:                   0, // it does not say
		} {
			az := fakeazure.New(tt.vault())
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("Authorization") == "" || r.URL.Path != tt.asked {
					return false
				}
				_, _ = fmt.Fprintf(w, tt.answer, attributes)
				return true
			}
			client, _ := connect(az)
			if got, err := tt.look(client, t.Context(), "myvault", "a"); err != nil || got.Days != want {
				t.Errorf("%s, %s: got %+v, %v", tt.kind, attributes, got, err)
			}
		}
	}
}

// The user has said yes to what they saw.
func TestDeleteTheKeyOrCertificateTheUserSaw(t *testing.T) {
	for _, tt := range removals {
		v := tt.vault()
		v.Keeps = 7
		az := fakeazure.New(v)
		client, _ := connect(az)
		for _, seen := range []Deletable{{1, 7}, {3, 7}, {2, 90}} {
			if err := tt.delete(client, t.Context(), "myvault", "a", seen); err == nil || !strings.Contains(err.Error(), "changed") {
				t.Errorf("%s, %+v: got %v", tt.kind, seen, err)
			}
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("%s: sent %v", tt.kind, c)
		}
		if err := tt.delete(client, t.Context(), "myvault", "a", Deletable{2, 7}); err != nil {
			t.Errorf("%s: %v", tt.kind, err)
		}
	}
}

// The key of a certificate goes when the certificate is deleted, and not
// alone. Nothing is sent for it, nor for what is not there.
func TestDeleteLeavesTheKeyOfACertificate(t *testing.T) {
	v := vault("myvault")
	v.AddCertificate("web", "shop.contoso.com", t0, t0.AddDate(1, 0, 0))
	az := fakeazure.New(v)
	client, _ := connect(az)
	_, look := client.DeletableKey(t.Context(), "myvault", "web")
	for _, err := range []error{look, client.DeleteKey(t.Context(), "myvault", "web", Deletable{1, 90})} {
		var stays *NotChanged
		if !errors.As(err, &stays) || !stays.Managed || !strings.Contains(err.Error(), "goes when that is deleted") {
			t.Errorf("a certificate's key: got %v", err)
		}
	}
	for _, tt := range removals {
		_, look := tt.look(client, t.Context(), "myvault", "nothing")
		for _, err := range []error{look, tt.delete(client, t.Context(), "myvault", "nothing", Deletable{1, 90})} {
			if p := Explain(err); p == nil || p.Reason != NotFound {
				t.Errorf("a %s that is not there: got %+v", tt.kind, p)
			}
		}
	}
	if c := changes(az); len(c) != 0 || len(v.Keys) != 1 {
		t.Errorf("sent %v, and the vault has %d keys", c, len(v.Keys))
	}
}

// Azure can still list what it has said yes to deleting for a moment, as with a
// secret. It would look as if it had not worked.
func TestDeletingKeysAndCertificatesWaitsUntilItIsDone(t *testing.T) {
	for _, tt := range removals {
		synctest.Test(t, func(t *testing.T) {
			az := fakeazure.New(tt.vault())
			az.Settling = 10 * time.Second
			client, _ := connect(az)
			time.Sleep(time.Minute) // since they were made
			from := time.Now()
			if err := tt.delete(client, t.Context(), "myvault", "a", Deletable{2, 90}); err != nil || time.Since(from) < 10*time.Second || time.Since(from) > 12*time.Second {
				t.Fatalf("%s: got %v after %v", tt.kind, err, time.Since(from))
			}
			if got := all(t, client, "myvault", tt.kind); len(got) != 0 {
				t.Errorf("%s: the vault has %v", tt.kind, names(got))
			}

			// Nobody waits forever, nor because of an answer that will stay the same.
			for name, longest := range map[string]time.Duration{"an Azure that takes an hour": 2 * time.Minute, "no right to look": 10 * time.Second} {
				az := fakeazure.New(tt.vault())
				az.Settling = time.Hour
				if longest < time.Minute {
					az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
						if !strings.HasPrefix(r.URL.Path, "/deleted") {
							return false
						}
						w.WriteHeader(http.StatusForbidden)
						return true
					}
				}
				client, _ := connect(az)
				from := time.Now()
				if err := tt.delete(client, t.Context(), "myvault", "a", Deletable{2, 90}); err != nil || time.Since(from) > longest {
					t.Errorf("%s, %s: got %v after %v", tt.kind, name, err, time.Since(from))
				}
			}
		})
	}
}
