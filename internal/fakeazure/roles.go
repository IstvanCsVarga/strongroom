package fakeazure

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// More of Azure's built-in roles. Only the first one lets somebody read what
// is in a vault. PlainReader is the one that Azure calls Reader.
const (
	Administrator    = "00482a5a-887f-4fb3-b363-3b7fe8e74483"
	Owner            = "8e3af657-a8ff-443c-a75c-2fe8c4bcb635"
	Contributor      = "b24988ac-6180-42a0-ab88-20f7382dd24c"
	VaultContributor = "f25e0fa2-a7c8-4377-a976-54943a77a395"
	PlainReader      = "acdd72a7-3385-48ef-bd42-f606fba81ae7"
)

// Role is what Azure says about a role.
type Role struct {
	Name           string
	DataActions    []string // what it lets people do with what is in a vault
	NotDataActions []string
	// Actions are what it lets people do with the vault itself, such as
	// "Microsoft.KeyVault/*". The fake only looks at them for a vault that
	// names its roles in Manages, and does not show them.
	Actions    []string
	NotActions []string
	Hidden     bool // the user may not read it
}

func builtInRoles() map[string]*Role {
	return map[string]*Role{
		SecretsUser:   {Name: "Key Vault Secrets User", DataActions: []string{"Microsoft.KeyVault/vaults/secrets/getSecret/action", "Microsoft.KeyVault/vaults/secrets/readMetadata/action"}},
		Reader:        {Name: "Key Vault Reader", DataActions: []string{"Microsoft.KeyVault/vaults/*/read", "Microsoft.KeyVault/vaults/secrets/readMetadata/action"}},
		Administrator: {Name: "Key Vault Administrator", DataActions: []string{"Microsoft.KeyVault/vaults/*"}},
		Owner:         {Name: "Owner", Actions: []string{"*"}},
		// What Contributor and Reader have is from memory, and Contributor is not
		// allowed some more that has nothing to do with a vault.
		Contributor: {Name: "Contributor", Actions: []string{"*"}, NotActions: []string{"Microsoft.Authorization/*/Delete", "Microsoft.Authorization/*/Write", "Microsoft.Authorization/elevateAccess/Action"}},
		PlainReader: {Name: "Reader", Actions: []string{"*/read"}},
		VaultContributor: {
			Name:       "Key Vault Contributor",
			Actions:    []string{"Microsoft.Authorization/*/read", "Microsoft.Insights/alertRules/*", "Microsoft.KeyVault/*", "Microsoft.Resources/deployments/*", "Microsoft.Resources/subscriptions/resourceGroups/read", "Microsoft.Support/*"},
			NotActions: []string{"Microsoft.KeyVault/locations/deletedVaults/purge/action", "Microsoft.KeyVault/hsmPools/*", "Microsoft.KeyVault/managedHsms/*"},
		},
	}
}

// may tells whether one of the roles that a vault names in Manages lets the
// user do something with it.
func (a *Azure) may(v *Vault, action string) bool {
	covers := func(patterns []string) bool {
		return slices.ContainsFunc(patterns, func(pattern string) bool {
			ok, _ := regexp.MatchString("(?i)^"+strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*")+"$", action)
			return ok
		})
	}
	return slices.ContainsFunc(v.Manages, func(id string) bool {
		role := a.Roles[id]
		return role != nil && covers(role.Actions) && !covers(role.NotActions)
	})
}

// Eligible is a role that the user may switch on for a time, as Privileged
// Identity Management has it. Microsoft's pages say what its answers look like,
// but not all of how it refuses: the status of each no, and the code for a
// sign-in that only the portal can do, are from memory.
type Eligible struct {
	ID    string    // of its schedule, a GUID
	Role  string    // by ID
	Scope string    // where it is for, such as "/subscriptions/1/resourceGroups/rg"
	Place string    // what Azure calls that place
	Until time.Time // when the user stops being eligible, if ever
	Group string    // the ID of the group that the user is eligible through, if any
	// Condition holds the role to a part of what it names, if it is set.
	Condition string

	// What the role asks of whoever switches it on.
	Longest time.Duration // how long it can be on: eight hours if zero
	Reason  bool          // why they need it
	Ticket  bool          // and for which ticket
	MFA     bool          // a second factor, which the fake's user never has
	Context bool          // or a way of signing in that only the portal knows
	// Status is what Azure says has become of a request, if not that the role
	// is on: PendingApproval where somebody has to approve it first. The role
	// stays off then.
	Status string

	Since time.Time     // when it was switched on
	For   time.Duration // and for how long
}

func (e *Eligible) active() bool { return time.Since(e.Since) < e.For }

// allows tells whether the role lets somebody do this with what is in a vault.
// Azure does not care about case, and a star stands for anything.
func (r *Role) allows(action string) bool {
	has := func(pattern string) bool {
		like, err := regexp.Compile("(?i)^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$")
		return err == nil && like.MatchString(action)
	}
	return slices.ContainsFunc(r.DataActions, has) && !slices.ContainsFunc(r.NotDataActions, has)
}

// reads tells whether a role that the user has switched on opens what the
// vault has of a kind: "secrets", "keys" or "certificates". A role opens what
// it lets people list, and nothing else. The value of a secret is not in a
// list: a role gives that out only if it lets people read it. Each role takes
// its own time to work, and what another one has opened stays open meanwhile.
func (a *Azure) reads(v *Vault, kind string, value bool) bool {
	action := "Microsoft.KeyVault/vaults/" + kind + "/read"
	if kind == "secrets" {
		action = "Microsoft.KeyVault/vaults/secrets/readMetadata/action"
		if value {
			action = "Microsoft.KeyVault/vaults/secrets/getSecret/action"
		}
	}
	return slices.ContainsFunc(v.Eligible, func(e *Eligible) bool {
		role := a.Roles[e.Role]
		return e.active() && time.Since(e.Since) >= a.Propagation && role != nil && role.allows(action)
	})
}

const pimVersion = "2020-10-01"

// asked checks what Azure checks before it looks at what a request is about.
func asked(version string, do http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case tenantOf(r) == "":
			fail(w, http.StatusUnauthorized, "AuthenticationFailed", "Authentication failed. The 'Authorization' header is missing.", "")
		case r.URL.Query().Get("api-version") < version:
			fail(w, http.StatusBadRequest, "InvalidApiVersionParameter", "The api-version '"+r.URL.Query().Get("api-version")+"' is invalid.", "")
		default:
			do(w, r)
		}
	}
}

// unlicensed answers as Azure does in a tenant without a licence for roles that
// are given for a time, and tells whether it has.
func (a *Azure) unlicensed(w http.ResponseWriter) bool {
	if a.NoLicence {
		fail(w, http.StatusBadRequest, "AadPremiumLicenseRequired", "The tenant needs to have Microsoft Entra ID P2 or Microsoft Entra ID Governance license.", "")
	}
	return a.NoLicence
}

// scopeOf is what a request to Microsoft.Authorization is about.
func scopeOf(r *http.Request) string {
	scope, _, _ := strings.Cut(r.URL.Path, "/providers/Microsoft.Authorization/")
	return scope
}

func (a *Azure) roleDefinition(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	role := a.Roles[id]
	// Azure shows a role to whoever may read at the scope that the request names.
	at, from := scopeOf(r), a.ReadsFrom
	above := len(at) < len(from) || !strings.EqualFold(at[:len(from)], from) || len(at) > len(from) && at[len(from)] != '/'
	switch {
	case role == nil:
		fail(w, http.StatusNotFound, "RoleDefinitionDoesNotExist", "The specified role definition with ID '"+id+"' does not exist.", "")
	case role.Hidden || from != "" && above:
		fail(w, http.StatusForbidden, "AuthorizationFailed", "The client '"+User+"' with object id '"+ObjectID+"' does not have authorization to perform action 'Microsoft.Authorization/roleDefinitions/read' over scope '"+r.URL.Path+"' or the scope is invalid. If access was recently granted, please refresh your credentials.", "")
	default:
		reply(w, http.StatusOK, map[string]any{
			"id": r.URL.Path, "name": id, "type": "Microsoft.Authorization/roleDefinitions",
			"properties": map[string]any{
				"roleName": role.Name, "type": "BuiltInRole", "description": "", "assignableScopes": []string{"/"},
				"permissions": []map[string]any{{
					"actions": []string{}, "notActions": []string{},
					"dataActions": append([]string{}, role.DataActions...), "notDataActions": append([]string{}, role.NotDataActions...),
				}},
			},
		})
	}
}

// definitionID is how Azure names a role that is for a scope.
func definitionID(scope, role string) string {
	above := ""
	if rest, ok := strings.CutPrefix(scope, "/subscriptions/"); ok {
		subscription, _, _ := strings.Cut(rest, "/")
		above = "/subscriptions/" + subscription
	}
	return above + "/providers/Microsoft.Authorization/roleDefinitions/" + role
}

// expanded is what Azure adds about a role and where it is for.
func (a *Azure) expanded(scope, place, role string) map[string]any {
	kind := "resource"
	switch parts := strings.Split(strings.Trim(scope, "/"), "/"); {
	case strings.HasPrefix(scope, "/providers/Microsoft.Management/"):
		kind = "managementgroup"
	case len(parts) == 2:
		kind = "subscription"
	case len(parts) == 4:
		kind = "resourcegroup"
	}
	name := role
	if known := a.Roles[role]; known != nil {
		name = known.Name
	}
	return map[string]any{
		"scope":          map[string]any{"id": scope, "displayName": cmp.Or(place, scope[strings.LastIndex(scope, "/")+1:]), "type": kind},
		"roleDefinition": map[string]any{"id": definitionID(scope, role), "displayName": name, "type": "BuiltInRole"},
		"principal":      map[string]any{"id": ObjectID, "displayName": User, "email": User, "type": "User"},
	}
}

// eligible lists the roles that the user may switch on at the vault or above it.
func (a *Azure) eligible(w http.ResponseWriter, r *http.Request, v *Vault) {
	var items []map[string]any
	for _, e := range v.Eligible {
		if !e.Until.IsZero() && !time.Now().Before(e.Until) {
			continue
		}
		properties := map[string]any{
			"roleEligibilityScheduleId": e.Scope + "/providers/Microsoft.Authorization/roleEligibilitySchedules/" + e.ID,
			"scope":                     e.Scope, "roleDefinitionId": definitionID(e.Scope, e.Role),
			"principalId": cmp.Or(e.Group, ObjectID), "principalType": "User", "memberType": "Direct",
			"status": "Provisioned", "startDateTime": "2026-01-02T03:04:05.67Z", "createdOn": "2026-01-02T03:04:05.67Z",
			"expandedProperties": a.expanded(e.Scope, e.Place, e.Role),
		}
		if e.Group != "" {
			properties["principalType"], properties["memberType"] = "Group", "Group"
		}
		if !e.Until.IsZero() {
			properties["endDateTime"] = e.Until.UTC().Format(time.RFC3339Nano)
		}
		if e.Condition != "" {
			properties["condition"], properties["conditionVersion"] = e.Condition, "2.0"
		}
		items = append(items, map[string]any{
			"properties": properties, "name": e.ID, "type": "Microsoft.Authorization/roleEligibilityScheduleInstances",
			"id": e.Scope + "/providers/Microsoft.Authorization/roleEligibilityScheduleInstances/" + e.ID,
		})
	}
	a.pageOfRoles(w, r, items)
}

// assigned lists the roles that the user has at the vault or above it: those
// that are switched on for a time, and those that the vault itself has for good.
func (a *Azure) assigned(w http.ResponseWriter, r *http.Request, v *Vault) {
	var items []map[string]any
	add := func(id, scope, place, role, kind string, more map[string]any) {
		properties := map[string]any{
			"scope": scope, "roleDefinitionId": definitionID(scope, role), "principalId": ObjectID, "principalType": "User",
			"assignmentType": kind, "memberType": "Direct", "status": "Provisioned", "startDateTime": "2026-01-02T03:04:05.67Z",
			"expandedProperties": a.expanded(scope, place, role),
		}
		for name, value := range more {
			properties[name] = value
		}
		items = append(items, map[string]any{
			"properties": properties, "name": id, "type": "Microsoft.Authorization/roleAssignmentScheduleInstances",
			"id": scope + "/providers/Microsoft.Authorization/roleAssignmentScheduleInstances/" + id,
		})
	}
	for _, role := range v.Roles {
		add(role, v.ID(), v.Name, role, "Assigned", nil)
	}
	for _, e := range v.Eligible {
		if e.active() {
			add(e.ID, e.Scope, e.Place, e.Role, "Activated", map[string]any{
				"linkedRoleEligibilityScheduleId": e.ID, "endDateTime": e.Since.Add(e.For).UTC().Format(time.RFC3339Nano),
			})
		}
	}
	a.pageOfRoles(w, r, items)
}

// pageOfRoles answers with what is for the user, and with a link to the rest if
// RolePage is set.
func (a *Azure) pageOfRoles(w http.ResponseWriter, r *http.Request, items []map[string]any) {
	if a.unlicensed(w) {
		return
	}
	if r.URL.Query().Get("$filter") != "asTarget()" {
		fail(w, http.StatusBadRequest, "BadRequest", "The fake only lists what is for its user.", "")
		return
	}
	from, _ := strconv.Atoi(r.URL.Query().Get("$skiptoken"))
	from = min(from, len(items))
	to := len(items)
	if a.RolePage > 0 {
		to = min(from+a.RolePage, to)
	}
	answer := map[string]any{"value": items[from:to]}
	if to < len(items) {
		answer["nextLink"] = fmt.Sprintf("https://management.azure.com%s?$filter=asTarget()&api-version=%s&$skiptoken=%d", r.URL.EscapedPath(), r.URL.Query().Get("api-version"), to)
	}
	reply(w, http.StatusOK, answer)
}

var (
	guid   = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	period = regexp.MustCompile(`^PT(?:(\d+)H)?(?:(\d+)M)?$`)
)

// activate switches a role on for the user, if they are eligible for it at the
// scope that the request is for, and if the role's rules allow it.
func (a *Azure) activate(w http.ResponseWriter, r *http.Request) {
	if a.unlicensed(w) {
		return
	}
	var body struct {
		Properties struct {
			Principal     string `json:"principalId"`
			Role          string `json:"roleDefinitionId"`
			Type          string `json:"requestType"`
			Linked        string `json:"linkedRoleEligibilityScheduleId"`
			Justification string `json:"justification"`
			Schedule      struct {
				Start      *time.Time `json:"startDateTime"` // now if there is none
				Expiration struct {
					Type     string `json:"type"`
					Duration string `json:"duration"`
				} `json:"expiration"`
			} `json:"scheduleInfo"`
			Ticket struct {
				Number string `json:"ticketNumber"`
			} `json:"ticketInfo"`
		} `json:"properties"`
	}
	err := json.NewDecoder(r.Body).Decode(&body)
	p, scope := body.Properties, scopeOf(r)
	span := period.FindStringSubmatch(p.Schedule.Expiration.Duration)
	if err != nil || !guid.MatchString(r.PathValue("id")) || p.Principal != ObjectID || p.Type != "SelfActivate" || p.Schedule.Expiration.Type != "AfterDuration" || span == nil {
		fail(w, http.StatusBadRequest, "BadRequest", "The fake only switches roles on for its user, for a time.", "")
		return
	}
	hours, _ := strconv.Atoi(span[1])
	minutes, _ := strconv.Atoi(span[2])
	wanted := time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
	rules := func(failed ...string) {
		names, _ := json.Marshal(failed)
		fail(w, http.StatusBadRequest, "RoleAssignmentRequestPolicyValidationFailed", "The following policy rules failed: "+string(names), "")
	}
	// Microsoft's examples name the eligibility by its GUID, and one of its pages
	// by its whole ID.
	linked := p.Linked[strings.LastIndex(p.Linked, "/")+1:]
	var e *Eligible
	for _, v := range a.vaults {
		for _, x := range v.Eligible {
			if strings.EqualFold(x.Scope, scope) && strings.EqualFold(x.ID, linked) && strings.EqualFold(definitionID(x.Scope, x.Role), p.Role) && (x.Until.IsZero() || time.Now().Before(x.Until)) {
				e = x
			}
		}
	}
	if e == nil {
		rules("EligibilityRule")
		return
	}
	var failed []string
	if wanted > cmp.Or(e.Longest, 8*time.Hour) {
		failed = append(failed, "ExpirationRule")
	}
	if e.Reason && strings.TrimSpace(p.Justification) == "" {
		failed = append(failed, "JustificationRule")
	}
	if e.Ticket && p.Ticket.Number == "" {
		failed = append(failed, "TicketingRule")
	}
	if e.MFA {
		failed = append(failed, "MfaRule")
	}
	switch {
	case e.active():
		fail(w, http.StatusBadRequest, "RoleAssignmentExists", "The Role assignment already exists.", "")
		return
	case len(failed) > 0:
		rules(failed...)
		return
	case e.Context:
		fail(w, http.StatusBadRequest, "RoleAssignmentRequestAcrsValidationFailed", "&claims=%7B%22access_token%22%3A%7B%22acrs%22%3A%7B%22essential%22%3Atrue%2C%20%22value%22%3A%22c1%22%7D%7D%7D", "")
		return
	}
	status, start := cmp.Or(e.Status, "Provisioned"), time.Now()
	if p.Schedule.Start != nil {
		start = *p.Schedule.Start
	}
	if status == "Provisioned" {
		e.Since, e.For = time.Now(), wanted
	}
	id := r.PathValue("id")
	reply(w, http.StatusCreated, map[string]any{
		"name": id, "type": "Microsoft.Authorization/RoleAssignmentScheduleRequests",
		"id": scope + "/providers/Microsoft.Authorization/RoleAssignmentScheduleRequests/" + id,
		"properties": map[string]any{
			"scope": scope, "roleDefinitionId": p.Role, "principalId": ObjectID, "principalType": "User", "requestorId": ObjectID,
			"requestType": "SelfActivate", "status": status, "linkedRoleEligibilityScheduleId": e.ID, "justification": p.Justification,
			"scheduleInfo": map[string]any{
				"startDateTime": start.UTC().Format(time.RFC3339Nano),
				"expiration":    map[string]any{"type": "AfterDuration", "endDateTime": nil, "duration": p.Schedule.Expiration.Duration},
			},
			"createdOn": time.Now().UTC().Format(time.RFC3339Nano), "expandedProperties": a.expanded(e.Scope, e.Place, e.Role),
		},
	})
}
