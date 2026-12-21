package azure

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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
	gone, err := client.DeletedSecrets(t.Context(), "myvault")
	if err != nil || len(gone) != 1 || gone[0].Name != "a" || time.Since(gone[0].Deleted) > time.Minute || gone[0].Until == nil || gone[0].Until.Sub(gone[0].Deleted) < 89*24*time.Hour {
		t.Fatalf("got %+v, %v", gone, err)
	}
	if err := client.RecoverSecret(t.Context(), "myvault", "a"); err != nil {
		t.Fatal(err)
	}
	versions, err := client.Versions(t.Context(), "myvault", Secret, "a")
	if err != nil || len(versions) != 2 {
		t.Errorf("got %+v, %v", versions, err)
	}
	if got, err := client.SecretValue(t.Context(), "myvault", "a", ""); err != nil || got.Reveal() != "new" {
		t.Errorf("got %q, %v", got.Reveal(), err)
	}
	if gone, err := client.DeletedSecrets(t.Context(), "myvault"); err != nil || gone == nil || len(gone) != 0 {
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
		for _, err := range []error{look, client.DeleteSecret(t.Context(), "myvault", "a", Deletable{1, 0})} {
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
	if c := changes(az); len(c) != 0 {
		t.Errorf("sent %v", c)
	}
	// It only comes back together with its certificate.
	if gone, err := client.DeletedSecrets(t.Context(), "myvault"); err != nil || len(gone) != 0 {
		t.Errorf("got %+v, %v", gone, err)
	}
}

func TestDeletedSecretsOnEveryPage(t *testing.T) {
	v := vault("myvault")
	for i := range 60 {
		v.Deleted = append(v.Deleted, &fakeazure.Deleted{Object: secret("s" + strings.Repeat("x", i)), At: t0.Add(time.Duration(i) * time.Hour)})
	}
	client, _ := connect(fakeazure.New(v))
	gone, err := client.DeletedSecrets(t.Context(), "myvault")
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

// Azure says yes before it is done. Until then the secret is in no list, and it
// would look as if it had not worked.
func TestRecoverWaitsUntilItIsThere(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := vault("myvault")
		v.Deleted = []*fakeazure.Deleted{{Object: secret("a"), At: time.Now().Add(-time.Hour)}}
		az := fakeazure.New(v)
		az.Settling = 10 * time.Second
		client, _ := connect(az)
		if err := client.RecoverSecret(t.Context(), "myvault", "a"); err != nil {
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
		if err := client.RecoverSecret(t.Context(), "myvault", "b"); err != nil || time.Since(from) > 2*time.Minute {
			t.Errorf("got %v after %v", err, time.Since(from))
		}
		az.Change(func() {
			v.Secrets, v.Deleted = nil, []*fakeazure.Deleted{{Object: secret("c"), At: time.Now().Add(-2 * time.Hour)}}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		from = time.Now()
		_ = client.RecoverSecret(ctx, "myvault", "c")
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
		if gone, err := client.DeletedSecrets(t.Context(), "myvault"); err != nil || len(gone) != 1 || gone[0].Protected != want {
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
		if gone, err := client.DeletedSecrets(t.Context(), "myvault"); err != nil || len(gone) != 1 || gone[0].Protected != tt.protected {
			t.Errorf("%+v: got %+v, %v", tt, gone, err)
		}
	}
}
