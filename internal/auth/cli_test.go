package auth

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

// tokenJSON is what az prints.
func tokenJSON(token string, lifetime time.Duration) string {
	return fmt.Sprintf(`{"accessToken":%q,"expiresOn":"ignored","expires_on":%d}`, token, time.Now().Add(lifetime).Unix())
}

// An az that was there when the session began can be gone when the next token
// is wanted: taken away, or in the middle of an update. That is the Azure CLI
// not being installed, which the window has an answer to. The system's words
// about a file are not, and they name the folder that az was in.
func TestAnAzThatIsGoneIsNoCLI(t *testing.T) {
	name := "az"
	if runtime.GOOS == "windows" {
		name = "az.cmd" // as it is found there
	}
	dir := t.TempDir()
	_, err := cli{filepath.Join(dir, name), dir}.run(t.Context(), "account", "get-access-token")
	if !errors.Is(err, ErrNoCLI) || strings.Contains(err.Error(), dir) {
		t.Errorf("got %v, want %v", err, ErrNoCLI)
	}
}

func TestCLITokensAreReused(t *testing.T) {
	var runs []string
	lifetime := time.Hour
	c := &cliCredential{run: func(_ context.Context, args ...string) ([]byte, error) {
		runs = append(runs, strings.Join(args, " "))
		return []byte(tokenJSON("t", lifetime)), nil
	}}
	get := func(tenant TenantID, scope string) {
		t.Helper()
		if _, err := c.GetToken(t.Context(), policy.TokenRequestOptions{TenantID: string(tenant), Scopes: []string{scope}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []struct {
		what   string
		tenant TenantID
		scope  string
		runs   int
	}{
		{"first use", contoso, vaultScope, 1},
		{"same again", contoso, vaultScope, 1},
		{"other scope", contoso, armScope, 2},
		{"other tenant", fabrikam, vaultScope, 3},
		{"the first tenant is still cached", contoso, armScope, 3},
	} {
		if get(s.tenant, s.scope); len(runs) != s.runs {
			t.Fatalf("%s: az ran %d times, want %d", s.what, len(runs), s.runs)
		}
	}
	if want := "account get-access-token --output json --resource https://vault.azure.net --tenant " + string(contoso); runs[0] != want {
		t.Errorf("ran az %s\nwant   az %s", runs[0], want)
	}

	lifetime = 2 * time.Minute
	get(contoso, "short/.default")
	get(contoso, "short/.default")
	if len(runs) != 5 {
		t.Error("reused a token that is about to expire")
	}
}

// az can take long, for example when a tenant does not answer.
func TestCLITokensDoNotHoldEachOtherUp(t *testing.T) {
	var runs atomic.Int32
	release := make(chan struct{})
	c := &cliCredential{run: func(_ context.Context, args ...string) ([]byte, error) {
		runs.Add(1)
		if slices.Contains(args, string(fabrikam)) {
			<-release
		}
		return []byte(tokenJSON("t", time.Hour)), nil
	}}
	slow := policy.TokenRequestOptions{TenantID: string(fabrikam), Scopes: []string{armScope}}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, err := c.GetToken(t.Context(), slow); err != nil {
				t.Error(err)
			}
		})
	}
	for runs.Load() == 0 {
		time.Sleep(time.Millisecond)
	}

	quick := make(chan error, 1)
	go func() {
		_, err := c.GetToken(t.Context(), policy.TokenRequestOptions{TenantID: string(contoso), Scopes: []string{armScope}})
		quick <- err
	}()
	select {
	case err := <-quick:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("one tenant waits for another")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	impatient := make(chan error, 1)
	go func() { _, err := c.GetToken(ctx, slow); impatient <- err }()
	select {
	case err := <-impatient:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("got %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("cannot give up while az is running for someone else")
	}

	close(release)
	wg.Wait()
	if n := runs.Load(); n != 2 {
		t.Errorf("az ran %d times for 2 tokens", n)
	}
}

// Azure sends a claims challenge when it refuses a token, for example because
// the user has to do MFA first. az cannot answer one without the user.
func TestCLIClaimsChallenge(t *testing.T) {
	runs := 0
	c := &cliCredential{run: func(context.Context, ...string) ([]byte, error) {
		runs++
		return []byte(tokenJSON("t", time.Hour)), nil
	}}
	o := policy.TokenRequestOptions{TenantID: string(contoso), Scopes: []string{armScope}}
	if _, err := c.GetToken(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	challenged := o
	challenged.Claims = `{"access_token":{}}`
	_, err := c.GetToken(t.Context(), challenged)
	var need *SignInRequiredError
	if !errors.As(err, &need) || need.Request.Claims != challenged.Claims {
		t.Fatalf("got %v, want SignInRequiredError with the claims", err)
	}
	if want := "az login --tenant " + string(contoso) + " --claims-challenge eyJhY2Nlc3NfdG9rZW4iOnt9fQ=="; !strings.Contains(err.Error(), want) {
		t.Errorf("%q does not tell the user to run %q", err, want)
	}
	if _, err := c.GetToken(t.Context(), o); err != nil {
		t.Fatal(err)
	}
	if runs != 2 {
		t.Error("handed out the token Azure had already refused")
	}
}

func TestCLIOutputIsNeverRepeated(t *testing.T) {
	for _, out := range []string{`{"accessToken":"s3cret-token","expires_on":"soon"`, `s3cret-token`, `{"accessToken":"s3cret-token"}`} {
		c := &cliCredential{run: func(context.Context, ...string) ([]byte, error) { return []byte(out), nil }}
		_, err := c.GetToken(t.Context(), policy.TokenRequestOptions{Scopes: []string{armScope}})
		if err == nil {
			t.Errorf("accepted %s", out)
		} else if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("error repeats the token: %v", err)
		}
	}
}

// az before 2.54 only prints the expiry in local time.
func TestCLIOldVersion(t *testing.T) {
	expires := time.Now().Add(time.Hour).Truncate(time.Second)
	c := &cliCredential{run: func(context.Context, ...string) ([]byte, error) {
		return fmt.Appendf(nil, `{"accessToken":"t","expiresOn":%q}`, expires.Format("2006-01-02 15:04:05.000000")), nil
	}}
	tk, err := c.GetToken(t.Context(), policy.TokenRequestOptions{Scopes: []string{armScope}})
	if err != nil || !tk.ExpiresOn.Equal(expires) {
		t.Errorf("expires %v, %v; want %v", tk.ExpiresOn, err, expires)
	}
}
