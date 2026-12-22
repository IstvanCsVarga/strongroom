package azure

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
)

func names(items []Item) []string {
	all := []string{}
	for _, i := range items {
		all = append(all, i.Name)
	}
	return all
}

func TestDeleteAndRecoverASecret(t *testing.T) {
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{Value: "old"}, &fakeazure.Version{Value: "new"}), secret("b")}
	az := fakeazure.New(v)
	client, _ := connect(az)
	d, err := client.Deletable(t.Context(), "myvault", "a")
	if err != nil || d != (Deletable{Versions: 2, Days: 90}) {
		t.Errorf("got %+v, %v", d, err)
	}
	if len(changes(az)) != 0 {
		t.Errorf("looking sent %v", changes(az))
	}
	if err := client.DeleteSecret(t.Context(), "myvault", "a", d); err != nil {
		t.Fatal(err)
	}
	if got := names(all(t, client, "myvault", Secret)); !slices.Equal(got, []string{"b"}) {
		t.Errorf("the vault has %v", got)
	}
	gone, err := client.DeletedItems(t.Context(), "myvault", Secret)
	if err != nil || len(gone) != 1 || gone[0].Name != "a" || time.Since(gone[0].Deleted) > time.Minute || gone[0].Until == nil || gone[0].Until.Sub(gone[0].Deleted) < 89*24*time.Hour {
		t.Fatalf("got %+v, %v", gone, err)
	}
	if err := client.Recover(t.Context(), "myvault", Secret, "a"); err != nil {
		t.Fatal(err)
	}
	versions, err := client.Versions(t.Context(), "myvault", Secret, "a")
	if err != nil || len(versions) != 2 {
		t.Errorf("got %+v, %v", versions, err)
	}
	if got, err := client.SecretValue(t.Context(), "myvault", "a", ""); err != nil || got.Reveal() != "new" {
		t.Errorf("got %q, %v", got.Reveal(), err)
	}
	if gone, err := client.DeletedItems(t.Context(), "myvault", Secret); err != nil || gone == nil || len(gone) != 0 {
		t.Errorf("got %+v, %v", gone, err)
	}
}

// Strongroom only deletes what can be brought back. Azure says that of each
// secret, and no word is not a yes.
func TestDeleteOnlyWhatCanComeBack(t *testing.T) {
	for name, attributes := range map[string]string{
		"an old vault":      `"recoveryLevel":"Purgeable","recoverableDays":0`,
		"only days":         `"recoverableDays":90`,
		"nothing about it":  `"enabled":true`,
		"something unknown": `"recoveryLevel":"Purgeable+Something"`,
	} {
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{secret("a")}
		az := fakeazure.New(v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || r.Method != http.MethodGet {
				return false
			}
			_, _ = w.Write([]byte(`{"value":[{"id":"https://myvault.vault.azure.net/secrets/a/` + strings.Repeat("1", 32) + `","attributes":{` + attributes + `}}]}`))
			return true
		}
		client, _ := connect(az)
		_, look := client.Deletable(t.Context(), "myvault", "a")
		for _, err := range []error{look, client.DeleteSecret(t.Context(), "myvault", "a", Deletable{1, 0}), client.DeleteListed(t.Context(), "myvault", inList("a"))} {
			if err == nil || !strings.Contains(err.Error(), "for good") {
				t.Errorf("%s: got %v", name, err)
			}
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("%s: sent %v", name, c)
		}
	}
	v := vault("myvault")
	v.Secrets, v.Forgets = []*fakeazure.Object{secret("a")}, true
	client, _ := connect(fakeazure.New(v))
	if err := client.DeleteSecret(t.Context(), "myvault", "a", Deletable{1, 0}); err == nil || len(v.Secrets) != 1 {
		t.Errorf("got %v, and the vault has %d secrets", err, len(v.Secrets))
	}
	if err := client.DeleteListed(t.Context(), "myvault", inList("a")); err == nil || len(v.Secrets) != 1 {
		t.Errorf("one of several: got %v, and the vault has %d secrets", err, len(v.Secrets))
	}
}

// A list of secrets says of each one whether Azure would keep it once it is
// deleted, as the list of its versions does. Whoever deletes several of them
// can tell before anybody is asked.
func TestListedSecretsSayWhetherTheyComeBack(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*fakeazure.Vault)
		want   Recovery
	}{
		"a vault as they are made": {func(*fakeazure.Vault) {}, Recovery{true, 90}},
		"for a week":               {func(v *fakeazure.Vault) { v.Keeps = 7 }, Recovery{true, 7}},
		"with purge protection":    {func(v *fakeazure.Vault) { v.Protected = true }, Recovery{true, 90}},
		"an old vault":             {func(v *fakeazure.Vault) { v.Forgets = true }, Recovery{}},
	} {
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{secret("a")}
		tt.change(v)
		client, _ := connect(fakeazure.New(v))
		if got := all(t, client, "myvault", Secret); len(got) != 1 || got[0].Recovery() != tt.want {
			t.Errorf("%s: got %+v, want %+v", name, got, tt.want)
		}
	}
}

func TestDaysToBringBack(t *testing.T) {
	for attributes, want := range map[string]int{
		`"recoveryLevel":"CustomizedRecoverable+Purgeable","recoverableDays":7`:             7,
		`"recoveryLevel":"CustomizedRecoverable","recoverableDays":30`:                      30,
		`"recoveryLevel":"CustomizedRecoverable+ProtectedSubscription","recoverableDays":7`: 7,
		`"recoveryLevel":"Recoverable+Purgeable","recoverableDays":90`:                      90,
		`"recoveryLevel":"Recoverable+ProtectedSubscription"`:                               0, // it does not say
		`"recoveryLevel":"Recoverable"`:                                                     0,
	} {
		az := fakeazure.New(vault("myvault"))
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" {
				return false
			}
			_, _ = w.Write([]byte(`{"value":[{"id":"https://myvault.vault.azure.net/secrets/a/` + strings.Repeat("1", 32) + `","attributes":{` + attributes + `}}]}`))
			return true
		}
		client, _ := connect(az)
		if got, err := client.Deletable(t.Context(), "myvault", "a"); err != nil || got != (Deletable{1, want}) {
			t.Errorf("%s: got %+v, %v", attributes, got, err)
		}
	}
}

// The user has said yes to what they saw.
func TestDeleteWhatTheUserSaw(t *testing.T) {
	v := vault("myvault")
	v.Keeps = 7
	v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{Value: "old"}, &fakeazure.Version{Value: "new"})}
	az := fakeazure.New(v)
	client, _ := connect(az)
	for _, seen := range []Deletable{{1, 7}, {3, 7}, {2, 90}} {
		if err := client.DeleteSecret(t.Context(), "myvault", "a", seen); err == nil || !strings.Contains(err.Error(), "changed") {
			t.Errorf("%+v: got %v", seen, err)
		}
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
	if err := client.DeleteSecret(t.Context(), "myvault", "a", Deletable{2, 7}); err != nil {
		t.Error(err)
	}
}

func TestDeleteLeavesOthersAlone(t *testing.T) {
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("web", &fakeazure.Version{Value: "x", Managed: true})}
	v.Deleted = []*fakeazure.Deleted{{Object: secret("web-old", &fakeazure.Version{Value: "x", Managed: true})}}
	az := fakeazure.New(v)
	client, _ := connect(az)
	if err := client.DeleteSecret(t.Context(), "myvault", "web", Deletable{1, 90}); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("a certificate's secret: got %v", err)
	}
	if p := Explain(client.DeleteSecret(t.Context(), "myvault", "nothing", Deletable{1, 90})); p == nil || p.Reason != NotFound {
		t.Errorf("got %+v", p)
	}
	// Whoever deletes several has to tell a certificate's from trouble.
	var stays *NotChanged
	if err := client.DeleteListed(t.Context(), "myvault", inList("web")); !errors.As(err, &stays) || !stays.Managed || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("a certificate's secret among several: got %v", err)
	}
	if p := Explain(client.DeleteListed(t.Context(), "myvault", inList("nothing"))); p == nil || p.Reason != NotFound {
		t.Errorf("among several: got %+v", p)
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
	// It only comes back together with its certificate.
	if gone, err := client.DeletedItems(t.Context(), "myvault", Secret); err != nil || len(gone) != 0 {
		t.Errorf("got %+v, %v", gone, err)
	}
}

// always is for a wait that nobody ends.
func always() bool { return true }

// inList is a secret as a list of its vault has it, if it is one that these
// tests make without dates and switched on.
func inList(name string) Item { return Item{Kind: Secret, Name: name, Enabled: true} }

// One yes is for several secrets as a list of the vault has had them, and a
// long run takes its time. So each one is looked at once more just before its
// change, and stays as it is if its newest version is not what the list had:
// somebody has saved another one since, changed this one, or made another
// secret by that name. Nobody has said yes to that.
func TestOneOfSeveralStaysIfItHasChanged(t *testing.T) {
	for what, change := range map[string]func(o *fakeazure.Object, theirs *fakeazure.Version){
		"a new version":               func(o *fakeazure.Object, theirs *fakeazure.Version) { o.Versions = append(o.Versions, theirs) },
		"another secret by that name": func(o *fakeazure.Object, theirs *fakeazure.Version) { o.Versions = []*fakeazure.Version{theirs} },
		"changed":                     func(o *fakeazure.Object, _ *fakeazure.Version) { o.Versions[1].Updated = t0.Add(3 * time.Hour) },
		"switched":                    func(o *fakeazure.Object, _ *fakeazure.Version) { o.Versions[1].Disabled = !o.Versions[1].Disabled },
	} {
		for name, tt := range map[string]struct {
			off  bool // whether the list has it switched off
			send func(*Client, Item) error
		}{
			"DeleteListed": {false, func(c *Client, seen Item) error { return c.DeleteListed(t.Context(), "myvault", seen) }},
			"Enable":       {true, func(c *Client, seen Item) error { return c.Enable(t.Context(), "myvault", seen, true) }},
			"Enable, off":  {false, func(c *Client, seen Item) error { return c.Enable(t.Context(), "myvault", seen, false) }},
		} {
			if what == "switched" && name != "DeleteListed" {
				continue // then it is as it was to become
			}
			// Theirs is from the second in which the current one was changed last.
			o := secret("a", &fakeazure.Version{Value: "old", Created: t0, Updated: t0}, &fakeazure.Version{Value: "new", Created: t0.Add(time.Hour), Updated: t0.Add(2 * time.Hour), Disabled: tt.off})
			v := vault("myvault")
			v.Secrets = []*fakeazure.Object{o}
			az := fakeazure.New(v)
			client, _ := connect(az)
			seen := all(t, client, "myvault", Secret)[0]
			// Whoever saves a version that is off wants it to be off, also while
			// somebody else switches the secret on.
			change(o, &fakeazure.Version{ID: fakeazure.VersionID(), Value: "theirs", Created: t0.Add(2 * time.Hour), Updated: t0.Add(2 * time.Hour), Disabled: tt.off})
			var stays *NotChanged
			if err := tt.send(client, seen); !errors.As(err, &stays) || !stays.Meanwhile || stays.Managed || stays.Already || !strings.Contains(err.Error(), "changed meanwhile") {
				t.Errorf("%s, %s: got %v", name, what, err)
			}
			if c := changes(az); len(c) != 0 {
				t.Errorf("%s, %s: sent %v", name, what, c)
			}
			// As the list has it now, it goes.
			if err := tt.send(client, all(t, client, "myvault", Secret)[0]); err != nil || len(changes(az)) != 1 {
				t.Errorf("%s, %s, as it is now: got %v, sent %v", name, what, err, changes(az))
			}
		}
	}
}

// Azure only tells the second in which a version was made, and lists those
// from the same one in an order of its own. Of two newest versions the look
// can find the other one first than the list of the vault has had. A deletion
// takes all versions, whichever is the current one, so it goes on if the list
// has had one of the newest as it is now, and the secret stays if it has had
// none of them. A switch is for one version, and nothing tells which.
func TestOneOfSeveralWithTwoNewestVersions(t *testing.T) {
	made, later := t0.Add(time.Hour), t0.Add(2*time.Hour)
	for what, tt := range map[string]struct {
		other fakeazure.Version               // the one of the two that the list has not had
		since func(listed *fakeazure.Version) // what somebody does after the list to the one that it has had
	}{
		"alike":                    {fakeazure.Version{Updated: made}, nil},
		"the other one is off":     {fakeazure.Version{Updated: later, Disabled: true}, nil},
		"the other one is changed": {fakeazure.Version{Updated: later}, nil},
		"changed since":            {fakeazure.Version{Updated: later}, func(listed *fakeazure.Version) { listed.Updated = later.Add(time.Hour) }},
		"switched since":           {fakeazure.Version{Updated: later}, func(listed *fakeazure.Version) { listed.Disabled = true }},
	} {
		for _, first := range []bool{true, false} { // whether Azure lists the other one first
			other, listed := tt.other, &fakeazure.Version{Value: "listed", Created: made, Updated: made}
			other.Value, other.Created = "other", made
			o := secret("a", &fakeazure.Version{Value: "old", Created: t0, Updated: t0}, &other, listed)
			v := vault("myvault")
			v.Secrets = []*fakeazure.Object{o}
			az := fakeazure.New(v)
			client, _ := connect(az)
			seen := all(t, client, "myvault", Secret)[0]
			if !first {
				o.Versions[1], o.Versions[2] = o.Versions[2], o.Versions[1]
			}
			var stays *NotChanged
			if tt.since != nil {
				tt.since(listed)
				if err := client.DeleteListed(t.Context(), "myvault", seen); !errors.As(err, &stays) || !stays.Meanwhile || len(changes(az)) != 0 {
					t.Errorf("%s, the other one first %t: got %v, sent %v", what, first, err, changes(az))
				}
				continue
			}
			if err := client.Enable(t.Context(), "myvault", seen, false); !errors.As(err, &stays) || !stays.Tied || len(changes(az)) != 0 {
				t.Errorf("%s, the other one first %t, a switch: got %v, sent %v", what, first, err, changes(az))
			}
			if err := client.DeleteListed(t.Context(), "myvault", seen); err != nil || !slices.Equal(changes(az), []string{"DELETE myvault /secrets/a"}) {
				t.Errorf("%s, the other one first %t: got %v, sent %v", what, first, err, changes(az))
			}
		}
	}

	// Only the newest ones count. An older version that is as the list had the
	// secret says nothing: somebody has saved another one since.
	o := secret("a", &fakeazure.Version{Value: "listed", Created: made, Updated: made})
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{o}
	az := fakeazure.New(v)
	client, _ := connect(az)
	seen := all(t, client, "myvault", Secret)[0]
	o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Value: "theirs", Created: later, Updated: later})
	var stays *NotChanged
	if err := client.DeleteListed(t.Context(), "myvault", seen); !errors.As(err, &stays) || !stays.Meanwhile || len(changes(az)) != 0 {
		t.Errorf("a newer version since: got %v, sent %v", err, changes(az))
	}
}

// A secret or a key belongs to a certificate if its newest version does. Of
// two newest versions from the same second nobody can tell which is the
// current one, and Azure lists them in an order of its own. So if one of them
// belongs to a certificate, the thing is taken for a certificate's whichever
// comes first: it is neither deleted nor switched, and says why.
func TestOneOfTwoNewestVersionsIsACertificates(t *testing.T) {
	made := t0.Add(time.Hour)
	for _, first := range []bool{true, false} { // whether Azure lists the certificate's one first
		pair := func(o *fakeazure.Object) *fakeazure.Object {
			o.Versions[2].Managed = true
			if first {
				o.Versions[1], o.Versions[2] = o.Versions[2], o.Versions[1]
			}
			return o
		}
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{pair(secret("a", &fakeazure.Version{Created: t0, Updated: t0}, &fakeazure.Version{Created: made, Updated: made}, &fakeazure.Version{Created: made, Updated: made}))}
		v.Keys = []*fakeazure.Object{pair(key("k", &fakeazure.Version{Created: t0, Updated: t0}, &fakeazure.Version{Created: made, Updated: made}, &fakeazure.Version{Created: made, Updated: made}))}
		az := fakeazure.New(v)
		client, _ := connect(az)
		seen := all(t, client, "myvault", Secret)[0]
		_, look := client.Deletable(t.Context(), "myvault", "a")
		_, lookAtKey := client.DeletableKey(t.Context(), "myvault", "k")
		for what, err := range map[string]error{
			"the look before a deletion":          look,
			"one of several that are deleted":     client.DeleteListed(t.Context(), "myvault", seen),
			"one of several that are switched":    client.Enable(t.Context(), "myvault", seen, false),
			"the look before a key is deleted":    lookAtKey,
			"the deletion of a key after the yes": client.DeleteKey(t.Context(), "myvault", "k", Removable{}),
		} {
			var stays *NotChanged
			if !errors.As(err, &stays) || !stays.Managed || !strings.Contains(err.Error(), "belongs to a certificate") {
				t.Errorf("the certificate's one first %t, %s: got %v", first, what, err)
			}
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("the certificate's one first %t: sent %v", first, c)
		}
	}
}

// Nobody knows when a version without a date was made, so it can be the
// newest one. If it belongs to a certificate, the secret or the key is taken
// for a certificate's, as with two newest versions from one second.
func TestACertificatesVersionWithoutADateCounts(t *testing.T) {
	const one, two = "11111111111111111111111111111111", "22222222222222222222222222222222"
	dated := map[string]any{"enabled": true, "created": t0.Unix(), "updated": t0.Unix(), "recoveryLevel": "Recoverable", "recoverableDays": 90}
	for _, first := range []bool{true, false} { // whether Azure lists the certificate's one first
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{ID: one, Created: t0, Updated: t0})}
		v.Keys = []*fakeazure.Object{key("k", &fakeazure.Version{ID: one, Created: t0, Updated: t0})}
		az := fakeazure.New(v)
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			id, ok := map[string]string{"/secrets/a/versions": "id", "/keys/k/versions": "kid"}[r.URL.Path]
			if r.Header.Get("Authorization") == "" || !ok {
				return false
			}
			at := "https://myvault.vault.azure.net" + strings.TrimSuffix(r.URL.Path, "versions")
			versions := []any{map[string]any{id: at + one, "attributes": dated}, map[string]any{id: at + two, "managed": true}}
			if first {
				slices.Reverse(versions)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"value": versions})
			return true
		}
		client, _ := connect(az)
		seen := all(t, client, "myvault", Secret)[0]
		_, look := client.Deletable(t.Context(), "myvault", "a")
		_, lookAtKey := client.DeletableKey(t.Context(), "myvault", "k")
		for what, err := range map[string]error{
			"the look before a deletion":          look,
			"one of several that are deleted":     client.DeleteListed(t.Context(), "myvault", seen),
			"one of several that are switched":    client.Enable(t.Context(), "myvault", seen, false),
			"the look before a key is deleted":    lookAtKey,
			"the deletion of a key after the yes": client.DeleteKey(t.Context(), "myvault", "k", Removable{}),
		} {
			var stays *NotChanged
			if !errors.As(err, &stays) || !stays.Managed || !strings.Contains(err.Error(), "belongs to a certificate") {
				t.Errorf("the certificate's one first %t, %s: got %v", first, what, err)
			}
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("the certificate's one first %t: sent %v", first, c)
		}
	}
}

// Only the newest versions say whether a thing is a certificate's. An older
// version that belonged to one does not: with a newer version of its own, the
// secret or the key is an ordinary one, and is deleted and switched as such.
func TestAnOlderVersionOfACertificateDoesNotDecide(t *testing.T) {
	made := t0.Add(time.Hour)
	stock := func() (*Client, *fakeazure.Azure, Item) {
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{secret("a", &fakeazure.Version{Created: t0, Updated: t0, Managed: true}, &fakeazure.Version{Created: made, Updated: made})}
		v.Keys = []*fakeazure.Object{key("k", &fakeazure.Version{Created: t0, Updated: t0, Managed: true}, &fakeazure.Version{Created: made, Updated: made})}
		az := fakeazure.New(v)
		client, _ := connect(az)
		return client, az, all(t, client, "myvault", Secret)[0]
	}
	client, az, seen := stock()
	if what, err := client.Deletable(t.Context(), "myvault", "a"); err != nil || what.Versions != 2 {
		t.Errorf("the look before a deletion: got %+v, %v", what, err)
	}
	if what, err := client.DeletableKey(t.Context(), "myvault", "k"); err != nil || what.Versions != 2 {
		t.Errorf("the look before a key is deleted: got %+v, %v", what, err)
	}
	if err := client.Enable(t.Context(), "myvault", seen, false); err != nil || len(changes(az)) != 1 || !strings.HasPrefix(changes(az)[0], "PATCH myvault /secrets/a/") {
		t.Errorf("one of several that are switched: got %v, sent %v", err, changes(az))
	}
	client, az, seen = stock()
	if err := client.DeleteListed(t.Context(), "myvault", seen); err != nil || !slices.Equal(changes(az), []string{"DELETE myvault /secrets/a"}) {
		t.Errorf("one of several that are deleted: got %v, sent %v", err, changes(az))
	}
}

func TestDeletedSecretsOnEveryPage(t *testing.T) {
	v := vault("myvault")
	for i := range 60 {
		v.Deleted = append(v.Deleted, &fakeazure.Deleted{Object: secret("s" + strings.Repeat("x", i)), At: t0.Add(time.Duration(i) * time.Hour)})
	}
	client, _ := connect(fakeazure.New(v))
	gone, err := client.DeletedItems(t.Context(), "myvault", Secret)
	if err != nil || len(gone) != 60 || !gone[0].Deleted.After(gone[59].Deleted) {
		t.Errorf("got %d, %v, or not the last one first", len(gone), err)
	}
}

// Azure can still list a secret for a moment after it has said yes. It would
// look as if it had not worked.
func TestDeleteWaitsUntilItIsDone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{secret("a"), secret("b"), secret("c")}
		az := fakeazure.New(v)
		az.Settling = 10 * time.Second
		client, _ := connect(az)
		time.Sleep(time.Minute) // since they were made
		if err := client.DeleteSecret(t.Context(), "myvault", "a", Deletable{1, 90}); err != nil {
			t.Fatal(err)
		}
		if got := names(all(t, client, "myvault", Secret)); !slices.Equal(got, []string{"b", "c"}) {
			t.Errorf("the vault has %v", got)
		}

		// Nobody waits forever, nor because of an answer that will stay the same.
		az.Change(func() { az.Settling = time.Hour })
		from := time.Now()
		if err := client.DeleteSecret(t.Context(), "myvault", "b", Deletable{1, 90}); err != nil || time.Since(from) > 2*time.Minute {
			t.Errorf("got %v after %v", err, time.Since(from))
		}
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasPrefix(r.URL.Path, "/deletedsecrets") {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		from = time.Now()
		if err := client.DeleteSecret(t.Context(), "myvault", "c", Deletable{1, 90}); err != nil || time.Since(from) > 10*time.Second {
			t.Errorf("got %v after %v", err, time.Since(from))
		}
	})
}

// Twenty secrets that each wait for Azure would take twenty times as long. So
// one of several is sent without a wait, and whoever sends them waits once
// for all: no longer than for one, and not for an answer that will stay the
// same.
func TestSeveralDeletionsAreWaitedForOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := vault("myvault")
		for _, name := range []string{"a", "b", "c", "d", "e", "f", "g"} {
			v.Secrets = append(v.Secrets, secret(name, &fakeazure.Version{Value: "old"}, &fakeazure.Version{Value: "new"}))
		}
		az := fakeazure.New(v)
		az.Settling = 10 * time.Second
		client, _ := connect(az)
		time.Sleep(time.Minute) // since they were made
		// A long run takes its time, so the first is done before the last.
		if err := client.DeleteListed(t.Context(), "myvault", inList("a")); err != nil {
			t.Fatal(err)
		}
		time.Sleep(6 * time.Second)
		from := time.Now()
		for _, name := range []string{"b", "c"} {
			if err := client.DeleteListed(t.Context(), "myvault", inList(name)); err != nil {
				t.Fatal(err)
			}
		}
		if time.Since(from) != 0 || len(v.Deleted) != 3 || len(v.Deleted[0].Versions) != 2 {
			t.Errorf("after %v the vault keeps %d deleted secrets", time.Since(from), len(v.Deleted))
		}
		// Each one was looked at and sent once, and none was asked about since.
		if got, want := az.Requests()[1:], []string{
			"GET myvault /secrets/a/versions", "DELETE myvault /secrets/a",
			"GET myvault /secrets/b/versions", "DELETE myvault /secrets/b",
			"GET myvault /secrets/c/versions", "DELETE myvault /secrets/c",
		}; !slices.Equal(got, want) {
			t.Errorf("asked for %q", got)
		}
		// It waits for the last of them, and not only for the first.
		client.Settled(t.Context(), "myvault", []string{"a", "b", "c"}, always)
		if took := time.Since(from); took < 10*time.Second || took > 12*time.Second {
			t.Errorf("waited for %v", took)
		}
		if got := names(all(t, client, "myvault", Secret)); !slices.Equal(got, []string{"d", "e", "f", "g"}) {
			t.Errorf("the vault has %v", got)
		}

		// Nobody waits forever, nor longer for several than for one.
		az.Change(func() { az.Settling = time.Hour })
		for _, name := range []string{"d", "e", "f"} {
			if err := client.DeleteListed(t.Context(), "myvault", inList(name)); err != nil {
				t.Fatal(err)
			}
		}
		from = time.Now()
		client.Settled(t.Context(), "myvault", []string{"d", "e", "f"}, always)
		if took := time.Since(from); took < 30*time.Second || took > 2*time.Minute {
			t.Errorf("waited for %v", took)
		}
		// An answer that will stay the same is asked for once, not for each.
		asked := 0
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasPrefix(r.URL.Path, "/deletedsecrets") {
				return false
			}
			asked++
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		from = time.Now()
		client.Settled(t.Context(), "myvault", []string{"d", "e", "f"}, always)
		if time.Since(from) > 10*time.Second || asked != 1 {
			t.Errorf("waited for %v and asked %d times", time.Since(from), asked)
		}
		// Nor after the window is gone.
		az.Intercept = nil
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		from = time.Now()
		client.Settled(ctx, "myvault", []string{"d", "e", "f"}, always)
		if time.Since(from) > 6*time.Second {
			t.Errorf("went on for %v after the window was gone", time.Since(from))
		}
		// Nor when nobody wants it any more, which it asks before each look.
		asked, from = 0, time.Now()
		client.Settled(t.Context(), "myvault", []string{"d", "e", "f"}, func() bool {
			asked++
			return asked < 3
		})
		if took := time.Since(from); took != 4*time.Second || asked != 3 {
			t.Errorf("it went on for %v and asked %d times whether it is wanted", took, asked)
		}
		// Names that cannot be are asked about nowhere.
		before := len(az.Requests())
		client.Settled(t.Context(), "myvault", []string{"d", "../keys/signing"}, always)
		client.Settled(t.Context(), "evil.example/", []string{"d"}, always)
		if len(az.Requests()) != before {
			t.Errorf("asked for %q", az.Requests()[before:])
		}
	})
}

// A busy Azure says nothing about a deletion, and neither does one that is in
// trouble. If the wait ended there, the list would show secrets as if nothing
// had worked. It goes on, but no longer than it would anyway.
func TestTheWaitForDeletionsGoesOnWhileAzureIsBusy(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v := vault("myvault")
				v.Secrets = []*fakeazure.Object{secret("a"), secret("b"), secret("c")}
				az := fakeazure.New(v)
				az.Settling = 20 * time.Second
				client, _ := connect(az)
				for _, name := range []string{"a", "b"} {
					if err := client.DeleteListed(t.Context(), "myvault", inList(name)); err != nil {
						t.Fatal(err)
					}
				}
				from, until := time.Now(), 8*time.Second
				az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if !strings.HasPrefix(r.URL.Path, "/deletedsecrets/") || time.Since(from) > until {
						return false
					}
					w.WriteHeader(status)
					return true
				}
				client.Settled(t.Context(), "myvault", []string{"a", "b"}, always)
				if took := time.Since(from); took < 20*time.Second || took > 25*time.Second {
					t.Errorf("waited for %v", took)
				}
				if got := names(all(t, client, "myvault", Secret)); !slices.Equal(got, []string{"c"}) {
					t.Errorf("the vault has %v", got)
				}

				// Nobody waits forever for an Azure that stays busy.
				if err := client.DeleteListed(t.Context(), "myvault", inList("c")); err != nil {
					t.Fatal(err)
				}
				az.Change(func() { from, until = time.Now(), 24*time.Hour })
				client.Settled(t.Context(), "myvault", []string{"c"}, always)
				if took := time.Since(from); took < 30*time.Second || took > 2*time.Minute {
					t.Errorf("for good: waited for %v", took)
				}
			})
		})
	}
}

// The look at what is deleted can stall like any other answer: its headers
// come, and something on the way holds the rest. Whoever deletes several
// secrets does not give up on it, so the wait has an end of its own.
func TestTheWaitForDeletionsEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := vault("myvault")
		v.Secrets = []*fakeazure.Object{secret("a")}
		az := &losing{Azure: fakeazure.New(v), lost: func(*http.Request) bool { return false }}
		az.stuck = func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/deletedsecrets/") }
		client := New(&fakeCredential{}, egress.New(az))
		if err := client.DeleteListed(t.Context(), "myvault", inList("a")); err != nil {
			t.Fatal(err)
		}
		ctx, giveUp := context.WithCancel(t.Context())
		defer giveUp()
		start, ended := time.Now(), make(chan struct{})
		go func() {
			client.Settled(ctx, "myvault", []string{"a"}, always)
			close(ended)
		}()
		select {
		case <-ended:
			if took := time.Since(start).Truncate(time.Second); took != 2*time.Minute {
				t.Errorf("it ended after %v, want 2 minutes", took)
			}
		case <-time.After(24 * time.Hour):
			t.Error("it has not ended after a day")
			giveUp()
			<-ended
		}
	})
}

// Azure says yes before it is done. Until then the secret is in no list, and it
// would look as if it had not worked.
func TestRecoverWaitsUntilItIsThere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := vault("myvault")
		v.Deleted = []*fakeazure.Deleted{{Object: secret("a"), At: time.Now().Add(-time.Hour)}}
		az := fakeazure.New(v)
		az.Settling = 10 * time.Second
		client, _ := connect(az)
		if err := client.Recover(t.Context(), "myvault", Secret, "a"); err != nil {
			t.Fatal(err)
		}
		if got := all(t, client, "myvault", Secret); len(got) != 1 {
			t.Errorf("got %+v", got)
		}

		// Nobody waits forever, and nobody is told that it has failed.
		az.Change(func() {
			v.Secrets, v.Deleted, az.Settling = nil, []*fakeazure.Deleted{{Object: secret("b"), At: time.Now().Add(-2 * time.Hour)}}, time.Hour
		})
		from := time.Now()
		if err := client.Recover(t.Context(), "myvault", Secret, "b"); err != nil || time.Since(from) > 2*time.Minute {
			t.Errorf("got %v after %v", err, time.Since(from))
		}
		az.Change(func() {
			v.Secrets, v.Deleted = nil, []*fakeazure.Deleted{{Object: secret("c"), At: time.Now().Add(-2 * time.Hour)}}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		from = time.Now()
		_ = client.Recover(ctx, "myvault", Secret, "c")
		if time.Since(from) > 6*time.Second {
			t.Errorf("went on for %v after the window was gone", time.Since(from))
		}
	})
}

// A vault with purge protection keeps what is deleted until its day, and Azure
// says so with each deleted secret: only a level with "Purgeable" in it lets
// anybody purge. What Azure does not say, nobody knows.
func TestDeletedSecretsSayWhetherTheyAreProtected(t *testing.T) {
	for attributes, want := range map[string]bool{
		`"recoveryLevel":"Recoverable+Purgeable"`:                       false,
		`"recoveryLevel":"CustomizedRecoverable+Purgeable"`:             false,
		`"recoveryLevel":"Recoverable"`:                                 true,
		`"recoveryLevel":"CustomizedRecoverable"`:                       true,
		`"recoveryLevel":"Recoverable+ProtectedSubscription"`:           true,
		`"recoveryLevel":"CustomizedRecoverable+ProtectedSubscription"`: true,
		`"recoveryLevel":"Something"`:                                   true,
		`"enabled":true`:                                                false, // it does not say
	} {
		az := fakeazure.New(vault("myvault"))
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" {
				return false
			}
			_, _ = w.Write([]byte(`{"value":[{"id":"https://myvault.vault.azure.net/secrets/a","deletedDate":1,"attributes":{` + attributes + `}}]}`))
			return true
		}
		client, _ := connect(az)
		if gone, err := client.DeletedItems(t.Context(), "myvault", Secret); err != nil || len(gone) != 1 || gone[0].Protected != want {
			t.Errorf("%s: got %+v, %v", attributes, gone, err)
		}
	}
	for _, tt := range []struct {
		protected bool
		keeps     int
	}{{false, 0}, {false, 7}, {true, 0}, {true, 7}} {
		v := vault("myvault")
		v.Protected, v.Keeps, v.Deleted = tt.protected, tt.keeps, []*fakeazure.Deleted{{Object: secret("a")}}
		client, _ := connect(fakeazure.New(v))
		if gone, err := client.DeletedItems(t.Context(), "myvault", Secret); err != nil || len(gone) != 1 || gone[0].Protected != tt.protected {
			t.Errorf("%+v: got %+v, %v", tt, gone, err)
		}
	}
}

// purge looks and purges, as if the user had said yes in between.
func purge(t *testing.T, c *Client, kind Kind, name string) error {
	seen, err := c.Purgeable(t.Context(), "myvault", kind, name)
	if err != nil {
		return err
	}
	return c.Purge(t.Context(), "myvault", kind, name, seen)
}

// "The name is taken by one that I deleted by mistake." A purged secret is gone
// for good, and its name is free at once.
func TestPurgeSecret(t *testing.T) {
	v := vault("myvault")
	v.Secrets = []*fakeazure.Object{secret("b")}
	v.Deleted = []*fakeazure.Deleted{{Object: secret("a"), At: t0}, {Object: secret("c"), At: t0}}
	az := fakeazure.New(v)
	client, _ := connect(az)
	seen, err := client.Purgeable(t.Context(), "myvault", Secret, "a")
	if err != nil || seen.Name != "a" || !seen.Deleted.Equal(t0) || seen.Protected {
		t.Fatalf("got %+v, %v", seen, err)
	}
	if len(changes(az)) != 0 {
		t.Errorf("looking sent %v", changes(az))
	}
	if err := client.Purge(t.Context(), "myvault", Secret, "A", seen); err != nil {
		t.Fatal(err)
	}
	if c := changes(az); !slices.Equal(c, []string{"DELETE myvault /deletedsecrets/A"}) {
		t.Errorf("sent %v", c)
	}
	if gone, err := client.DeletedItems(t.Context(), "myvault", Secret); err != nil || len(gone) != 1 || gone[0].Name != "c" {
		t.Errorf("got %+v, %v", gone, err)
	}
	if got := names(all(t, client, "myvault", Secret)); !slices.Equal(got, []string{"b"}) {
		t.Errorf("the vault has %v", got)
	}
	if p := Explain(client.Recover(t.Context(), "myvault", Secret, "a")); p == nil || p.Reason != NotFound {
		t.Errorf("bringing it back: got %+v", p)
	}
	if _, err := client.CreateSecret(t.Context(), "myvault", "a", "new", Properties{Enabled: true}); err != nil {
		t.Errorf("its name is not free: %v", err)
	}
}

// Nobody is asked about a purge that cannot be, and nothing is sent for one:
// where the vault has purge protection, for what is not deleted, and for what
// belongs to a certificate, which goes with that.
func TestPurgeOnlyWhatCanBePurged(t *testing.T) {
	v := vault("myvault")
	v.Protected = true
	v.Secrets = []*fakeazure.Object{secret("live")}
	v.Deleted = []*fakeazure.Deleted{{Object: secret("a"), At: t0}, {Object: secret("web", &fakeazure.Version{Value: "x", Managed: true}), At: t0}}
	az := fakeazure.New(v)
	client, _ := connect(az)
	_, look := client.Purgeable(t.Context(), "myvault", Secret, "a")
	for _, err := range []error{look, client.Purge(t.Context(), "myvault", Secret, "a", DeletedItem{Name: "a", Deleted: t0})} {
		if err == nil || !strings.Contains(err.Error(), "purge protection") {
			t.Errorf("a protected vault: got %v", err)
		}
	}
	for _, name := range []string{"live", "nothing", "web"} {
		_, look := client.Purgeable(t.Context(), "myvault", Secret, name)
		for _, err := range []error{look, client.Purge(t.Context(), "myvault", Secret, name, DeletedItem{Name: name, Deleted: t0})} {
			if p := Explain(err); p == nil || p.Reason != NotFound {
				t.Errorf("%s: got %+v", name, p)
			}
		}
	}
	if c := changes(az); len(c) != 0 || len(v.Deleted) != 2 {
		t.Errorf("sent %v, and %d are left", c, len(v.Deleted))
	}
}

// The user has said yes to the secret that was deleted then. Somebody may have
// brought it back since, and it may be deleted once more, with other versions.
func TestPurgeWhatTheUserSaw(t *testing.T) {
	v := vault("myvault")
	v.Deleted = []*fakeazure.Deleted{{Object: secret("a"), At: t0}}
	az := fakeazure.New(v)
	client, _ := connect(az)
	seen, err := client.Purgeable(t.Context(), "myvault", Secret, "a")
	if err != nil {
		t.Fatal(err)
	}
	az.Change(func() { v.Deleted[0].At = t0.Add(time.Hour) })
	if err := client.Purge(t.Context(), "myvault", Secret, "a", seen); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("deleted once more: got %v", err)
	}
	az.Change(func() { v.Deleted[0].At, v.Protected = t0, true })
	if err := client.Purge(t.Context(), "myvault", Secret, "a", seen); err == nil || !strings.Contains(err.Error(), "purge protection") {
		t.Errorf("protected by now: got %v", err)
	}
	if c := changes(az); len(c) != 0 || len(v.Deleted) != 1 {
		t.Errorf("sent %v, and %d are left", c, len(v.Deleted))
	}
	az.Change(func() { v.Protected = false })
	if err := client.Purge(t.Context(), "myvault", Secret, "a", seen); err != nil || len(v.Deleted) != 0 {
		t.Errorf("got %v, and %d are left", err, len(v.Deleted))
	}
}

// The time of its deletion is all that tells something deleted from another of
// that name, which may be deleted later. Where Azure does not say it, nobody is
// asked about a purge and nothing is sent, whatever time the window has seen.
func TestPurgeNeedsToKnowWhenItWasDeleted(t *testing.T) {
	v := vault("myvault")
	v.Deleted = []*fakeazure.Deleted{{Object: secret("a"), At: t0}}
	az := fakeazure.New(v)
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.Method != http.MethodGet || r.URL.Path != "/deletedsecrets" {
			return false
		}
		_, _ = w.Write([]byte(`{"value":[{"id":"https://myvault.vault.azure.net/secrets/a","attributes":{"recoveryLevel":"Recoverable+Purgeable"}}]}`))
		return true
	}
	client, _ := connect(az)
	seen, look := client.Purgeable(t.Context(), "myvault", Secret, "a")
	for _, err := range []error{look, client.Purge(t.Context(), "myvault", Secret, "a", seen), client.Purge(t.Context(), "myvault", Secret, "a", DeletedItem{Name: "a", Deleted: t0})} {
		if err == nil || !strings.Contains(err.Error(), "does not say when a was deleted") || !strings.Contains(err.Error(), "not purged") {
			t.Errorf("got %v", err)
		}
	}
	if c := changes(az); len(c) != 0 || len(v.Deleted) != 1 {
		t.Errorf("sent %v, and %d are left", c, len(v.Deleted))
	}
}

// Somebody who may delete may not always purge. With access policies that is a
// permission of its own, and a role can leave it out. It is a right that they
// lack, and has nothing to do with who is signed in.
func TestPurgeIsARightOfItsOwn(t *testing.T) {
	for how, tt := range map[string]struct {
		rbac *bool
		want Reason
		says string
	}{
		"roles":           {new(true), NoRole, "secrets/purge/action"},
		"access policies": {nil, NoPolicy, "does not have secrets purge permission"},
	} {
		v := vault("myvault")
		v.RBAC, v.NoPurge = tt.rbac, true
		v.Secrets = []*fakeazure.Object{secret("b")}
		v.Deleted = []*fakeazure.Deleted{{Object: secret("a"), At: t0}}
		az := fakeazure.New(v)
		client, _ := connect(az)
		if p := Explain(purge(t, client, Secret, "a")); p == nil || p.Reason != tt.want || !strings.Contains(p.Message, tt.says) {
			t.Errorf("%s: got %+v", how, p)
		}
		if len(v.Deleted) != 1 {
			t.Errorf("%s: %d are left", how, len(v.Deleted))
		}
		// The rest is still theirs to do.
		if err := client.Recover(t.Context(), "myvault", Secret, "a"); err != nil {
			t.Errorf("%s: %v", how, err)
		}
		if err := client.DeleteSecret(t.Context(), "myvault", "b", Deletable{1, 90}); err != nil {
			t.Errorf("%s: %v", how, err)
		}
	}
}

// Where Azure did not say whether the vault is protected, the purge is tried,
// and Azure's no is told as what it is: nothing is gone, and Azure says why.
func TestPurgeWithoutKnowingWhetherTheVaultIsProtected(t *testing.T) {
	v := vault("myvault")
	v.Protected = true
	v.Deleted = []*fakeazure.Deleted{{Object: secret("a"), At: t0}}
	az := fakeazure.New(v)
	az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.Method != http.MethodGet || r.URL.Path != "/deletedsecrets" {
			return false
		}
		_, _ = w.Write([]byte(`{"value":[{"id":"https://myvault.vault.azure.net/secrets/a","deletedDate":` + strconv.FormatInt(t0.Unix(), 10) + `,"attributes":{"enabled":true}}]}`))
		return true
	}
	client, _ := connect(az)
	if p := Explain(purge(t, client, Secret, "a")); p == nil || p.Reason != Other || !strings.Contains(p.Message, "purge protection") {
		t.Errorf("got %+v", p)
	}
	if c := changes(az); !slices.Equal(c, []string{"DELETE myvault /deletedsecrets/a"}) || len(v.Deleted) != 1 {
		t.Errorf("sent %v, and %d are left", c, len(v.Deleted))
	}
}

// old makes what a vault keeps an hour old, for tests whose clock is made up
// and stands before t0.
func old(v *fakeazure.Vault) *fakeazure.Vault {
	for _, d := range slices.Concat(v.Deleted, v.DeletedKeys, v.DeletedCertificates) {
		d.At = time.Now().Add(-time.Hour)
	}
	return v
}

// Azure's yes to a purge has no words, unlike its others, so it cannot say what
// it is about. Whether the thing is still among the deleted ones of its kind
// tells.
func TestPurgeLooksWhetherTheSecretIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for kind, name := range map[Kind]string{Secret: "old-secret", Key: "old-key", Certificate: "old-cert"} {
			v := old(bin())
			az := fakeazure.New(v)
			az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Header.Get("Authorization") == "" || r.Method != http.MethodDelete {
					return false
				}
				w.WriteHeader(http.StatusNoContent) // and nothing is purged
				return true
			}
			client, _ := connect(az)
			from := time.Now()
			name = strings.ToUpper(name) // which is the same name to Azure
			if p := Explain(purge(t, client, kind, name)); p == nil || p.Reason != Unsure || !strings.Contains(p.Message, name+" is still among the deleted "+string(kind)+"s") || time.Since(from) > 2*time.Minute {
				t.Errorf("%s: got %+v after %v", kind, p, time.Since(from))
			}
			if c := changes(az); !slices.Equal(c, []string{"DELETE myvault /deleted" + string(kind) + "s/" + name}) {
				t.Errorf("%s: sent %v", kind, c)
			}
		}
	})
}

// Only Azure's own word tells that something is gone. A look that fails says
// nothing about it: Azure may be busy, the network may be in trouble, and
// whoever may purge may not always look.
func TestPurgeTakesNoFailedLookForGone(t *testing.T) {
	for how, status := range map[string]int{
		"a fault":             http.StatusInternalServerError,
		"too many requests":   http.StatusTooManyRequests,
		"a no without a word": http.StatusForbidden,
		"no answer":           0,
	} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				v := vault("myvault")
				v.Deleted = []*fakeazure.Deleted{{Object: secret("a"), At: time.Now().Add(-time.Hour)}}
				sent := false
				look := func(r *http.Request) bool {
					return sent && r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/deletedsecrets")
				}
				az := &losing{Azure: fakeazure.New(v), lost: func(r *http.Request) bool { return status == 0 && look(r) }}
				az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					switch {
					case r.Header.Get("Authorization") == "":
						return false
					case r.Method == http.MethodDelete:
						sent = true
						w.WriteHeader(http.StatusNoContent) // and nothing is purged
					case status != 0 && look(r):
						w.WriteHeader(status)
					default:
						return false
					}
					return true
				}
				client := New(&fakeCredential{}, egress.New(az))
				from := time.Now()
				p := Explain(purge(t, client, Secret, "a"))
				if p == nil || p.Reason != Unsure || !strings.Contains(p.Message, "did not say whether a is gone") {
					t.Errorf("got %+v", p)
				}
				// It has looked again and again, but not forever.
				if took := time.Since(from); took < 50*time.Second || took > 5*time.Minute {
					t.Errorf("it took %v", took)
				}
				if c := changes(az.Azure); !slices.Equal(c, []string{"DELETE myvault /deletedsecrets/a"}) || len(v.Deleted) != 1 {
					t.Errorf("sent %v, and %d are left", c, len(v.Deleted))
				}
			})
		})
	}
}

// A look says that the thing is gone if it is a list as Azure sends it, and the
// thing is not in it. An answer without a list, or with an entry that says
// nothing, does not tell what is deleted, so it says nothing about the thing
// either, even if it is gone. What belonged to a certificate is in Azure's list
// and is left out here, and that is no such entry.
func TestPurgeTakesNoListThatNobodyCanReadForGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, body := range []string{``, `{}`, `null`, `[]`, `{"value":null}`, `{"value":{}}`, `{"value":[null]}`, `{"value":[{}]}`, `{"value":[{"attributes":{"enabled":true}}]}`, `{"value":[{"id":"a"}]}`, `{"nextLink":null}`} {
			for kind, name := range map[Kind]string{Secret: "old-secret", Key: "old-key", Certificate: "old-cert"} {
				az := fakeazure.New(old(bin()))
				sent := false
				az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					switch {
					case r.Header.Get("Authorization") == "":
					case r.Method == http.MethodDelete:
						sent = true // and it is purged
					case sent && r.Method == http.MethodGet && r.URL.Path == "/deleted"+string(kind)+"s":
						_, _ = w.Write([]byte(body))
						return true
					}
					return false
				}
				client, _ := connect(az)
				from := time.Now()
				p := Explain(purge(t, client, kind, name))
				if p == nil || p.Reason != Unsure || !strings.Contains(p.Message, "did not say whether "+name+" is gone") {
					t.Errorf("%s, %s: got %+v", kind, body, p)
				}
				// It has looked again and again, but not forever.
				if took := time.Since(from); took < 50*time.Second || took > 5*time.Minute {
					t.Errorf("%s, %s: it took %v", kind, body, took)
				}
				if c := changes(az); !slices.Equal(c, []string{"DELETE myvault /deleted" + string(kind) + "s/" + name}) {
					t.Errorf("%s, %s: sent %v", kind, body, c)
				}
			}
		}
		v := old(bin())
		client, _ := connect(fakeazure.New(v))
		from := time.Now()
		if err := purge(t, client, Key, "old-key"); err != nil || time.Since(from) > time.Second || len(v.DeletedKeys) != 1 {
			t.Errorf("got %v after %v, and Azure keeps %d keys", err, time.Since(from), len(v.DeletedKeys))
		}
	})
}

// Azure's list can still have something for a moment after it is purged. That
// does not stay so, and then nobody has to be told that it is unclear.
func TestPurgeWaitsUntilTheListHasCaughtUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		at := time.Now().Add(-time.Hour)
		v := vault("myvault")
		v.Deleted = []*fakeazure.Deleted{{Object: secret("a"), At: at}}
		az := fakeazure.New(v)
		looks := 0 // since it was purged
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || len(v.Deleted) > 0 || r.Method != http.MethodGet || r.URL.Path != "/deletedsecrets" {
				return false
			}
			if looks++; looks > 2 {
				return false
			}
			_, _ = w.Write([]byte(`{"value":[{"id":"https://myvault.vault.azure.net/secrets/a","deletedDate":` + strconv.FormatInt(at.Unix(), 10) + `,"attributes":{"recoveryLevel":"Recoverable+Purgeable"}}]}`))
			return true
		}
		client, _ := connect(az)
		from := time.Now()
		if err := purge(t, client, Secret, "a"); err != nil || time.Since(from) < 3*time.Second || time.Since(from) > 10*time.Second || looks != 3 {
			t.Errorf("got %v after %v and %d looks", err, time.Since(from), looks)
		}

		// Another one of that name, deleted meanwhile, is not the one that was purged.
		az.Change(func() { v.Deleted = []*fakeazure.Deleted{{Object: secret("b"), At: at}} })
		az.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") != "" && r.Method == http.MethodDelete {
				v.Deleted = append(v.Deleted, &fakeazure.Deleted{Object: secret("b"), At: at.Add(time.Minute)})
			}
			return false
		}
		from = time.Now()
		if err := purge(t, client, Secret, "b"); err != nil || time.Since(from) > time.Second || len(v.Deleted) != 1 {
			t.Errorf("got %v after %v, and %d are left", err, time.Since(from), len(v.Deleted))
		}
	})
}

// bin returns a vault that keeps a deleted secret, a deleted key and a deleted
// certificate. The key and the secret of that are deleted with it.
func bin() *fakeazure.Vault {
	v := vault("myvault")
	v.Deleted = []*fakeazure.Deleted{{Object: secret("old-secret"), At: t0}}
	v.DeletedKeys = []*fakeazure.Deleted{{Object: secret("old-key", &fakeazure.Version{Key: fakeazure.NewKey()}), At: t0}}
	v.AddCertificate("old-cert", "old.example", t0, t0.Add(time.Hour))
	v.DeleteCertificate("old-cert", t0)
	return v
}

// Azure keeps deleted keys and certificates as it keeps deleted secrets. The key
// and the secret of a deleted certificate are among the deleted keys and
// secrets, but only come back with it. So Strongroom leaves them out, and does
// not take them for something that it could bring back or purge.
func TestDeletedKeysAndCertificates(t *testing.T) {
	v := bin()
	az := fakeazure.New(v)
	client, _ := connect(az)
	if len(v.Deleted) != 2 || len(v.DeletedKeys) != 2 || len(v.DeletedCertificates) != 1 {
		t.Fatalf("Azure keeps %d secrets, %d keys and %d certificates", len(v.Deleted), len(v.DeletedKeys), len(v.DeletedCertificates))
	}
	for _, protected := range []bool{false, true} {
		az.Change(func() { v.Protected = protected })
		for kind, want := range map[Kind]string{Secret: "old-secret", Key: "old-key", Certificate: "old-cert"} {
			got, err := client.DeletedItems(t.Context(), "myvault", kind)
			if err != nil || len(got) != 1 || got[0].Name != want || !got[0].Deleted.Equal(t0) || got[0].Until == nil || got[0].Protected != protected {
				t.Errorf("%s: got %+v, %v", kind, got, err)
			}
		}
	}
	az.Change(func() { v.Protected = false })
	for _, kind := range []Kind{Secret, Key} {
		_, look := client.Purgeable(t.Context(), "myvault", kind, "old-cert")
		for _, err := range []error{look, client.Purge(t.Context(), "myvault", kind, "old-cert", DeletedItem{Name: "old-cert", Deleted: t0})} {
			if p := Explain(err); p == nil || p.Reason != NotFound {
				t.Errorf("the certificate's %s: got %+v", kind, p)
			}
		}
	}
	if _, err := client.DeletedItems(t.Context(), "myvault", "vault"); err == nil {
		t.Error("listed a kind that there is not")
	}
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
}

// A key comes back as a secret does. A certificate brings its key and its
// secret with it.
func TestRecoverKeysAndCertificates(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := old(bin())
		az := fakeazure.New(v)
		az.Settling = 10 * time.Second
		// Whoever may bring a key or a certificate back may not always read secrets.
		az.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasPrefix(r.URL.Path, "/secrets/") {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			return true
		}
		client, _ := connect(az)
		for _, tt := range []struct {
			kind Kind
			name string
		}{{Key, "old-key"}, {Certificate, "old-cert"}} {
			if _, err := client.Deleted(t.Context(), "myvault", tt.kind, tt.name); err != nil {
				t.Fatal(err)
			}
			// Azure says yes before it is done. Strongroom waits until the thing
			// itself is there, and for nothing of another kind.
			from := time.Now()
			if err := client.Recover(t.Context(), "myvault", tt.kind, tt.name); err != nil || time.Since(from) < 10*time.Second || time.Since(from) > 12*time.Second {
				t.Errorf("%s: got %v after %v", tt.kind, err, time.Since(from))
			}
		}
		az.Change(func() { az.Intercept = nil })
		if c := changes(az); !slices.Equal(c, []string{"POST myvault /deletedkeys/old-key/recover", "POST myvault /deletedcertificates/old-cert/recover"}) {
			t.Errorf("sent %v", c)
		}
		for kind, want := range map[Kind][]string{Secret: {"old-cert"}, Key: {"old-cert", "old-key"}, Certificate: {"old-cert"}} {
			got := names(all(t, client, "myvault", kind))
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("%ss: the vault has %v, want %v", kind, got, want)
			}
		}
		for kind, want := range map[Kind]int{Secret: 1, Key: 0, Certificate: 0} {
			if gone, err := client.DeletedItems(t.Context(), "myvault", kind); err != nil || len(gone) != want {
				t.Errorf("%ss: still deleted are %+v, %v", kind, gone, err)
			}
		}
		// Azure does not bring back what it does not keep, nor a part of a certificate.
		for _, kind := range []Kind{Key, Certificate} {
			if p := Explain(client.Recover(t.Context(), "myvault", kind, "nothing")); p == nil || p.Reason != NotFound {
				t.Errorf("a %s that is not deleted: got %+v", kind, p)
			}
		}
		az.Change(func() { v.DeleteCertificate("old-cert", time.Now().Add(-time.Hour)) })
		for _, kind := range []Kind{Secret, Key} {
			if p := Explain(client.Recover(t.Context(), "myvault", kind, "old-cert")); p == nil || p.Reason != Other || len(v.DeletedCertificates) != 1 {
				t.Errorf("the certificate's %s: got %+v", kind, p)
			}
		}
	})
}

// A purged key or certificate is gone for good, and a certificate takes its key
// and its secret along. The same rules hold as for a secret.
func TestPurgeKeysAndCertificates(t *testing.T) {
	v := bin()
	az := fakeazure.New(v)
	client, _ := connect(az)
	if err := purge(t, client, Key, "old-key"); err != nil {
		t.Fatal(err)
	}
	if err := purge(t, client, Certificate, "old-cert"); err != nil {
		t.Fatal(err)
	}
	if c := changes(az); !slices.Equal(c, []string{"DELETE myvault /deletedkeys/old-key", "DELETE myvault /deletedcertificates/old-cert"}) {
		t.Errorf("sent %v", c)
	}
	if len(v.Deleted) != 1 || len(v.DeletedKeys) != 0 || len(v.DeletedCertificates) != 0 {
		t.Errorf("Azure keeps %d secrets, %d keys and %d certificates", len(v.Deleted), len(v.DeletedKeys), len(v.DeletedCertificates))
	}

	for kind, name := range map[Kind]string{Key: "old-key", Certificate: "old-cert"} {
		v := bin()
		az := fakeazure.New(v)
		client, _ := connect(az)
		seen, err := client.Purgeable(t.Context(), "myvault", kind, name)
		if err != nil {
			t.Fatal(err)
		}
		// Not the one that the user saw, and not where the vault keeps it.
		if err := client.Purge(t.Context(), "myvault", kind, name, DeletedItem{Name: name, Deleted: t0.Add(time.Hour)}); err == nil || !strings.Contains(err.Error(), "changed") {
			t.Errorf("%s, deleted once more: got %v", kind, err)
		}
		az.Change(func() { v.Protected = true })
		if err := client.Purge(t.Context(), "myvault", kind, name, seen); err == nil || !strings.Contains(err.Error(), "purge protection") {
			t.Errorf("%s, protected: got %v", kind, err)
		}
		if c := changes(az); len(c) != 0 {
			t.Errorf("%s: sent %v", kind, c)
		}
		// Purging is a right of its own for each kind.
		az.Change(func() { v.Protected, v.NoPurge, v.RBAC = false, true, new(true) })
		if p := Explain(client.Purge(t.Context(), "myvault", kind, name, seen)); p == nil || p.Reason != NoRole || !strings.Contains(p.Message, string(kind)+"s/purge/action") {
			t.Errorf("%s, without the right: got %+v", kind, p)
		}
		if len(v.DeletedKeys) != 2 || len(v.DeletedCertificates) != 1 {
			t.Errorf("%s: Azure keeps %d keys and %d certificates", kind, len(v.DeletedKeys), len(v.DeletedCertificates))
		}
	}
}

// Nobody can give up on a purge or a bring-back: both go on when the deleted
// items are closed, and a second one of the same thing waits for the first.
// An answer can begin and never end, so each of them has the two minutes of a
// secret that is saved, and so has each look that is taken before and after
// it. A look before it that does not end has changed nothing: Azure did not
// answer. After the change itself nobody knows whether Azure has made it, and
// it is not sent again. After a purge that Azure said yes to, only its list
// tells whether the thing is gone, so without that list nobody knows either.
// What Azure has said yes to bringing back is back.
func TestAPurgeOrABringBackWhoseAnswerNeverEnds(t *testing.T) {
	purged := func(ctx context.Context, c *Client, kind Kind, name string) error {
		seen, err := c.Purgeable(ctx, "myvault", kind, name)
		if err != nil {
			return err
		}
		return c.Purge(ctx, "myvault", kind, name, seen) // after the yes
	}
	back := func(ctx context.Context, c *Client, kind Kind, name string) error {
		if _, err := c.Deleted(ctx, "myvault", kind, name); err != nil {
			return err
		}
		return c.Recover(ctx, "myvault", kind, name) // after the yes
	}
	// list tells whether it is the nth time that somebody looks at what is deleted.
	list := func(n int) func(*http.Request, int) bool {
		return func(r *http.Request, lists int) bool {
			return r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/deleted") && lists == n
		}
	}
	for what, tt := range map[string]struct {
		change func(context.Context, *Client, Kind, string) error
		never  func(r *http.Request, lists int) bool // which answer never ends
		reason Reason                                // none if it has worked
		says   string
		sent   int
	}{
		"a purge, the look before the question":      {purged, list(1), Unreachable, "did not answer in time", 0},
		"a purge, the look after the yes":            {purged, list(2), Unreachable, "did not answer in time", 0},
		"a purge":                                    {purged, func(r *http.Request, _ int) bool { return r.Method == http.MethodDelete }, Unsure, "did not end in time", 1},
		"a purge, the look after it":                 {purged, list(3), Unsure, "did not say whether", 1},
		"a bring-back, the look before the question": {back, list(1), Unreachable, "did not answer in time", 0},
		"a bring-back":                               {back, func(r *http.Request, _ int) bool { return r.Method == http.MethodPost }, Unsure, "did not end in time", 1},
		"a bring-back, the look after it":            {back, func(r *http.Request, _ int) bool { return strings.HasSuffix(r.URL.Path, "/versions") }, "", "", 1},
	} {
		for kind, name := range map[Kind]string{Secret: "old-secret", Key: "old-key", Certificate: "old-cert"} {
			t.Run(what+", "+string(kind), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					lists := 0
					az := &losing{Azure: fakeazure.New(old(bin())), lost: func(*http.Request) bool { return false }}
					az.stuck = func(r *http.Request) bool {
						if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/deleted") {
							lists++
						}
						return tt.never(r, lists)
					}
					client := New(&fakeCredential{}, egress.New(az))
					ctx, giveUp := context.WithCancel(t.Context())
					defer giveUp()
					start, ended := time.Now(), make(chan error, 1)
					go func() { ended <- tt.change(ctx, client, kind, name) }()
					select {
					case err := <-ended:
						if p := Explain(err); (p == nil) != (tt.reason == "") || p != nil && (p.Reason != tt.reason || !strings.Contains(p.Message, tt.says) || p.Intercepted) || Late(err) != (tt.reason == Unreachable) {
							t.Errorf("got %+v, want %q: %s", p, tt.reason, tt.says)
						}
						if took := time.Since(start).Truncate(time.Second); took != 2*time.Minute {
							t.Errorf("it ended after %v, want 2 minutes", took)
						}
					case <-time.After(24 * time.Hour):
						t.Error("it has not ended after a day")
						giveUp()
						<-ended
					}
					if len(az.wrote) != tt.sent {
						t.Errorf("sent %v", az.wrote)
					}
				})
			})
		}
	}
}

// An old vault without soft delete keeps nothing that is deleted, so it has no
// list of that. That is not a fault, and the user can do nothing about it here.
func TestAVaultThatKeepsNothing(t *testing.T) {
	v := vault("myvault")
	v.Forgets = true
	client, _ := connect(fakeazure.New(v))
	for _, kind := range []Kind{Secret, Key, Certificate} {
		gone, err := client.DeletedItems(t.Context(), "myvault", kind)
		if p := Explain(err); gone != nil || p == nil || p.Reason != NotKept {
			t.Errorf("%s: got %+v, %+v", kind, gone, p)
		}
	}
}
