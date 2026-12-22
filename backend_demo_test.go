//go:build demo

package main

import (
	"slices"
	"testing"

	"github.com/IstvanCsVarga/strongroom/internal/terminal"
)

// In a demo nothing is started for a terminal. The window gets the names that
// one would have, and what is no name of a vault is refused as elsewhere.
func TestTheDemoAnswersWithTheNamesOfATerminal(t *testing.T) {
	v := terminal.Values{Vault: "payments-prod", Subscription: "00000000-0000-0000-0000-00000000000a", Tenant: "11111111-1111-1111-1111-111111111111"}
	names, err := openTerminal(v)
	if want := []string{"KEY_VAULT_NAME", "AZURE_SUBSCRIPTION_ID", "AZURE_TENANT_ID"}; err != nil || !slices.Equal(names, want) {
		t.Errorf("got %v, %v", names, err)
	}
	v.Vault = "$(id)"
	if names, err := openTerminal(v); err == nil || names != nil {
		t.Errorf("for what is no vault: got %v, %v", names, err)
	}
}
