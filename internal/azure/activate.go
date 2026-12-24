package azure

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
	"uuid"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
)

// Many companies give people their roles for a time only: whoever needs one
// switches it on, which Azure calls activating it, in what it calls Privileged
// Identity Management. Nobody could try this file against a real tenant, which
// takes a licence. What Azure sends is from Microsoft's pages about its
// management API, and the threat model lists what rests on them.

// Microsoft's only version of this part of its management API that is no
// preview.
const pimVersion = "2020-10-01"

// Place is how far a role reaches.
type Place string

const (
	InVault        Place = "vault"
	InGroup        Place = "resource-group"   // everything in the vault's resource group
	InSubscription Place = "subscription"     // everything in its subscription
	InManagement   Place = "management-group" // every subscription of a management group above it
)

// Eligible is a role that the user may switch on for a time, to read a vault.
// Only Client.Eligible makes one that Activate takes.
type Eligible struct {
	Role  string // as Azure calls it
	Place Place  // how far it reaches
	Where string // what that place is called
	Reads []Kind // what of a vault it opens, which is never nothing
	// Values tells whether it reads the values of the secrets that it opens. A
	// role that does not shows their names and no more.
	Values bool
	Until  *time.Time // when the user stops being eligible, if Azure says

	scope      string // where it is for, as a path of the management API
	group      string // the ID of the management group that it is for, if it is for one
	definition string // what Azure calls the role
	schedule   string // and this eligibility
}

// What it takes to list each kind in a vault, as a role names it. Strongroom
// shows what it can list. To read the value of a secret is another thing: a
// role that may only do that opens no list.
var readActions = []struct {
	kind    Kind
	actions []string
}{
	{Secret, []string{"Microsoft.KeyVault/vaults/secrets/readMetadata/action"}},
	{Key, []string{"Microsoft.KeyVault/vaults/keys/read"}},
	{Certificate, []string{"Microsoft.KeyVault/vaults/certificates/read"}},
}

// permission is one part of what a role allows, in patterns such as
// "Microsoft.KeyVault/vaults/*". What Not has is taken away from Data again.
type permission struct {
	Data []string `json:"dataActions"`
	Not  []string `json:"notDataActions"`
}

// definition is what Azure says about a role.
type definition struct {
	Properties struct {
		Name        string       `json:"roleName"`
		Permissions []permission `json:"permissions"`
	} `json:"properties"`
}

// reads tells which kinds the role lets somebody list in a vault that uses
// Azure roles: secrets, keys, certificates. Owner and Contributor list none:
// they are for the vault itself, and not for what is in it.
func (d definition) reads() (kinds []Kind) {
	for _, of := range readActions {
		if slices.ContainsFunc(of.actions, d.allows) {
			kinds = append(kinds, of.kind)
		}
	}
	return kinds
}

// values tells whether the role lets somebody read the values of the secrets
// that it lists. Key Vault Reader does not: it shows what there is, by name.
func (d definition) values() bool {
	return slices.Contains(d.reads(), Secret) && d.allows("Microsoft.KeyVault/vaults/secrets/getSecret/action")
}

// allows tells whether a part of the role lets somebody do this with what is
// in a vault. What a part takes away, it takes from what it gives itself.
func (d definition) allows(action string) bool {
	return slices.ContainsFunc(d.Properties.Permissions, func(p permission) bool {
		has := func(pattern string) bool { return covered(pattern, action) }
		return slices.ContainsFunc(p.Data, has) && !slices.ContainsFunc(p.Not, has)
	})
}

// covered tells whether a pattern of a role has an action. Azure does not care
// about case, and a star stands for anything.
func covered(pattern, action string) bool {
	parts := strings.Split(strings.ToLower(pattern), "*")
	action = strings.ToLower(action)
	if len(parts) == 1 {
		return parts[0] == action
	}
	if !strings.HasPrefix(action, parts[0]) {
		return false
	}
	action = action[len(parts[0]):]
	for _, part := range parts[1 : len(parts)-1] {
		i := strings.Index(action, part)
		if i < 0 {
			return false
		}
		action = action[i+len(part):]
	}
	return strings.HasSuffix(action, parts[len(parts)-1])
}

var (
	guid = regexp.MustCompile(`^[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)
	// What Azure allows in the ID of a management group. It is not ".." either.
	managementGroup = regexp.MustCompile(`^[0-9A-Za-z_()-][0-9A-Za-z_().-]{0,89}$`)
)

// hidden tells whether a character shows nothing in a question, or more than
// itself. That is what Go does not call printable, such as a line break or a
// mark that turns the text around. Go calls some printable that nobody sees
// either: the fillers that Unicode lists as ignorable, the marks that only
// say how the character before them is drawn, the blank of Braille, and the
// two blanks among the Egyptian hieroglyphs, which count as letters.
func hidden(r rune) bool {
	return !unicode.IsPrint(r) || r == '\u2800' || r == '\U00013441' || r == '\U00013442' || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// Shown tells whether a text that somebody else has written can be in a
// question as it is: all of it fits and can be seen, and it is more than
// spaces. So it cannot pass for anything else, nor for nothing. Neither does
// it cover what stands beside it: see piled.
func Shown(text string, most int) bool {
	return strings.Trim(text, " ") != "" && utf8.ValidString(text) && utf8.RuneCountInString(text) <= most && !strings.ContainsFunc(text, hidden) && !piled(text)
}

// piled tells whether a text has more than four marks in a row that are
// drawn on the character before them, as accents are. A language writes a
// few on a letter. Many of them stand on top of each other, over the lines
// above and below.
func piled(text string) bool {
	row := 0
	for _, r := range text {
		if row++; !unicode.In(r, unicode.Mn, unicode.Me) {
			row = 0
		}
		if row > 4 {
			return true
		}
	}
	return false
}

// reach tells how far a role reaches that is for scope, what that place is
// called, and its path in the management API. Azure names a scope as such a
// path already, but it is only taken for the vault itself and for what Azure
// has above every vault: its resource group, its subscription and management
// groups. So no word of Azure's can send a request, and with it the token and
// the change, to any other place.
func (v Vault) reach(scope string) (place Place, name, path string, ok bool) {
	rest, _ := strings.CutPrefix(scope, "/")
	parts := strings.Split(rest, "/")
	is := func(want ...string) bool {
		return len(parts) == len(want) && !slices.ContainsFunc(want, func(w string) bool { return w == "" }) &&
			slices.EqualFunc(parts, want, strings.EqualFold)
	}
	group := []string{"subscriptions", v.SubscriptionID, "resourceGroups", v.ResourceGroup}
	switch {
	case rest == scope: // it does not start where a path starts
		return "", "", "", false
	case is(append(group, "providers", "Microsoft.KeyVault", "vaults", v.Name)...):
		place, name = InVault, v.Name
	case is(group...):
		place, name = InGroup, parts[3] // as Azure writes it: the list of vaults has it in small letters
	case is(group[:2]...):
		place, name = InSubscription, v.Subscription
		if !Shown(name, 128) {
			name = v.SubscriptionID
		}
	case len(parts) == 4 && is("providers", "Microsoft.Management", "managementGroups", parts[3]) && managementGroup.MatchString(parts[3]):
		place, name = InManagement, parts[3]
	default:
		return "", "", "", false
	}
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return place, name, "/" + strings.Join(parts, "/"), true
}

// roleOf checks what Azure calls a role, which is where the management API has
// it: a GUID, for the whole tenant or for a place that reach knows. It returns
// the GUID in small letters.
func (v Vault) roleOf(id string) (name string, ok bool) {
	const at = "/providers/Microsoft.Authorization/roleDefinitions/"
	i := strings.LastIndex(id, "/") + 1
	if i < len(at) || !strings.EqualFold(id[i-len(at):i], at) || !guid.MatchString(id[i:]) {
		return "", false
	}
	if above := id[:i-len(at)]; above != "" {
		if _, _, _, ok := v.reach(above); !ok {
			return "", false
		}
	}
	return strings.ToLower(id[i:]), true
}

// schedule is one of the user's roles as Azure lists them: one that they may
// switch on, or one that is on.
type schedule struct {
	Properties struct {
		Scope    string `json:"scope"`
		Role     string `json:"roleDefinitionId"`
		Schedule string `json:"roleEligibilityScheduleId"`
		Until    string `json:"endDateTime"`
		// Condition holds the role to a part of what it names, if Azure has one.
		Condition string `json:"condition"`
		Expanded  struct {
			Scope struct {
				Name string `json:"displayName"`
			} `json:"scope"`
		} `json:"expandedProperties"`
	} `json:"properties"`
}

// Azure has a few such roles for one person, and few to a page. These numbers
// only keep an answer that goes on and on from keeping Strongroom.
const (
	maxPages = 10
	maxRoles = 20
)

// Azure allows no longer name for a role.
const maxName = 512

// schedules reads one of Azure's two lists of the user's roles that are for
// the vault or for something above it: all pages of it.
func (c *Client) schedules(ctx context.Context, v Vault, list string) ([]schedule, error) {
	path := v.Path() + "/providers/Microsoft.Authorization/" + list
	here, err := url.Parse("https://management.azure.com" + path)
	if err != nil {
		return nil, err
	}
	query := "$filter=asTarget()&api-version=" + pimVersion // only what is for whoever asks
	var all []schedule
	for range maxPages {
		var page struct {
			Value []schedule `json:"value"`
			Next  string     `json:"nextLink"`
		}
		if err := c.ask(ctx, http.MethodGet, path, query, nil, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Value...)
		if page.Next == "" {
			return all, nil
		}
		// The rest is where the first page was. Only what the link asks there is
		// taken from it, so the token goes nowhere else whatever it says.
		next, err := url.Parse(page.Next)
		if err != nil || next.Scheme != "https" || next.User != nil || next.Host != here.Host || !strings.EqualFold(next.Path, here.Path) {
			return nil, errors.New("Azure sent a link to the rest of your roles that leads somewhere else, which Strongroom does not follow")
		}
		query = next.RawQuery
	}
	return nil, errors.New("Azure's list of your roles has no end")
}

// What Azure calls its no in a tenant that has no licence for such roles. It
// comes as a 400, like a question that Azure does not understand.
const noLicence = "AadPremiumLicenseRequired"

// nothing is for the error of something that Eligible reads. Azure's own no
// says that there is nothing to switch on: the tenant may have no licence for
// such roles, or the user may not read them. It is told as the reason for
// that, and not as an error: the user has not asked for any of this.
func nothing(err error) (roles []Eligible, why, failed error) {
	var refused *azcore.ResponseError
	if code := errorCode(err); errors.As(err, &refused) && code != "" && (refused.StatusCode == http.StatusForbidden || refused.StatusCode == http.StatusNotFound || code == noLicence) {
		return nil, err, nil
	}
	return nil, nil, err
}

// Eligible finds the roles that the user may switch on for a time to read a
// listed vault: those for the vault itself, its resource group, its
// subscription or a management group, that let somebody read what is in a
// vault, and that are not on already for any of these. Each says which kinds
// it reads there, and whether it reads the values of secrets. The narrowest
// come first, and of the roles for one place those that read values.
//
// If Azure refuses to say, there are none, and why tells the reason. It is
// also why some are missing: Azure does not let the user read what a role
// allows, or Strongroom leaves out a role that would open the vault. All of
// this has two minutes.
func (c *Client) Eligible(ctx context.Context, v Vault) (roles []Eligible, why, err error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	roles, why, err = c.eligible(ctx, v)
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		err = &finding{Unreachable, "Azure did not answer in time"}
	}
	return roles, why, err
}

func (c *Client) eligible(ctx context.Context, v Vault) (roles []Eligible, why, err error) {
	is, err := c.settings(ctx, v)
	if err != nil {
		return nothing(err)
	}
	if !is.Properties.RBAC {
		return nil, &finding{NoPolicy, v.Name + " uses access policies, so Azure roles have no effect on it"}, nil
	}
	may, err := c.schedules(ctx, v, "roleEligibilityScheduleInstances")
	if err != nil || len(may) == 0 {
		return nothing(err)
	}
	has, err := c.schedules(ctx, v, "roleAssignmentScheduleInstances")
	if err != nil {
		return nothing(err)
	}
	// A role is the same one wherever Azure has written it down.
	type key struct{ role, scope string }
	keyOf := func(s schedule) (key, bool) {
		role, ok := v.roleOf(s.Properties.Role)
		return key{role, strings.ToLower(s.Properties.Scope)}, ok
	}
	// A role that is on reads the vault if it is on for the vault or for anything
	// above it. To switch it on for another such place as well gets the user
	// nothing here.
	on := map[string]bool{}
	for _, s := range has {
		if _, _, _, covers := v.reach(s.Properties.Scope); !covers {
			continue
		}
		if k, ok := keyOf(s); ok {
			on[k.role] = true
		}
	}
	seen := map[key]bool{}
	// What a role allows is read at the vault, which is below every place that a
	// role can be for. Azure shows it to whoever may read there. Where its list
	// has the role, it may not: somebody can be eligible for a role on a
	// subscription and may read nothing of the subscription itself.
	definitions := v.Path() + "/providers/Microsoft.Authorization/roleDefinitions/"
	known := map[string]*definition{} // nil for a role that Azure does not show
	for _, s := range may {
		p := s.Properties
		place, name, scope, inReach := v.reach(p.Scope)
		k, isRole := keyOf(s)
		id := p.Schedule[strings.LastIndex(p.Schedule, "/")+1:]
		if !inReach || !isRole || !guid.MatchString(id) || on[k.role] || seen[k] {
			continue
		}
		seen[k] = true
		d, asked := known[k.role]
		if !asked && len(known) == maxRoles {
			why = cmp.Or[error](why, &finding{Other, fmt.Sprintf("Azure has more roles for you here than Strongroom looks at. It looked at the first %d only, so one that opens this vault may be missing. The Azure portal has them all", maxRoles)})
			continue
		}
		if !asked {
			d = new(definition)
			if _, no, err := nothing(c.manage(ctx, http.MethodGet, definitions+k.role, "2022-04-01", nil, d)); err != nil {
				return nil, nil, err
			} else if no != nil {
				d, why = nil, cmp.Or(why, no)
			}
			known[k.role] = d
		}
		if d == nil {
			continue
		}
		kinds := d.reads()
		if len(kinds) == 0 {
			continue
		}
		// The role would open the vault. With a condition it is for a part of what
		// it names only: the question could not say which part, and the request
		// would name no condition.
		if p.Condition != "" {
			why = cmp.Or[error](why, &finding{Other, "Strongroom leaves out a role that Azure gives you with a condition. The Azure portal can activate it"})
			continue
		}
		if !Shown(d.Properties.Name, maxName) {
			why = cmp.Or[error](why, &finding{Other, fmt.Sprintf("Strongroom leaves out a role whose name it cannot show: the name is longer than %d characters, or not all of it can be seen. The Azure portal can activate it", maxName)})
			continue
		}
		found := Eligible{Role: d.Properties.Name, Place: place, Where: name, Reads: kinds, Values: d.values(), scope: scope, definition: p.Role, schedule: id}
		if place == InManagement {
			found.group = name
			if Shown(p.Expanded.Scope.Name, 128) {
				found.Where = p.Expanded.Scope.Name
			}
		}
		if until, err := time.Parse(time.RFC3339, p.Until); err == nil {
			found.Until = &until
		}
		roles = append(roles, found)
	}
	// Two management groups above a vault can be called the same. Every role for
	// one of them says the ID of its group as well then. That tells apart what is
	// called the same, and no more. Whoever names a group can still have it read
	// like another one: a group called "Platform (Contoso-EU)" reads like the
	// group Contoso-EU that is called "Platform", and a space at the end of a
	// name does not show.
	found := slices.Clone(roles)
	for i, r := range found {
		other := func(o Eligible) bool {
			return o.group != "" && o.Where == r.Where && !strings.EqualFold(o.group, r.group)
		}
		if r.group != "" && r.group != r.Where && slices.ContainsFunc(found, other) {
			roles[i].Where += " (" + r.group + ")"
		}
	}
	order := []Place{InVault, InGroup, InSubscription, InManagement}
	names := func(r Eligible) int { // 1 for a role that reads no values
		if r.Values {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(roles, func(a, b Eligible) int {
		return cmp.Or(cmp.Compare(slices.Index(order, a.Place), slices.Index(order, b.Place)), cmp.Compare(names(a), names(b)), strings.Compare(a.Role, b.Role))
	})
	return roles, why, nil
}

// Outcome is what has become of a request to switch a role on.
type Outcome string

const (
	Active  Outcome = "active"  // Azure says that the role is on
	Waiting Outcome = "waiting" // somebody has to approve the request first
	Started Outcome = "started" // Azure has the request, and has not said yet that the role is on
	Refused Outcome = "refused" // Azure has said no, for a reason that the user can do something about
)

// Refusal sorts Azure's no to such a request by what the user can do about it.
type Refusal string

const (
	TooLong       Refusal = "too-long"       // ask for a shorter time
	NeedsReason   Refusal = "needs-reason"   // say why
	NeedsTicket   Refusal = "needs-ticket"   // the role wants a ticket number, which only the portal takes
	SecondFactor  Refusal = "second-factor"  // the role wants a new sign-in with a second factor, which only the portal does
	Denied        Refusal = "denied"         // ask whoever approves the role
	AlreadyActive Refusal = "active-already" // the role is on
	NotEligible   Refusal = "not-eligible"   // the user may not switch it on any more
)

type Activation struct {
	Outcome Outcome
	Refusal Refusal // for Refused
}

// What Azure calls a request that has come to nothing.
var dropped = []string{"Failed", "FailedAsResourceIsLocked", "Canceled", "Revoked", "PendingRevocation", "TimedOut", "Invalid"}

// Activate asks Azure to switch a role on for who, for so long, and tells what
// has become of that. The request goes to the place that the role is for, and
// the role is on in all of that place then.
//
// It is sent once. If no clear answer comes within two minutes, nobody knows
// whether the role is on, and the error says so. An error is also every no of
// Azure's that is not sorted as a Refusal.
func (c *Client) Activate(ctx context.Context, role Eligible, who auth.Account, d time.Duration, why string) (Activation, error) {
	switch {
	case role.scope == "" || role.definition == "" || role.schedule == "":
		return Activation{}, errors.New("this is not a role that Azure has listed for you")
	case who.ObjectID == "":
		return Activation{}, errors.New("Azure did not say who you are")
	case d < time.Minute || d%time.Minute != 0:
		return Activation{}, errors.New("a role is switched on for whole minutes")
	}
	properties := map[string]any{
		"principalId":                     who.ObjectID,
		"roleDefinitionId":                role.definition,
		"requestType":                     "SelfActivate",
		"linkedRoleEligibilityScheduleId": role.schedule,
		// No start, as in Microsoft's example for this request: Azure starts the
		// role when it takes the request. The clock of this computer can be
		// wrong, and Azure would take its time for a wish to start then.
		"scheduleInfo": map[string]any{
			"startDateTime": nil,
			"expiration":    map[string]string{"type": "AfterDuration", "duration": period(d)},
		},
	}
	if why != "" {
		properties["justification"] = why
	}
	var now struct {
		ID         string `json:"id"`
		Properties struct {
			Status string `json:"status"`
			Who    string `json:"principalId"`
			Role   string `json:"roleDefinitionId"`
			Scope  string `json:"scope"`
		} `json:"properties"`
	}
	change, cancel := context.WithTimeout(c.once(ctx), patience)
	defer cancel()
	path := role.scope + "/providers/Microsoft.Authorization/roleAssignmentScheduleRequests/" + uuid.NewV4().String()
	if err := c.manage(change, http.MethodPut, path, pimVersion, map[string]any{"properties": properties}, &now); err != nil {
		err = unsure(change, err)
		if no, ok := refusal(err); ok {
			return Activation{Outcome: Refused, Refusal: no}, nil
		}
		return Activation{}, err
	}
	if err := named(now.ID); err != nil {
		return Activation{}, err
	}
	// Azure's yes names the request that it has taken, and says whose it is, of
	// which role and where. One that names another is not Azure's, or not to
	// this request, whatever it says of the role.
	if p := now.Properties; !answers(now.ID, path) || !said(p.Who, who.ObjectID) || !saidRole(p.Role, role.definition) || p.Scope != "" && !answers(p.Scope, role.scope) {
		return Activation{}, &finding{Unsure, "the answer was a yes that is not about the request that was sent"}
	}
	// Microsoft: "A status value of Provisioned confirms activation. Don't treat
	// request submission alone as completed activation."
	switch status := now.Properties.Status; {
	case status == "Provisioned":
		return Activation{Outcome: Active}, nil
	case status == "PendingApproval", status == "PendingApprovalProvisioning", status == "PendingAdminDecision":
		return Activation{Outcome: Waiting}, nil
	case status == "Denied", status == "AdminDenied":
		return Activation{Outcome: Refused, Refusal: Denied}, nil
	case slices.Contains(dropped, status):
		return Activation{}, fmt.Errorf("Azure took the request, but did not switch the role on. It calls the request %s", status)
	}
	return Activation{Outcome: Started}, nil
}

// refusal sorts a no of Azure's to an activation. What only the portal can do
// comes first, because the rest would not be enough then.
func refusal(err error) (Refusal, bool) {
	var refused *azcore.ResponseError
	if !errors.As(err, &refused) {
		return "", false
	}
	code, message := errorCode(err), Explain(err).Message
	broke := func(rule string) bool {
		return code == "RoleAssignmentRequestPolicyValidationFailed" && strings.Contains(message, `"`+rule+`"`)
	}
	switch {
	case code == "RoleAssignmentExists":
		return AlreadyActive, true
	case code == "RoleAssignmentRequestAcrsValidationFailed", broke("MfaRule"):
		return SecondFactor, true
	case broke("TicketingRule"):
		return NeedsTicket, true
	case broke("ExpirationRule"):
		return TooLong, true
	case broke("JustificationRule"):
		return NeedsReason, true
	case broke("EligibilityRule"):
		return NotEligible, true
	}
	return "", false
}

// period writes whole minutes the way Azure reads a time span, such as PT1H30M.
func period(d time.Duration) string {
	hours, minutes := int(d/time.Hour), int(d%time.Hour/time.Minute)
	switch {
	case hours == 0:
		return "PT" + strconv.Itoa(minutes) + "M"
	case minutes == 0:
		return "PT" + strconv.Itoa(hours) + "H"
	}
	return "PT" + strconv.Itoa(hours) + "H" + strconv.Itoa(minutes) + "M"
}
