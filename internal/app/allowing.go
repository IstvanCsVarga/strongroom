package app

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// PolicyChange is what has become of the user's wish for an access policy.
type PolicyChange struct {
	// Changed tells whether Azure has changed the policy. If not, the policy
	// allowed all of it already, and nobody was asked.
	Changed bool   `json:"changed"`
	Message string `json:"message"` // that in words
}

// AllowMe adds what the user has ticked to their own access policy on a listed
// vault, or gives them one, if they say yes. It returns nil if not. That is
// for a vault that uses access policies: where roles decide, GrantAccess is.
//
// The window says what the policy should allow as ticks, and never in Azure's
// words. What Azure has in the policy already stays in it, and the question
// says all that the policy allows afterwards, with Azure's words for each tick.
func (s *Service) AllowMe(ctx context.Context, vault string, wants []azure.Want) (*PolicyChange, error) {
	c, v, err := s.withListed(azure.ForChange(ctx), vault)
	if err != nil {
		return nil, err
	}
	// One at a time: a second change would look at the entry as it was before
	// the first one, and what one of the two adds could be lost.
	if !c.allowing.TryLock() {
		return nil, s.fail(c, errors.New("an access policy is being changed already. Wait for what Azure says about it"))
	}
	defer c.allowing.Unlock()
	who := c.session.Account
	seen, err := c.azure.OwnPolicy(ctx, v, who, wants)
	if err != nil {
		return nil, s.fail(c, err)
	}
	if len(seen.New) == 0 {
		return &PolicyChange{Message: "Your access policy on " + v.Name + " allows all of that already. Nothing was changed."}, nil
	}
	q := Question{
		Title:  "Give yourself an access policy on " + v.Name + "?",
		Text:   who.Name + " gets an access policy on this vault. It allows:\n" + allows(seen.After),
		Action: "Add policy",
	}
	if seen.Had {
		q.Title, q.Action = "Add to your access policy on "+v.Name+"?", "Change policy"
		q.Text = who.Name + " has an access policy on this vault. After the change it allows:\n" + allows(seen.After) + "\nNew in it:\n" + allows(seen.New)
	}
	if seen.ReadsSecrets {
		q.Text += "\nReading secrets also opens the private key of each certificate that can be exported, because Key Vault keeps it as a secret."
	}
	q.Text += "\nWhoever manages the vault can see the policy, and can change or remove it."
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}
	if err := c.azure.AllowMore(ctx, v, who, seen); err != nil {
		return nil, s.fail(c, err)
	}
	return &PolicyChange{true, "Your access policy on " + v.Name + " is changed. The vault can take a few seconds until it goes by that."}, nil
}

// allows writes what an access policy allows, with a line for each kind. After
// each level it has the permissions that the level stands for, as Azure calls
// them: those are what the portal shows. What Strongroom has no word for is in
// Azure's, written as Go writes a string.
func allows(all []azure.Allowed) string {
	kinds := map[string]string{"secrets": "Secrets", "keys": "Keys", "certificates": "Certificates", "storage": "Storage accounts"}
	var lines []string
	for _, a := range all {
		var parts []string
		for _, level := range a.Levels {
			parts = append(parts, string(level)+" ("+strings.Join(azure.Permissions(a.Kind, level), ", ")+")")
		}
		if len(a.Others) > 0 {
			others := make([]string, len(a.Others))
			for i, name := range a.Others {
				others[i] = strconv.Quote(name)
			}
			azures := "what Azure calls " + strings.Join(others, ", ")
			if len(parts) > 0 {
				azures = "and " + azures
			}
			parts = append(parts, azures)
		}
		lines = append(lines, kinds[a.Kind]+": "+strings.Join(parts, ", ")+".")
	}
	return strings.Join(lines, "\n")
}
