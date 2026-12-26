// Package fakeazure is an in-memory Azure that answers on the wire the way the
// real one does. Tests and the demo build run the real client code against it.
package fakeazure

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"software.sslmate.com/src/go-pkcs12"
)

const (
	Tenant   = "11111111-1111-1111-1111-111111111111"
	ObjectID = "aaaaaaaa-0000-0000-0000-000000000001"
	// Address is where Azure sees the user connecting from.
	Address = "203.0.113.7"
)

// Refusals are Key Vault's inner error codes for 403 responses, except for
// Gone: such a vault has no address any more.
const (
	NoRole      = "ForbiddenByRbac"
	NoPolicy    = "ForbiddenByPolicy"
	Firewall    = "ForbiddenByFirewall"
	PrivateOnly = "ForbiddenByConnection"
	Gone        = "gone"
)

type Azure struct {
	mu       sync.Mutex
	vaults   []*Vault
	requests []string
	arm      *http.ServeMux
	data     *http.ServeMux

	// Tenants are the ones the user can switch to.
	Tenants []map[string]string
	// GraphPage is how many rows a Resource Graph answer holds.
	GraphPage int
	// Delay is how long every answer takes.
	Delay time.Duration
	// Propagation is how long a change of who can use a vault takes to work.
	Propagation time.Duration
	// Settling is how long a vault takes to finish deleting a secret, a key or
	// a certificate, and to bring one back, after it has said yes.
	Settling time.Duration
	// KeepDates leaves dates alone that a request wants to remove. Microsoft
	// does not say which way the real one does it.
	KeepDates bool
	// ReplacesPolicies makes more permissions for somebody who has an access
	// policy take the place of what they had. Without it they are added to it.
	// Microsoft does not say which way the real one does it.
	ReplacesPolicies bool
	// Intercept, if set, may answer a request itself by returning true.
	Intercept func(w http.ResponseWriter, r *http.Request) bool
	// Roles is what Azure says about each role, by ID. It starts with some of
	// the built-in ones.
	Roles map[string]*Role
	// RolePage is how many roles an answer holds that lists what the user has or
	// may switch on. All of them if it is zero.
	RolePage int
	// ReadsFrom is the scope from which on down the user may read what a role
	// is, such as "/subscriptions/1/resourceGroups/rg". Everywhere if it is empty.
	ReadsFrom string
	// NoLicence means that the tenant has no licence for roles that are given
	// for a time, so that Azure answers no question about them.
	NoLicence bool
	// Looks is how often somebody has to ask how far a certificate is before
	// the vault has made it. Once if it is zero.
	Looks int
	// Ends is how the making of a certificate ends if not in a certificate:
	// Fails, Stopped, or Stalls if it does not end.
	Ends string
}

type Vault struct {
	Name           string
	Subscription   string // empty if the user may not read its name
	SubscriptionID string
	ResourceGroup  string
	Location       string
	RBAC           *bool  // Azure leaves this out for old vaults
	Tenant         string // the package's Tenant if empty
	Unlisted       bool   // the user may use it but has no role to see it
	Refuse         string
	ReadOnly       bool           // the user may not change secrets
	Fixed          bool           // the user may not change who can use the vault
	Manages        []string       // the roles that say what the user may change about the vault, by ID. Anything if nil
	PublicAccess   string         // publicNetworkAccess, which old vaults do not have
	Network        map[string]any // networkAcls in the management API
	Roles          []string       // what the user has been given, by ID
	Policies       []*Policy      // its access policies, which only count where Refuse is NoPolicy
	Eligible       []*Eligible    // what the user may switch on for a time, here or above
	Secrets        []*Object
	Keys           []*Object
	Certificates   []*Object
	Deleted        []*Deleted // secrets that could be brought back
	DeletedKeys    []*Deleted // and keys
	// DeletedCertificates could be brought back as well. The key and the secret
	// of each are among the deleted keys and secrets, and come and go with it.
	DeletedCertificates []*Deleted
	Forgets             bool // what is deleted is gone for good, as in old vaults
	Keeps               int  // for how many days what is deleted can come back, if not for 90
	Protected           bool // nobody can purge what is deleted, as with purge protection
	NoPurge             bool // the user may not purge, whatever else they may do

	changed time.Time // when its roles or its firewall changed
	policed time.Time // when its access policies changed
	was     []*Policy // what they were before that, which the vault goes by until the change has settled
	making  []*making // the certificates that it was asked to make
	asked   int       // how many such requests it has taken
}

// Deleted is a secret that a vault still keeps.
type Deleted struct {
	*Object
	At time.Time
}

// Object is a secret, key or certificate with its versions, oldest first.
type Object struct {
	Name     string
	Versions []*Version
	// Policy is the policy of a certificate that the vault has made, as it was
	// asked for.
	Policy map[string]any

	back time.Time // when it was brought back
}

type Version struct {
	ID          string
	Value       string
	ContentType string
	Disabled    bool
	Created     time.Time
	Updated     time.Time
	Expires     time.Time
	NotBefore   time.Time
	Tags        map[string]string
	Managed     bool             // belongs to a certificate
	Locked      bool             // the certificate's private key cannot leave the vault
	Key         *ecdsa.PublicKey // of an EC key
	Modulus     []byte           // of an RSA key, which has no Key
	Operations  []string         // what a key can be used for. All that its kind can do if nil
	CER         []byte
}

func New(vaults ...*Vault) *Azure {
	a := &Azure{vaults: vaults, GraphPage: 1000, arm: http.NewServeMux(), data: http.NewServeMux(), Roles: builtInRoles()}
	a.arm.HandleFunc("POST /providers/Microsoft.ResourceGraph/resources", a.graph)
	a.arm.HandleFunc("GET /tenants", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, map[string]any{"value": a.Tenants})
	})
	const vault = "/subscriptions/{sub}/resourceGroups/{group}/providers/Microsoft.KeyVault/vaults/{name}"
	a.arm.HandleFunc("GET "+vault, a.manage("2026-02-01", "Microsoft.KeyVault/vaults/read", a.readVault))
	a.arm.HandleFunc("PATCH "+vault, a.manage("2026-02-01", "Microsoft.KeyVault/vaults/write", a.changeVault))
	a.arm.HandleFunc("PUT "+vault+"/accessPolicies/{kind}", a.manage("2026-02-01", "Microsoft.KeyVault/vaults/accessPolicies/write", a.changePolicies))
	a.arm.HandleFunc("PUT "+vault+"/providers/Microsoft.Authorization/roleAssignments/{id}", a.manage("2022-04-01", "Microsoft.Authorization/roleAssignments/write", a.assignRole))
	a.arm.HandleFunc("GET "+vault+"/providers/Microsoft.Authorization/roleEligibilityScheduleInstances", a.manage(pimVersion, "Microsoft.Authorization/roleEligibilityScheduleInstances/read", a.eligible))
	a.arm.HandleFunc("GET "+vault+"/providers/Microsoft.Authorization/roleAssignmentScheduleInstances", a.manage(pimVersion, "Microsoft.Authorization/roleAssignmentScheduleInstances/read", a.assigned))
	// A role can be for a vault and for everything that Azure has above it.
	for _, scope := range []string{vault, "/subscriptions/{sub}/resourceGroups/{group}", "/subscriptions/{sub}", "/providers/Microsoft.Management/managementGroups/{above}", ""} {
		a.arm.HandleFunc("GET "+scope+"/providers/Microsoft.Authorization/roleDefinitions/{id}", asked("2022-04-01", a.roleDefinition))
		a.arm.HandleFunc("PUT "+scope+"/providers/Microsoft.Authorization/roleAssignmentScheduleRequests/{id}", asked(pimVersion, a.activate))
	}
	a.data.HandleFunc("PUT /secrets/{name}", a.setSecret)
	a.data.HandleFunc("PATCH /secrets/{name}/{version}", a.updateSecret)
	a.data.HandleFunc("DELETE /secrets/{name}", a.deleteSecret)
	a.data.HandleFunc("POST /keys/{name}/create", a.createKey)
	a.data.HandleFunc("DELETE /keys/{name}", a.remove("keys"))
	a.data.HandleFunc("DELETE /certificates/{name}", a.remove("certificates"))
	a.data.HandleFunc("POST /certificates/{name}/create", a.createCertificate)
	a.data.HandleFunc("POST /certificates/{name}/import", a.importCertificate)
	a.data.HandleFunc("GET /certificates/{name}/pending", a.pendingCertificate)
	for _, kind := range []string{"secrets", "keys", "certificates"} {
		a.data.HandleFunc("GET /"+kind, a.list(kind))
		a.data.HandleFunc("GET /deleted"+kind, a.listDeleted(kind))
		a.data.HandleFunc("GET /deleted"+kind+"/{name}", a.getDeleted(kind))
		a.data.HandleFunc("POST /deleted"+kind+"/{name}/recover", a.recoverDeleted(kind))
		a.data.HandleFunc("DELETE /deleted"+kind+"/{name}", a.purgeDeleted(kind))
		a.data.HandleFunc("GET /"+kind+"/{name}/versions", a.versions(kind))
		a.data.HandleFunc("GET /"+kind+"/{name}/{version}", a.get(kind))
		a.data.HandleFunc("GET /"+kind+"/{name}/{$}", a.get(kind))
	}
	return a
}

// Add adds a vault while the fake is in use.
func (a *Azure) Add(v *Vault) { a.Change(func() { a.vaults = append(a.vaults, v) }) }

// Requests lists what was asked so far, such as "GET myvault /secrets".
func (a *Azure) Requests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.requests)
}

// Change lets a test or the demo alter vaults while requests are running.
func (a *Azure) Change(change func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	change()
}

func (a *Azure) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if r.Body != nil {
		defer r.Body.Close()
	}
	select {
	case <-time.After(a.Delay):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	w := httptest.NewRecorder()
	host, vault, isVault := strings.Cut(r.URL.Hostname(), ".")
	a.requests = append(a.requests, fmt.Sprintf("%s %s %s", r.Method, host, r.URL.Path))
	switch {
	case a.Intercept != nil && a.Intercept(w, r):
	case r.URL.Hostname() == "management.azure.com":
		a.arm.ServeHTTP(w, r)
	case isVault && vault == "vault.azure.net":
		v := a.vault(host)
		if v == nil || v.Refuse == Gone {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: r.URL.Host, IsNotFound: true}}
		}
		a.authorize(w, r, v)
	default:
		return nil, fmt.Errorf("fakeazure has no %s", r.URL.Host)
	}
	resp := w.Result()
	resp.Request = r
	return resp, nil
}

func (a *Azure) vault(name string) *Vault {
	i := slices.IndexFunc(a.vaults, func(v *Vault) bool { return strings.EqualFold(v.Name, name) })
	if i < 0 {
		return nil
	}
	return a.vaults[i]
}

func (v *Vault) ID() string {
	return fmt.Sprintf("/subscriptions/%s/resourceGroups/%s/providers/Microsoft.KeyVault/vaults/%s", v.SubscriptionID, v.ResourceGroup, v.Name)
}

func (a *Azure) authorize(w http.ResponseWriter, r *http.Request, v *Vault) {
	tenant := cmp.Or(v.Tenant, Tenant)
	from, who := tokenOf(r)
	if from != tenant {
		w.Header().Set("WWW-Authenticate", `Bearer authorization="https://login.microsoftonline.com/`+tenant+`", resource="https://vault.azure.net"`)
		message := "AKV10000: Request is missing a Bearer or PoP token."
		if from != "" {
			message = "AKV10032: Invalid issuer. Expected one of https://sts.windows.net/" + tenant + "/, found https://sts.windows.net/" + from + "/."
		}
		fail(w, http.StatusUnauthorized, "Unauthorized", message, "")
		return
	}
	caller := "appid=04b07795-8ddb-461a-bbee-02f9e1bf7b46;oid=" + ObjectID + ";iss=https://sts.windows.net/" + tenant + "/"
	at := v.Name + ";location=" + v.Location
	kind, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	// A secret by its name, or one of its versions, comes with its value.
	value := kind == "secrets" && r.Method == http.MethodGet && rest != "" && !strings.HasSuffix(rest, "/versions")
	refuse := v.Refuse
	settled := time.Since(v.changed) >= a.Propagation
	what, permission := needs(r)
	roles := v.RBAC != nil && *v.RBAC // or the vault's access policies decide
	policies := v.Policies
	if time.Since(v.policed) < a.Propagation {
		policies = v.was
	}
	if refuse == NoRole && (settled && v.hasReadRoles() || a.reads(v, strings.TrimPrefix(kind, "deleted"), value)) || refuse == Firewall && settled && v.lets(Address) || refuse == NoPolicy && !roles && allows(policies, who, what, permission) {
		refuse = ""
	}
	if refuse == "" && v.ReadOnly && r.Method != http.MethodGet {
		fail(w, http.StatusForbidden, "Forbidden", "Caller is not authorized to perform action on resource.\r\nCaller: "+caller+"\r\nAction: '"+action(r)+"'\r\nVault: "+at+"\r\n", NoRole)
		return
	}
	// Purging is a right of its own, by a role or by an access policy.
	if purges := r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/deleted"); refuse == "" && v.NoPurge && purges {
		what := strings.TrimPrefix(kind, "deleted")
		if v.RBAC != nil && *v.RBAC {
			fail(w, http.StatusForbidden, "Forbidden", "Caller is not authorized to perform action on resource.\r\nCaller: "+caller+"\r\nAction: 'Microsoft.KeyVault/vaults/"+what+"/purge/action'\r\nVault: "+at+"\r\n", NoRole)
		} else {
			fail(w, http.StatusForbidden, "Forbidden", "The user, group or application '"+caller+"' does not have "+what+" purge permission on key vault '"+at+"'. For help resolving this issue, please see https://go.microsoft.com/fwlink/?linkid=2125287", NoPolicy)
		}
		return
	}
	switch refuse {
	case "":
		a.data.ServeHTTP(w, r)
	case NoRole:
		action := kind + "/readMetadata/action"
		if value {
			action = "secrets/getSecret/action"
		}
		fail(w, http.StatusForbidden, "Forbidden", "Caller is not authorized to perform action on resource.\r\nIf role assignments, deny assignments or role definitions were changed recently, please observe propagation time.\r\nCaller: "+caller+"\r\nAction: 'Microsoft.KeyVault/vaults/"+action+"'\r\nResource: '"+strings.ToLower(v.ID())+"'\r\nAssignment: (not found)\r\nDenyAssignmentId: null\r\nDecisionReason: null \r\nVault: "+at+"\r\n", NoRole)
	case NoPolicy:
		fail(w, http.StatusForbidden, "Forbidden", "The user, group or application '"+caller+"' does not have "+what+" "+permission+" permission on key vault '"+at+"'. For help resolving this issue, please see https://go.microsoft.com/fwlink/?linkid=2125287", NoPolicy)
	case Firewall:
		fail(w, http.StatusForbidden, "Forbidden", "Client address is not authorized and caller is not a trusted service.\r\nClient address: "+Address+"\r\nCaller: "+caller+"\r\nVault: "+at, Firewall)
	case PrivateOnly:
		fail(w, http.StatusForbidden, "Forbidden", "Public network access is disabled and request is not from a trusted service nor via an approved private link.\r\nCaller: "+caller+"\r\nVault: "+at, PrivateOnly)
	default:
		fail(w, http.StatusForbidden, "Forbidden", "Refused: "+v.Refuse, v.Refuse)
	}
}

// action is the right that a change needs, as Microsoft's list of what a role
// can allow names it. The fake only knows those of what it does to keys and
// certificates, and names the one for saving a secret for everything else.
func action(r *http.Request) string {
	kind, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	switch {
	case r.Method == http.MethodDelete && (kind == "keys" || kind == "certificates"):
		return "Microsoft.KeyVault/vaults/" + kind + "/delete"
	case r.Method == http.MethodPost && kind == "keys" && strings.HasSuffix(r.URL.Path, "/create"):
		return "Microsoft.KeyVault/vaults/keys/create/action"
	case r.Method == http.MethodPost && kind == "certificates" && strings.HasSuffix(r.URL.Path, "/create"):
		return "Microsoft.KeyVault/vaults/certificates/create/action"
	case r.Method == http.MethodPost && kind == "certificates" && strings.HasSuffix(r.URL.Path, "/import"):
		return "Microsoft.KeyVault/vaults/certificates/import/action"
	}
	return "Microsoft.KeyVault/vaults/secrets/setSecret/action"
}

func fail(w http.ResponseWriter, status int, code, message, inner string) {
	e := map[string]any{"code": code, "message": message}
	if inner != "" {
		e["innererror"] = map[string]any{"code": inner}
	}
	reply(w, status, map[string]any{"error": e})
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (a *Azure) graph(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Query   string `json:"query"`
		Options struct {
			Top       int    `json:"$top"`
			SkipToken string `json:"$skipToken"`
		} `json:"options"`
	}
	body, _ := io.ReadAll(r.Body)
	if json.Unmarshal(body, &q) != nil || !strings.Contains(strings.ToLower(q.Query), "'microsoft.keyvault/vaults'") {
		fail(w, http.StatusBadRequest, "BadRequest", "Please provide below info when asking for support", "")
		return
	}
	from, _ := strconv.Atoi(q.Options.SkipToken)
	rows := make([]map[string]any, 0, len(a.vaults))
	for _, v := range a.vaults {
		if v.Unlisted || cmp.Or(v.Tenant, Tenant) != tenantOf(r) {
			continue
		}
		row := map[string]any{
			"id": v.ID(), "name": v.Name, "location": v.Location, "resourceGroup": strings.ToLower(v.ResourceGroup),
			"subscriptionId": v.SubscriptionID, "subscription": nil,
		}
		if v.Subscription != "" {
			row["subscription"] = v.Subscription
		}
		rows = append(rows, row)
	}
	to := min(from+a.GraphPage, len(rows))
	answer := map[string]any{"totalRecords": len(rows), "count": to - from, "resultTruncated": "false", "facets": []any{}, "data": rows[from:to]}
	if to < len(rows) {
		answer["$skipToken"] = strconv.Itoa(to)
	}
	reply(w, http.StatusOK, answer)
}

func (v *Vault) objects(kind string) []*Object {
	switch kind {
	case "secrets":
		return v.Secrets
	case "keys":
		return v.Keys
	}
	return v.Certificates
}

func (a *Azure) find(r *http.Request, kind string) (*Vault, *Object) {
	host, _, _ := strings.Cut(r.URL.Host, ".")
	v := a.vault(host)
	for _, o := range v.objects(kind) {
		if strings.EqualFold(o.Name, r.PathValue("name")) && time.Since(o.back) >= a.Settling {
			return v, o
		}
	}
	return v, nil
}

const pageSize = 25

// list answers with at most pageSize items and a link to the next page, like
// Key Vault does.
func (a *Azure) list(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, _ := a.find(r, kind)
		var items []map[string]any
		for _, o := range v.objects(kind) {
			if time.Since(o.back) < a.Settling {
				continue
			}
			items = append(items, listed(v, kind, o, o.Versions[len(o.Versions)-1], false))
		}
		// What is being deleted is still in the list for a moment. Microsoft
		// says that a deletion takes a while, and not what a list has meanwhile:
		// that is a guess, for keys and certificates as for secrets.
		for _, d := range *v.gone(kind) {
			if time.Since(d.At) < a.Settling {
				items = append(items, listed(v, kind, d.Object, d.Versions[len(d.Versions)-1], false))
			}
		}
		page(w, r, items)
	}
}

// listed is what a list says about a version. In Microsoft's examples the lists
// of certificates and of a certificate's versions do not say whether Azure
// would keep what is deleted, as those of secrets and keys do, and as a
// certificate that is asked for alone does. So the fake leaves it out there.
// The real one may say it all the same.
func listed(v *Vault, kind string, o *Object, ver *Version, withVersion bool) map[string]any {
	item := describe(v, kind, o, ver, withVersion)
	if kind == "certificates" {
		attributes := item["attributes"].(map[string]any)
		delete(attributes, "recoveryLevel")
		delete(attributes, "recoverableDays")
	}
	return item
}

func (a *Azure) versions(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, o := a.find(r, kind)
		var items []map[string]any
		if o != nil {
			for _, ver := range o.Versions {
				items = append(items, listed(v, kind, o, ver, true))
			}
		}
		page(w, r, items)
	}
}

func page(w http.ResponseWriter, r *http.Request, items []map[string]any) {
	from, _ := strconv.Atoi(r.URL.Query().Get("$skiptoken"))
	from = min(from, len(items)) // items can be gone by now
	to := min(from+pageSize, len(items))
	// An empty list is [] as Azure writes it, and not null.
	answer := map[string]any{"value": append([]map[string]any{}, items[from:to]...), "nextLink": nil}
	if to < len(items) {
		answer["nextLink"] = fmt.Sprintf("https://%s:443%s?api-version=%s&$skiptoken=%d&maxresults=%d", r.URL.Hostname(), r.URL.Path, r.URL.Query().Get("api-version"), to, pageSize)
	}
	reply(w, http.StatusOK, answer)
}

func (a *Azure) get(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, o := a.find(r, kind)
		var ver *Version
		if o != nil {
			ver = o.Versions[len(o.Versions)-1]
			if id := r.PathValue("version"); id == "policy" && kind == "certificates" {
				reply(w, http.StatusOK, policyOf(o))
				return
			} else if id != "" {
				ver = nil
				if i := slices.IndexFunc(o.Versions, func(x *Version) bool { return x.ID == id }); i >= 0 {
					ver = o.Versions[i]
				}
			}
		}
		singular := one(kind)
		if ver == nil {
			fail(w, http.StatusNotFound, singular+"NotFound", fmt.Sprintf("A %s with (name/id) %s was not found in this key vault. If you recently deleted this %[1]s you may be able to recover it using the correct recovery command. For help resolving this issue, please see https://go.microsoft.com/fwlink/?linkid=2125182", strings.ToLower(singular), r.PathValue("name")), "")
			return
		}
		if ver.Disabled && kind != "certificates" {
			fail(w, http.StatusForbidden, "Forbidden", "Operation get is not allowed on a disabled "+strings.ToLower(singular)+".", singular+"Disabled")
			return
		}
		answer := whole(v, kind, o, ver)
		switch {
		case kind == "secrets":
			answer["value"] = ver.Value
		case kind == "certificates" && r.PathValue("version") == "":
			answer["policy"] = policyOf(o)
		}
		reply(w, http.StatusOK, answer)
	}
}

// whole is what Key Vault says about a version that it is asked for alone, or
// that it has changed: a key with its public part, and a certificate as it is,
// with where its key and its secret are.
func whole(v *Vault, kind string, o *Object, ver *Version) map[string]any {
	answer := describe(v, kind, o, ver, true)
	base := fmt.Sprintf("https://%s.vault.azure.net/", v.Name)
	switch kind {
	case "keys":
		delete(answer, "kid")
		key, encode := map[string]any{"kid": base + "keys/" + o.Name + "/" + ver.ID}, base64.RawURLEncoding.EncodeToString
		if ver.Modulus != nil {
			key["kty"], key["n"], key["e"] = "RSA", encode(ver.Modulus), "AQAB"
			key["key_ops"] = []string{"encrypt", "decrypt", "sign", "verify", "wrapKey", "unwrapKey"}
		} else {
			point, _ := ver.Key.Bytes() // a 4, then x and y
			half := len(point) / 2
			key["kty"], key["crv"], key["key_ops"] = "EC", ver.Key.Curve.Params().Name, []string{"sign", "verify"}
			key["x"], key["y"] = encode(point[1:half+1]), encode(point[half+1:])
		}
		if ver.Operations != nil {
			key["key_ops"] = ver.Operations
		}
		answer["key"] = key
	case "certificates":
		answer["kid"] = base + "keys/" + o.Name + "/" + ver.ID
		answer["sid"] = base + "secrets/" + o.Name + "/" + ver.ID
		answer["cer"] = base64.StdEncoding.EncodeToString(ver.CER)
	}
	return answer
}

// policyOf is the one policy that a certificate has for all its versions. It does
// not come along with a version that was asked for.
func policyOf(o *Object) map[string]any {
	if o.Policy != nil {
		return o.Policy
	}
	last := o.Versions[len(o.Versions)-1]
	return map[string]any{
		"key_props":    map[string]any{"exportable": !last.Locked},
		"secret_props": map[string]any{"contentType": cmp.Or(last.ContentType, "application/x-pkcs12")},
		"x509_props":   map[string]any{"subject": "CN=" + o.Name, "sans": map[string]any{"dns_names": []string{o.Name}}},
	}
}

func describe(v *Vault, kind string, o *Object, ver *Version, withVersion bool) map[string]any {
	id := fmt.Sprintf("https://%s.vault.azure.net/%s/%s", v.Name, kind, o.Name)
	if withVersion {
		id += "/" + ver.ID
	}
	attributes := map[string]any{"enabled": !ver.Disabled, "recoveryLevel": "Recoverable", "recoverableDays": days}
	if v.Keeps > 0 {
		attributes["recoveryLevel"], attributes["recoverableDays"] = "CustomizedRecoverable", v.Keeps
	}
	if v.Forgets {
		attributes["recoveryLevel"], attributes["recoverableDays"] = "Purgeable", 0
	} else if !v.Protected {
		attributes["recoveryLevel"] = attributes["recoveryLevel"].(string) + "+Purgeable"
	}
	for name, t := range map[string]time.Time{"created": ver.Created, "updated": ver.Updated, "exp": ver.Expires, "nbf": ver.NotBefore} {
		if !t.IsZero() {
			attributes[name] = t.Unix()
		}
	}
	item := map[string]any{"id": id, "attributes": attributes}
	if ver.Tags != nil {
		item["tags"] = ver.Tags
	}
	if ver.Managed {
		item["managed"] = true
	}
	switch kind {
	case "keys":
		delete(item, "id")
		item["kid"] = id
	case "secrets":
		if ver.ContentType != "" {
			item["contentType"] = ver.ContentType
		}
	case "certificates":
		sum := sha1.Sum(ver.CER)
		item["x5t"] = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	return item
}

// VersionID returns a new random version ID.
func VersionID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// NewKey returns a public key for a key object.
func NewKey() *ecdsa.PublicKey {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return &k.PublicKey
}

// NewCertificate returns a self-signed certificate in DER form.
func NewCertificate(name string, from, to time.Time) []byte {
	der, _ := newCertificate(name, from, to)
	return der
}

// AddCertificate adds a certificate with the key and the secret that Key Vault
// makes for it. The secret is a PKCS #12 file without a password, and holds the
// private key.
func (v *Vault) AddCertificate(name, host string, from, to time.Time) {
	der, k := newCertificate(host, from, to)
	c, err := x509.ParseCertificate(der)
	if err != nil {
		panic(err)
	}
	file, err := pkcs12.LegacyDES.Encode(k, c, nil, "")
	if err != nil {
		panic(err)
	}
	id := VersionID() // the same for all three
	version := func(change func(*Version)) *Object {
		x := &Version{ID: id, Created: from, Updated: from, NotBefore: from, Expires: to}
		change(x)
		return &Object{Name: name, Versions: []*Version{x}}
	}
	v.Certificates = append(v.Certificates, version(func(x *Version) { x.CER = der }))
	v.Keys = append(v.Keys, version(func(x *Version) { x.Key, x.Managed = &k.PublicKey, true }))
	v.Secrets = append(v.Secrets, version(func(x *Version) {
		x.Value, x.ContentType, x.Managed = base64.StdEncoding.EncodeToString(file), "application/x-pkcs12", true
	}))
}

func newCertificate(name string, from, to time.Time) ([]byte, *ecdsa.PrivateKey) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	t := &x509.Certificate{SerialNumber: big.NewInt(from.Unix()), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}, NotBefore: from, NotAfter: to}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &k.PublicKey, k)
	if err != nil {
		panic(err)
	}
	return der, k
}
