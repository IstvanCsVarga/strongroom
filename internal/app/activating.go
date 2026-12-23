package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/IstvanCsVarga/strongroom/internal/azure"
)

// EligibleRole is a role that the user may switch on for a time to read a
// vault, which Azure calls activating it.
type EligibleRole struct {
	// Handle stands for the role when the window asks to activate it. Where the
	// role is for and what Azure calls it stay in Go: the window could send
	// back any other.
	Handle string       `json:"handle"`
	Name   string       `json:"name"`  // as Azure calls it
	Place  azure.Place  `json:"place"` // how far it reaches
	Where  string       `json:"where"` // that in words, such as "the whole subscription Production"
	Reads  []azure.Kind `json:"reads"` // what of the vault it opens: some of secrets, keys and certificates
	// Values tells whether it reads the values of the secrets that it opens,
	// and not their names alone.
	Values bool       `json:"values"`
	Until  *time.Time `json:"until"` // when the user stops being eligible, if Azure says
}

// Eligibility is what Azure has for somebody whom a vault refuses for a
// missing role.
type Eligibility struct {
	Roles []EligibleRole `json:"roles"` // the narrowest first
	// Problem is why there are no roles, or not all: Azure has refused to say,
	// or Strongroom has left one out. It is for whoever wonders, and nothing
	// that the user has to act on.
	Problem *Problem `json:"problem"`
}

// offered is a role that Go has read for a vault.
type offered struct {
	vault string // in lower case
	role  azure.Eligible
}

// EligibleRoles finds the roles that the user may activate to read a listed
// vault. Only what it has found last for a vault can be activated for it.
// It changes nothing, so it finds the vault as located says.
func (s *Service) EligibleRoles(ctx context.Context, vault string) (Eligibility, error) {
	c, err := s.with(ctx, vault)
	if err != nil {
		return Eligibility{}, err
	}
	v, ok, err := s.located(ctx, c, vault, fmt.Sprintf("Strongroom cannot look for roles that you could activate for %q", vault))
	if err != nil {
		return Eligibility{}, err
	}
	if !ok {
		return Eligibility{}, s.fail(c, fmt.Errorf("Azure does not list %q among your vaults, so Strongroom cannot look for roles that you could activate for it", vault))
	}
	roles, why, err := c.azure.Eligible(ctx, v)
	if err != nil {
		return Eligibility{}, s.fail(c, err)
	}
	found := Eligibility{Roles: []EligibleRole{}, Problem: s.explain(c, why, "")}
	name := strings.ToLower(v.Name)
	c.mu.Lock()
	defer c.mu.Unlock()
	maps.DeleteFunc(c.roles, func(_ string, o offered) bool { return o.vault == name })
	for _, r := range roles {
		handle := rand.Text()
		c.roles[handle] = offered{name, r}
		where := "this vault"
		switch r.Place {
		case azure.InGroup:
			where = "the whole resource group " + r.Where
		case azure.InSubscription:
			where = "the whole subscription " + r.Where
		case azure.InManagement:
			where = "the whole management group " + r.Where
		}
		found.Roles = append(found.Roles, EligibleRole{handle, r.Role, r.Place, where, r.Reads, r.Values, r.Until})
	}
	return found, nil
}

// Activation is what has become of a request to activate a role.
type Activation struct {
	Outcome azure.Outcome `json:"outcome"`
	Refusal azure.Refusal `json:"refusal"` // if Azure said no: what the user can do about it
	Message string        `json:"message"` // all of that in words
}

// The shortest and the longest time that a role can be asked for. Azure never
// gives one for more than a day, and most companies allow eight hours.
const (
	shortest = 30
	longest  = 8 * 60
)

// ActivateRole asks Azure to switch on a role that EligibleRoles has found for
// the vault, for so many minutes and with this reason, if the user says yes.
// It returns nil if not. Azure can say no for a reason that the user can do
// something about, which is no error either.
func (s *Service) ActivateRole(ctx context.Context, vault, handle string, minutes int, why string) (*Activation, error) {
	c, v, err := s.withListed(azure.ForChange(ctx), vault)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	o, found := c.roles[handle]
	c.mu.Unlock()
	switch {
	case !found || o.vault != strings.ToLower(v.Name):
		// With a reason of its own: the window looks for the roles again for it,
		// and does not have to know this sentence.
		return nil, failure{&Problem{Reason: azure.UnknownRole, Message: fmt.Sprintf("Strongroom has not found this role for %s. Look for the roles again", v.Name)}}
	case minutes < shortest || minutes > longest:
		return nil, s.fail(c, errors.New("a role can be active for 30 minutes to 8 hours"))
	case why != "" && !azure.Shown(why, 500):
		return nil, s.fail(c, errors.New("a reason can have up to 500 characters on one line. All of them have to be visible, and spaces alone are no reason"))
	}
	// One at a time: who waits for Azure's answer about one role has not asked
	// for another.
	if !c.activating.TryLock() {
		return nil, s.fail(c, errors.New("another role is being activated. Wait for what Azure says about that one"))
	}
	defer c.activating.Unlock()
	who, r := c.session.Account, o.role
	// The role is active wherever it is for, and that can be far more than the
	// vault that the user wanted to read. Others have written the names and the
	// reason, so the question writes them as Go writes a string: a quote in one
	// of them cannot end the quotes around it and go on in Strongroom's words.
	q := Question{Title: fmt.Sprintf("Activate %q?", r.Role), Action: "Activate"}
	q.Text = fmt.Sprintf("%s gets the role %q on ", who.Name, r.Role)
	all := func(kind, holds string) string {
		return fmt.Sprintf("the %s %q for %s. It is active on all of that %[1]s: on every %[4]s, not only on %[5]s.", kind, r.Where, span(minutes), holds, v.Name)
	}
	switch r.Place {
	case azure.InVault:
		q.Text += v.Name + " for " + span(minutes) + ". It is active on this vault only."
	case azure.InGroup:
		q.Text += all("resource group", "vault and everything else in it")
	case azure.InSubscription:
		q.Text += all("subscription", "vault and everything else in it")
	case azure.InManagement:
		q.Text += all("management group", "subscription in it and everything that they hold")
	default:
		return nil, s.fail(c, errors.New("Strongroom does not know where this role is for"))
	}
	if why == "" {
		q.Text += "\nNo reason goes with it."
	} else {
		q.Text += fmt.Sprintf("\nAzure keeps this reason with it: %q", why)
	}
	if yes, err := s.confirmed(ctx, c, q); !yes || err != nil {
		return nil, s.fail(c, err)
	}
	got, err := c.azure.Activate(ctx, r, who, time.Duration(minutes)*time.Minute, why)
	if err != nil {
		return nil, s.fail(c, err)
	}
	return &Activation{got.Outcome, got.Refusal, said(got)}, nil
}

// span writes minutes the way people say them.
func span(minutes int) string {
	count := func(n int, of string) string {
		if n == 1 {
			return "1 " + of
		}
		return fmt.Sprintf("%d %ss", n, of)
	}
	switch hours, rest := minutes/60, minutes%60; {
	case hours == 0:
		return count(rest, "minute")
	case rest == 0:
		return count(hours, "hour")
	default:
		return count(hours, "hour") + " and " + count(rest, "minute")
	}
}

// said puts what has become of a request in words that say what to do next.
// None of them are Azure's, and none says that the vault opens: a role can be
// for a part of what is in it.
func said(a azure.Activation) string {
	switch a.Outcome {
	case azure.Active:
		return "The role is active. Azure can take some minutes until it works."
	case azure.Waiting:
		return "Azure has the request, but somebody has to approve it before the role is active. Ask whoever approves this role, then try the vault again."
	case azure.Started:
		return "Azure has the request, but has not said yet that the role is active. Try the vault again in a few minutes."
	}
	switch a.Refusal {
	case azure.TooLong:
		return "Azure does not give this role for so long. Choose a shorter time."
	case azure.NeedsReason:
		return "Azure wants a reason for this role. Say why you need it."
	case azure.NeedsTicket:
		return "Azure wants a ticket number for this role, and Strongroom cannot send one. Activate the role in the Azure portal."
	case azure.SecondFactor:
		return "Azure wants you to sign in again with a second factor for this role. Strongroom cannot do that step, but the Azure portal can: activate the role there."
	case azure.Denied:
		return "Azure says that the request was denied. Ask whoever approves this role."
	case azure.AlreadyActive:
		return "Azure says that this role is active already. It can take some minutes until it works."
	case azure.NotEligible:
		return "Azure says that you are not eligible for this role any more. Ask whoever gave it to you."
	}
	return "Azure said no to the request."
}
