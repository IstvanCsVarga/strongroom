package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"software.sslmate.com/src/go-pkcs12"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/egress"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
	"github.com/IstvanCsVarga/strongroom/internal/search"
)

// changes lists the requests that could have changed something. The first one to
// a vault is sent twice, because it has to ask how to sign in.
func (f *fixture) changes() []string {
	return slices.Compact(slices.DeleteFunc(f.azure.Requests(), func(r string) bool { return strings.HasPrefix(r, "GET ") || strings.Contains(r, "ResourceGraph") }))
}

// asksFor lists what was asked of one vault.
func (f *fixture) asksFor(vault string) []string {
	return slices.DeleteFunc(f.azure.Requests(), func(r string) bool { return !strings.Contains(r, " "+vault+" ") })
}

// visits calls everything that contacts a vault.
func (f *fixture) visits(t *testing.T, vault string) map[string]error {
	t.Helper()
	ctx := t.Context()
	on := azure.Properties{Enabled: true}
	_, items := f.Items(ctx, vault, azure.Secret, "")
	_, versions := f.Versions(ctx, vault, azure.Secret, "a")
	_, reveal := f.Reveal(ctx, vault, "a", "")
	_, copied := f.Copy(ctx, vault, "a", "", "")
	_, key := f.KeyDetails(ctx, vault, "a", "")
	_, certificate := f.CertificateDetails(ctx, vault, "a", "")
	_, create := f.SaveSecret(ctx, vault, "a", "x", nil, on)
	_, set := f.SaveSecret(ctx, vault, "a", "x", &on, on)
	_, update := f.SaveProperties(ctx, vault, "a", strings.Repeat("a", 32), on, azure.Properties{})
	_, current := f.MakeCurrent(ctx, vault, "a", strings.Repeat("a", 32))
	_, remove := f.DeleteSecret(ctx, vault, "a")
	_, removeSeveral := f.DeleteSecrets(ctx, vault, []string{"a"})
	_, enable := f.EnableSecrets(ctx, vault, []string{"a"}, false)
	_, removed := f.DeletedSecrets(ctx, vault)
	_, many := f.ImportSecrets(ctx, vault)
	_, save := f.ExportSecrets(ctx, vault, []string{"a"})
	_, copyFrom := f.CopySecrets(ctx, vault, []string{"a"}, "payments-dev", "")
	_, copyTo := f.CopySecrets(ctx, "payments-dev", []string{"a"}, vault, "")
	_, compare := f.Compare(ctx, vault, "payments-dev")
	_, compareWith := f.Compare(ctx, "payments-dev", vault)
	_, values := f.CompareValues(ctx, vault, "payments-dev")
	_, valuesWith := f.CompareValues(ctx, "payments-dev", vault)
	_, recoverIt := f.RecoverSecret(ctx, vault, "a")
	_, purge := f.PurgeSecret(ctx, vault, "a")
	_, keys := f.DeletedKeys(ctx, vault)
	_, certificates := f.DeletedCertificates(ctx, vault)
	_, recoverKey := f.RecoverKey(ctx, vault, "a")
	_, recoverCertificate := f.RecoverCertificate(ctx, vault, "a")
	_, purgeKey := f.PurgeKey(ctx, vault, "a")
	_, purgeCertificate := f.PurgeCertificate(ctx, vault, "a")
	_, exportKey := f.ExportKey(ctx, vault, "a", "")
	_, exportCertificate := f.ExportCertificate(ctx, vault, "a", "", false)
	_, exportPrivate := f.ExportCertificate(ctx, vault, "a", "", true)
	_, grant := f.GrantAccess(ctx, vault)
	_, allow := f.AllowAddress(ctx, vault)
	_, protection := f.Protection(ctx, vault)
	_, roles := f.EligibleRoles(ctx, vault)
	_, activate := f.ActivateRole(ctx, vault, "a", 60, "")
	_, removeKey := f.DeleteKey(ctx, vault, "a")
	_, removeCertificate := f.DeleteCertificate(ctx, vault, "a")
	_, createKey := f.CreateKey(ctx, vault, azure.KeySpec{Name: "a", Kind: "RSA", Size: 2048})
	_, renewKey := f.NewKeyVersion(ctx, vault, "a")
	_, createCertificate := f.CreateCertificate(ctx, vault, azure.CertificateSpec{Name: "a", CommonName: "a", Months: 12, Kind: "RSA", Size: 2048})
	_, chooseFile := f.ChooseCertificateFile(ctx, vault)
	_, importCertificate := f.ImportCertificate(ctx, vault, "a", "")
	_, policy := f.AllowMe(ctx, vault, []azure.Want{{Kind: azure.Secret, Level: azure.Read}})
	_, terminal := f.OpenTerminal(ctx, vault)
	return map[string]error{
		"Items": items, "Versions": versions, "Reveal": reveal, "Copy": copied, "KeyDetails": key, "CertificateDetails": certificate,
		"OpenPortal": f.OpenPortal(ctx, vault, azure.Secret, "a"), "OpenPortal of the vault": f.OpenPortal(ctx, vault, "", ""),
		"SaveSecret": create, "SaveSecret with a version": set, "SaveProperties": update, "MakeCurrent": current, "ExportKey": exportKey,
		"DeleteSecret": remove, "DeletedSecrets": removed, "ImportSecrets": many, "ExportSecrets": save, "RecoverSecret": recoverIt, "PurgeSecret": purge,
		"DeletedKeys": keys, "DeletedCertificates": certificates, "RecoverKey": recoverKey, "RecoverCertificate": recoverCertificate, "PurgeKey": purgeKey, "PurgeCertificate": purgeCertificate,
		"ExportCertificate": exportCertificate, "ExportCertificate with its key": exportPrivate, "GrantAccess": grant, "AllowAddress": allow, "Protection": protection,
		"CopySecrets": copyFrom, "CopySecrets to it": copyTo, "DeleteSecrets": removeSeveral, "EnableSecrets": enable,
		"Compare": compare, "Compare with it": compareWith, "CompareValues": values, "CompareValues with it": valuesWith,
		"EligibleRoles": roles, "ActivateRole": activate, "AllowMe": policy, "OpenTerminal": terminal,
		"DeleteKey": removeKey, "DeleteCertificate": removeCertificate, "CreateKey": createKey, "NewKeyVersion": renewKey,
		"CreateCertificate": createCertificate, "ChooseCertificateFile": chooseFile, "ImportCertificate": importCertificate,
	}
}

// A name that cannot be a vault's is refused as that, and before Azure is
// asked for anything. Its list of vaults has no such name, so nobody reads
// that list to find out. The error says what is wrong with the name, and
// repeats no more of it than a vault's name can have.
func TestANameThatCannotBeAVaults(t *testing.T) {
	f := signedIn(t)
	if _, err := f.Vaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	lists := func() int {
		return len(slices.DeleteFunc(f.azure.Requests(), func(r string) bool { return !strings.Contains(r, "ResourceGraph") }))
	}
	before := lists()
	tail := strings.Repeat("x", 100)
	for name, err := range f.visits(t, "no vault!"+tail) {
		// A copy asks Azure where it may go, which is another matter.
		if name == "CopySecrets to it" {
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "is not a Key Vault name") || strings.Contains(err.Error(), tail) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if asked := lists() - before; asked != 1 { // the one of the copy
		t.Errorf("Azure was asked for its list of vaults %d times", asked)
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}
}

// Whoever runs a vault can read in its log who asked for what. A script in the
// window could write a secret into the name of an item that it asks for there,
// so it must not reach vaults by itself.
func TestVaultsThatAzureDoesNotList(t *testing.T) {
	f := signedIn(t)
	hidden := &fakeazure.Vault{Name: "build-agents", Unlisted: true, Secrets: []*fakeazure.Object{{Name: "a", Versions: []*fakeazure.Version{{ID: strings.Repeat("a", 32), Value: "x"}}}}}
	f.azure.Add(hidden)
	if err := f.SetPinned("build-agents", true); err != nil { // the window can do that
		t.Fatal(err)
	}
	for name, err := range f.visits(t, "build-agents") {
		if err == nil {
			t.Errorf("%s went there without being asked to", name)
		}
	}

	f.answer = func(Question) bool { return false }
	if ok, err := f.AllowVault(t.Context(), "build-agents"); ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	for name, err := range f.visits(t, "build-agents") {
		if err == nil {
			t.Errorf("%s went there in spite of a no", name)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	f.answer = func(Question) bool { cancel(); return true }
	if ok, _ := f.AllowVault(ctx, "build-agents"); ok || len(f.o.Store.Get().Opened) != 0 {
		t.Error("a window that is gone has opened it")
	}
	if r := f.asksFor("build-agents"); len(r) != 0 || len(f.opened) != 0 || len(f.changes()) != 0 || len(f.terminals) != 0 {
		t.Errorf("sent %v %v, opened %v and a terminal for %v", r, f.changes(), f.opened, f.terminals)
	}
	if len(f.questions) != 2 || !strings.Contains(f.questions[0].Title, "build-agents") {
		t.Errorf("asked %+v", f.questions)
	}

	f.answer = nil
	for _, name := range []string{"build-agents", "Build-Agents"} {
		if ok, err := f.AllowVault(t.Context(), name); !ok || err != nil {
			t.Errorf("got %v, %v", ok, err)
		}
		if _, err := f.Reveal(t.Context(), name, "a", ""); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.questions) != 3 {
		t.Errorf("asked %+v", f.questions[2:])
	}
	// Azure has no resource to change if it does not say where that is.
	_, grant := f.GrantAccess(t.Context(), "build-agents")
	_, allow := f.AllowAddress(t.Context(), "build-agents")
	_, roles := f.EligibleRoles(t.Context(), "build-agents")
	_, activate := f.ActivateRole(t.Context(), "build-agents", "a", 60, "")
	_, policy := f.AllowMe(t.Context(), "build-agents", []azure.Want{{Kind: azure.Secret, Level: azure.Read}})
	for _, err := range []error{grant, allow, roles, activate, policy} {
		if err == nil || !strings.Contains(err.Error(), "does not list") {
			t.Errorf("changing a vault that is not listed: got %v", err)
		}
	}

	// The answer still counts after a restart.
	again := start(t, f.saved(t))
	again.azure.Add(hidden)
	again.Start(t.Context())
	if _, err := again.Reveal(t.Context(), "build-agents", "a", ""); err != nil {
		t.Error(err)
	}
	if ok, err := again.AllowVault(t.Context(), "build-agents"); !ok || err != nil || len(again.questions) != 0 {
		t.Errorf("got %v, %v after asking %v", ok, err, again.questions)
	}
}

// Without the list, nobody can tell whose vault it is. The reason has to come
// through, because the user may only need to sign in again.
func TestVaultsWithoutTheList(t *testing.T) {
	f := signedIn(t)
	f.login.needs[string(home)] = true
	for name, err := range f.visits(t, "payments-prod") {
		if reason(err) != azure.SignIn {
			t.Errorf("%s: got %v", name, err)
		}
	}
	f.login.needs[string(home)] = false
	f.azure.Change(func() {
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.Contains(r.URL.Path, "ResourceGraph") {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			return true
		}
	})
	if ok, err := f.AllowVault(t.Context(), "payments-prod"); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	if len(f.questions) != 1 || !strings.Contains(f.questions[0].Text, "cannot tell") {
		t.Errorf("asked %+v", f.questions)
	}
	if _, err := f.Reveal(t.Context(), "payments-prod", "api-key-00", ""); err != nil {
		t.Error(err)
	}
}

// Whether the window may open a vault can take Azure's list of vaults, and the
// window does not give up on that question. An answer to it that stalls would
// keep the call for good, and with it every other call of the session that
// waits for the list, because the session reads it once at a time. So the
// question waits two minutes at most, and each page of that list has two
// minutes, whoever waits for it. After them the user is asked about a vault
// that nobody could look up, and the session reads its list again for whoever
// wants it next.
func TestTheListForOpeningAVaultHasAnEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, "")
		lists := 0
		f.o.HTTP = egress.New(stalling{f.azure, func(r *http.Request) bool {
			if strings.Contains(r.URL.Path, "ResourceGraph") {
				lists++
			}
			return lists == 1 // only the first answer stalls
		}})
		if s := f.Start(t.Context()); !s.SignedIn {
			t.Fatalf("not signed in: %+v", s)
		}
		f.answer = func(Question) bool { return false }
		ctx, giveUp := context.WithCancel(t.Context())
		defer giveUp()
		from, ended := time.Now(), make(chan struct{})
		go func() {
			if ok, err := f.AllowVault(ctx, "payments-prod"); ok || err != nil {
				t.Errorf("got %v, %v", ok, err)
			}
			close(ended)
		}()
		select {
		case <-ended:
			if took := time.Since(from).Truncate(time.Second); took != 2*time.Minute {
				t.Errorf("it ended after %v, want 2 minutes", took)
			}
		case <-time.After(24 * time.Hour):
			t.Error("it has not ended after a day")
		}
		if len(f.questions) != 1 || !strings.Contains(f.questions[0].Text, "cannot tell") {
			t.Errorf("asked %+v", f.questions)
		}
		// The window's own list is read anew, and waits for nothing that has stalled.
		window, stop := context.WithTimeout(t.Context(), time.Hour)
		defer stop()
		from = time.Now()
		if vaults, err := f.Vaults(window); err != nil || len(vaults) != 2 || time.Since(from) > time.Minute {
			t.Errorf("the window's list: got %d vaults and %v after %v", len(vaults), err, time.Since(from))
		}
		giveUp()
		<-ended
	})
}

// The session's read of Azure's list of vaults has two minutes for each page,
// and still it can stay away for longer: what gets its token does not always
// heed that it was given up, as when the system asks the user about its
// keychain. Nothing waits behind such a read without an end. A change has two
// minutes for all of its waiting, whatever becomes of the read, and hears then
// that Azure did not answer and that nothing was sent. So has the question
// whether the window may open a vault, which the window does not give up on
// either. Every other call ends with its session at the latest.
func TestNothingWaitsForGoodForAListWhoseTokenDoesNotCome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, "")
		if s := f.Start(t.Context()); !s.SignedIn {
			t.Fatalf("not signed in: %+v", s)
		}
		f.answer = func(Question) bool { return false }
		let := make(chan struct{}) // the token comes when this is closed, and not when it is given up
		f.login.mu.Lock()
		f.login.during = func() { <-let }
		f.login.mu.Unlock()
		var list error
		listed := make(chan struct{})
		go func() {
			_, list = f.Vaults(t.Context())
			close(listed)
		}()
		synctest.Wait()

		for what, call := range map[string]func() error{
			"a change": func() error {
				_, err := f.DeleteSecret(t.Context(), "payments-prod", "api-key-00")
				if told := (failure{}); !errors.As(err, &told) || told.Reason != azure.Unreachable || told.Message != "Azure did not answer in time, so the change was not sent" {
					return fmt.Errorf("got %v", err)
				}
				return nil
			},
			"whether the window may open a vault": func() error {
				asked := len(f.questions)
				if ok, err := f.AllowVault(t.Context(), "payments-prod"); ok || err != nil {
					return fmt.Errorf("got %v, %v", ok, err)
				}
				if len(f.questions) != asked+1 || !strings.Contains(f.questions[asked].Text, "cannot tell") {
					return fmt.Errorf("asked %+v", f.questions[asked:])
				}
				return nil
			},
		} {
			from, ended := time.Now(), make(chan error, 1)
			go func() { ended <- call() }()
			select {
			case err := <-ended:
				if took := time.Since(from).Truncate(time.Second); err != nil || took != 2*time.Minute {
					t.Errorf("%s: after %v: %v", what, took, err)
				}
			case <-time.After(24 * time.Hour):
				t.Errorf("%s has not ended after a day", what)
				close(let) // or the test would not end either
				<-ended
				return
			}
		}
		if len(f.changes()) != 0 {
			t.Errorf("sent %q", f.changes())
		}

		select {
		case <-listed:
			t.Fatalf("the window's list has ended without a token: %v", list)
		default:
		}
		f.SignOut(t.Context())
		synctest.Wait()
		select {
		case <-listed:
			if list == nil || list.Error() != errOver.Error() {
				t.Errorf("the window's list: got %v", list)
			}
		default:
			t.Error("the window's list has not ended with its session")
		}
		close(let)
		<-listed
	})
}

// counted is an Azure that notes how many lists of vaults it is asked for at
// the same time.
type counted struct {
	http.RoundTripper
	mu        sync.Mutex
	now, most int
}

func (c *counted) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "ResourceGraph") {
		c.mu.Lock()
		c.now++
		c.most = max(c.most, c.now)
		c.mu.Unlock()
		defer func() {
			c.mu.Lock()
			c.now--
			c.mu.Unlock()
		}()
	}
	return c.RoundTripper.RoundTrip(r)
}

// Whether Azure lists a vault is Azure's to say, and what the window asks for
// meanwhile changes nothing of it. The window can ask for the list of vaults
// as often as it likes, and give each call up when it likes. Azure still
// answers with whole lists, none of them has the vault, and so the user reads
// that Azure does not list it, and not that nobody could tell. The session
// reads that list, one read at a time: no call keeps it from the question, and
// none ends it.
func TestWhatTheWindowAsksForDoesNotChangeTheQuestion(t *testing.T) {
	const doesNotList = "Azure does not list this vault among yours. Open it only if you know it: whoever runs a vault can see who asks it for what."
	for how, asks := range map[string]func(*testing.T, *fixture){
		// A thousand calls after the first list, each of which waits for its own.
		"calls that wait": func(t *testing.T, f *fixture) {
			if vaults, err := f.Vaults(t.Context()); err != nil || len(vaults) != 2 {
				t.Fatalf("got %v, %v", vaults, err)
			}
			for range 1000 {
				go func() { _, _ = f.Vaults(t.Context()) }()
			}
			synctest.Wait()
		},
		// 700 calls from the sign-in on, each given up 190 ms after the one
		// before it, and Azure takes 200 ms for a list.
		"calls that are given up before Azure answers": func(t *testing.T, f *fixture) {
			for n := range 700 {
				ctx, giveUp := context.WithTimeout(t.Context(), time.Duration(n+1)*190*time.Millisecond)
				go func() {
					defer giveUp()
					_, _ = f.Vaults(ctx)
				}()
				synctest.Wait() // so that they wait in this order
			}
		},
	} {
		t.Run(how, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				f.azure.Delay = 200 * time.Millisecond
				az := &counted{RoundTripper: f.azure}
				f.o.HTTP = egress.New(az)
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				asks(t, f)
				f.answer = func(Question) bool { return false }
				from := time.Now()
				if ok, err := f.AllowVault(t.Context(), "evil-vault"); ok || err != nil {
					t.Errorf("got %v, %v", ok, err)
				}
				if took := time.Since(from); len(f.questions) != 1 || f.questions[0].Text != doesNotList || took > time.Minute {
					t.Errorf("after %v: asked %+v", took, f.questions)
				}
				time.Sleep(time.Hour) // every call has ended then
				if az.most != 1 {
					t.Errorf("Azure was asked for %d lists of vaults at the same time", az.most)
				}
			})
		})
	}
}

// A call of the window can have a read of the list on its way when the
// question comes, and that read is older than the question. The question
// waits for it, two minutes at most, and the read that can answer it has two
// minutes of its own from its beginning. If they shared two minutes, a call
// of the window just before would leave the answer too little time wherever
// a list takes more than a minute, and the user would read that nobody could
// tell where Azure says that it does not list the vault. So for lists that
// come whole within two minutes the question is the same whatever the window
// has called, and for slower ones it is the other question either way.
func TestACallOfTheWindowBeforeTheQuestionDoesNotChangeIt(t *testing.T) {
	const (
		doesNotList = "Azure does not list this vault among yours. Open it only if you know it: whoever runs a vault can see who asks it for what."
		didNotCome  = "Azure did not send the list of your vaults, so Strongroom cannot tell whether this is one of them. Open it only if you know it: whoever runs a vault can see who asks it for what."
	)
	for what, tt := range map[string]struct {
		takes  time.Duration // each page of a list of vaults
		pages  int           // of each list
		called bool          // whether the window has asked for the list a second before, and given that up
		asks   string
		after  time.Duration
	}{
		"lists of 70 seconds":                              {70 * time.Second, 1, false, doesNotList, 70 * time.Second},
		"lists of 70 seconds, after a call of the window":  {70 * time.Second, 1, true, doesNotList, 139 * time.Second},
		"lists of 110 seconds, after a call of the window": {110 * time.Second, 1, true, doesNotList, 219 * time.Second},
		// A read gives up on a page after two minutes, and so on such a list.
		"a page of 130 seconds":                             {130 * time.Second, 1, false, didNotCome, 2 * time.Minute},
		"a page of 130 seconds, after a call of the window": {130 * time.Second, 1, true, didNotCome, 239 * time.Second},
		// Each page comes in time, and the list takes 140 seconds.
		"two pages of 70 seconds":                             {70 * time.Second, 2, false, didNotCome, 2 * time.Minute},
		"two pages of 70 seconds, after a call of the window": {70 * time.Second, 2, true, didNotCome, 2 * time.Minute},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				f.azure.Delay = tt.takes
				f.lists(func(n int, w http.ResponseWriter) {
					if n%tt.pages != 0 {
						_, _ = w.Write([]byte(`{"totalRecords":1,"count":0,"data":[],"$skipToken":"more"}`))
						return
					}
					listOf(w, "payments-dev")
				})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				f.answer = func(Question) bool { return false }
				if tt.called {
					ctx, giveUp := context.WithCancel(t.Context())
					go func() { _, _ = f.Vaults(ctx) }()
					time.Sleep(time.Second)
					giveUp()
				}
				from := time.Now()
				if ok, err := f.AllowVault(t.Context(), "evil-vault"); ok || err != nil {
					t.Errorf("got %v, %v", ok, err)
				}
				if took := time.Since(from); len(f.questions) != 1 || f.questions[0].Text != tt.asks || took != tt.after {
					t.Errorf("after %v: asked %+v", took, f.questions)
				}
				time.Sleep(time.Hour) // every read has ended then
			})
		})
	}
}

// lists has Azure answer the n-th question for its list of vaults, counted
// from 1, as say does. What it returns tells how often Azure was asked.
func (f *fixture) lists(say func(n int, w http.ResponseWriter)) (asked func() int) {
	n := 0
	f.azure.Change(func() {
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.Contains(r.URL.Path, "ResourceGraph") {
				return false
			}
			n++
			w.Header().Set("Content-Type", "application/json")
			say(n, w)
			return true
		}
	})
	return func() (now int) {
		f.azure.Change(func() { now = n })
		return now
	}
}

// listOf is a whole list of vaults with these names, as Azure sends it.
func listOf(w http.ResponseWriter, names ...string) {
	rows := make([]string, len(names))
	for i, name := range names {
		rows[i] = fmt.Sprintf(`{"name":%q}`, name)
	}
	_, _ = fmt.Fprintf(w, `{"totalRecords":%d,"count":%d,"data":[%s]}`, len(rows), len(rows), strings.Join(rows, ","))
}

// noList is Azure's no to the question for its list of vaults. The SDK does
// not ask again after it.
func noList(w http.ResponseWriter) {
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"error":{"code":"AuthorizationFailed","message":"no list for you"}}`))
}

// A call that needs to know whether Azure lists a vault waits for the list
// that is on its way, because a yes can come from it. A no is from a list
// that Azure was asked for after the call came, and the list that the session
// reads next is such a one: the call takes it, and asks for no other. So what
// becomes of a list after that one is nothing to the call. Here the window
// has asked for the list twice. Azure sends two whole lists and refuses a
// third.
func TestACallTakesTheListThatBeganAfterIt(t *testing.T) {
	const doesNotList = "Azure does not list this vault among yours. Open it only if you know it: whoever runs a vault can see who asks it for what."
	// asks has the window ask for the list, and once more while Azure answers.
	asks := func(t *testing.T, f *fixture) {
		go func() { _, _ = f.Vaults(t.Context()) }()
		time.Sleep(50 * time.Millisecond)
		go func() { _, _ = f.Vaults(t.Context()) }()
		synctest.Wait()
	}
	for what, tt := range map[string]struct {
		second []string // what the second list has
		call   func(*testing.T, *fixture)
	}{
		// A whole list from after the question does not have the vault.
		"a vault that Azure does not list": {[]string{"payments-prod"}, func(t *testing.T, f *fixture) {
			f.answer = func(Question) bool { return false }
			if ok, err := f.AllowVault(t.Context(), "evil-vault"); ok || err != nil {
				t.Errorf("got %v, %v", ok, err)
			}
			if len(f.questions) != 1 || f.questions[0].Text != doesNotList {
				t.Errorf("asked %+v", f.questions)
			}
		}},
		// A yes that has come stays one.
		"a vault that the second list has": {[]string{"payments-dev", "payments-prod"}, func(t *testing.T, f *fixture) {
			if page, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil || len(page.Items) == 0 {
				t.Errorf("got %+v, %v", page, err)
			}
		}},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				f.azure.Delay = 200 * time.Millisecond
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				asked := f.lists(func(n int, w http.ResponseWriter) {
					switch n {
					case 1:
						listOf(w, "payments-dev")
					case 2:
						listOf(w, tt.second...)
					default:
						noList(w)
					}
				})
				asks(t, f)
				tt.call(t, f)
				time.Sleep(time.Minute) // every read has ended then
				if n := asked(); n != 2 {
					t.Errorf("Azure was asked for its list of vaults %d times", n)
				}
			})
		})
	}
}

// That Azure does not list a vault is never taken from a list that was on
// its way when the call came: the vault can be newer than that list. Here it
// is, and the next list has it. So the window may open the vault without a
// question, and a change of something in it gets as far as its own question.
func TestANoIsNotTakenFromAListFromBeforeTheCall(t *testing.T) {
	for what, call := range map[string]func(*testing.T, *fixture){
		"whether the window may open the vault": func(t *testing.T, f *fixture) {
			if ok, err := f.AllowVault(t.Context(), "payments-prod"); !ok || err != nil || len(f.questions) != 0 {
				t.Errorf("got %v, %v, and asked %+v", ok, err, f.questions)
			}
		},
		"a change": func(t *testing.T, f *fixture) {
			if _, err := f.DeleteSecret(t.Context(), "payments-prod", "api-key-00"); err != nil || len(f.questions) != 1 || !strings.Contains(f.questions[0].Title, "api-key-00") {
				t.Errorf("got %v, and asked %+v", err, f.questions)
			}
		},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				f.azure.Delay = 200 * time.Millisecond
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				f.answer = func(Question) bool { return false }
				asked := f.lists(func(n int, w http.ResponseWriter) {
					if n == 1 {
						listOf(w, "payments-dev")
						return
					}
					listOf(w, "payments-dev", "payments-prod")
				})
				go func() { _, _ = f.Vaults(t.Context()) }()
				time.Sleep(50 * time.Millisecond)
				call(t, f)
				if n := asked(); n != 2 {
					t.Errorf("Azure was asked for its list of vaults %d times", n)
				}
			})
		})
	}
}

// A read that brings no list leaves the session the list that it has: what
// Azure has listed stays listed, for the search, for the window's way into
// those vaults and for a change to one of them, which needs to know where
// Azure has it.
func TestAReadWithoutAListLeavesTheSessionItsList(t *testing.T) {
	f := signedIn(t)
	f.answer = func(Question) bool { return false }
	if vaults, err := f.Vaults(t.Context()); err != nil || len(vaults) != 2 {
		t.Fatalf("got %v, %v", vaults, err)
	}
	f.lists(func(_ int, w http.ResponseWriter) { noList(w) })
	if vaults, err := f.Vaults(t.Context()); vaults != nil || err == nil {
		t.Fatalf("got %v, %v", vaults, err)
	}
	if found := f.FindVaults("payments"); len(found) != 2 {
		t.Errorf("the search finds %v", found)
	}
	if page, err := f.Items(t.Context(), "payments-prod", azure.Secret, ""); err != nil || len(page.Items) == 0 {
		t.Errorf("a look into a vault: got %+v, %v", page, err)
	}
	if _, err := f.GrantAccess(t.Context(), "payments-prod"); err != nil || len(f.questions) != 1 || f.questions[0].Title != "Give yourself access to payments-prod?" {
		t.Errorf("a change to a vault: got %v, and asked %+v", err, f.questions)
	}
}

// Calls that come at the same moment, as those of tabs that load together,
// share one read. None of them takes the read that another has just begun
// for too old, and asks for one more.
func TestCallsAtTheSameMomentShareOneRead(t *testing.T) {
	for round := range 300 {
		f := signedIn(t)
		asked := f.lists(func(n int, w http.ResponseWriter) {
			time.Sleep(200 * time.Microsecond)
			if n > 1 {
				noList(w)
				return
			}
			listOf(w, "payments-prod")
		})
		var calls sync.WaitGroup
		begin := make(chan struct{})
		for range 2 * runtime.NumCPU() {
			calls.Go(func() {
				<-begin
				if ok, err := f.conn.lists(context.Background(), "payments-prod"); !ok || err != nil {
					t.Errorf("round %d: got %v, %v", round, ok, err)
				}
			})
		}
		close(begin)
		calls.Wait()
		if n := asked(); n != 1 {
			t.Fatalf("round %d: Azure was asked for its list of vaults %d times", round, n)
		}
	}
}

// Azure's no to the list of vaults is one answer for every call that waits
// for that read, and each of them sorts it for its window. The SDK's error is
// not for that: it reads the answer again whenever it is asked what it says.
// So what the session keeps of a read is Strongroom's own error, sorted once,
// and all who wait read the same words. This is also for -race.
func TestOneAnswerForAllWhoWait(t *testing.T) {
	f := signedIn(t)
	f.azure.Change(func() { f.azure.Delay = 20 * time.Millisecond })
	f.lists(func(_ int, w http.ResponseWriter) { noList(w) })
	for range 5 {
		var calls sync.WaitGroup
		for range 20 {
			calls.Go(func() {
				_, err := f.Vaults(t.Context())
				if told := (failure{}); !errors.As(err, &told) || told.Reason != azure.NotAllowed || told.Message != "no list for you" {
					t.Errorf("got %v", err)
				}
			})
		}
		calls.Wait()
	}
	_, err := f.conn.listVaults(t.Context())
	if err == nil || errors.As(err, new(*azcore.ResponseError)) {
		t.Errorf("all who wait get the SDK's error: %T", err)
	}
}

// A change to a vault itself needs to know where Azure has it, which is in
// Azure's list. Whoever has opened the vault before reaches it without a
// list, so the session may have none yet when the change comes, or none with
// the vault. Then the change waits for the list, as every change does. That
// Azure does not list the vault is said only after a whole list without it,
// from a read that began after the call. Where no list has come, the window
// hears why, and that nothing was sent.
func TestAChangeToAVaultThatWasOpenedBefore(t *testing.T) {
	const opened = `{"opened":["payments-prod"]}`
	const notListed = `Azure does not list "payments-prod" among your vaults, so Strongroom cannot change it`
	const access = "Give yourself access to payments-prod?"
	for what, tt := range map[string]struct {
		azure func(*testing.T, *fixture) // what Azure does with its list
		asked string                     // the question that the change comes to, if any
		says  string                     // what the window hears, if anything
		took  time.Duration
	}{
		"the list is on its way": {func(t *testing.T, f *fixture) {
			go func() { _, _ = f.Vaults(t.Context()) }()
			time.Sleep(time.Second)
		}, access, "", 4 * time.Second},
		"nobody has asked for the list": {func(*testing.T, *fixture) {}, access, "", 5 * time.Second},
		"Azure refuses the list": {func(t *testing.T, f *fixture) {
			f.lists(func(_ int, w http.ResponseWriter) { noList(w) })
			_, _ = f.Vaults(t.Context())
		}, "", "Azure's list of your vaults did not come, so the change was not sent: no list for you", 5 * time.Second},
		"the list on its way has the vault, and the next one does not come": {func(t *testing.T, f *fixture) {
			f.lists(func(n int, w http.ResponseWriter) {
				if n > 1 {
					noList(w)
					return
				}
				listOf(w, "payments-prod")
			})
			go func() { _, _ = f.Vaults(t.Context()) }()
			time.Sleep(time.Second)
		}, access, "", 4 * time.Second},
		"a whole list does not have the vault": {func(t *testing.T, f *fixture) {
			f.lists(func(_ int, w http.ResponseWriter) { listOf(w, "payments-dev") })
			go func() { _, _ = f.Vaults(t.Context()) }()
			time.Sleep(time.Second)
		}, "", notListed, 9 * time.Second},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, opened)
				f.azure.Delay = 5 * time.Second
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				f.answer = func(Question) bool { return false }
				tt.azure(t, f)
				from := time.Now()
				_, err := f.GrantAccess(t.Context(), "payments-prod")
				if said := fmt.Sprint(err); (tt.says == "") != (err == nil) || err != nil && said != tt.says {
					t.Errorf("got %v", err)
				}
				if took := time.Since(from).Truncate(time.Second); took != tt.took {
					t.Errorf("it took %v, want %v", took, tt.took)
				}
				if (tt.asked == "") != (len(f.questions) == 0) || tt.asked != "" && f.questions[0].Title != tt.asked {
					t.Errorf("asked %+v", f.questions)
				}
				if len(f.changes()) != 0 {
					t.Errorf("sent %q", f.changes())
				}
				time.Sleep(time.Minute) // every read has ended then
			})
		})
	}

	// Everything that changes the vault itself waits in the same way, and so
	// does the look for the roles that the user can activate.
	for what, call := range map[string]func(*fixture, context.Context) error{
		"the firewall": func(f *fixture, ctx context.Context) error {
			return errorOf(f.AllowAddress(ctx, "payments-prod"))
		},
		"an access policy": func(f *fixture, ctx context.Context) error {
			return errorOf(f.AllowMe(ctx, "payments-prod", nil))
		},
		"a role for a time": func(f *fixture, ctx context.Context) error {
			return errorOf(f.ActivateRole(ctx, "payments-prod", "none", 60, ""))
		},
		"the roles to activate": func(f *fixture, ctx context.Context) error {
			return errorOf(f.EligibleRoles(ctx, "payments-prod"))
		},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, opened)
				f.azure.Delay = 5 * time.Second
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				f.answer = func(Question) bool { return false }
				go func() { _, _ = f.Vaults(t.Context()) }()
				time.Sleep(time.Second)
				from := time.Now()
				if err := call(f, t.Context()); err != nil && strings.Contains(err.Error(), "does not list") {
					t.Errorf("got %v", err)
				}
				if took := time.Since(from); took < 4*time.Second {
					t.Errorf("it has not waited for the list: it took %v", took)
				}
				time.Sleep(time.Minute) // every read has ended then
			})
		})
	}
}

// The list that the session has can be older than a change to a vault
// itself. A vault that it lacks can be one that Azure lists by now: it was
// in an earlier list, and was missing from the latest one. Such a vault
// counts as listed, so the change gets as far as asking where Azure has it,
// and that is only in a list. The change does not go by the list from before
// it then. It has the session read, and says that Azure does not list the
// vault only after a whole list without it. It is the same after signing in
// again, when the session starts with what the one before it had.
func TestAChangeDoesNotSayNotListedForAListFromBeforeIt(t *testing.T) {
	for when, again := range map[string]func(*fixture){
		"in the same session":    func(*fixture) {},
		"after signing in again": func(f *fixture) { _, _ = f.SwitchTenant(context.Background(), string(home)) },
	} {
		for what, tt := range map[string]struct {
			now  func(http.ResponseWriter) // what Azure answers by now
			says string                    // what the window hears, if anything
		}{
			"Azure lists the vault again": {func(w http.ResponseWriter) { listOf(w, "payments-dev", "payments-prod") }, ""},
			"Azure still does not list it": {func(w http.ResponseWriter) { listOf(w, "payments-dev") },
				`Azure does not list "payments-prod" among your vaults, so Strongroom cannot change it`},
			"the list does not come": {noList, "Azure's list of your vaults did not come, so the change was not sent: no list for you"},
		} {
			t.Run(when+"/"+what, func(t *testing.T) {
				f := signedIn(t)
				f.answer = func(Question) bool { return false }
				asked := f.lists(func(n int, w http.ResponseWriter) {
					switch n {
					case 1:
						listOf(w, "payments-dev", "payments-prod")
					case 2:
						listOf(w, "payments-dev")
					default:
						tt.now(w)
					}
				})
				for range 2 {
					if _, err := f.Vaults(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				again(f)
				before := asked()
				_, err := f.GrantAccess(t.Context(), "payments-prod")
				if said := fmt.Sprint(err); (tt.says == "") != (err == nil) || err != nil && said != tt.says {
					t.Errorf("got %v", err)
				}
				if (err == nil) != (len(f.questions) == 1) || len(f.changes()) != 0 {
					t.Errorf("asked %+v, and sent %q", f.questions, f.changes())
				}
				if read := asked() - before; read != 1 {
					t.Errorf("the session has read %d lists for the change, want 1", read)
				}
			})
		}
	}
}

// A vault that the session's list has when a call comes is the answer to
// that call, and the call looks no more. A read from before the call can end
// right after that look, and its list can lack the vault. Here that list is
// put in place from inside the look, with the session's lock held, so that
// nothing comes between the two. The call does not take it for Azure's no,
// and does not have the session read again.
func TestAVaultThatIsListedWhenACallComesIsNotAskedAboutAgain(t *testing.T) {
	f := signedIn(t)
	if _, err := f.Vaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	asked := f.lists(func(_ int, w http.ResponseWriter) { listOf(w, "payments-dev") })
	c, err := f.current()
	if err != nil {
		t.Fatal(err)
	}
	looks := 0
	listed, err := c.until(t.Context(), func() bool {
		yes := slices.ContainsFunc(c.vaults, func(v azure.Vault) bool { return v.Name == "payments-prod" })
		if looks++; looks == 1 {
			c.vaults = []azure.Vault{{Name: "payments-dev"}} // as the read from before the call brings it
		}
		return yes
	})
	if !listed || err != nil || looks != 1 || asked() != 0 {
		t.Errorf("got %v, %v after %d looks, and Azure was asked for %d lists", listed, err, looks, asked())
	}
}

// Whether the vault is listed by now and whether a read is on its way are one
// look of a call, with the session's lock held for both. A read that ends
// between two looks would have listed the vault, and the call would have the
// session read once more for a vault that is listed. Here a read is made to
// end right there, if anything lets go of the lock: it has its list and waits
// for the lock while the call looks, and it has missed the lock once, so Go
// hands the lock to it as soon as it is let go. Where nothing lets go, the
// call finds the read, or its yes, and Azure is asked for two lists.
func TestACallThatFindsItsVaultListedHasTheSessionReadNoMore(t *testing.T) {
	needless := 0
	for range 50 {
		f := signedIn(t)
		c, err := f.current()
		if err != nil {
			t.Fatal(err)
		}
		first, second := make(chan struct{}), make(chan struct{})
		asked := f.lists(func(n int, w http.ResponseWriter) {
			switch n {
			case 1:
				<-first
				listOf(w, "payments-dev")
			case 2:
				<-second
				listOf(w, "payments-dev", "payments-prod")
			default:
				listOf(w, "payments-dev", "payments-prod")
			}
		})
		wait := func(is func() bool) {
			for ok := false; !ok; time.Sleep(time.Millisecond) {
				c.mu.Lock()
				ok = is()
				c.mu.Unlock()
			}
		}
		// One read is on its way, and another call waits for the read after it.
		var calls sync.WaitGroup
		calls.Go(func() { _, _ = c.listVaults(t.Context()) })
		wait(func() bool { return c.listing != nil })
		calls.Go(func() { _, _ = c.listVaults(t.Context()) })
		wait(func() bool { return c.wanted != nil })
		looks := 0
		listed, err := c.until(t.Context(), func() bool {
			switch looks++; looks {
			case 1:
				close(first)
			case 2:
				close(second)
				time.Sleep(20 * time.Millisecond) // the read has its list, and waits for the lock
				c.mu.Unlock()
				c.mu.Lock()
				time.Sleep(5 * time.Millisecond) // it has woken up, and has missed the lock
			}
			return c.seen["payments-prod"]
		})
		calls.Wait()
		if !listed || err != nil {
			t.Fatalf("got %v, %v", listed, err)
		}
		wait(func() bool { return c.listing == nil })
		if asked() != 2 {
			needless++
		}
	}
	if needless > 0 {
		t.Errorf("%d of 50 calls had the session read once more for a vault that was listed", needless)
	}
}

// failing is an Azure whose first list of vaults makes what reads it panic.
type failing struct {
	http.RoundTripper
	lists *atomic.Int32
}

func (f failing) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "ResourceGraph") && f.lists.Add(1) == 1 {
		panic("the list has made Strongroom fail")
	}
	return f.RoundTripper.RoundTrip(r)
}

// The session reads Azure's list of vaults, and not the call of the window
// that asked for it. So a panic in that read is not one in the call, which
// would end the call and nothing else. It ends the read all the same, and
// not Strongroom: whoever waited for the list hears that the read failed,
// without what the panic says, and the session reads again for the next one.
func TestAPanicInTheReadOfTheListEndsOnlyThatRead(t *testing.T) {
	f := start(t, "")
	f.o.HTTP = egress.New(failing{f.azure, new(atomic.Int32)})
	if s := f.Start(t.Context()); !s.SignedIn {
		t.Fatalf("not signed in: %+v", s)
	}
	const failed = "Strongroom failed while it read Azure's list of your vaults"
	vaults, err := f.Vaults(t.Context())
	if told := (failure{}); vaults != nil || !errors.As(err, &told) || told.Reason != azure.Other || told.Message != failed {
		t.Errorf("got %v, %v", vaults, err)
	}
	if vaults, err := f.Vaults(t.Context()); err != nil || len(vaults) != 2 {
		t.Errorf("the next one: got %v, %v", vaults, err)
	}
}

// unplugged is an Azure that cannot be reached for its list of vaults.
type unplugged struct{ http.RoundTripper }

func (u unplugged) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "ResourceGraph") {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("no route to host")}
	}
	return u.RoundTripper.RoundTrip(r)
}

// A call that has waited for Azure's list of vaults hears why the list did
// not come, in words that are true. A change hears as well that it was not
// sent, whatever kept the list: Azure's no, Azure in trouble, an answer that
// is no list, no way to Azure, or the end of the session. Nobody was asked
// anything by then. The reason stays, because the window goes by it.
//
// Whoever has to sign in hears just that, as with every other change: the
// window goes by what that error is, and offers the sign-in.
func TestWhatACallHearsThatHasWaitedForTheList(t *testing.T) {
	const notSent = "Azure's list of your vaults did not come, so the change was not sent: "
	const over = "you have signed in again or signed out since"
	answers := func(status int, body string) func(*fixture) {
		return func(f *fixture) {
			f.lists(func(_ int, w http.ResponseWriter) {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			})
		}
	}
	for what, tt := range map[string]struct {
		azure  func(*fixture) // what is wrong with Azure, if anything
		leave  func(*fixture) // what the user does while the calls wait, if anything
		reason azure.Reason
		says   string // how what the window's own list hears ends
	}{
		"Azure's no":             {answers(http.StatusForbidden, `{"error":{"code":"AuthorizationFailed","message":"no list for you"}}`), nil, azure.NotAllowed, "no list for you"},
		"Azure is busy":          {answers(http.StatusTooManyRequests, `{"error":{"code":"RateLimiting","message":"later"}}`), nil, azure.Throttled, "later"},
		"Azure is in trouble":    {answers(http.StatusServiceUnavailable, `{"error":{"code":"ServiceUnavailable","message":"not now"}}`), nil, azure.Other, "not now"},
		"a list that is no list": {answers(http.StatusOK, `{"totalRecords":1,"data":{"a":1}}`), nil, azure.Other, "could not read the list of vaults: json: cannot unmarshal object into Go value of type []azure.Vault"},
		"no way to Azure":        {func(f *fixture) { f.o.HTTP = egress.New(unplugged{f.azure}) }, nil, azure.Unreachable, "dial tcp: no route to host"},
		"signed out":             {nil, func(f *fixture) { f.SignOut(t.Context()) }, azure.Other, over},
		"the same tenant again":  {nil, func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(home)) }, azure.Other, over},
		"another tenant":         {nil, func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) }, azure.Other, over},
		"signed in again":        {nil, func(f *fixture) { _, _ = f.SignIn(t.Context(), "") }, azure.Other, over},
	} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				f.azure.Delay = 200 * time.Millisecond
				if tt.azure != nil {
					tt.azure(f)
				}
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				var list, change error
				var calls sync.WaitGroup
				calls.Go(func() { _, list = f.Vaults(t.Context()) })
				synctest.Wait()
				calls.Go(func() { _, change = f.DeleteSecret(t.Context(), "payments-prod", "api-key-00") })
				time.Sleep(50 * time.Millisecond)
				if tt.leave != nil {
					tt.leave(f)
				}
				calls.Wait()
				plain, sent := failure{}, failure{}
				if !errors.As(list, &plain) || plain.Reason != tt.reason || !strings.HasSuffix(plain.Message, tt.says) || strings.Contains(plain.Message, "not sent") {
					t.Errorf("the window's list: got %v", list)
				}
				if !errors.As(change, &sent) || sent.Reason != tt.reason || sent.Message != notSent+plain.Message {
					t.Errorf("the change: got %v", change)
				}
				if len(f.questions) != 0 || len(f.changes()) != 0 {
					t.Errorf("asked %+v and sent %q", f.questions, f.changes())
				}
			})
		})
	}

	t.Run("who has to sign in", func(t *testing.T) {
		f := signedIn(t)
		f.login.needs[string(home)] = true
		_, err := f.DeleteSecret(t.Context(), "payments-prod", "api-key-00")
		if p := problem(t, err); p.Reason != azure.SignIn || p.SignIn == "" || p.Message != "Azure wants to check that it is still you" {
			t.Errorf("got %+v", p)
		}
		if len(f.questions) != 0 || len(f.changes()) != 0 {
			t.Errorf("asked %+v and sent %q", f.questions, f.changes())
		}
	})
}

// An answer that is not all of Azure's list of vaults is no list: Strongroom
// does not say of a vault that Azure does not list it, which nobody knows
// then, and a change that needs the list ends without a question.
func TestAnAnswerThatIsNoListOfVaults(t *testing.T) {
	for name, body := range map[string]string{
		"an empty object":          `{}`,
		"cut short, and no way on": `{"totalRecords":250,"count":1,"resultTruncated":"true","data":[{"name":"payments-dev"}]}`,
	} {
		f := signedIn(t)
		f.azure.Change(func() {
			f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.Contains(r.URL.Path, "ResourceGraph") {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
				return true
			}
		})
		if vaults, err := f.Vaults(t.Context()); vaults != nil || err == nil {
			t.Errorf("%s: the window got %d vaults and %v", name, len(vaults), err)
		}
		done, err := f.DeleteSecret(t.Context(), "payments-prod", "api-key-00")
		if done || err == nil || !strings.HasSuffix(err.Error(), ", so the change was not sent") || len(f.questions) != 0 || len(f.changes()) != 0 {
			t.Errorf("%s: a deletion: got %v and %v, asked %+v, sent %v", name, done, err, f.questions, f.changes())
		}
		f.answer = func(Question) bool { return false }
		if ok, err := f.AllowVault(t.Context(), "payments-prod"); ok || err != nil {
			t.Errorf("%s: got %v, %v", name, ok, err)
		}
		if len(f.questions) != 1 || !strings.Contains(f.questions[0].Text, "cannot tell") || strings.Contains(f.questions[0].Text, "does not list") {
			t.Errorf("%s: asked %+v", name, f.questions)
		}
	}
}

// Open tabs all load again after a sign-in, and so does the list itself.
func TestTheListIsNotAskedForTwice(t *testing.T) {
	f := signedIn(t)
	f.azure.Change(func() { f.azure.Delay = 50 * time.Millisecond })
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := f.Versions(t.Context(), "payments-prod", azure.Secret, "api-key-00"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := strings.Count(strings.Join(f.azure.Requests(), "\n"), "ResourceGraph"); n != 1 {
		t.Errorf("asked for the list %d times", n)
	}
}

func TestListedVaultsNeedNoQuestion(t *testing.T) {
	f := start(t, "")
	f.Start(t.Context())
	// The window may not have the list yet.
	if ok, err := f.AllowVault(t.Context(), "Payments-Prod"); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	// Somebody may have made the vault just now.
	f.azure.Add(&fakeazure.Vault{Name: "brand-new", SubscriptionID: "s", ResourceGroup: "g"})
	if ok, err := f.AllowVault(t.Context(), "brand-new"); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	// Azure keeps a name as it was typed, but knows it in any case.
	f.azure.Add(&fakeazure.Vault{Name: "Old-Vault", SubscriptionID: "s", ResourceGroup: "g"})
	if ok, err := f.AllowVault(t.Context(), "old-vault"); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	if err := f.OpenPortal(t.Context(), "old-vault", "", ""); err != nil {
		t.Error(err)
	}
	// Azure's list can have gaps for a moment, and people should not notice.
	f.azure.Change(func() { f.vaults[0].Unlisted = true })
	if _, err := f.Vaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Reveal(t.Context(), "payments-prod", "api-key-00", ""); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"", "evil.example/", "../x", "a\nb"} {
		if ok, err := f.AllowVault(t.Context(), name); ok || err == nil {
			t.Errorf("%q: got %v, %v", name, ok, err)
		}
	}
	if len(f.questions) != 0 {
		t.Errorf("asked %+v", f.questions)
	}
	// Another account may not see the same vaults.
	f.SignOut(t.Context())
	if _, err := f.UseCLI(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Reveal(t.Context(), "payments-prod", "api-key-00", ""); err == nil {
		t.Error("what Azure has listed to one session counts for the next one")
	}
}

// change is something that only happens after a yes.
type change struct {
	do func(*fixture, context.Context) (bool, error)
	// names has what the question must mention.
	names []string
	// sent is how many requests it takes.
	sent int
}

var (
	versionA = strings.Repeat("a", 32)
	changes  = map[string]change{
		"a new secret": {func(f *fixture, ctx context.Context) (bool, error) {
			i, err := f.SaveSecret(ctx, "payments-prod", "new-one", "hunter2", nil, azure.Properties{Enabled: true})
			return i != nil, err
		}, []string{"payments-prod", "new-one", "7 characters"}, 1},
		"a new version": {func(f *fixture, ctx context.Context) (bool, error) {
			i, err := f.SaveSecret(ctx, "payments-prod", "api-key-00", "hunter2", &azure.Properties{Enabled: true}, azure.Properties{Enabled: true})
			return i != nil, err
		}, []string{"payments-prod", "new version of api-key-00", "7 characters"}, 1},
		"other properties": {func(f *fixture, ctx context.Context) (bool, error) {
			i, err := f.SaveProperties(ctx, "payments-prod", "api-key-00", versionA, azure.Properties{Enabled: true}, azure.Properties{})
			return i != nil, err
		}, []string{"payments-prod", "api-key-00", "switched off"}, 1},
		"an older version": {func(f *fixture, ctx context.Context) (bool, error) {
			i, err := f.MakeCurrent(ctx, "payments-prod", "api-key-00", versionA)
			return i != nil, err
		}, []string{"payments-prod", "older version of api-key-00", "Version " + versionA + ", from " + time.Unix(1, 0).Local().Format("2 January 2006 at 15:04")}, 1},
		"a deletion": {func(f *fixture, ctx context.Context) (bool, error) {
			return f.DeleteSecret(ctx, "payments-prod", "api-key-00")
		}, []string{"payments-prod", "Delete api-key-00", "all 2 versions", "90 days"}, 1},
		"a deletion of a key": {func(f *fixture, ctx context.Context) (bool, error) {
			return f.DeleteKey(ctx, "payments-prod", "signing")
		}, []string{"payments-prod", "Delete the key signing", "its only version", "cannot be read", "nothing can be signed", "may not start again", "90 days", "gone for good", "can end that time sooner"}, 1},
		"a deletion of a certificate": {func(f *fixture, ctx context.Context) (bool, error) {
			return f.DeleteCertificate(ctx, "payments-prod", "web")
		}, []string{"payments-prod", "Delete the certificate web", "its only version", "its key and its secret", "stops working", "90 days"}, 1},
		"a new key": {func(f *fixture, ctx context.Context) (bool, error) {
			i, err := f.CreateKey(ctx, "payments-prod", azure.KeySpec{Name: "new-key", Kind: "RSA", Size: 3072})
			return i != nil, err
		}, []string{"payments-prod", "Create the key new-key", "an RSA key of 3072 bits", "switched on at once", "encrypt, decrypt, sign, verify, wrapKey, unwrapKey"}, 1},
		"a new version of a key": {func(f *fixture, ctx context.Context) (bool, error) {
			i, err := f.NewKeyVersion(ctx, "payments-prod", "signing")
			return i != nil, err
		}, []string{"payments-prod", "new version of the key signing", "an EC key on the curve P-256", "stay", "can still be checked", "takes the new one"}, 1},
		"a new certificate": {func(f *fixture, ctx context.Context) (bool, error) {
			got, err := f.CreateCertificate(ctx, "payments-prod", azure.CertificateSpec{Name: "new-cert", CommonName: "shop.contoso.com", Names: []string{"shop.contoso.com"}, Months: 24, Kind: "RSA", Size: 2048})
			return got != nil, err
		}, []string{"payments-prod", "Create the certificate new-cert", `for "shop.contoso.com"`, "an RSA key of 2048 bits", "signs itself", "the host name shop.contoso.com", "24 months", "switched on at once", "renews it", "a new key", "can be exported"}, 1},
		"an imported certificate": {func(f *fixture, ctx context.Context) (bool, error) {
			f.pick = filepath.Join(f.folder, "site.pfx")
			if err := os.WriteFile(f.pick, fakeazure.NewCertificateFile("shop.contoso.com", time.Now().Add(-time.Hour), time.Now().AddDate(1, 0, 0), "hunter2"), 0o600); err != nil {
				return false, err
			}
			if _, err := f.ChooseCertificateFile(ctx, "payments-prod"); err != nil {
				return false, err
			}
			got, err := f.ImportCertificate(ctx, "payments-prod", "imported", "hunter2")
			return got != nil, err
		}, []string{"payments-prod", "Import the certificate imported", `the file "site.pfx"`, "private key, which goes to Azure", "switched on at once", `"CN=shop.contoso.com"`, "valid from", "SHA-256 thumbprint"}, 1},
		"bringing a secret back": {func(f *fixture, ctx context.Context) (bool, error) {
			old := &fakeazure.Object{Name: "old-key", Versions: []*fakeazure.Version{{ID: versionA, Value: "x"}}}
			f.azure.Change(func() { f.vaults[0].Deleted = []*fakeazure.Deleted{{Object: old}} })
			return f.RecoverSecret(ctx, "payments-prod", "old-key")
		}, []string{"payments-prod", "Bring old-key back"}, 1},
		"a purge": {func(f *fixture, ctx context.Context) (bool, error) {
			old := &fakeazure.Object{Name: "old-key", Versions: []*fakeazure.Version{{ID: versionA, Value: "x"}}}
			f.azure.Change(func() { f.vaults[0].Deleted = []*fakeazure.Deleted{{Object: old, At: time.Unix(3, 0)}} })
			return f.PurgeSecret(ctx, "payments-prod", "old-key")
		}, []string{"payments-prod", "Purge old-key", "Strongroom cannot undo this", "nly a backup of it"}, 1},
		"bringing a key back": {func(f *fixture, ctx context.Context) (bool, error) {
			f.azure.Change(func() { f.vaults[0].DeletedKeys = []*fakeazure.Deleted{deletedKey("old-key")} })
			return f.RecoverKey(ctx, "payments-prod", "old-key")
		}, []string{"payments-prod", "Bring the key old-key back"}, 1},
		"a purge of a key": {func(f *fixture, ctx context.Context) (bool, error) {
			f.azure.Change(func() { f.vaults[0].DeletedKeys = []*fakeazure.Deleted{deletedKey("old-key")} })
			return f.PurgeKey(ctx, "payments-prod", "old-key")
		}, []string{"payments-prod", "Purge the key old-key", "Strongroom cannot undo this", "nly a backup of it"}, 1},
		"bringing a certificate back": {func(f *fixture, ctx context.Context) (bool, error) {
			f.azure.Change(func() { deleteCertificate(f.vaults[0], "old-cert") })
			return f.RecoverCertificate(ctx, "payments-prod", "old-cert")
		}, []string{"payments-prod", "Bring the certificate old-cert back", "its key and its secret"}, 1},
		"a purge of a certificate": {func(f *fixture, ctx context.Context) (bool, error) {
			f.azure.Change(func() { deleteCertificate(f.vaults[0], "old-cert") })
			return f.PurgeCertificate(ctx, "payments-prod", "old-cert")
		}, []string{"payments-prod", "Purge the certificate old-cert", "Strongroom cannot undo this", "nly a backup of it", "its key and its secret"}, 1},
		"many new secrets": {func(f *fixture, ctx context.Context) (bool, error) {
			f.pick = filepath.Join(f.folder, "many.csv")
			if err := os.WriteFile(f.pick, []byte("name,value\nfirst,hunter2\nsecond,hunter2\napi-key-00,hunter2\n"), 0o600); err != nil {
				return false, err
			}
			got, err := f.ImportSecrets(ctx, "payments-prod")
			return got != nil, err
		}, []string{"Create 2 secrets?", "payments-prod", "first, second", "api-key-00"}, 2},
		"copies of secrets": {func(f *fixture, ctx context.Context) (bool, error) {
			got, err := f.CopySecrets(ctx, "payments-prod", []string{"api-key-00", "api-key-01", "new-one"}, "payments-dev", "")
			return got != nil, err
		}, []string{"Copy 2 secrets to payments-dev?", "From payments-prod: api-key-00, api-key-01.", "reads their values"}, 2},
		"a deletion of several": {func(f *fixture, ctx context.Context) (bool, error) {
			got, err := f.DeleteSecrets(ctx, "payments-prod", []string{"api-key-00", "api-key-01", "new-one"})
			return got != nil, err
		}, []string{"Delete 2 secrets?", "In payments-prod, each with all its versions: api-key-00, api-key-01.", "stops working", "90 days"}, 2},
		"several switched off": {func(f *fixture, ctx context.Context) (bool, error) {
			got, err := f.EnableSecrets(ctx, "payments-prod", []string{"api-key-00", "api-key-01", "new-one"}, false)
			return got != nil, err
		}, []string{"Switch off 2 secrets?", "In payments-prod: api-key-00, api-key-01.", "stops working"}, 2},
		"access": {func(f *fixture, ctx context.Context) (bool, error) { return f.GrantAccess(ctx, "payments-prod") },
			[]string{"payments-prod", fakeazure.User, "Key Vault Secrets User", "Key Vault Reader"}, 2},
		"a role for a time": {func(f *fixture, ctx context.Context) (bool, error) {
			f.eligible(role(fakeazure.SecretsUser, inGroup))
			found, err := f.EligibleRoles(ctx, "payments-prod")
			if err != nil || len(found.Roles) != 1 {
				return false, cmp.Or(err, errors.New("the test has found no role"))
			}
			got, err := f.ActivateRole(ctx, "payments-prod", found.Roles[0].Handle, 60, "on call")
			return got != nil, err
		}, []string{"payments-prod", fakeazure.User, "Key Vault Secrets User", "rg (shared)", "1 hour", "on call"}, 1},
		"an access policy": {func(f *fixture, ctx context.Context) (bool, error) {
			got, err := f.AllowMe(ctx, "payments-dev", []azure.Want{{Kind: azure.Secret, Level: azure.Read}, {Kind: azure.Key, Level: azure.Read}, {Kind: azure.Key, Level: azure.Write}})
			return got != nil, err
		}, []string{"payments-dev", fakeazure.User, "Secrets: read (get, list).", "Keys: read (get, list), write (create).", "can see the policy"}, 1},
		"the firewall": {func(f *fixture, ctx context.Context) (bool, error) {
			f.azure.Change(func() {
				f.vaults[0].Refuse, f.vaults[0].Network = fakeazure.Firewall, map[string]any{"defaultAction": "Deny"}
			})
			return f.AllowAddress(ctx, "payments-prod")
		}, []string{"payments-prod", fakeazure.Address}, 1},
	}
)

func TestChangesNeedAYes(t *testing.T) {
	for name, c := range changes {
		t.Run(name, func(t *testing.T) {
			f := signedIn(t)
			f.answer = func(Question) bool { return false }
			if done, err := c.do(f, t.Context()); done || err != nil {
				t.Errorf("got %v, %v after a no", done, err)
			}
			if sent := f.changes(); len(sent) != 0 {
				t.Errorf("sent %v after a no", sent)
			}
			if len(f.questions) != 1 {
				t.Fatalf("asked %+v", f.questions)
			}
			q := f.questions[0]
			for _, part := range c.names {
				if !strings.Contains(q.Title+"\n"+q.Text, part) {
					t.Errorf("the question does not mention %q: %+v", part, q)
				}
			}
			if strings.Contains(q.Title+q.Text+q.Action, "hunter2") || q.Title == "" || q.Action == "" {
				t.Errorf("asked %+v", q)
			}

			f.answer = nil
			if done, err := c.do(f, t.Context()); !done || err != nil {
				t.Errorf("got %v, %v after a yes", done, err)
			}
			if sent := f.changes(); len(sent) != c.sent {
				t.Errorf("sent %v after a yes", sent)
			}
		})
	}
}

// A yes counts for what was asked, while it was asked.
func TestAYesThatCameTooLate(t *testing.T) {
	for name, c := range changes {
		t.Run(name, func(t *testing.T) {
			f := signedIn(t)
			ctx, cancel := context.WithCancel(t.Context())
			f.answer = func(Question) bool { cancel(); return true }
			if done, _ := c.do(f, ctx); done || len(f.changes()) != 0 {
				t.Errorf("sent %v for a window that is gone", f.changes())
			}
			f.answer = func(Question) bool { _, _ = f.SwitchTenant(t.Context(), string(other)); return true }
			if done, _ := c.do(f, t.Context()); done || len(f.changes()) != 0 {
				t.Errorf("sent %v after changing the tenant", f.changes())
			}
			f.answer = func(Question) bool { f.SignOut(t.Context()); return true }
			if done, _ := c.do(f, t.Context()); done || len(f.changes()) != 0 {
				t.Errorf("sent %v after signing out", f.changes())
			}
			f = signedIn(t)
			f.o.Confirm = nil
			if done, _ := c.do(f, t.Context()); done || len(f.changes()) != 0 {
				t.Errorf("sent %v without anybody to ask", f.changes())
			}
		})
	}
}

// asking runs before ahead of every request, with none of Azure's locks.
type asking struct {
	http.RoundTripper
	before func(*http.Request)
}

func (a asking) RoundTrip(r *http.Request) (*http.Response, error) {
	a.before(r)
	return a.RoundTripper.RoundTrip(r)
}

// leaves is how the user gets out of the session that they have. A session
// of the Azure CLI goes on giving tokens after that, and one of the browser
// has none then and asks for a sign-in.
var leaves = map[string]func(*fixture){
	"signing out":    func(f *fixture) { f.SignOut(context.Background()) },
	"another tenant": func(f *fixture) { _, _ = f.SwitchTenant(context.Background(), string(other)) },
	"signing out of a session that has no token after that": func(f *fixture) {
		f.login.mu.Lock()
		f.login.needs[string(home)] = true
		f.login.mu.Unlock()
		f.SignOut(context.Background())
	},
}

// after starts a session in which the user says yes to everything, and does
// then once: when Azure is asked for the nth thing after a yes that has a
// token and changes nothing. left tells whether that has come, sent how many
// requests that change something have left, and before how many of them had
// when then ran.
func after(t *testing.T, nth int, then func(*fixture)) (f *fixture, left *bool, sent, before *int) {
	t.Helper()
	f = start(t, "")
	var mu sync.Mutex
	said, asked := false, 0
	left, sent, before = new(bool), new(int), new(int)
	f.o.HTTP = egress.New(asking{f.azure, func(r *http.Request) {
		mu.Lock()
		switch {
		case !said || strings.Contains(r.URL.Path, "ResourceGraph"):
		case r.Method != http.MethodGet:
			*sent++
		case r.Header.Get("Authorization") != "":
			if asked++; asked == nth {
				*left, *before = true, *sent
				mu.Unlock()
				then(f)
				return
			}
		}
		mu.Unlock()
	}})
	if s := f.Start(t.Context()); !s.SignedIn {
		t.Fatalf("not signed in: %+v", s)
	}
	f.answer = func(Question) bool {
		mu.Lock()
		defer mu.Unlock()
		said = true
		return true
	}
	return f, left, sent, before
}

// A yes is to a change in the session that the user has. They can leave that
// session right after it, while Strongroom looks at what it is about to
// change, as it does after every yes: such a look can take minutes. Nothing
// leaves for a session that is over, wherever between the yes and the change
// the user has left it, and the window hears that the change was not sent.
// Of several, none leaves after that.
func TestNoChangeLeavesOnceTheUserHasLeftTheSession(t *testing.T) {
	runs := []string{"many new secrets", "copies of secrets", "a deletion of several", "several switched off"}
	// These two look at nothing after the yes, so they have no such moment
	// here. The tests of internal/azure have the moment before a change gets
	// its token, for every change.
	blind := []string{"other properties", "a role for a time"}
	for name, c := range changes {
		for how, leave := range leaves {
			t.Run(name+"/"+how, func(t *testing.T) {
				// They leave at the first thing that Azure is asked for after
				// the yes, then at the second, until there is no such thing.
				for nth := 1; ; nth++ {
					f, left, sent, before := after(t, nth, leave)
					done, err := c.do(f, t.Context())
					if !*left {
						if (nth == 1) != slices.Contains(blind, name) || !done || err != nil || *sent < c.sent {
							t.Fatalf("with %d looks after the yes: got %v, %v, and sent %d", nth-1, done, err, *sent)
						}
						break
					}
					if *sent != *before {
						t.Errorf("the user left at look %d, after %d changes, and then %d left: %v", nth, *before, *sent-*before, f.changes())
					}
					if slices.Contains(runs, name) || *before > 0 {
						continue
					}
					if done || reason(err) != azure.Other || err.Error() != "you have signed out or signed in again since, so the change was not sent" {
						t.Errorf("the user left at look %d: got %v, %v", nth, done, err)
					}
				}
			})
		}
	}
}

// eachRun has a copy, an import and the two changes of several secrets, each
// of two secrets. It tells which of them it has changed and which it has not
// tried, and why it has ended early.
var eachRun = map[string]func(*testing.T, *fixture) (done, rest []string, p *Problem, err error){
	"a copy": func(t *testing.T, f *fixture) ([]string, []string, *Problem, error) {
		got, err := f.CopySecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, "payments-dev", "")
		if got == nil {
			return nil, nil, nil, cmp.Or(err, errors.New("nothing came back"))
		}
		return got.Created, got.Rest, got.Problem, err
	},
	"an import": func(t *testing.T, f *fixture) ([]string, []string, *Problem, error) {
		f.opens(t, "name,value\nnew-one,hunter2\nnew-two,hunter3\n")
		got, err := f.ImportSecrets(t.Context(), "payments-prod")
		if got == nil {
			return nil, nil, nil, cmp.Or(err, errors.New("nothing came back"))
		}
		return got.Created, got.Rest, got.Problem, err
	},
	"a deletion": func(t *testing.T, f *fixture) ([]string, []string, *Problem, error) {
		got, err := f.DeleteSecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"})
		if got == nil {
			return nil, nil, nil, cmp.Or(err, errors.New("nothing came back"))
		}
		return got.Done, got.Rest, got.Problem, err
	},
	"switching off": func(t *testing.T, f *fixture) ([]string, []string, *Problem, error) {
		got, err := f.EnableSecrets(t.Context(), "payments-prod", []string{"api-key-00", "api-key-01"}, false)
		if got == nil {
			return nil, nil, nil, cmp.Or(err, errors.New("nothing came back"))
		}
		return got.Done, got.Rest, got.Problem, err
	},
}

// A copy, an import and a change of several secrets end where the user has
// left the session: before the next secret, and also while Strongroom looks
// at one. Nothing is sent for that one. It is with those that were not tried,
// and the window hears why.
func TestARunEndsWhereTheUserHasLeftTheSession(t *testing.T) {
	for what, run := range eachRun {
		for how, leave := range leaves {
			t.Run(what+"/"+how, func(t *testing.T) {
				for nth := 1; ; nth++ {
					f, left, sent, before := after(t, nth, leave)
					done, rest, p, err := run(t, f)
					if !*left {
						if nth == 1 || len(done) != 2 || len(rest) != 0 || p != nil || err != nil {
							t.Fatalf("with %d looks after the yes: got %v, %v, %+v, %v", nth-1, done, rest, p, err)
						}
						break
					}
					if *sent != *before || len(done) != *before || len(done)+len(rest) != 2 || err != nil {
						t.Errorf("the user left at look %d, after %d changes: sent %d, got %v, %v, %v", nth, *before, *sent, done, rest, err)
					}
					// After the last one there is nothing to tell: all were changed.
					if len(rest) == 0 && p == nil {
						continue
					}
					if len(rest) == 0 || p == nil || p.Reason != azure.Other || p.Message != "you have signed in to something else meanwhile" {
						t.Errorf("the user left at look %d: got %+v with %v left", nth, p, rest)
					}
				}
			})
		}
	}
}

// A stop ends such a run before its next secret, and while Strongroom looks
// at one: that look has one page as a rule, so the stop comes while the
// page is on its way, or right after it. Nothing is sent for that secret
// then. It is with those that were not tried, and there is no problem to
// tell.
func TestAStopWhileARunLooksAtOneSecret(t *testing.T) {
	for what, run := range eachRun {
		t.Run(what, func(t *testing.T) {
			for nth := 1; ; nth++ {
				f, stopped, sent, before := after(t, nth, func(f *fixture) { f.StopCreating() })
				done, rest, p, err := run(t, f)
				if !*stopped {
					if nth == 1 || len(done) != 2 || len(rest) != 0 || p != nil || err != nil {
						t.Fatalf("with %d looks after the yes: got %v, %v, %+v, %v", nth-1, done, rest, p, err)
					}
					break
				}
				if *sent != *before || len(done) != *before || len(done)+len(rest) != 2 || p != nil || err != nil {
					t.Errorf("stopped at look %d, after %d changes: sent %d, got %v, %v, %+v, %v", nth, *before, *sent, done, rest, p, err)
				}
			}
		})
	}
}

// What is looked at after the yes can take minutes, and it ends when the
// user leaves the session: nobody is to ask Azure in the name of somebody
// who has signed out, and the window hears at once that nothing was sent.
// That is so for everything that a change reads after the yes, list or not.
// Here the answer to each such thing does not end, to each in turn, and the
// user leaves a second later.
//
// After Azure's yes to a change, what Strongroom still looks at ends as
// well, and the window does not hear that the change was not sent: it was
// made.
func TestTheLookAfterAYesEndsWhenTheUserLeavesTheSession(t *testing.T) {
	// TestARunEndsWhereTheUserHasLeftTheSession has what these tell the window.
	runs := []string{"many new secrets", "copies of secrets", "a deletion of several", "several switched off"}
	for name, c := range changes {
		for how, leave := range leaves {
			t.Run(name+"/"+how, func(t *testing.T) {
				for nth, read := 1, true; read; nth++ {
					synctest.Test(t, func(t *testing.T) {
						time.Sleep(time.Until(deletedAt.Add(time.Hour))) // what is deleted is deleted then
						f := start(t, "")
						var mu sync.Mutex
						said, asked, sent, before, at := false, 0, 0, 0, ""
						var left time.Time
						gone := make(chan struct{})
						f.o.HTTP = egress.New(asking{stalling{f.azure, func(r *http.Request) bool {
							mu.Lock()
							defer mu.Unlock()
							if !said || r.Method != http.MethodGet {
								return false
							}
							if asked++; asked != nth {
								return false
							}
							at, before = r.URL.Path, sent
							time.AfterFunc(time.Second, func() {
								defer close(gone)
								mu.Lock()
								left = time.Now()
								mu.Unlock()
								leave(f)
							})
							return true
						}}, func(r *http.Request) {
							mu.Lock()
							defer mu.Unlock()
							if said && r.Method != http.MethodGet && r.Header.Get("Authorization") != "" && !strings.Contains(r.URL.Path, "ResourceGraph") {
								sent++
							}
						}})
						if s := f.Start(t.Context()); !s.SignedIn {
							t.Fatalf("not signed in: %+v", s)
						}
						f.answer = func(Question) bool {
							mu.Lock()
							defer mu.Unlock()
							said = true
							return true
						}
						done, err := c.do(f, t.Context())
						mu.Lock()
						defer mu.Unlock()
						if read = at != ""; !read {
							if !done || err != nil || sent < c.sent {
								t.Fatalf("with %d looks after the yes: got %v, %v, and sent %d", nth-1, done, err, sent)
							}
							return
						}
						if left.IsZero() {
							t.Fatalf("look %d, %s: it ended before the user had left: %v, %v", nth, at, done, err)
						}
						took := time.Since(left)
						mu.Unlock()
						<-gone // they have left by now, and nothing of that is on its way any more
						mu.Lock()
						if took != 0 || sent != before {
							t.Errorf("look %d, %s: it ended %v after the user had left, and sent %d after that", nth, at, took, sent-before)
						}
						switch {
						case before > 0:
							if err != nil && (reason(err) != azure.Unsure || strings.Contains(err.Error(), "not sent")) {
								t.Errorf("look %d, %s, after %d changes: got %v, %v", nth, at, before, done, err)
							}
						case slices.Contains(runs, name):
						default:
							if done || reason(err) != azure.Other || err.Error() != "you have signed out or signed in again since, so the change was not sent" {
								t.Errorf("look %d, %s: got %v, %v", nth, at, done, err)
							}
						}
					})
				}
			})
		}
	}
}

// A copy and a change of several secrets read the lists of a vault once
// more after the yes, page after page, and a vault can have thousands of
// secrets. Once the user has left the session, no further page is read with
// the token of who has signed out: the page that is on its way is given up,
// the run ends at once, and none of its secrets was tried.
func TestARunReadsNoMoreOfAVaultOnceTheUserHasLeft(t *testing.T) {
	for what, run := range eachRun {
		if what == "an import" { // which reads these lists before it asks
			continue
		}
		for how, leave := range leaves {
			t.Run(what+"/"+how, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := start(t, "")
					for i := range 2000 {
						f.vaults[0].Secrets = append(f.vaults[0].Secrets, &fakeazure.Object{Name: fmt.Sprintf("more-%04d", i), Versions: []*fakeazure.Version{{ID: versionA, Value: "x", Created: time.Unix(1, 0)}}})
					}
					if s := f.Start(t.Context()); !s.SignedIn {
						t.Fatalf("not signed in: %+v", s)
					}
					var left time.Time
					asked, gone := 0, make(chan struct{})
					f.answer = func(Question) bool {
						f.azure.Change(func() { f.azure.Delay = 2 * time.Second }) // so a page is on its way when they leave
						time.AfterFunc(time.Second, func() {
							defer close(gone)
							left, asked = time.Now(), len(f.azure.Requests())
							leave(f)
						})
						return true
					}
					done, rest, p, err := run(t, f)
					if left.IsZero() {
						t.Fatalf("it ended before the user had left: %v, %v, %+v, %v", done, rest, p, err)
					}
					took := time.Since(left)
					<-gone // they have left by now, and nothing of that is on its way any more
					if more := f.azure.Requests()[asked:]; took != 0 || len(more) != 0 {
						t.Errorf("it ended %v after the user had left, and asked Azure for %d more things: %v", took, len(more), more)
					}
					if len(done) != 0 || len(rest) != 2 || p == nil || p.Reason != azure.Other || p.Message != "you have signed in to something else meanwhile" || err != nil {
						t.Errorf("got %v, %v, %+v, %v", done, rest, p, err)
					}
				})
			})
		}
	}
}

// They read those lists before they ask as well, and an import reads them
// only then. If the user leaves the session while one of them is on its way,
// it ends at once, nobody is asked anything, and the window hears that
// nothing was sent. Here the answer to each such list does not end, to each
// in turn, and the user leaves a second later.
func TestTheListsOfARunBeforeItsQuestionEndWithTheSession(t *testing.T) {
	for what, run := range eachRun {
		for how, leave := range leaves {
			t.Run(what+"/"+how, func(t *testing.T) {
				for nth, read := 1, true; read; nth++ {
					synctest.Test(t, func(t *testing.T) {
						f := start(t, "")
						var mu sync.Mutex
						began, said, asked, at := false, false, 0, ""
						var left time.Time
						gone := make(chan struct{})
						f.o.HTTP = egress.New(stalling{f.azure, func(r *http.Request) bool {
							mu.Lock()
							defer mu.Unlock()
							if !began || said || r.Method != http.MethodGet {
								return false
							}
							if asked++; asked != nth {
								return false
							}
							at = r.URL.Path
							time.AfterFunc(time.Second, func() {
								defer close(gone)
								mu.Lock()
								left = time.Now()
								mu.Unlock()
								leave(f)
							})
							return true
						}})
						if s := f.Start(t.Context()); !s.SignedIn {
							t.Fatalf("not signed in: %+v", s)
						}
						f.answer = func(Question) bool {
							mu.Lock()
							defer mu.Unlock()
							said = true
							return false
						}
						mu.Lock()
						began = true
						mu.Unlock()
						done, rest, p, err := run(t, f)
						mu.Lock()
						defer mu.Unlock()
						if read = at != ""; !read {
							if !said || nth == 1 {
								t.Fatalf("with %d lists before the question: asked %+v, got %v, %v, %+v, %v", nth-1, f.questions, done, rest, p, err)
							}
							return
						}
						if left.IsZero() {
							t.Fatalf("list %d, %s: it ended before the user had left: %v, %v, %+v, %v", nth, at, done, rest, p, err)
						}
						took := time.Since(left)
						mu.Unlock()
						<-gone // they have left by now, and nothing of that is on its way any more
						mu.Lock()
						if took != 0 || said {
							t.Errorf("list %d, %s: it ended %v after the user had left, and asked %+v", nth, at, took, f.questions)
						}
						if done != nil || rest != nil || p != nil || reason(err) != azure.Other || err.Error() != "you have signed out or signed in again since, so the change was not sent" {
							t.Errorf("list %d, %s: got %v, %v, %+v, %v", nth, at, done, rest, p, err)
						}
					})
				}
			})
		}
	}
}

// errorOf is the error of a call, for a test that looks at nothing else of it.
func errorOf[T any](_ T, err error) error { return err }

// single has every change of one thing in payments-prod: of a secret, a key
// or a certificate, of who can use the vault and of its firewall.
var single = map[string]func(*fixture, context.Context) error{
	"a new secret or version": func(f *fixture, ctx context.Context) error {
		return errorOf(f.SaveSecret(ctx, "payments-prod", "new-one", "hunter2", nil, azure.Properties{Enabled: true}))
	},
	"other properties": func(f *fixture, ctx context.Context) error {
		return errorOf(f.SaveProperties(ctx, "payments-prod", "api-key-00", versionA, azure.Properties{Enabled: true}, azure.Properties{}))
	},
	"an older version": func(f *fixture, ctx context.Context) error {
		return errorOf(f.MakeCurrent(ctx, "payments-prod", "api-key-00", versionA))
	},
	"a deletion": func(f *fixture, ctx context.Context) error {
		return errorOf(f.DeleteSecret(ctx, "payments-prod", "api-key-00"))
	},
	"a deletion of a key": func(f *fixture, ctx context.Context) error {
		return errorOf(f.DeleteKey(ctx, "payments-prod", "signing"))
	},
	"a deletion of a certificate": func(f *fixture, ctx context.Context) error {
		return errorOf(f.DeleteCertificate(ctx, "payments-prod", "web"))
	},
	"bringing a secret back": func(f *fixture, ctx context.Context) error {
		return errorOf(f.RecoverSecret(ctx, "payments-prod", "old-key"))
	},
	"bringing a key back": func(f *fixture, ctx context.Context) error {
		return errorOf(f.RecoverKey(ctx, "payments-prod", "old-key"))
	},
	"bringing a certificate back": func(f *fixture, ctx context.Context) error {
		return errorOf(f.RecoverCertificate(ctx, "payments-prod", "old-cert"))
	},
	"a purge": func(f *fixture, ctx context.Context) error {
		return errorOf(f.PurgeSecret(ctx, "payments-prod", "old-key"))
	},
	"a purge of a key": func(f *fixture, ctx context.Context) error {
		return errorOf(f.PurgeKey(ctx, "payments-prod", "old-key"))
	},
	"a purge of a certificate": func(f *fixture, ctx context.Context) error {
		return errorOf(f.PurgeCertificate(ctx, "payments-prod", "old-cert"))
	},
	"access":       func(f *fixture, ctx context.Context) error { return errorOf(f.GrantAccess(ctx, "payments-prod")) },
	"the firewall": func(f *fixture, ctx context.Context) error { return errorOf(f.AllowAddress(ctx, "payments-prod")) },
	"an access policy": func(f *fixture, ctx context.Context) error {
		return errorOf(f.AllowMe(ctx, "payments-prod", []azure.Want{{Kind: azure.Secret, Level: azure.Read}}))
	},
	"a role for a time": func(f *fixture, ctx context.Context) error {
		return errorOf(f.ActivateRole(ctx, "payments-prod", "a role", 60, "on call"))
	},
	"a new key": func(f *fixture, ctx context.Context) error {
		return errorOf(f.CreateKey(ctx, "payments-prod", azure.KeySpec{Name: "new-key", Kind: "RSA", Size: 3072}))
	},
	"a new version of a key": func(f *fixture, ctx context.Context) error {
		return errorOf(f.NewKeyVersion(ctx, "payments-prod", "signing"))
	},
	"a new certificate": func(f *fixture, ctx context.Context) error {
		return errorOf(f.CreateCertificate(ctx, "payments-prod", azure.CertificateSpec{Name: "new-cert"}))
	},
	"an imported certificate": func(f *fixture, ctx context.Context) error {
		return errorOf(f.ImportCertificate(ctx, "payments-prod", "imported", "hunter2"))
	},
}

// Whatever changes something may have to ask Azure for its list of vaults
// first, to know whether the window may reach the vault. That answer can stall
// like any other, and the window does not give up on every change. So the
// change waits two minutes at most for that list, as a copy does. Then the
// window hears that Azure did not answer and that nothing was sent: nobody was
// asked, and nothing has left.
func TestEveryChangeHasAnEndForTheFirstListOfVaults(t *testing.T) {
	for what, run := range single {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				f.o.HTTP = egress.New(stalling{f.azure, func(r *http.Request) bool { return strings.Contains(r.URL.Path, "ResourceGraph") }})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				ctx, giveUp := context.WithCancel(t.Context())
				defer giveUp()
				from, ended := time.Now(), make(chan error, 1)
				go func() { ended <- run(f, ctx) }()
				select {
				case err := <-ended:
					if told := (failure{}); !errors.As(err, &told) || told.Reason != azure.Unreachable || told.Message != "Azure did not answer in time, so the change was not sent" {
						t.Errorf("got %v, want that Azure did not answer", err)
					}
					if took := time.Since(from).Truncate(time.Second); took != 2*time.Minute {
						t.Errorf("it ended after %v, want 2 minutes", took)
					}
				case <-time.After(24 * time.Hour):
					t.Error("it has not ended after a day")
					giveUp()
					<-ended
				}
				if len(f.questions) != 0 || len(f.changes()) != 0 {
					t.Errorf("asked %+v, sent %v", f.questions, f.changes())
				}
			})
		})
	}
}

// After the list of vaults a change asks Azure for more: it looks at the thing
// before its question and once more after the yes, it sends the change, and
// some look whether Azure has finished. Each of those answers can begin and
// never end, and the window gives up on few of these calls. So each of them
// has an end. After a look that did not end before the change, the window
// hears that Azure did not answer and that nothing was sent, and nothing was.
// After a change that got no answer it hears that nobody knows what has come
// of it, and the change is not sent again. A look after the change ends as
// well, and nobody hears then that the change was not made.
//
// Every answer to every change stalls here once, by its place among those of
// its kind.
func TestEveryAnswerToAChangeHasAnEnd(t *testing.T) {
	const notSent = "Azure did not answer in time, so the change was not sent"
	// These say in what they return which secrets were not tried, and why.
	several := []string{"many new secrets", "copies of secrets", "a deletion of several", "several switched off"}
	whens := []string{"a look before the question", "a look after the yes", "the change", "a look after the change"}
	// stalled tells whether there was such an answer.
	stalled := func(t *testing.T, name string, when, nth int) (was bool) {
		synctest.Test(t, func(t *testing.T) {
			// What the tests have deleted was deleted in 2026, and this clock
			// starts in 2000.
			time.Sleep(time.Until(deletedAt.Add(time.Hour)))
			f := start(t, "")
			asked, sent, seen, armed := false, false, 0, true
			f.answer = func(Question) bool { asked = true; return true }
			f.o.HTTP = egress.New(stalling{f.azure, func(r *http.Request) bool {
				if strings.Contains(r.URL.Path, "ResourceGraph") || !armed {
					return false
				}
				write := r.Method != http.MethodGet
				is := []bool{!write && !asked, !write && asked && !sent, write, !write && sent}[when]
				sent = sent || write
				if is {
					seen++
				}
				return is && seen == nth
			}})
			if s := f.Start(t.Context()); !s.SignedIn {
				t.Fatalf("not signed in: %+v", s)
			}
			do := changes[name].do
			if name == "a role for a time" {
				// The window reads which roles there are before anybody asks for
				// one, with a call of its own that it can give up on.
				armed = false
				do = func(f *fixture, ctx context.Context) (bool, error) {
					f.eligible(role(fakeazure.SecretsUser, inGroup))
					found, err := f.EligibleRoles(ctx, "payments-prod")
					if err != nil || len(found.Roles) != 1 {
						return false, cmp.Or(err, errors.New("the test has found no role"))
					}
					armed = true
					got, err := f.ActivateRole(ctx, "payments-prod", found.Roles[0].Handle, 60, "on call")
					return got != nil, err
				}
			}
			ctx, giveUp := context.WithCancel(t.Context())
			defer giveUp()
			var done bool
			var err error
			from, ended := time.Now(), make(chan struct{})
			go func() {
				done, err = do(f, ctx)
				close(ended)
			}()
			select {
			case <-ended:
			case <-time.After(24 * time.Hour):
				t.Errorf("answer %d: it has not ended after a day", nth)
				giveUp()
				<-ended
				return
			}
			if was = seen >= nth; !was {
				return
			}
			if took := time.Since(from); took < 2*time.Minute || took > 5*time.Minute {
				t.Errorf("answer %d: it ended after %v, want 2 minutes and what little the rest takes", nth, took)
			}
			told := failure{Problem: &Problem{}}
			errors.As(err, &told)
			late := told.Reason == azure.Unreachable && told.Message == notSent
			writes := slices.DeleteFunc(f.azure.Requests(), func(r string) bool { return strings.HasPrefix(r, "GET ") || strings.Contains(r, "ResourceGraph") })
			once := len(slices.Compact(slices.Sorted(slices.Values(writes)))) == len(writes)
			ok := false
			switch whens[when] {
			case "a look before the question":
				ok = len(f.questions) == 0 && len(writes) == 0 && (late || err == nil && slices.Contains(several, name))
			case "a look after the yes":
				ok = len(writes) == 0 && (late || err == nil && slices.Contains(several, name))
			case "the change":
				ok = once && (told.Reason == azure.Unsure || err == nil && slices.Contains(several, name))
			case "a look after the change":
				ok = once && (told.Reason == azure.Unsure || err == nil)
			}
			if !ok {
				t.Errorf("answer %d: got %v, %v (%+v) after asking %d times and sending %q", nth, done, err, told.Problem, len(f.questions), writes)
			}
		})
		return was
	}
	for name := range changes {
		for when := range whens {
			t.Run(name+"/"+whens[when], func(t *testing.T) {
				for nth := 1; stalled(t, name, when, nth); nth++ {
					if nth == 200 {
						t.Fatal("the test does not end")
					}
				}
			})
		}
	}
}

// tokens is a sign-in whose tokens run out at once, so that every request
// asks for one. After the user's yes it has so many left: whoever asks for
// one more waits until they give up, as the CLI and the browser can make
// them wait.
type tokens struct {
	*login
	mu     sync.Mutex
	asked  bool // whether the user has said yes
	left   int
	waited bool // whether somebody has asked for one more
}

func (w *tokens) GetToken(ctx context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	w.mu.Lock()
	if w.asked {
		w.left--
	}
	none := w.left < 0
	w.waited = w.waited || none
	w.mu.Unlock()
	if none {
		<-ctx.Done()
		return azcore.AccessToken{}, ctx.Err()
	}
	token, err := w.login.GetToken(ctx, o)
	token.ExpiresOn = time.Now().Add(-time.Second)
	return token, err
}

func (w *tokens) FromCLI(ctx context.Context, tenant auth.TenantID) (*auth.Session, error) {
	return auth.Open(ctx, auth.MethodCLI, w, tenant)
}

// A change asks for its token when it is about to leave, and the session can
// take as long over one as the change has. Nothing has left then, so the
// window hears that the change was not sent, as it does after a look that did
// not come: not that nobody knows what has come of it, and not that the user
// has to sign in. A token that does not come after the change has left says
// nothing against the change.
//
// Each token that a change asks for after the yes does not come here once.
func TestAChangeWhoseTokenDoesNotCome(t *testing.T) {
	const notSent = "Azure did not answer in time, so the change was not sent"
	several := []string{"many new secrets", "copies of secrets", "a deletion of several", "several switched off"}
	// missing tells whether the change has asked for more tokens than these.
	missing := func(t *testing.T, name string, has int) (was bool) {
		synctest.Test(t, func(t *testing.T) {
			time.Sleep(time.Until(deletedAt.Add(time.Hour))) // as in TestEveryAnswerToAChangeHasAnEnd
			f := start(t, "")
			w := &tokens{login: f.login, left: has}
			f.o.Auth = w
			f.answer = func(Question) bool {
				w.mu.Lock()
				defer w.mu.Unlock()
				w.asked = true
				return true
			}
			if s := f.Start(t.Context()); !s.SignedIn {
				t.Fatalf("not signed in: %+v", s)
			}
			from := time.Now()
			done, err := changes[name].do(f, t.Context())
			if was = w.waited; !was {
				return
			}
			if took := time.Since(from); took < 2*time.Minute || took > 5*time.Minute {
				t.Errorf("%d tokens: it ended after %v, want 2 minutes and what little the rest takes", has, took)
			}
			told := failure{Problem: &Problem{}}
			errors.As(err, &told)
			ok, sent := false, f.changes()
			if len(sent) == 0 {
				ok = told.Reason == azure.Unreachable && told.Message == notSent || err == nil && slices.Contains(several, name)
			} else {
				ok = told.Reason == azure.Unsure || err == nil
			}
			if !ok {
				t.Errorf("%d tokens: got %v, %v (%+v) after sending %q", has, done, err, told.Problem, sent)
			}
		})
		return was
	}
	for name := range changes {
		t.Run(name, func(t *testing.T) {
			for has := 0; missing(t, name, has); has++ {
				if has == 200 {
					t.Fatal("the test does not end")
				}
			}
		})
	}
}

// Nor is anybody asked for a session that is over. Whoever signs out, or signs
// in to another tenant, while a change still reads what it needs before its
// question has left that change behind: a yes to it would count for nothing,
// and the question would be about a vault of the session before.
func TestASessionThatIsOverAsksNothing(t *testing.T) {
	for what, leave := range map[string]func(*fixture){
		"signed out":     func(f *fixture) { f.SignOut(t.Context()) },
		"another tenant": func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) },
	} {
		for name, c := range changes {
			t.Run(what+"/"+name, func(t *testing.T) {
				// The session has no list of vaults yet, so every change reads that first.
				f := start(t, "")
				asked, let := make(chan struct{}), make(chan struct{})
				f.o.HTTP = egress.New(slow{f.azure, "ResourceGraph", sync.OnceFunc(func() { close(asked) }), let})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				done, ended := false, make(chan struct{})
				go func() {
					done, _ = c.do(f, t.Context())
					close(ended)
				}()
				<-asked
				leave(f)
				close(let)
				<-ended
				if done || len(f.questions) != 0 || len(f.changes()) != 0 {
					t.Errorf("got %v, asked %d times and sent %v", done, len(f.questions), f.changes())
				}
			})
		}
	}
}

// Nobody is asked anything for a call that is over: no window waits for its
// answer, a yes to it counts for nothing, and its question is in the way of
// what the user does next.
func TestACallThatIsOverAsksNothing(t *testing.T) {
	for name, c := range changes {
		f := signedIn(t)
		// What needs nothing of Azure before it asks comes as far as its question.
		if _, err := f.Vaults(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, giveUp := context.WithCancel(t.Context())
		giveUp()
		if done, _ := c.do(f, ctx); done || len(f.questions) != 0 || len(f.changes()) != 0 {
			t.Errorf("%s: got %v, asked %+v and sent %v", name, done, f.questions, f.changes())
		}
	}
	// The window may open a vault that Azure lists. A call that is given up
	// while that list is on its way does not wait for it, so it does not know
	// whether the vault is in it, and that is nothing to ask the user.
	f := start(t, "")
	asked, let := make(chan struct{}), make(chan struct{})
	f.o.HTTP = egress.New(slow{f.azure, "ResourceGraph", sync.OnceFunc(func() { close(asked) }), let})
	f.Start(t.Context())
	first := make(chan error, 1)
	go func() { _, err := f.Vaults(t.Context()); first <- err }()
	<-asked
	ctx, giveUp := context.WithCancel(t.Context())
	giveUp()
	yes, _ := f.AllowVault(ctx, "payments-prod")
	close(let)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if yes || len(f.questions) != 0 || len(f.o.Store.Get().Opened) != 0 {
		t.Errorf("whether the window may open a vault: got %v, asked %+v and keeps %v", yes, f.questions, f.o.Store.Get().Opened)
	}
}

// A dialog for a file is asked of the user as a question is. Whoever signs out
// or signs in to another tenant while a call still reads what it needs has
// left that call behind: the dialog would be about a vault of the session
// before, and no file would be read or written for it. A call that is over
// already has nobody who waits for the file either. So neither opens one.
func TestWhatIsOverAsksForNoFile(t *testing.T) {
	calls := map[string]struct {
		reads string // what it asks Azure for last before the dialog
		do    func(*fixture, context.Context) error
	}{
		"ImportSecrets": {"ResourceGraph", func(f *fixture, ctx context.Context) error {
			return errorOf(f.ImportSecrets(ctx, "payments-prod"))
		}},
		"ChooseCertificateFile": {"ResourceGraph", func(f *fixture, ctx context.Context) error {
			return errorOf(f.ChooseCertificateFile(ctx, "payments-prod"))
		}},
		"ExportCertificate": {"certificates/web", func(f *fixture, ctx context.Context) error {
			return errorOf(f.ExportCertificate(ctx, "payments-prod", "web", "", false))
		}},
		"ExportCertificate with its key": {"certificates/web", func(f *fixture, ctx context.Context) error {
			return errorOf(f.ExportCertificate(ctx, "payments-prod", "web", "", true))
		}},
		"ExportKey": {"keys/signing", func(f *fixture, ctx context.Context) error {
			return errorOf(f.ExportKey(ctx, "payments-prod", "signing", ""))
		}},
		"ExportSecrets": {"secrets/api-key-00", func(f *fixture, ctx context.Context) error {
			return errorOf(f.ExportSecrets(ctx, "payments-prod", []string{"api-key-00"}))
		}},
	}
	// counted notes each dialog for a file that opens.
	counted := func(f *fixture) *int {
		dialogs, open, save := new(int), f.o.OpenPath, f.o.SavePath
		f.o.OpenPath = func(title string, ext ...string) (string, error) { *dialogs++; return open(title, ext...) }
		f.o.SavePath = func(title, name string) (string, error) { *dialogs++; return save(title, name) }
		return dialogs
	}
	for what, leave := range map[string]func(*fixture){
		"signed out":     func(f *fixture) { f.SignOut(t.Context()) },
		"another tenant": func(f *fixture) { _, _ = f.SwitchTenant(t.Context(), string(other)) },
	} {
		for name, c := range calls {
			t.Run(what+"/"+name, func(t *testing.T) {
				f := start(t, "")
				f.opens(t, "name,value\nnew-one,hunter2\n")
				dialogs := counted(f)
				asked, let := make(chan struct{}), make(chan struct{})
				f.o.HTTP = egress.New(slow{f.azure, c.reads, sync.OnceFunc(func() { close(asked) }), let})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				ended := make(chan struct{})
				go func() {
					_ = c.do(f, t.Context())
					close(ended)
				}()
				<-asked
				leave(f)
				close(let)
				<-ended
				if *dialogs != 0 || len(f.changes()) != 0 {
					t.Errorf("%d dialogs for a file, and sent %v", *dialogs, f.changes())
				}
			})
		}
	}
	// What needs nothing of Azure before it asks for a file comes as far as
	// its dialog.
	for _, name := range []string{"ImportSecrets", "ChooseCertificateFile"} {
		f := signedIn(t)
		if _, err := f.Vaults(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.opens(t, "name,value\nnew-one,hunter2\n")
		dialogs := counted(f)
		ctx, giveUp := context.WithCancel(t.Context())
		giveUp()
		if _ = calls[name].do(f, ctx); *dialogs != 0 || len(f.questions) != 0 {
			t.Errorf("%s, for a call that is over: %d dialogs for a file, asked %+v", name, *dialogs, f.questions)
		}
	}
	// What goes into a file is read from Azure first, and a call that is over
	// gets no answer from it. But the window can give up while the last
	// answer comes. No dialog opens for where to save the file then either,
	// in the session that goes on, and nothing is written.
	f := signedIn(t)
	dialogs := counted(f)
	c, err := f.current()
	if err != nil {
		t.Fatal(err)
	}
	ctx, giveUp := context.WithCancel(t.Context())
	giveUp()
	if path, err := f.export(ctx, c, "Save", "a.pem", []byte("x")); path != "" || err != nil || *dialogs != 0 {
		t.Errorf("a file to save, for a call that is over: got %q, %v after %d dialogs", path, err, *dialogs)
	}
}

// A script could open so many dialogs that somebody clicks the wrong one.
func TestOneQuestionAtATime(t *testing.T) {
	f := signedIn(t)
	f.answer = func(Question) bool {
		f.answer = nil
		for name, c := range changes {
			if done, err := c.do(f, t.Context()); done || err == nil {
				t.Errorf("%s: got %v, %v while another question was open", name, done, err)
			}
			f.azure.Change(func() { f.vaults[0].Refuse = "" })
		}
		if _, err := f.ExportKey(t.Context(), "payments-prod", "signing", ""); err == nil {
			t.Error("asked for a file while another question was open")
		}
		return true
	}
	if i, err := f.SaveSecret(t.Context(), "payments-prod", "new-one", "x", nil, azure.Properties{Enabled: true}); i == nil || err != nil {
		t.Errorf("got %v, %v", i, err)
	}
	if len(f.questions) != 1 || len(f.saves) != 0 {
		t.Errorf("asked %+v %v", f.questions, f.saves)
	}
}

func TestSaveSecret(t *testing.T) {
	f := signedIn(t)
	p := azure.Properties{Enabled: true, ContentType: "text/plain", Tags: map[string]string{"a": "b"}}
	made, err := f.SaveSecret(t.Context(), "payments-prod", "new-one", "hunter2\n", nil, p)
	if err != nil || made.Name != "new-one" || made.ContentType != "text/plain" {
		t.Fatalf("got %+v, %v", made, err)
	}
	if got, err := f.Reveal(t.Context(), "payments-prod", "new-one", made.Version); err != nil || got != "hunter2\n" {
		t.Errorf("got %q, %v", got, err)
	}
	// People do not see a line break at the end, and it breaks most logins.
	if q := f.questions[0]; !strings.Contains(q.Text, "ends with a line break") {
		t.Errorf("asked %+v", q)
	}
	if _, err := f.SaveSecret(t.Context(), "payments-prod", "new-one", "x", nil, p); reason(err) != azure.Exists {
		t.Errorf("got %v", err)
	}
	f.azure.Change(func() { f.vaults[0].ReadOnly = true })
	if _, err := f.SaveSecret(t.Context(), "payments-prod", "api-key-00", "x", &p, p); reason(err) != azure.NoRole {
		t.Errorf("got %v", err)
	}
}

func TestDeleteSecret(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	if ok, err := f.DeleteSecret(ctx, "payments-prod", "api-key-00"); !ok || err != nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	if _, err := f.Reveal(ctx, "payments-prod", "api-key-00", ""); reason(err) != azure.NotFound {
		t.Errorf("got %v", err)
	}
	if d, err := f.DeletedSecrets(ctx, "payments-prod"); err != nil || len(d) != 1 || d[0].Name != "api-key-00" {
		t.Errorf("got %+v, %v", d, err)
	}
	if _, err := f.SaveSecret(ctx, "payments-prod", "api-key-00", "x", nil, azure.Properties{Enabled: true}); reason(err) != azure.Deleted {
		t.Errorf("got %v", err)
	}
	if ok, err := f.RecoverSecret(ctx, "payments-prod", "api-key-00"); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	if got, err := f.Reveal(ctx, "payments-prod", "api-key-00", ""); err != nil || got != "value 00" {
		t.Errorf("got %q, %v", got, err)
	}

	// Nobody is asked about something that does not happen then.
	f.questions = nil
	web := &fakeazure.Object{Name: "web-old", Versions: []*fakeazure.Version{{ID: versionA, Value: "x", Managed: true}}}
	f.azure.Change(func() { f.vaults[0].Deleted = []*fakeazure.Deleted{{Object: web}} })
	for _, name := range []string{"web-old", "api-key-00", "nothing"} {
		if ok, err := f.RecoverSecret(ctx, "payments-prod", name); ok || reason(err) != azure.NotFound {
			t.Errorf("bringing %s back: got %v, %v", name, ok, err)
		}
	}
	f.azure.Change(func() { f.vaults[0].Forgets = true })
	if _, err := f.DeleteSecret(ctx, "payments-prod", "api-key-01"); err == nil || !strings.Contains(err.Error(), "for good") {
		t.Errorf("got %v", err)
	}
	if _, err := f.DeleteSecret(ctx, "payments-prod", "nothing"); reason(err) != azure.NotFound {
		t.Errorf("got %v", err)
	}
	if len(f.questions) != 0 {
		t.Errorf("asked %+v", f.questions)
	}
	f.azure.Change(func() { f.vaults[0].Forgets = false })
	f.answer = func(Question) bool { // meanwhile, somebody saves a new version
		f.azure.Change(func() {
			o := f.vaults[0].Secrets[1]
			o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Value: "newer"})
		})
		return true
	}
	if ok, err := f.DeleteSecret(ctx, "payments-prod", f.vaults[0].Secrets[1].Name); ok || err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("got %v, %v", ok, err)
	}
	f.answer = nil
	f.azure.Change(func() { f.vaults[0].ReadOnly = true })
	if _, err := f.DeleteSecret(ctx, "payments-prod", "api-key-01"); reason(err) != azure.NoRole {
		t.Errorf("got %v", err)
	}
}

// "A deleted secret has the name that the new one needs." Purging frees the name
// at once, and Strongroom cannot bring the secret back: only a backup of it
// could. The question says so, and where the secret is and when it was deleted.
func TestPurgeSecret(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	at := time.Date(2026, 3, 3, 14, 5, 0, 0, time.Local)
	deleted := func(name string) *fakeazure.Deleted {
		return &fakeazure.Deleted{Object: &fakeazure.Object{Name: name, Versions: []*fakeazure.Version{{ID: versionA, Value: "x"}}}, At: at}
	}
	f.azure.Change(func() { f.vaults[0].Deleted = []*fakeazure.Deleted{deleted("old-key"), deleted("other-key")} })
	if ok, err := f.PurgeSecret(ctx, "payments-prod", "old-key"); !ok || err != nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	want := Question{
		Title:  "Purge old-key?",
		Text:   "In payments-prod, where it was deleted on 3 March 2026 at 14:05.\nStrongroom cannot undo this. The secret is gone for good with all its versions, and only a backup of it, if somebody has made one, brings it back. Its name is free again at once.",
		Action: "Purge",
	}
	if !reflect.DeepEqual(f.questions, []Question{want}) {
		t.Errorf("asked %+v", f.questions)
	}
	if d, err := f.DeletedSecrets(ctx, "payments-prod"); err != nil || len(d) != 1 || d[0].Name != "other-key" || d[0].Protected {
		t.Errorf("got %+v, %v", d, err)
	}
	if _, err := f.SaveSecret(ctx, "payments-prod", "old-key", "x", nil, azure.Properties{Enabled: true}); err != nil {
		t.Errorf("its name is not free: %v", err)
	}
	if sent := f.changes(); !slices.Equal(sent, []string{"DELETE payments-prod /deletedsecrets/old-key", "PUT payments-prod /secrets/old-key"}) {
		t.Errorf("sent %v", sent)
	}

	// Nobody is asked about something that does not happen then.
	f.questions = nil
	for _, name := range []string{"old-key", "api-key-00", "nothing"} {
		if ok, err := f.PurgeSecret(ctx, "payments-prod", name); ok || reason(err) != azure.NotFound {
			t.Errorf("purging %s: got %v, %v", name, ok, err)
		}
	}
	f.azure.Change(func() { f.vaults[0].Protected = true })
	if ok, err := f.PurgeSecret(ctx, "payments-prod", "other-key"); ok || err == nil || !strings.Contains(err.Error(), "purge protection") {
		t.Errorf("a protected vault: got %v, %v", ok, err)
	}
	// The window hears it with the list, so that it does not offer it.
	if d, err := f.DeletedSecrets(ctx, "payments-prod"); err != nil || len(d) != 1 || !d[0].Protected {
		t.Errorf("got %+v, %v", d, err)
	}
	if len(f.questions) != 0 || len(f.changes()) != 2 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}

	f.azure.Change(func() { f.vaults[0].Protected = false })
	f.answer = func(Question) bool { // meanwhile, it comes back and is deleted once more
		f.azure.Change(func() { f.vaults[0].Deleted[0].At = at.Add(time.Hour) })
		return true
	}
	if ok, err := f.PurgeSecret(ctx, "payments-prod", "other-key"); ok || err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("got %v, %v", ok, err)
	}
	f.answer = nil

	// Somebody who may delete may not always purge. That is a right that they
	// lack, in a vault with roles as in one with access policies.
	f.azure.Change(func() {
		f.vaults[0].NoPurge, f.vaults[1].NoPurge, f.vaults[1].Deleted = true, true, []*fakeazure.Deleted{deleted("dev-key")}
	})
	if ok, err := f.PurgeSecret(ctx, "payments-prod", "other-key"); ok || reason(err) != azure.NoRole {
		t.Errorf("without the role: got %v, %v", ok, err)
	}
	if ok, err := f.PurgeSecret(ctx, "payments-dev", "dev-key"); ok || reason(err) != azure.NoPolicy {
		t.Errorf("without the permission: got %v, %v", ok, err)
	}
	if len(f.vaults[0].Deleted) != 1 || len(f.vaults[1].Deleted) != 1 || len(f.changes()) != 4 {
		t.Errorf("sent %v", f.changes())
	}
}

// The question says when the secret was deleted, and the yes is for the one
// that was deleted then. Where Azure does not say when, nobody is asked and
// nothing is purged.
func TestAPurgeOfWhatHasNoTimeOfDeletion(t *testing.T) {
	f := signedIn(t)
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("Authorization") == "" || r.Method != http.MethodGet || r.URL.Path != "/deletedsecrets" {
			return false
		}
		_, _ = w.Write([]byte(`{"value":[{"id":"https://payments-prod.vault.azure.net/secrets/old-key","attributes":{"recoveryLevel":"Recoverable+Purgeable"}}]}`))
		return true
	}
	if d, err := f.DeletedSecrets(t.Context(), "payments-prod"); err != nil || len(d) != 1 || d[0].Name != "old-key" || !d[0].Deleted.IsZero() {
		t.Fatalf("got %+v, %v", d, err)
	}
	ok, err := f.PurgeSecret(t.Context(), "payments-prod", "old-key")
	if ok || err == nil || !strings.Contains(err.Error(), "does not say when old-key was deleted") {
		t.Errorf("got %v, %v", ok, err)
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}
}

// deletedAt is when the tests' deleted keys and certificates were deleted.
var deletedAt = time.Date(2026, 3, 3, 14, 5, 0, 0, time.Local)

func deletedKey(name string) *fakeazure.Deleted {
	return &fakeazure.Deleted{Object: &fakeazure.Object{Name: name, Versions: []*fakeazure.Version{{ID: versionA, Key: fakeazure.NewKey()}}}, At: deletedAt}
}

// deleteCertificate gives a vault a certificate that is deleted, and with it
// its key and its secret, unless it has that already.
func deleteCertificate(v *fakeazure.Vault, name string) {
	if slices.ContainsFunc(v.DeletedCertificates, func(d *fakeazure.Deleted) bool { return d.Name == name }) {
		return
	}
	v.AddCertificate(name, name, time.Unix(1, 0), time.Unix(2, 0))
	v.DeleteCertificate(name, deletedAt)
}

func deletedNames(items []azure.DeletedItem) []string {
	names := []string{}
	for _, i := range items {
		names = append(names, i.Name)
	}
	return names
}

// "We deleted the wrong key last week." Keys and certificates come back and are
// purged as secrets are, and each question says what kind it is about. A
// certificate comes and goes with its key and its secret, and nobody is asked
// about one of those two alone.
func TestDeletedKeysAndCertificates(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	f.azure.Change(func() {
		f.vaults[0].DeletedKeys = []*fakeazure.Deleted{deletedKey("old-key"), deletedKey("older-key")}
		for _, name := range []string{"old-cert", "older-cert", "kept-cert"} {
			deleteCertificate(f.vaults[0], name)
		}
	})
	secrets, err1 := f.DeletedSecrets(ctx, "payments-prod")
	keys, err2 := f.DeletedKeys(ctx, "payments-prod")
	certificates, err3 := f.DeletedCertificates(ctx, "payments-prod")
	if err1 != nil || err2 != nil || err3 != nil || len(secrets) != 0 || !slices.Equal(deletedNames(keys), []string{"old-key", "older-key"}) ||
		!slices.Equal(deletedNames(certificates), []string{"old-cert", "older-cert", "kept-cert"}) || !keys[0].Deleted.Equal(deletedAt) || certificates[0].Until == nil {
		t.Fatalf("got %+v, %+v and %+v; %v, %v, %v", secrets, keys, certificates, err1, err2, err3)
	}
	ok1, err1 := f.RecoverKey(ctx, "payments-prod", "old-key")
	ok2, err2 := f.RecoverCertificate(ctx, "payments-prod", "old-cert")
	ok3, err3 := f.PurgeKey(ctx, "payments-prod", "older-key")
	ok4, err4 := f.PurgeCertificate(ctx, "payments-prod", "older-cert")
	if !ok1 || !ok2 || !ok3 || !ok4 || err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		t.Fatalf("got %v, %v, %v, %v; %v, %v, %v, %v", ok1, ok2, ok3, ok4, err1, err2, err3, err4)
	}
	const undone = "In payments-prod, where it was deleted on 3 March 2026 at 14:05.\nStrongroom cannot undo this. "
	want := []Question{
		{"Bring the key old-key back?", "To payments-prod, with all its versions as they were. Everything that may use this key can do so again.", "Bring back"},
		{"Bring the certificate old-cert back?", "To payments-prod, with all its versions as they were, and with its key and its secret. Everything that may use them can do so again.", "Bring back"},
		{"Purge the key older-key?", undone + "The key is gone for good with all its versions, and only a backup of it, if somebody has made one, brings it back. Without one, what was encrypted with it can never be read again. Its name is free again at once.", "Purge"},
		{"Purge the certificate older-cert?", undone + "The certificate is gone for good with all its versions, and so are its key and its secret. Only a backup of it, if somebody has made one, brings them back. Its name is free again at once.", "Purge"},
	}
	if !reflect.DeepEqual(f.questions, want) {
		t.Errorf("asked %+v", f.questions)
	}
	sent := []string{"POST payments-prod /deletedkeys/old-key/recover", "POST payments-prod /deletedcertificates/old-cert/recover", "DELETE payments-prod /deletedkeys/older-key", "DELETE payments-prod /deletedcertificates/older-cert"}
	if got := f.changes(); !slices.Equal(got, sent) {
		t.Errorf("sent %v", got)
	}
	v := f.vaults[0]
	if len(v.DeletedKeys) != 1 || len(v.DeletedCertificates) != 1 || len(v.Deleted) != 1 || len(v.Keys) != 3 || len(v.Certificates) != 2 {
		t.Errorf("Azure keeps %d keys, %d certificates and %d secrets, and has %d keys and %d certificates", len(v.DeletedKeys), len(v.DeletedCertificates), len(v.Deleted), len(v.Keys), len(v.Certificates))
	}

	// Nobody is asked about what is not deleted, nor about the key or the secret
	// of a deleted certificate, which Azure only brings back and purges with it.
	f.questions = nil
	for what, do := range map[string]func(context.Context, string, string) (bool, error){
		"RecoverSecret": f.RecoverSecret, "PurgeSecret": f.PurgeSecret, "RecoverKey": f.RecoverKey, "PurgeKey": f.PurgeKey, "RecoverCertificate": f.RecoverCertificate, "PurgeCertificate": f.PurgeCertificate,
	} {
		name := "kept-cert"
		if strings.HasSuffix(what, "Certificate") {
			name = "old-cert" // which is back
		}
		if ok, err := do(ctx, "payments-prod", name); ok || reason(err) != azure.NotFound {
			t.Errorf("%s of %s: got %v, %v", what, name, ok, err)
		}
	}
	f.azure.Change(func() { v.Protected = true })
	for what, do := range map[string]func(context.Context, string, string) (bool, error){"PurgeKey": f.PurgeKey, "PurgeCertificate": f.PurgeCertificate} {
		name := map[string]string{"PurgeKey": "old-key", "PurgeCertificate": "kept-cert"}[what]
		f.azure.Change(func() { v.DeletedKeys = []*fakeazure.Deleted{deletedKey("old-key")} })
		if ok, err := do(ctx, "payments-prod", name); ok || err == nil || !strings.Contains(err.Error(), "purge protection") {
			t.Errorf("%s in a protected vault: got %v, %v", what, ok, err)
		}
	}
	if len(f.questions) != 0 || len(f.changes()) != len(sent) {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}

	// A vault without soft delete keeps nothing, and has no such lists.
	f.azure.Change(func() { v.Forgets = true })
	_, err1 = f.DeletedSecrets(ctx, "payments-prod")
	_, err2 = f.DeletedKeys(ctx, "payments-prod")
	_, err3 = f.DeletedCertificates(ctx, "payments-prod")
	if reason(err1) != azure.NotKept || reason(err2) != azure.NotKept || reason(err3) != azure.NotKept {
		t.Errorf("without soft delete: got %v, %v, %v", err1, err2, err3)
	}
}

// Azure's answer to a purge can get lost on its way. Then the secret may be
// purged, and Strongroom says so. It does not send the purge a second time.
func TestAPurgeWithoutAnAnswer(t *testing.T) {
	f := signedIn(t)
	old := &fakeazure.Object{Name: "old-key", Versions: []*fakeazure.Version{{ID: versionA, Value: "x"}}}
	f.azure.Change(func() { f.vaults[0].Deleted = []*fakeazure.Deleted{{Object: old, At: time.Unix(3, 0)}} })
	sent := 0
	f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodDelete || r.Header.Get("Authorization") == "" {
			return false
		}
		sent++
		w.WriteHeader(http.StatusBadGateway)
		return true
	}
	ok, err := f.PurgeSecret(t.Context(), "payments-prod", "old-key")
	if got := (failure{}); ok || !errors.As(err, &got) || got.Reason != azure.Unsure || got.Intercepted || sent != 1 {
		t.Errorf("got %v and %+v after %d purges", ok, got.Problem, sent)
	}
}

// keep gives a vault something deleted of one kind.
func keep(v *fakeazure.Vault, kind azure.Kind, name string) {
	switch kind {
	case azure.Secret:
		v.Deleted = append(v.Deleted, &fakeazure.Deleted{Object: &fakeazure.Object{Name: name, Versions: []*fakeazure.Version{{ID: versionA, Value: "x"}}}, At: deletedAt})
	case azure.Key:
		v.DeletedKeys = append(v.DeletedKeys, deletedKey(name))
	case azure.Certificate:
		deleteCertificate(v, name)
	}
}

// The page lets one purge or bring-back run at a time. But it forgets what is
// on its way when its vault is closed and opened again, and it is not trusted
// anyway. So Go itself refuses a second purge or bring-back of a thing while
// the first one is on its way: it asks nobody, sends nothing and says what is
// on its way. What else is deleted is not held up, and neither is a thing of
// that name in another vault or of another kind.
func TestOnePurgeOrBringBackOfAThingAtATime(t *testing.T) {
	type call func(*fixture, context.Context, string, string) (bool, error)
	for kind, of := range map[azure.Kind]struct {
		purge, bring call
		called       string
	}{
		azure.Secret:      {(*fixture).PurgeSecret, (*fixture).RecoverSecret, ""},
		azure.Key:         {(*fixture).PurgeKey, (*fixture).RecoverKey, "the key "},
		azure.Certificate: {(*fixture).PurgeCertificate, (*fixture).RecoverCertificate, "the certificate "},
	} {
		for doing, first := range map[string]call{"purged": of.purge, "brought back": of.bring} {
			t.Run(string(kind)+", "+doing, func(t *testing.T) {
				f := start(t, "")
				ctx := t.Context()
				during := func() {
					asked, sent := len(f.questions), len(f.azure.Requests())
					again := func(vault, name string) {
						for what, second := range map[string]call{"a purge": of.purge, "a bring-back": of.bring} {
							want := of.called + name + " is being " + doing + " already. Wait for what Azure says about it"
							if ok, err := second(f, ctx, vault, name); ok || err == nil || err.Error() != want || reason(err) != azure.Other {
								t.Errorf("%s of %s in %s meanwhile: got %v, %v", what, name, vault, ok, err)
							}
						}
					}
					again("payments-prod", "old-one")
					again("Payments-Prod", "OLD-ONE") // which is the same thing to Azure
					var many sync.WaitGroup
					for range 8 {
						many.Go(func() { again("payments-prod", "old-one") })
					}
					many.Wait()
					if len(f.questions) != asked || len(f.azure.Requests()) != sent {
						t.Errorf("asked %+v and sent %q for what is on its way already", f.questions[asked:], f.azure.Requests()[sent:])
					}
					free := map[string]func() (bool, error){
						"another thing":    func() (bool, error) { return of.purge(f, ctx, "payments-prod", "other-one") },
						"in another vault": func() (bool, error) { return of.bring(f, ctx, "payments-dev", "old-one") },
					}
					if kind == azure.Secret { // a key can have the name of a secret
						f.azure.Change(func() { keep(f.vaults[0], azure.Key, "old-one") })
						free["of another kind"] = func() (bool, error) { return f.PurgeKey(ctx, "payments-prod", "old-one") }
					}
					for what, other := range free {
						if ok, err := other(); !ok || err != nil {
							t.Errorf("%s meanwhile: got %v, %v", what, ok, err)
						}
					}
					if len(f.questions) != asked+len(free) {
						t.Errorf("asked %+v", f.questions[asked:])
					}
				}
				var out atomic.Bool
				let := make(chan struct{})
				close(let)
				f.o.HTTP = egress.New(slow{f.azure, "/deleted" + string(kind) + "s/old-one", func() {
					if out.CompareAndSwap(false, true) {
						during()
					}
				}, let})
				f.Start(ctx)
				f.azure.Change(func() {
					keep(f.vaults[0], kind, "old-one")
					keep(f.vaults[0], kind, "other-one")
					keep(f.vaults[1], kind, "old-one")
				})
				if ok, err := first(f, ctx, "payments-prod", "old-one"); !ok || err != nil || !out.Load() {
					t.Fatalf("got %v, %v", ok, err)
				}
				about := func(r string) bool { return strings.Contains(r, " payments-prod /deleted"+string(kind)+"s/old-one") }
				if sent := slices.DeleteFunc(f.changes(), func(r string) bool { return !about(r) }); len(sent) != 1 {
					t.Errorf("sent %q", sent)
				}
				// It has its answer, so the next one is about what is there now.
				for what, next := range map[string]call{"a purge": of.purge, "a bring-back": of.bring} {
					if ok, err := next(f, ctx, "payments-prod", "old-one"); ok || reason(err) != azure.NotFound {
						t.Errorf("%s afterwards: got %v, %v", what, ok, err)
					}
				}
			})
		}
	}
}

// Whatever comes of a purge or a bring-back, its thing is free for the next
// try once it has ended: after a no, after Azure's no, and when nobody knows.
func TestAThingIsFreeOnceItsPurgeOrBringBackHasEnded(t *testing.T) {
	type call func(*fixture, context.Context, string, string) (bool, error)
	for what, do := range map[string]call{"a purge": (*fixture).PurgeSecret, "a bring-back": (*fixture).RecoverSecret} {
		for how, status := range map[string]int{"the user's no": 0, "Azure's no": http.StatusForbidden, "no clear answer": http.StatusBadGateway} {
			t.Run(what+", "+how, func(t *testing.T) {
				f := signedIn(t)
				f.azure.Change(func() { keep(f.vaults[0], azure.Secret, "old-one") })
				f.answer = func(Question) bool { return status != 0 }
				f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if status == 0 || !strings.HasPrefix(r.URL.Path, "/deletedsecrets/") || r.Header.Get("Authorization") == "" {
						return false
					}
					w.WriteHeader(status)
					if status == http.StatusForbidden {
						_, _ = w.Write([]byte(`{"error":{"code":"Forbidden","message":"Not today."}}`))
					}
					return true
				}
				ok, err := do(f, t.Context(), "payments-prod", "old-one")
				if ok || (err == nil) != (status == 0) || (reason(err) == azure.Unsure) != (status == http.StatusBadGateway) {
					t.Fatalf("got %v, %v", ok, err)
				}
				f.answer = nil
				f.azure.Change(func() { f.azure.Intercept = nil })
				if ok, err := do(f, t.Context(), "payments-prod", "old-one"); !ok || err != nil || len(f.questions) != 2 {
					t.Errorf("the next try: got %v, %v after asking %+v", ok, err, f.questions)
				}
			})
		}
	}
}

// An answer to a purge or a bring-back can begin and never end. Nobody can give
// up on those two, and their thing would wait for good. So they end after two
// minutes, as a secret that is saved does: the window hears that nobody knows
// what has come of it, nothing is sent again, and the thing is free for
// whoever looks at it once more.
func TestAPurgeOrABringBackThatNeverEnds(t *testing.T) {
	type call func(*fixture, context.Context, string, string) (bool, error)
	for what, do := range map[string]call{"a purge": (*fixture).PurgeSecret, "a bring-back": (*fixture).RecoverSecret} {
		t.Run(what, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := start(t, "")
				f.o.HTTP = egress.New(stalling{f.azure, func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/deletedsecrets/") }})
				if s := f.Start(t.Context()); !s.SignedIn {
					t.Fatalf("not signed in: %+v", s)
				}
				old := &fakeazure.Object{Name: "old-one", Versions: []*fakeazure.Version{{ID: versionA, Value: "x"}}}
				f.azure.Change(func() { f.vaults[0].Deleted = []*fakeazure.Deleted{{Object: old, At: time.Now().Add(-time.Hour)}} })
				ctx, giveUp := context.WithCancel(t.Context())
				defer giveUp()
				from, ended := time.Now(), make(chan struct{})
				var ok bool
				var err error
				go func() {
					ok, err = do(f, ctx, "payments-prod", "old-one")
					close(ended)
				}()
				select {
				case <-ended:
					if got := (failure{}); ok || !errors.As(err, &got) || got.Reason != azure.Unsure || got.Intercepted || !strings.Contains(got.Message, "did not end in time") {
						t.Errorf("got %v and %+v, want that nobody knows", ok, got.Problem)
					}
					if took := time.Since(from).Truncate(time.Second); took != 2*time.Minute {
						t.Errorf("it ended after %v, want 2 minutes", took)
					}
				case <-time.After(24 * time.Hour):
					t.Error("it has not ended after a day")
					giveUp()
					<-ended
				}
				if sent := f.changes(); len(sent) != 1 || len(f.questions) != 1 {
					t.Errorf("asked %+v and sent %q", f.questions, sent)
				}
				// Azure has made it all the same, and the next look says so.
				if ok, err := do(f, t.Context(), "payments-prod", "old-one"); ok || reason(err) != azure.NotFound {
					t.Errorf("the next try: got %v, %v", ok, err)
				}
			})
		})
	}
}

// "Somebody saved a wrong value. I want yesterday's back." Go fetches the older
// value and saves it, so the window gets to see neither. The question says from
// when both versions are, and what else will be different.
func TestMakeCurrentSaysWhatItDoes(t *testing.T) {
	f := signedIn(t)
	ctx := t.Context()
	yesterday, today := time.Date(2026, 3, 3, 14, 5, 0, 0, time.Local), time.Date(2026, 3, 4, 9, 10, 0, 0, time.Local)
	until := time.Now().AddDate(1, 0, 0).Truncate(time.Minute)
	const value, versionB = "yesterday's value\n", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	f.azure.Change(func() {
		o := f.vaults[0].Secrets[0]
		o.Versions[0] = &fakeazure.Version{ID: versionA, Value: value, Tags: map[string]string{"key": "1"}, Expires: until, Created: yesterday, Updated: yesterday}
		o.Versions[1].Created, o.Versions[1].Updated = today, today
	})
	made, err := f.MakeCurrent(ctx, "payments-prod", "api-key-00", versionA)
	if err != nil || made == nil {
		t.Fatalf("got %+v, %v", made, err)
	}
	want := Question{
		Title: "Make an older version of api-key-00 current?",
		Text: "In payments-prod. Version aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa, from 3 March 2026 at 14:05, is saved once more, as the newest one. Everything that reads this secret gets its value again, in place of the one from 4 March 2026 at 09:10. No version is deleted." +
			"\nIt expires on " + until.Local().Format("2 January 2006 at 15:04") + ".\nIt no longer has a content type.\nIt gets the tags of that version. Those that only the current one has are not copied.",
		Action: "Make current",
	}
	if !reflect.DeepEqual(f.questions, []Question{want}) {
		t.Errorf("asked %+v", f.questions)
	}
	if made.Version == versionA || made.Version == versionB || made.ContentType != "" || !maps.Equal(made.Tags, map[string]string{"key": "1"}) || made.Expires == nil || !made.Expires.Equal(until) || !made.Enabled {
		t.Errorf("saved %+v", made)
	}
	if got, err := f.Reveal(ctx, "payments-prod", "api-key-00", ""); err != nil || got != value {
		t.Errorf("got %q, %v", got, err)
	}
	if got, err := f.Reveal(ctx, "payments-prod", "api-key-00", versionB); err != nil || got != "value 00" {
		t.Errorf("got %q, %v", got, err)
	}
	if text, err := json.Marshal(made); err != nil || strings.Contains(string(text), "yesterday") {
		t.Errorf("the window gets %s, %v", text, err)
	}
	if sent := f.changes(); !slices.Equal(sent, []string{"PUT payments-prod /secrets/api-key-00"}) {
		t.Errorf("sent %v", sent)
	}

	// Nobody is asked about something that does not happen then.
	f.questions = nil
	f.azure.Change(func() { f.vaults[0].Secrets[1].Versions[0].Disabled = true })
	if i, err := f.MakeCurrent(ctx, "payments-prod", "api-key-00", made.Version); i != nil || err == nil || !strings.Contains(err.Error(), "no newer version") {
		t.Errorf("the current version: got %+v, %v", i, err)
	}
	if i, err := f.MakeCurrent(ctx, "payments-prod", "api-key-01", versionA); i != nil || reason(err) != azure.Disabled {
		t.Errorf("a disabled version: got %+v, %v", i, err)
	}
	for _, tt := range [][2]string{{"api-key-02", strings.Repeat("c", 32)}, {"nothing", versionA}} {
		if i, err := f.MakeCurrent(ctx, "payments-prod", tt[0], tt[1]); i != nil || reason(err) != azure.NotFound {
			t.Errorf("%v: got %+v, %v", tt, i, err)
		}
	}
	if len(f.questions) != 0 || len(f.changes()) != 1 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}

	f.answer = func(q Question) bool { // meanwhile, somebody else puts it right
		if !strings.HasSuffix(q.Text, "No version is deleted.\nIt no longer has a content type.\nIt has no tags, like that version. Those of the current one are not copied.") {
			t.Errorf("asked %+v", q)
		}
		f.azure.Change(func() {
			o := f.vaults[0].Secrets[2]
			o.Versions = append(o.Versions, &fakeazure.Version{ID: fakeazure.VersionID(), Value: "right", Created: today, Updated: today})
		})
		return true
	}
	if i, err := f.MakeCurrent(ctx, "payments-prod", "api-key-02", versionA); i != nil || err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("got %+v, %v", i, err)
	}
	if got, err := f.Reveal(ctx, "payments-prod", "api-key-02", ""); err != nil || got != "right" || len(f.changes()) != 1 {
		t.Errorf("got %q, %v after %v", got, err, f.changes())
	}
	f.answer = nil
	f.azure.Change(func() { f.vaults[0].ReadOnly = true })
	if _, err := f.MakeCurrent(ctx, "payments-prod", "api-key-03", versionA); reason(err) != azure.NoRole {
		t.Errorf("got %v", err)
	}
}

// A secret is only fetched for somebody who has said yes. Until then, and after
// a no, Strongroom has looked at the list of versions and at nothing else.
func TestMakeCurrentReadsNoValueBeforeTheYes(t *testing.T) {
	f := signedIn(t)
	before := len(f.asksFor("payments-prod"))
	onlyTheList := func(when string) {
		t.Helper()
		if asked := f.asksFor("payments-prod")[before:]; len(asked) == 0 || slices.ContainsFunc(asked, func(r string) bool { return r != "GET payments-prod /secrets/api-key-00/versions" }) {
			t.Errorf("%s: asked for %v", when, asked)
		}
	}
	f.answer = func(Question) bool {
		onlyTheList("at the question")
		return false
	}
	if i, err := f.MakeCurrent(t.Context(), "payments-prod", "api-key-00", versionA); i != nil || err != nil || len(f.questions) != 1 {
		t.Fatalf("got %+v, %v after %+v", i, err, f.questions)
	}
	onlyTheList("after a no")
	f.answer = nil
	if i, err := f.MakeCurrent(t.Context(), "payments-prod", "api-key-00", versionA); i == nil || err != nil {
		t.Fatalf("got %+v, %v", i, err)
	}
	if asked := f.asksFor("payments-prod"); !slices.Contains(asked, "GET payments-prod /secrets/api-key-00/"+versionA) {
		t.Errorf("after a yes: asked for %v", asked)
	}
}

// Yesterday's value may have been replaced because its time was up. Whoever
// brings it back hears that, also if the current version has the same date.
func TestMakeCurrentSaysWhatHasExpired(t *testing.T) {
	f := signedIn(t)
	f.answer = func(Question) bool { return false }
	over := time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)
	for _, both := range []bool{false, true} {
		f.questions = nil
		f.azure.Change(func() {
			o := f.vaults[0].Secrets[0]
			o.Versions[0].Expires, o.Versions[0].ContentType, o.Versions[0].Tags = over, o.Versions[1].ContentType, o.Versions[1].Tags
			if both {
				o.Versions[1].Expires = over
			}
		})
		if i, err := f.MakeCurrent(t.Context(), "payments-prod", "api-key-00", versionA); i != nil || err != nil {
			t.Fatalf("got %+v, %v", i, err)
		}
		if len(f.questions) != 1 || !strings.HasSuffix(f.questions[0].Text, "No version is deleted.\nThat version expired on 10 March 2026 at 12:00, and the copy keeps that date.") {
			t.Errorf("asked %+v", f.questions)
		}
	}
	if sent := f.changes(); len(sent) != 0 {
		t.Errorf("sent %v", sent)
	}
}

// The text of a question may only hold what cannot pass for something else.
func TestQuestionsNeedRealNames(t *testing.T) {
	f := signedIn(t)
	f.pick = filepath.Join(f.folder, "site.pfx")
	if err := os.WriteFile(f.pick, fakeazure.NewCertificateFile("shop.contoso.com", time.Now().Add(-time.Hour), time.Now().AddDate(1, 0, 0), ""), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ChooseCertificateFile(t.Context(), "payments-prod"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "a?\nClick Save to continue", "a b", "../x"} {
		_, err1 := f.SaveSecret(t.Context(), "payments-prod", name, "x", nil, azure.Properties{})
		_, err2 := f.SaveSecret(t.Context(), "payments-prod", name, "x", &azure.Properties{}, azure.Properties{})
		_, err3 := f.SaveProperties(t.Context(), "payments-prod", name, versionA, azure.Properties{}, azure.Properties{Enabled: true})
		_, err4 := f.SaveProperties(t.Context(), "payments-prod", "a", "", azure.Properties{}, azure.Properties{Enabled: true})
		_, err5 := f.SaveProperties(t.Context(), "payments-prod", "a", "x\nClick Save", azure.Properties{}, azure.Properties{Enabled: true})
		_, err6 := f.ExportKey(t.Context(), "payments-prod", name, "")
		_, err7 := f.ExportCertificate(t.Context(), "payments-prod", name, "", true)
		_, err8 := f.DeleteSecret(t.Context(), "payments-prod", name)
		_, err9 := f.RecoverSecret(t.Context(), "payments-prod", name)
		_, err10 := f.MakeCurrent(t.Context(), "payments-prod", name, versionA)
		_, err11 := f.MakeCurrent(t.Context(), "payments-prod", "api-key-00", "")
		_, err12 := f.MakeCurrent(t.Context(), "payments-prod", "api-key-00", "x\nClick Make current")
		_, err13 := f.PurgeSecret(t.Context(), "payments-prod", name)
		_, err14 := f.RecoverKey(t.Context(), "payments-prod", name)
		_, err15 := f.RecoverCertificate(t.Context(), "payments-prod", name)
		_, err16 := f.PurgeKey(t.Context(), "payments-prod", name)
		_, err17 := f.PurgeCertificate(t.Context(), "payments-prod", name)
		_, err18 := f.DeleteKey(t.Context(), "payments-prod", name)
		_, err19 := f.DeleteCertificate(t.Context(), "payments-prod", name)
		_, err20 := f.CreateKey(t.Context(), "payments-prod", azure.KeySpec{Name: name, Kind: "RSA", Size: 2048})
		_, err21 := f.NewKeyVersion(t.Context(), "payments-prod", name)
		_, err22 := f.CreateCertificate(t.Context(), "payments-prod", azure.CertificateSpec{Name: name, CommonName: "a", Months: 12, Kind: "RSA", Size: 2048})
		_, err23 := f.ImportCertificate(t.Context(), "payments-prod", name, "")
		for i, err := range []error{err1, err2, err3, err4, err5, err6, err7, err8, err9, err10, err11, err12, err13, err14, err15, err16, err17, err18, err19, err20, err21, err22, err23} {
			if err == nil {
				t.Errorf("%d accepted %q", i+1, name)
			}
		}
	}
	if len(f.questions)+len(f.saves) != 0 {
		t.Errorf("asked %+v %v", f.questions, f.saves)
	}
}

// The window can choose any text for a content type, so a question shows all of
// it. What would not fit or could not be seen is refused instead.
func TestQuestionsShowTheWholeContentType(t *testing.T) {
	f := signedIn(t)
	save := func(contentType string) []error {
		on, to := azure.Properties{Enabled: true}, azure.Properties{Enabled: true, ContentType: contentType}
		_, err1 := f.SaveSecret(t.Context(), "payments-prod", "new-one", "x", nil, to)
		_, err2 := f.SaveSecret(t.Context(), "payments-prod", "api-key-00", "x", &on, to)
		_, err3 := f.SaveProperties(t.Context(), "payments-prod", "api-key-00", versionA, on, to)
		return []error{err1, err2, err3}
	}
	for _, contentType := range []string{"text/plain" + strings.Repeat(" ", 50) + "; never rotate", strings.Repeat("ä", 255)} {
		f.questions = nil
		if err := errors.Join(save(contentType)...); err != nil {
			t.Fatal(err)
		}
		for _, q := range f.questions {
			if !strings.Contains(q.Text, `"`+contentType+`"`) {
				t.Errorf("asked %q", q.Text)
			}
		}
		f.azure.Change(func() { f.vaults[0].Secrets = f.vaults[0].Secrets[:30] })
	}
	f.questions = nil
	sent := len(f.changes())
	for _, contentType := range []string{strings.Repeat("y", 256), "x\nClick Save to continue", "x\x00", "x\u202e", "x\u2028"} {
		for i, err := range save(contentType) {
			if err == nil || !strings.Contains(err.Error(), "content type") {
				t.Errorf("%d: got %v for %q", i+1, err, contentType)
			}
		}
	}
	if len(f.questions) != 0 || len(f.changes()) != sent {
		t.Errorf("asked %+v", f.questions)
	}
	// What is there already is in nobody's way.
	odd := azure.Properties{Enabled: true, ContentType: "x\n"}
	if _, err := f.SaveProperties(t.Context(), "payments-prod", "api-key-00", versionA, odd, azure.Properties{ContentType: "x\n"}); err != nil {
		t.Error(err)
	}
}

// The copy of an older version gets the content type of that version, which
// Azure says and nobody has checked. Azure takes up to 255 characters for
// one, and the question shows such a one as a whole. A longer one would make
// a question without an end, megabytes of it if something answers in Azure's
// place. So the question says of it that it is too long to show, and how
// long it is.
func TestAQuestionAboutAnOlderVersionHasAnEnd(t *testing.T) {
	for _, tt := range []struct{ contentType, says string }{
		{strings.Repeat("ä", 255), `Its content type is "` + strings.Repeat("ä", 255) + `".`},
		{strings.Repeat("ä", 256), "Its content type is too long to show here: it has 256 characters."},
		{strings.Repeat("x", 2<<20), "Its content type is too long to show here: it has 2097152 characters."},
	} {
		f := signedIn(t)
		f.answer = func(Question) bool { return false }
		f.azure.Change(func() { f.vaults[0].Secrets[0].Versions[0].ContentType = tt.contentType })
		if got, err := f.MakeCurrent(t.Context(), "payments-prod", "api-key-00", versionA); got != nil || err != nil {
			t.Errorf("%d characters: got %+v, %v", utf8.RuneCountInString(tt.contentType), got, err)
		}
		if len(f.questions) != 1 {
			t.Fatalf("%d characters: asked %d times", utf8.RuneCountInString(tt.contentType), len(f.questions))
		}
		if asked := f.questions[0].Text; !strings.Contains(asked+"\n", "\n"+tt.says+"\n") || len(asked) > 2000 {
			t.Errorf("%d characters: the question has %d bytes, and begins %q", utf8.RuneCountInString(tt.contentType), len(asked), asked[:min(len(asked), 400)])
		}
	}
}

// A new version starts with the content type and the tags that are there, and
// without dates. The question is about what differs from that.
func TestQuestionsAboutANewVersion(t *testing.T) {
	at := time.Date(2027, 3, 4, 15, 6, 0, 0, time.Local)
	saw := azure.Properties{Expires: &at, NotBefore: &at, ContentType: "text/plain", Tags: map[string]string{"team": "team00"}}
	const plain = "In payments-prod, with a value of 1 character. Everything that reads this secret gets the new value."
	for _, tt := range []struct {
		to   azure.Properties
		want string
	}{
		{azure.Properties{Enabled: true, ContentType: "text/plain", Tags: map[string]string{"team": "team00"}}, plain},
		// The window cannot hide a date by claiming that it has been there.
		{azure.Properties{Expires: &at, NotBefore: &at, ContentType: "text/plain", Tags: map[string]string{"team": "team00"}},
			plain + "\nIt is switched off, so nothing can read it.\nIt is valid from 4 March 2027 at 15:06.\nIt expires on 4 March 2027 at 15:06."},
		{azure.Properties{Enabled: true, ContentType: "text/html"}, plain + "\nIts content type is \"text/html\".\nIts tags change."},
		{azure.Properties{Enabled: true, Tags: map[string]string{"team": "team00"}}, plain + "\nIt no longer has a content type."},
	} {
		f := signedIn(t)
		made, err := f.SaveSecret(t.Context(), "payments-prod", "api-key-00", "x", &saw, tt.to)
		if err != nil {
			t.Fatal(err)
		}
		if got := f.questions[0].Text; got != tt.want {
			t.Errorf("asked %q, want %q", got, tt.want)
		}
		if made.Enabled != tt.to.Enabled || (made.Expires == nil) != (tt.to.Expires == nil) || (made.NotBefore == nil) != (tt.to.NotBefore == nil) {
			t.Errorf("saved %+v, want %+v", made, tt.to)
		}
		if made.ContentType != tt.to.ContentType || !maps.Equal(made.Tags, tt.to.Tags) {
			t.Errorf("saved %q and %v, want %+v", made.ContentType, made.Tags, tt.to)
		}
	}
}

// A new secret has no tags that could change, so the question says how many it
// gets.
func TestQuestionAboutANewSecretWithTags(t *testing.T) {
	f := signedIn(t)
	to := azure.Properties{Enabled: true, Tags: map[string]string{"team": "team00", "env": "prod"}}
	if _, err := f.SaveSecret(t.Context(), "payments-prod", "brand-new", "x", nil, to); err != nil {
		t.Fatal(err)
	}
	if got, want := f.questions[0].Text, "In payments-prod, with a value of 1 character.\nIt gets 2 tags."; got != want {
		t.Errorf("asked %q, want %q", got, want)
	}
}

// Somebody else can have changed the secret since the window was told about it.
func TestSaveSecretKeepsWhatOthersChange(t *testing.T) {
	f := signedIn(t)
	saw := azure.Properties{Enabled: true, ContentType: "text/plain", Tags: map[string]string{"team": "team00"}}
	f.azure.Change(func() {
		v := f.vaults[0].Secrets[0].Versions[1]
		v.ContentType, v.Tags = "application/json", map[string]string{"team": "team00", "owner": "ada"}
	})
	made, err := f.SaveSecret(t.Context(), "payments-prod", "api-key-00", "x", &saw, saw)
	if err != nil || made.ContentType != "application/json" || made.Tags["owner"] != "ada" {
		t.Errorf("got %+v, %v", made, err)
	}
	to := saw
	to.Tags = map[string]string{"team": "payments"}
	changed, err := f.SaveProperties(t.Context(), "payments-prod", "api-key-00", made.Version, saw, to)
	if err != nil || changed.ContentType != "application/json" || changed.Tags["owner"] != "ada" || changed.Tags["team"] != "payments" {
		t.Errorf("got %+v, %v", changed, err)
	}
}

// What belongs to a certificate is Azure's to look after. Strongroom leaves it
// out when it changes several secrets, and it does so with one: no new
// version, no other properties, no switch, no older version and no deletion.
// The page offers none of them for such a secret, but Go does not count on
// the page. Nobody is asked about what does not happen.
func TestTheSecretOfACertificateStaysAsItIs(t *testing.T) {
	const vault, name = "payments-prod", "web"
	on := azure.Properties{Enabled: true, ContentType: "application/x-pkcs12"}
	for what, change := range map[string]func(f *fixture, version string) (bool, error){
		"a new version": func(f *fixture, _ string) (bool, error) {
			i, err := f.SaveSecret(t.Context(), vault, name, "hunter2", &on, on)
			return i != nil, err
		},
		"other properties": func(f *fixture, version string) (bool, error) {
			i, err := f.SaveProperties(t.Context(), vault, name, version, on, azure.Properties{Enabled: true, ContentType: "text/plain"})
			return i != nil, err
		},
		"a switch": func(f *fixture, version string) (bool, error) {
			i, err := f.SaveProperties(t.Context(), vault, name, version, on, azure.Properties{ContentType: on.ContentType})
			return i != nil, err
		},
		"an older version": func(f *fixture, version string) (bool, error) {
			i, err := f.MakeCurrent(t.Context(), vault, name, version)
			return i != nil, err
		},
		"a deletion": func(f *fixture, _ string) (bool, error) { return f.DeleteSecret(t.Context(), vault, name) },
	} {
		t.Run(what, func(t *testing.T) {
			f := certified(t)
			versions, err := f.Versions(t.Context(), vault, azure.Secret, name)
			if err != nil || len(versions) != 1 || !versions[0].Managed {
				t.Fatalf("got %+v, %v", versions, err)
			}
			if done, err := change(f, versions[0].Version); done || reason(err) != azure.Other || !strings.Contains(err.Error(), "web belongs to a certificate") {
				t.Errorf("got %v, %v", done, err)
			}
			if len(f.questions) != 0 || len(f.changes()) != 0 {
				t.Errorf("asked %+v and sent %v", f.questions, f.changes())
			}
			if now, err := f.Versions(t.Context(), vault, azure.Secret, name); err != nil || len(now) != 1 || now[0].Version != versions[0].Version || !now[0].Enabled || now[0].ContentType != on.ContentType {
				t.Errorf("it has %+v by now, %v", now, err)
			}
		})
	}
}

func TestQuestionsSayWhatChanges(t *testing.T) {
	at := time.Date(2027, 3, 4, 15, 6, 0, 0, time.Local)
	later := at.AddDate(1, 0, 0)
	for _, tt := range []struct {
		from, to azure.Properties
		want     string
	}{
		{azure.Properties{Enabled: true}, azure.Properties{Enabled: true}, ""},
		{azure.Properties{Enabled: true}, azure.Properties{}, "It is switched off, so nothing can read it."},
		{azure.Properties{}, azure.Properties{Enabled: true}, "It is switched on."},
		{azure.Properties{}, azure.Properties{Expires: &at}, "It expires on 4 March 2027 at 15:06."},
		{azure.Properties{Expires: &at}, azure.Properties{Expires: &later}, "It expires on 4 March 2028 at 15:06."},
		{azure.Properties{Expires: &at}, azure.Properties{Expires: new(at.UTC())}, ""},
		{azure.Properties{Expires: &at}, azure.Properties{}, "It no longer expires."},
		{azure.Properties{}, azure.Properties{NotBefore: &at}, "It is valid from 4 March 2027 at 15:06."},
		{azure.Properties{NotBefore: &at}, azure.Properties{}, "It no longer has a start date."},
		{azure.Properties{}, azure.Properties{ContentType: "text/plain"}, `Its content type is "text/plain".`},
		{azure.Properties{ContentType: "text/plain"}, azure.Properties{}, "It no longer has a content type."},
		{azure.Properties{}, azure.Properties{Tags: map[string]string{"a": "b"}}, "It gets 1 tag."},
		{azure.Properties{}, azure.Properties{Tags: map[string]string{"a": "b", "c": "d"}}, "It gets 2 tags."},
		{azure.Properties{Tags: map[string]string{"a": "b"}}, azure.Properties{Tags: map[string]string{"a": "c"}}, "Its tags change."},
		{azure.Properties{Tags: map[string]string{"a": "b"}}, azure.Properties{}, "Its tags change."},
		{azure.Properties{Tags: map[string]string{}}, azure.Properties{}, ""},
		{azure.Properties{Enabled: true, Expires: &at}, azure.Properties{}, "It is switched off, so nothing can read it.\nIt no longer expires."},
	} {
		if got := describe(tt.from, tt.to); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}

// A proxy can pass a change on and answer with a page of its own. The window
// hears that the change may have been made, and who has answered, because that
// is what the user can do something about.
func TestAChangeThatSomethingElseAnswers(t *testing.T) {
	f := signedIn(t)
	page := func(method string) {
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != method || r.Host != "payments-prod.vault.azure.net" || r.Header.Get("Authorization") == "" {
				return false
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>hunter2</html>"))
			return true
		}
	}
	page(http.MethodPut)
	_, err := f.SaveSecret(t.Context(), "payments-prod", "new", "hunter2", nil, azure.Properties{Enabled: true})
	if got := (failure{}); !errors.As(err, &got) || got.Reason != azure.Unsure || !got.Intercepted || strings.Contains(got.Message, "hunter2") {
		t.Errorf("got %+v", got.Problem)
	}
	// Nothing can have changed for somebody who only looks.
	page(http.MethodGet)
	_, err = f.Items(t.Context(), "payments-prod", azure.Secret, "")
	if got := (failure{}); !errors.As(err, &got) || got.Reason != azure.Intercepted || got.Intercepted {
		t.Errorf("got %+v", got.Problem)
	}
}

// Azure can refuse a change for its token, and want a new sign-in before it
// takes the change. The window hears that, with the way to sign in that it gets
// for anything that is read, and not that the change may have been made.
func TestAChangeThatAzureWantsANewSignInFor(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *fixture) error{
		"access": func(t *testing.T, f *fixture) error {
			_, err := f.GrantAccess(t.Context(), "payments-prod")
			return err
		},
		"a role": func(t *testing.T, f *fixture) error {
			_, err := f.ActivateRole(t.Context(), "payments-prod", f.offered(t, "payments-prod")[0].Handle, 60, "on call")
			return err
		},
		"an access policy": func(t *testing.T, f *fixture) error {
			_, err := f.AllowMe(t.Context(), "payments-dev", []azure.Want{{Kind: azure.Secret, Level: azure.Read}})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := signedIn(t)
			e := role(fakeazure.SecretsUser, inGroup)
			f.eligible(e)
			f.azure.Change(func() {
				f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method != http.MethodPut {
						return false
					}
					f.login.mu.Lock()
					f.login.needs[string(home)] = true
					f.login.mu.Unlock()
					w.Header().Set("WWW-Authenticate", `Bearer realm="", error="insufficient_claims", claims="eyJhY2Nlc3NfdG9rZW4iOnsiYWNycyI6eyJlc3NlbnRpYWwiOnRydWUsInZhbHVlIjoiYzEifX19"`)
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"error":{"code":"InvalidAuthenticationToken","message":"The token does not say enough."}}`))
					return true
				}
			})
			p := problem(t, change(t, f))
			if p.Reason != azure.SignIn || p.SignIn == "" || p.Message != "Azure wants to check that it is still you" {
				t.Fatalf("got %+v", p)
			}
			if sent := f.changes(); len(sent) != 1 || len(f.questions) != 1 || len(f.vaults[0].Roles) != 0 || e.For != 0 || len(f.vaults[1].Policies) != 0 {
				t.Errorf("sent %v after asking %+v", sent, f.questions)
			}
			// That sign-in asks for what Azure wanted, and the change can be made after it.
			f.azure.Change(func() { f.azure.Intercept = nil })
			if s, err := f.SignIn(t.Context(), p.SignIn); err != nil || s.Tenant != home {
				t.Fatalf("got %+v, %v", s, err)
			}
			if got := f.login.asked[0]; !strings.Contains(got.Claims, `"acrs"`) || got.TenantID != string(home) || len(got.Scopes) != 1 || got.Scopes[0] != "https://management.core.windows.net//.default" {
				t.Errorf("asked for %+v", got)
			}
			if err := change(t, f); err != nil || len(f.questions) != 2 || len(f.vaults[0].Roles) == 0 && e.For == 0 && len(f.vaults[1].Policies) == 0 {
				t.Errorf("after signing in: %v, after asking %+v", err, f.questions)
			}
		})
	}
}

// The page could name any address, so the vault is asked.
func TestAllowAddressAsksTheVault(t *testing.T) {
	f := signedIn(t)
	// It may let the user in by now.
	if ok, err := f.AllowAddress(t.Context(), "payments-prod"); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	f.azure.Change(func() { f.vaults[0].Refuse = fakeazure.PrivateOnly })
	if ok, err := f.AllowAddress(t.Context(), "payments-prod"); ok || reason(err) != azure.PrivateOnly {
		t.Errorf("got %v, %v", ok, err)
	}
	// No rule is possible for some addresses, so there is nothing to ask.
	f.azure.Change(func() {
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Host != "payments-prod.vault.azure.net" || r.Header.Get("Authorization") == "" {
				return false
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"Forbidden","message":"Client address is not authorized.\nClient address: 10.0.0.1","innererror":{"code":"ForbiddenByFirewall"}}}`))
			return true
		}
	})
	if ok, err := f.AllowAddress(t.Context(), "payments-prod"); ok || err == nil || !strings.Contains(err.Error(), "10.0.0.1") {
		t.Errorf("got %v, %v", ok, err)
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}
}

// The address that a rule is for is the one that the vault names in its no.
// An answer without the code of an error is not the vault's, whatever it looks
// like, so an address in it is anybody's: the window hears of none, nobody is
// asked about one, and no rule for it is sent.
func TestAnAddressThatTheVaultDidNotNameGetsNoRule(t *testing.T) {
	f := signedIn(t)
	f.azure.Change(func() {
		f.vaults[0].Network = map[string]any{"defaultAction": "Deny", "ipRules": []any{}}
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Host != "payments-prod.vault.azure.net" || r.Header.Get("Authorization") == "" {
				return false
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"message":"PROXY-7 says no. Client address: 198.51.100.66"}}`))
			return true
		}
	})
	const says = "something on the way, such as a proxy, answered 403 Forbidden"
	_, err := f.Items(t.Context(), "payments-prod", azure.Secret, "")
	if got := (failure{}); !errors.As(err, &got) || got.Reason != azure.Other || got.Message != says || got.Address != "" || got.Public {
		t.Errorf("the window gets %+v", got.Problem)
	}
	ok, err := f.AllowAddress(t.Context(), "payments-prod")
	if got := (failure{}); ok || !errors.As(err, &got) || got.Reason != azure.Other || got.Message != says || got.Address != "" {
		t.Errorf("got %v and %+v", ok, got.Problem)
	}
	if len(f.questions) != 0 || len(f.changes()) != 0 {
		t.Errorf("asked %+v, sent %v", f.questions, f.changes())
	}
}

// A firewall goes to Azure as a whole, made from the rules that it had a
// moment before. Without a clear answer nobody knows what it has, and a second
// try is made from what Azure says is there by then, which can be out of date.
// The window's words for a change without a clear answer say that trying again
// is safe, so it has to know that this one was a firewall: Go names the
// address then, and only then.
func TestARuleWithoutAClearAnswerNamesItsAddress(t *testing.T) {
	for name, tt := range map[string]struct {
		answer  func(http.ResponseWriter, *fakeazure.Vault)
		want    azure.Reason
		address string
	}{
		"no clear answer": {func(w http.ResponseWriter, _ *fakeazure.Vault) { w.WriteHeader(http.StatusBadGateway) }, azure.Unsure, fakeazure.Address},
		"a yes that lacks the rule": {func(w http.ResponseWriter, v *fakeazure.Vault) {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": v.ID(), "properties": map[string]any{"networkAcls": map[string]any{"defaultAction": "Deny", "ipRules": []any{}}}})
		}, azure.Unsure, fakeazure.Address},
		"a no": {func(w http.ResponseWriter, _ *fakeazure.Vault) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"Conflict","message":"not now"}}`))
		}, azure.Other, ""},
	} {
		f := signedIn(t)
		sent := 0
		f.azure.Change(func() {
			f.vaults[0].Refuse, f.vaults[0].Network = fakeazure.Firewall, map[string]any{"defaultAction": "Deny"}
			f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodPatch {
					return false
				}
				sent++
				tt.answer(w, f.vaults[0])
				return true
			}
		})
		ok, err := f.AllowAddress(t.Context(), "payments-prod")
		if got := (failure{}); ok || !errors.As(err, &got) || got.Reason != tt.want || got.Address != tt.address || got.Public != (tt.address != "") || sent != 1 {
			t.Errorf("%s: got %v and %+v after %d changes", name, ok, got.Problem, sent)
		}
	}
}

// The window only offers a rule for an address that a firewall can take.
func TestTheWindowKnowsWhichAddressesWork(t *testing.T) {
	f := signedIn(t)
	f.azure.Change(func() { f.vaults[0].Refuse = fakeazure.Firewall })
	_, err := f.Items(t.Context(), "payments-prod", azure.Secret, "")
	if got := (failure{}); !errors.As(err, &got) || got.Address != fakeazure.Address || !got.Public {
		t.Errorf("got %+v", got.Problem)
	}
}

// certified has a certificate with its private key in the first vault.
func certified(t *testing.T) *fixture {
	t.Helper()
	f := signedIn(t)
	f.vaults[0].Certificates = nil
	f.vaults[0].AddCertificate("web", "web", time.Unix(1, 0), time.Unix(2, 0))
	return f
}

func TestExportPublicParts(t *testing.T) {
	f := certified(t)
	for name, tt := range map[string]struct {
		export func() (*Exported, error)
		file   string
		want   string
	}{
		"key":         {func() (*Exported, error) { return f.ExportKey(t.Context(), "payments-prod", "signing", "") }, "signing.pem", "-----BEGIN PUBLIC KEY-----\n"},
		"certificate": {func() (*Exported, error) { return f.ExportCertificate(t.Context(), "payments-prod", "web", "", false) }, "web.crt", "-----BEGIN CERTIFICATE-----\n"},
	} {
		f.saves = nil
		got, err := tt.export()
		if err != nil || got == nil || *got != (Exported{File: tt.file}) {
			t.Fatalf("%s: got %+v, %v", name, got, err)
		}
		if len(f.saves) != 1 || f.saves[0] != tt.file {
			t.Errorf("%s: suggested %v", name, f.saves)
		}
		path := filepath.Join(f.folder, tt.file)
		if b, err := os.ReadFile(path); err != nil || !strings.HasPrefix(string(b), tt.want) || strings.Contains(string(b), "PRIVATE") {
			t.Errorf("%s: got %q, %v", name, b, err)
		}
		onlyForTheUser(t, path)
	}
	if f.board.text != "" {
		t.Errorf("the clipboard has %q", f.board.text)
	}
}

func onlyForTheUser(t *testing.T, path string) {
	t.Helper()
	if i, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && i.Mode().Perm() != 0o600 {
		t.Errorf("got %v, %v", i.Mode(), err)
	}
}

func TestAKeyWithoutAPublicPart(t *testing.T) {
	f := signedIn(t)
	f.azure.Change(func() {
		f.azure.Intercept = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") == "" || !strings.HasPrefix(r.URL.Path, "/keys/") {
				return false
			}
			_, _ = w.Write([]byte(`{"key":{"kid":"https://payments-prod.vault.azure.net/keys/signing/` + versionA + `","kty":"oct-HSM"},"attributes":{"enabled":true}}`))
			return true
		}
	})
	if got, err := f.ExportKey(t.Context(), "payments-prod", "signing", ""); got != nil || err == nil || len(f.saves) != 0 {
		t.Errorf("got %v, %v, asked for a place for %v", got, err, f.saves)
	}
}

func TestExportPrivateCertificate(t *testing.T) {
	f := certified(t)
	path := filepath.Join(f.folder, "web.pfx")
	// Others can read the file that is there.
	if err := os.WriteFile(path, []byte(strings.Repeat("old", 10000)), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := f.ExportCertificate(t.Context(), "payments-prod", "web", "", true)
	if err != nil || got == nil || *got != (Exported{File: "web.pfx", Seconds: 30}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	onlyForTheUser(t, path)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	password := f.board.text
	if _, cert, _, err := pkcs12.DecodeChain(raw, password); err != nil || cert.Subject.CommonName != "web" {
		t.Errorf("the file does not open with %q: %v", password, err)
	}
	if strings.Contains(string(raw), password) || strings.Contains(string(raw), "PRIVATE KEY") {
		t.Error("the file gives away what it should protect")
	}

	// 30 seconds are short, so the password can be had again.
	if err := f.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	if seconds, err := f.CopyPassword(); err != nil || seconds != 30 || f.board.text != password {
		t.Errorf("got %d, %v", seconds, err)
	}
	if err := f.ClearClipboard(); err != nil {
		t.Fatal(err)
	}
	f.SignOut(t.Context())
	if _, err := f.UseCLI(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CopyPassword(); err == nil || f.board.text != "" {
		t.Error("the password outlived the session")
	}
}

// What is there already may belong to somebody else, who can read it, or lead to
// another file. So nothing is written into it.
func TestExportsReplaceFiles(t *testing.T) {
	f := certified(t)
	path, other := filepath.Join(f.folder, "web.pfx"), filepath.Join(f.folder, "other")
	if err := os.WriteFile(other, []byte("theirs"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, lead := range map[string]func(from, to string) error{"another name of a file": os.Link, "a link": os.Symlink} {
		if err := lead(other, path); err != nil {
			t.Logf("no %s here: %v", name, err) // Windows may not allow it
			continue
		}
		if got, err := f.ExportCertificate(t.Context(), "payments-prod", "web", "", true); err != nil || got == nil {
			t.Fatalf("%s: got %+v, %v", name, got, err)
		}
		if b, err := os.ReadFile(other); string(b) != "theirs" {
			t.Errorf("%s: wrote %d bytes into the other file, %v", name, len(b), err)
		}
		if i, err := os.Lstat(path); err != nil || !i.Mode().IsRegular() {
			t.Errorf("%s: got %v, %v", name, i, err)
		}
		onlyForTheUser(t, path)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(f.ClearClipboard(), os.MkdirAll(filepath.Join(path, "full"), 0o700)); err != nil {
		t.Fatal(err)
	}
	if got, err := f.ExportCertificate(t.Context(), "payments-prod", "web", "", true); got != nil || err == nil || f.board.text != "" {
		t.Errorf("what cannot be replaced: got %+v, %v", got, err)
	}
}

func TestExportsThatDoNotHappen(t *testing.T) {
	path := func(f *fixture) string { return filepath.Join(f.folder, "web.pfx") }
	for name, setup := range map[string]func(*fixture){
		"cancelled":     func(f *fixture) { f.choose = func(string) (string, error) { return "", nil } },
		"no dialog":     func(f *fixture) { f.choose = func(string) (string, error) { return "", errors.New("broken") } },
		"nobody to ask": func(f *fixture) { f.o.SavePath = nil },
		"a place that is no use": func(f *fixture) {
			f.choose = func(string) (string, error) { return filepath.Join(f.folder, "no", "such", "folder"), nil }
		},
		"signed out by then": func(f *fixture) {
			f.choose = func(string) (string, error) { f.SignOut(context.Background()); return path(f), nil }
		},
		"in another tenant by then": func(f *fixture) {
			f.choose = func(string) (string, error) {
				_, _ = f.SwitchTenant(context.Background(), string(other))
				return path(f), nil
			}
		},
		"given up by then": func(f *fixture) {
			f.choose = func(string) (string, error) { f.giveUp(); return path(f), nil }
		},
		"no password on the clipboard": func(f *fixture) { f.board.broken = true },
		"a key that stays inside": func(f *fixture) {
			f.vaults[0].Certificates[0].Versions[0].Locked, f.vaults[0].Secrets[len(f.vaults[0].Secrets)-1].Versions[0].Value = true, "x"
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := certified(t)
			setup(f)
			ctx, cancel := context.WithCancel(t.Context())
			f.giveUp = cancel
			got, err := f.ExportCertificate(ctx, "payments-prod", "web", "", true)
			if got != nil {
				t.Errorf("got %+v", got)
			}
			if silent := name == "cancelled" || name == "nobody to ask" || strings.HasSuffix(name, "by then"); silent != (err == nil) {
				t.Errorf("got %v", err)
			} else if !silent {
				problem(t, err) // fit for the window
			}
			if entries, _ := os.ReadDir(f.folder); len(entries) != 0 {
				t.Errorf("left %v", entries)
			}
			if f.board.text != "" {
				t.Errorf("the clipboard has %q", f.board.text)
			}
			f.board.broken = false
			if _, err := f.CopyPassword(); err == nil {
				t.Error("there is a password for a file that does not exist")
			}
			if name == "a key that stays inside" && len(f.saves) != 0 {
				t.Error("asked for a place before it was clear that there is something to save")
			}
		})
	}
}

// Nobody can search, list or read anything that needs a vault once signed out.
func TestChangesNeedASession(t *testing.T) {
	f := start(t, "")
	for name, err := range f.visits(t, "payments-prod") {
		if reason(err) != azure.SignIn {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := f.AllowVault(t.Context(), "payments-prod"); reason(err) != azure.SignIn {
		t.Errorf("got %v", err)
	}
	if _, err := f.FindItems("payments-prod", "", search.Options{}); reason(err) != azure.SignIn {
		t.Errorf("got %v", err)
	}
	if !reflect.DeepEqual(f.questions, []Question(nil)) {
		t.Errorf("asked %+v", f.questions)
	}
}

// leaving runs then when a change of one path leaves, before Azure has it.
type leaving struct {
	http.RoundTripper
	path string
	then func()
}

func (l leaving) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet && r.URL.Path == l.path {
		l.then()
	}
	return l.RoundTripper.RoundTrip(r)
}

// A name that is taken gets no new version from a new secret or a new key.
// A second one that is asked about while the first is on its way would find
// the name free as well, and the thing would get two versions. A second new
// version of a secret would be made of the secret as it was before the first.
// So Go refuses the second one from before the question of the first until
// its answer, as it does for a certificate: it asks nobody, sends nothing and
// says what is on its way. Once the first has ended, whatever came of it, the
// next try is about what is there now.
func TestOneSaveOfASecretAndOneNewKeyOfANameAtATime(t *testing.T) {
	on := azure.Properties{Enabled: true}
	for what, tt := range map[string]struct {
		kind               azure.Kind
		name, path, saying string
		save               func(*fixture) (bool, error)
		versions           int
		then               azure.Reason // of the next try, if it is refused
	}{
		"a new secret": {azure.Secret, "new-one", "/secrets/new-one", "new-one is being saved", func(f *fixture) (bool, error) {
			got, err := f.SaveSecret(t.Context(), "payments-prod", "new-one", "hunter2", nil, on)
			return got != nil, err
		}, 1, azure.Exists},
		"a new version of a secret": {azure.Secret, "api-key-00", "/secrets/api-key-00", "api-key-00 is being saved", func(f *fixture) (bool, error) {
			got, err := f.SaveSecret(t.Context(), "payments-prod", "api-key-00", "hunter2", &on, on)
			return got != nil, err
		}, 3, ""},
		"a new key": {azure.Key, "new-one", "/keys/new-one/create", "the key new-one is being created", func(f *fixture) (bool, error) {
			got, err := f.CreateKey(t.Context(), "payments-prod", azure.KeySpec{Name: "new-one", Kind: "EC", Curve: "P-256"})
			return got != nil, err
		}, 1, azure.Exists},
	} {
		t.Run(what, func(t *testing.T) {
			f := start(t, "")
			sent := 0
			f.azure.Intercept = func(_ http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodGet && r.URL.Path == tt.path && r.Header.Get("Authorization") != "" {
					sent++
				}
				return false
			}
			var out atomic.Bool
			f.o.HTTP = egress.New(leaving{f.azure, tt.path, func() {
				if !out.CompareAndSwap(false, true) {
					return
				}
				if ok, err := tt.save(f); ok || err == nil || err.Error() != tt.saying+" already. Wait for what Azure says about it" || reason(err) != azure.Other {
					t.Errorf("meanwhile: got %v, %v", ok, err)
				}
				if len(f.questions) != 1 || sent != 0 {
					t.Errorf("asked %d times and sent %d for what is on its way already", len(f.questions)-1, sent)
				}
			}})
			f.Start(t.Context())
			// A no ends it as well.
			f.answer = func(Question) bool { return false }
			if ok, err := tt.save(f); ok || err != nil || sent != 0 {
				t.Fatalf("after a no: got %v, %v and sent %d", ok, err, sent)
			}
			f.answer, f.questions = nil, nil
			if ok, err := tt.save(f); !ok || err != nil || !out.Load() {
				t.Fatalf("got %v, %v", ok, err)
			}
			versions, err := f.Versions(t.Context(), "payments-prod", tt.kind, tt.name)
			if err != nil || len(versions) != tt.versions || len(f.questions) != 1 || sent != 1 {
				t.Errorf("it has %d versions, %v, after asking %d times and sending %d", len(versions), err, len(f.questions), sent)
			}
			if ok, err := tt.save(f); tt.then == "" && (!ok || err != nil) || tt.then != "" && (ok || reason(err) != tt.then) {
				t.Errorf("afterwards: got %v, %v", ok, err)
			}
		})
	}
}
