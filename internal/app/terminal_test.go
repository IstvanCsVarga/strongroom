package app

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
	"github.com/IstvanCsVarga/strongroom/internal/fakeazure"
	"github.com/IstvanCsVarga/strongroom/internal/terminal"
)

var allNames = []string{"KEY_VAULT_NAME", "AZURE_SUBSCRIPTION_ID", "AZURE_TENANT_ID"}

// The window names a vault and nothing else. What the terminal is told about
// it is what Azure has listed and where the user is signed in.
func TestOpenTerminal(t *testing.T) {
	f := signedIn(t)
	names, err := f.OpenTerminal(t.Context(), "PAYMENTS-prod")
	want := terminal.Values{Vault: "payments-prod", Subscription: "00000000-0000-0000-0000-00000000000a", Tenant: string(home)}
	if err != nil || !slices.Equal(names, allNames) || !slices.Equal(f.terminals, []terminal.Values{want}) {
		t.Errorf("got %v, %v, and a terminal for %+v", names, err, f.terminals)
	}
	// Nobody is asked, because nothing changes in Azure, and the vault itself is not asked for anything.
	if len(f.questions) != 0 || len(f.asksFor("payments-prod")) != 0 || len(f.changes()) != 0 || len(f.opened) != 0 {
		t.Errorf("asked %+v, sent %v %v, opened %v", f.questions, f.asksFor("payments-prod"), f.changes(), f.opened)
	}
}

// The subscription is the one in Azure's latest list, and the tenant is that of the session.
func TestATerminalGetsWhatAzureSays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		moved := "00000000-0000-0000-0000-00000000000c"
		f.azure.Change(func() { f.vaults[0].SubscriptionID = moved })
		if _, err := f.Vaults(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := f.OpenTerminal(t.Context(), "payments-prod"); err != nil {
			t.Fatal(err)
		}
		// The name is written as Azure spells it, however the window does.
		f.azure.Change(func() { f.vaults[1].Name = "Payments-Dev" })
		if _, err := f.Vaults(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		if _, err := f.OpenTerminal(t.Context(), "PAYMENTS-DEV"); err != nil {
			t.Fatal(err)
		}
		elsewhere := "00000000-0000-0000-0000-00000000000d"
		f.azure.Add(&fakeazure.Vault{Name: "fabrikam-web", Tenant: string(other), SubscriptionID: elsewhere, ResourceGroup: "rg", Location: "westeurope"})
		if s, err := f.SwitchTenant(t.Context(), string(other)); err != nil || s.Tenant != other {
			t.Fatalf("got %+v, %v", s, err)
		}
		time.Sleep(time.Second)
		if _, err := f.OpenTerminal(t.Context(), "fabrikam-web"); err != nil {
			t.Fatal(err)
		}
		want := []terminal.Values{
			{Vault: "payments-prod", Subscription: moved, Tenant: string(home)},
			{Vault: "Payments-Dev", Subscription: "00000000-0000-0000-0000-00000000000b", Tenant: string(home)},
			{Vault: "fabrikam-web", Subscription: elsewhere, Tenant: string(other)},
		}
		if !slices.Equal(f.terminals, want) {
			t.Errorf("got  %+v\nwant %+v", f.terminals, want)
		}
	})
}

// Azure does not say where a vault is that it does not list.
func TestATerminalForAVaultThatAzureDoesNotList(t *testing.T) {
	f := signedIn(t)
	f.azure.Add(&fakeazure.Vault{Name: "build-agents", Unlisted: true, SubscriptionID: "00000000-0000-0000-0000-00000000000e"})
	if _, err := f.OpenTerminal(t.Context(), "build-agents"); err == nil || len(f.terminals) != 0 {
		t.Errorf("a vault that nobody has opened: got %v, and a terminal for %+v", err, f.terminals)
	}
	if ok, err := f.AllowVault(t.Context(), "Build-Agents"); !ok || err != nil {
		t.Fatalf("got %v, %v", ok, err)
	}
	names, err := f.OpenTerminal(t.Context(), "Build-Agents")
	want := terminal.Values{Vault: "build-agents", Tenant: string(home)}
	if err != nil || !slices.Equal(names, []string{"KEY_VAULT_NAME", "AZURE_TENANT_ID"}) || !slices.Equal(f.terminals, []terminal.Values{want}) {
		t.Errorf("got %v, %v, and a terminal for %+v", names, err, f.terminals)
	}
}

// The window cannot have a terminal opened for what is no vault of the user's.
func TestATerminalNeedsAVault(t *testing.T) {
	f := signedIn(t)
	for _, vault := range []string{"", "ab", "evil.example/", "x y", "$(id)", "pay'ments", "payments-prod\n", "payments-prod; id", "unknown-vault"} {
		names, err := f.OpenTerminal(t.Context(), vault)
		if names != nil || reason(err) != azure.Other || len(f.terminals) != 0 {
			t.Errorf("%q: got %v, %v, and a terminal for %+v", vault, names, err, f.terminals)
		}
	}
	if len(f.questions) != 0 {
		t.Errorf("asked %+v", f.questions)
	}
	f.SignOut(t.Context())
	if _, err := f.OpenTerminal(t.Context(), "payments-prod"); reason(err) != azure.SignIn || len(f.terminals) != 0 {
		t.Errorf("signed out: got %v, and a terminal for %+v", err, f.terminals)
	}
}

// A terminal that does not start for a reason of this computer is not Azure
// being out of reach, and the window is not told to check the connection.
func TestATerminalThatFailsIsNotTheNetwork(t *testing.T) {
	for name, err := range map[string]error{
		"no room for the script":     fmt.Errorf("could not make a folder for the terminal's script: %w", syscall.ENOSPC),
		"a program that may not run": fmt.Errorf("could not open a terminal with kitty: %w", syscall.EACCES),
		"a program that is gone":     fmt.Errorf("could not open a terminal with kitty: %w", &os.PathError{Op: "fork/exec", Path: "/usr/bin/kitty", Err: syscall.ENOENT}),
		"a program that ends badly":  fmt.Errorf("could not open a terminal with open: %w", errors.New("exit status 1")),
	} {
		f := signedIn(t)
		f.noTerminal = err
		if _, got := f.OpenTerminal(t.Context(), "payments-prod"); reason(got) != azure.Other || got.Error() != err.Error() {
			t.Errorf("%s: the window is told %q, %v", name, reason(got), got)
		}
	}
}

// A page that has gone wrong asks again and again. It gets one terminal in a
// second.
func TestOneTerminalASecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		ask := func() error {
			_, err := f.OpenTerminal(t.Context(), "payments-prod")
			return err
		}
		if err := ask(); err != nil {
			t.Fatal(err)
		}
		for _, wait := range []time.Duration{0, 999 * time.Millisecond} {
			time.Sleep(wait)
			if err := ask(); reason(err) != azure.Other || !strings.Contains(err.Error(), "second") || len(f.terminals) != 1 {
				t.Errorf("after %v: got %v, and %d terminals", wait, err, len(f.terminals))
			}
		}
		time.Sleep(time.Millisecond)
		if err := ask(); err != nil || len(f.terminals) != 2 {
			t.Errorf("after a second: got %v, and %d terminals", err, len(f.terminals))
		}
		// One that did not start counts as well: it has run a program all the same.
		time.Sleep(time.Second)
		f.noTerminal = errors.New("there is no terminal")
		if err := ask(); reason(err) != azure.Other || !strings.Contains(err.Error(), "there is no terminal") {
			t.Errorf("got %v", err)
		}
		f.noTerminal = nil
		if err := ask(); err == nil || len(f.terminals) != 3 {
			t.Errorf("right after one that did not start: got %v, and %d terminals", err, len(f.terminals))
		}
	})
}

// A call that opens no terminal because Azure's list of vaults did not come
// is not counted as one: no program has run for it. So a terminal opens as
// soon as the list has come, and not a second after that call.
func TestACallWithoutAListIsNotCountedAsATerminal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := start(t, `{"opened":["payments-prod"]}`)
		if s := f.Start(t.Context()); !s.SignedIn {
			t.Fatalf("not signed in: %+v", s)
		}
		f.lists(func(n int, w http.ResponseWriter) {
			if n == 1 {
				noList(w)
				return
			}
			listOf(w, "payments-prod")
		})
		if _, err := f.OpenTerminal(t.Context(), "payments-prod"); err == nil || len(f.terminals) != 0 {
			t.Fatalf("without a list: got %v, and a terminal for %+v", err, f.terminals)
		}
		if _, err := f.OpenTerminal(t.Context(), "payments-prod"); err != nil || len(f.terminals) != 1 {
			t.Errorf("right after that, with a list: got %v, and %d terminals", err, len(f.terminals))
		}
	})
}

// And five in a minute, for all vaults together. Whoever asks for more is
// told how long to wait.
func TestFiveTerminalsAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		vaults := []string{"payments-prod", "payments-dev"}
		ask := func(vault string) error {
			_, err := f.OpenTerminal(t.Context(), vault)
			return err
		}
		for i := range 5 {
			if err := ask(vaults[i%2]); err != nil {
				t.Fatalf("number %d: %v", i+1, err)
			}
			time.Sleep(time.Second)
		}
		// The first one opened five seconds ago.
		for _, tt := range []struct {
			after time.Duration
			says  string
		}{
			{0, "wait 55 seconds and"},
			{53*time.Second + 500*time.Millisecond, "wait 2 seconds and"},
			{time.Second, "wait 1 second and"},
			{499 * time.Millisecond, "wait 1 second and"},
		} {
			time.Sleep(tt.after)
			for _, vault := range vaults {
				if err := ask(vault); reason(err) != azure.Other || !strings.Contains(err.Error(), tt.says) || len(f.terminals) != 5 {
					t.Errorf("%s, %v later: got %v, and %d terminals, want something about %q", vault, tt.after, err, len(f.terminals), tt.says)
				}
			}
		}
		time.Sleep(time.Millisecond)
		if err := ask("payments-dev"); err != nil || len(f.terminals) != 6 {
			t.Errorf("a minute after the first: got %v, and %d terminals", err, len(f.terminals))
		}
		// The second one opened a second after the first.
		if err := ask("payments-prod"); err == nil || len(f.terminals) != 6 {
			t.Errorf("right after: got %v, and %d terminals", err, len(f.terminals))
		}
		time.Sleep(time.Second)
		if err := ask("payments-prod"); err != nil || len(f.terminals) != 7 {
			t.Errorf("a minute after the second: got %v, and %d terminals", err, len(f.terminals))
		}
	})
	// A page that asks ten times a second, for a minute.
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		for i := range 600 {
			_, _ = f.OpenTerminal(t.Context(), []string{"payments-prod", "payments-dev"}[i%2])
			time.Sleep(100 * time.Millisecond)
		}
		if len(f.terminals) != 5 {
			t.Errorf("%d terminals in a minute of asking", len(f.terminals))
		}
	})
}

// The count is kept under a lock: of many that ask at the same moment, one
// gets a terminal.
func TestManyAtOnceAreOneTerminal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := signedIn(t)
		if _, err := f.Vaults(t.Context()); err != nil {
			t.Fatal(err)
		}
		var all sync.WaitGroup
		var refused atomic.Int32
		for i := range 50 {
			all.Go(func() {
				if _, err := f.OpenTerminal(t.Context(), []string{"payments-prod", "payments-dev"}[i%2]); reason(err) == azure.Other {
					refused.Add(1)
				}
			})
		}
		all.Wait()
		if len(f.terminals) != 1 || refused.Load() != 49 {
			t.Errorf("%d terminals, and %d were refused", len(f.terminals), refused.Load())
		}
	})
}
