package fakeazure

import (
	"cmp"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// The built-in roles that open a vault to readers.
const (
	SecretsUser = "4633458b-17de-408a-b874-0445c86b69e6"
	Reader      = "21090545-7ca7-4776-b22c-e363652d74d2"
)

func (v *Vault) hasReadRoles() bool {
	return slices.Contains(v.Roles, SecretsUser) && slices.Contains(v.Roles, Reader)
}

// lets tells whether the vault's firewall has a rule for address.
func (v *Vault) lets(address string) bool {
	rules, _ := v.Network["ipRules"].([]any)
	return slices.ContainsFunc(rules, func(rule any) bool {
		r, _ := rule.(map[string]any)
		p, err := netip.ParsePrefix(fmt.Sprint(r["value"]))
		return err == nil && p.Contains(netip.MustParseAddr(address))
	})
}

// setSecret adds a version, and the secret if there is none with that name.
func (a *Azure) setSecret(w http.ResponseWriter, r *http.Request) {
	v, o := a.find(r, "secrets")
	name := r.PathValue("name")
	if v.deleted("secrets", name) >= 0 {
		fail(w, http.StatusConflict, "Conflict", "Secret "+name+" is currently in a deleted but recoverable state, and its name cannot be reused; in this state, the secret can only be recovered or purged.", "ObjectIsDeletedButRecoverable")
		return
	}
	var body struct {
		Value       *string           `json:"value"`
		ContentType string            `json:"contentType"`
		Tags        map[string]string `json:"tags"`
		Attributes  struct {
			Enabled *bool  `json:"enabled"`
			Expires *int64 `json:"exp"`
			From    *int64 `json:"nbf"`
		} `json:"attributes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Value == nil {
		fail(w, http.StatusBadRequest, "BadParameter", "Property value is required.", "")
		return
	}
	if len(*body.Value) > 25600 {
		fail(w, http.StatusBadRequest, "BadParameter", "The value of the secret is too long. It can have up to 25600 characters.", "")
		return
	}
	now := time.Now().Truncate(time.Second)
	ver := &Version{ID: VersionID(), Value: *body.Value, ContentType: body.ContentType, Tags: body.Tags, Created: now, Updated: now}
	ver.Disabled = body.Attributes.Enabled != nil && !*body.Attributes.Enabled
	if t := body.Attributes.Expires; t != nil {
		ver.Expires = time.Unix(*t, 0)
	}
	if t := body.Attributes.From; t != nil {
		ver.NotBefore = time.Unix(*t, 0)
	}
	if o == nil {
		o = &Object{Name: name}
		v.Secrets = append(v.Secrets, o)
	}
	o.Versions = append(o.Versions, ver)
	answer := describe(v, "secrets", o, ver, true)
	answer["value"] = ver.Value
	reply(w, http.StatusOK, answer)
}

// updateSecret changes what the request names and leaves the rest alone.
func (a *Azure) updateSecret(w http.ResponseWriter, r *http.Request) {
	v, o := a.find(r, "secrets")
	i := -1
	if o != nil {
		i = slices.IndexFunc(o.Versions, func(x *Version) bool { return x.ID == r.PathValue("version") })
	}
	if i < 0 {
		fail(w, http.StatusNotFound, "SecretNotFound", "A secret with (name/id) "+r.PathValue("name")+"/"+r.PathValue("version")+" was not found in this key vault.", "")
		return
	}
	var body struct {
		Value       any               `json:"value"`
		ContentType *string           `json:"contentType"`
		Tags        map[string]string `json:"tags"`
		Attributes  map[string]any    `json:"attributes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Value != nil {
		fail(w, http.StatusBadRequest, "BadParameter", "The value of a secret cannot be changed.", "")
		return
	}
	ver := o.Versions[i]
	if body.ContentType != nil {
		ver.ContentType = *body.ContentType
	}
	if body.Tags != nil {
		ver.Tags = body.Tags
	}
	if on, ok := body.Attributes["enabled"].(bool); ok {
		ver.Disabled = !on
	}
	for name, at := range map[string]*time.Time{"exp": &ver.Expires, "nbf": &ver.NotBefore} {
		switch to, ok := body.Attributes[name]; {
		case ok && to == nil && !a.KeepDates:
			*at = time.Time{}
		case to != nil:
			*at = time.Unix(int64(to.(float64)), 0)
		}
	}
	ver.Updated = time.Now().Truncate(time.Second)
	reply(w, http.StatusOK, describe(v, "secrets", o, ver, true))
}

// createKey makes a key, or a new version of the key that has the name.
// Microsoft says what a request can hold and what the yes to it holds, and that
// a name that is taken gets a new version. It does not say how the real one
// refuses a request. So these are guesses: that a kind, a size or a curve
// which it does not make is a 400 with the code BadParameter, as is a size for
// an EC key and a curve for an RSA key, that a request without a size or a
// curve gets 2048 bits or P-256, that one which names no operations gets all
// that its kind can do, and that the key of a certificate gets no version,
// with a 403 in the words of a secret that belongs to one. The words for a
// name that a deleted key holds are those for a secret. An RSA key here has
// random bytes for a modulus: nothing can be encrypted with it.
func (a *Azure) createKey(w http.ResponseWriter, r *http.Request) {
	v, o := a.find(r, "keys")
	name := r.PathValue("name")
	if v.deleted("keys", name) >= 0 {
		fail(w, http.StatusConflict, "Conflict", "Key "+name+" is currently in a deleted but recoverable state, and its name cannot be reused; in this state, the key can only be recovered or purged.", "ObjectIsDeletedButRecoverable")
		return
	}
	if o != nil && o.Versions[len(o.Versions)-1].Managed {
		fail(w, http.StatusForbidden, "Forbidden", "Operation \"create\" is not allowed on a managed key.", "")
		return
	}
	var body struct {
		Kind       string            `json:"kty"`
		Size       int               `json:"key_size"`
		Curve      string            `json:"crv"`
		Operations []string          `json:"key_ops"`
		Tags       map[string]string `json:"tags"`
		Attributes struct {
			Enabled *bool  `json:"enabled"`
			Expires *int64 `json:"exp"`
			From    *int64 `json:"nbf"`
		} `json:"attributes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Kind == "" {
		fail(w, http.StatusBadRequest, "BadParameter", "Property kty is required.", "")
		return
	}
	now := time.Now().Truncate(time.Second)
	ver := &Version{ID: VersionID(), Operations: body.Operations, Tags: body.Tags, Created: now, Updated: now}
	curve := map[string]elliptic.Curve{"P-256": elliptic.P256(), "P-384": elliptic.P384(), "P-521": elliptic.P521()}[cmp.Or(body.Curve, "P-256")]
	switch {
	case body.Kind == "RSA" && body.Curve == "" && slices.Contains([]int{0, 2048, 3072, 4096}, body.Size):
		ver.Modulus = make([]byte, cmp.Or(body.Size, 2048)/8)
		_, _ = rand.Read(ver.Modulus)
		ver.Modulus[0] |= 0x80 // or it would be a shorter one
	case body.Kind == "EC" && body.Size == 0 && curve != nil:
		k, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			panic(err)
		}
		ver.Key = &k.PublicKey
	default:
		fail(w, http.StatusBadRequest, "BadParameter", "The fake only makes RSA keys of 2048, 3072 or 4096 bits and EC keys on P-256, P-384 or P-521.", "")
		return
	}
	ver.Disabled = body.Attributes.Enabled != nil && !*body.Attributes.Enabled
	if t := body.Attributes.Expires; t != nil {
		ver.Expires = time.Unix(*t, 0)
	}
	if t := body.Attributes.From; t != nil {
		ver.NotBefore = time.Unix(*t, 0)
	}
	if o == nil {
		o = &Object{Name: name}
		v.Keys = append(v.Keys, o)
	}
	o.Versions = append(o.Versions, ver)
	reply(w, http.StatusOK, whole(v, "keys", o, ver))
}

// days is how long a vault keeps what is deleted.
const days = 90

// one is what Key Vault calls one thing of a kind.
func one(kind string) string {
	return map[string]string{"secrets": "Secret", "keys": "Key", "certificates": "Certificate"}[kind]
}

// with is a kind and what comes and goes with it. For a certificate that is
// its key and its secret.
func with(kind string) []string {
	if kind == "certificates" {
		return []string{"certificates", "keys", "secrets"}
	}
	return []string{kind}
}

// live is what a vault has of a kind, and gone what it keeps of it once that is
// deleted.
func (v *Vault) live(kind string) *[]*Object {
	switch kind {
	case "secrets":
		return &v.Secrets
	case "keys":
		return &v.Keys
	}
	return &v.Certificates
}

func (v *Vault) gone(kind string) *[]*Deleted {
	switch kind {
	case "secrets":
		return &v.Deleted
	case "keys":
		return &v.DeletedKeys
	}
	return &v.DeletedCertificates
}

// deleted is where something deleted is in the list of its kind, or -1.
func (v *Vault) deleted(kind, name string) int {
	return slices.IndexFunc(*v.gone(kind), func(d *Deleted) bool { return strings.EqualFold(d.Name, name) })
}

func (d *Deleted) describe(v *Vault, kind string) map[string]any {
	answer := describe(v, kind, d.Object, d.Versions[len(d.Versions)-1], false)
	answer["recoveryId"] = "https://" + v.Name + ".vault.azure.net/deleted" + kind + "/" + d.Name
	answer["deletedDate"], answer["scheduledPurgeDate"] = d.At.Unix(), d.At.AddDate(0, 0, cmp.Or(v.Keeps, days)).Unix()
	return answer
}

// DeleteCertificate deletes a certificate as Key Vault does: its key and its
// secret go with it.
func (v *Vault) DeleteCertificate(name string, at time.Time) {
	for _, kind := range with("certificates") {
		live, gone := v.live(kind), v.gone(kind)
		if i := slices.IndexFunc(*live, func(o *Object) bool { return o.Name == name }); i >= 0 {
			*gone = append(*gone, &Deleted{(*live)[i], at})
			*live = slices.Delete(*live, i, i+1)
		}
	}
}

func (a *Azure) deleteSecret(w http.ResponseWriter, r *http.Request) {
	v, o := a.find(r, "secrets")
	if o == nil {
		fail(w, http.StatusNotFound, "SecretNotFound", "A secret with (name/id) "+r.PathValue("name")+" was not found in this key vault.", "")
		return
	}
	if o.Versions[len(o.Versions)-1].Managed {
		fail(w, http.StatusForbidden, "Forbidden", "Operation \"delete\" is not allowed on a managed secret.", "")
		return
	}
	v.Secrets = slices.DeleteFunc(v.Secrets, func(other *Object) bool { return other == o })
	d := &Deleted{o, time.Now()}
	answer := d.describe(v, "secrets")
	if v.Forgets {
		for _, name := range []string{"recoveryId", "deletedDate", "scheduledPurgeDate"} {
			delete(answer, name)
		}
	} else {
		v.Deleted = append(v.Deleted, d)
	}
	reply(w, http.StatusOK, answer)
}

// remove deletes a key with all its versions, as deleteSecret deletes a secret,
// or a certificate, whose key and whose secret go with it. Microsoft says what
// the yes to that holds. It does not say in which words the real one refuses to
// delete the key of a certificate alone, nor one that the vault does not have,
// so both are guesses. So is what a vault that keeps nothing leaves out of its
// yes, which is what deleteSecret leaves out.
func (a *Azure) remove(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, o := a.find(r, kind)
		if o == nil {
			fail(w, http.StatusNotFound, one(kind)+"NotFound", "A "+strings.ToLower(one(kind))+" with (name/id) "+r.PathValue("name")+" was not found in this key vault.", "")
			return
		}
		last := o.Versions[len(o.Versions)-1]
		if last.Managed {
			fail(w, http.StatusForbidden, "Forbidden", "Operation \"delete\" is not allowed on a managed "+strings.ToLower(one(kind))+".", "")
			return
		}
		answer, at := whole(v, kind, o, last), time.Now()
		if kind == "certificates" {
			answer["policy"] = policyOf(o)
		}
		for _, part := range with(kind) {
			live := v.live(part)
			i := slices.IndexFunc(*live, func(other *Object) bool { return strings.EqualFold(other.Name, o.Name) })
			if i < 0 {
				continue
			}
			if !v.Forgets {
				*v.gone(part) = append(*v.gone(part), &Deleted{(*live)[i], at})
			}
			*live = slices.Delete(*live, i, i+1)
		}
		if !v.Forgets {
			answer["recoveryId"] = "https://" + v.Name + ".vault.azure.net/deleted" + kind + "/" + o.Name
			answer["deletedDate"], answer["scheduledPurgeDate"] = at.Unix(), at.AddDate(0, 0, cmp.Or(v.Keeps, days)).Unix()
		}
		reply(w, http.StatusOK, answer)
	}
}

func (a *Azure) listDeleted(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, _ := a.find(r, kind)
		if v.Forgets {
			fail(w, http.StatusBadRequest, "NotSupported", "Operation is not enabled for this vault.", "SoftDeleteNotEnabledForVault")
			return
		}
		var items []map[string]any
		for _, d := range *v.gone(kind) {
			if time.Since(d.At) >= a.Settling {
				items = append(items, d.describe(v, kind))
			}
		}
		page(w, r, items)
	}
}

// kept finds what a request is about among the deleted things of a kind, or
// says that it is not there.
func (a *Azure) kept(w http.ResponseWriter, r *http.Request, kind string) (*Vault, *Deleted) {
	v, _ := a.find(r, kind)
	i := v.deleted(kind, r.PathValue("name"))
	if i < 0 {
		fail(w, http.StatusNotFound, one(kind)+"NotFound", "Deleted "+one(kind)+" not found: "+r.PathValue("name"), "")
		return v, nil
	}
	return v, (*v.gone(kind))[i]
}

func (a *Azure) getDeleted(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, _ := a.find(r, kind)
		i := v.deleted(kind, r.PathValue("name"))
		if i < 0 || time.Since((*v.gone(kind))[i].At) < a.Settling {
			fail(w, http.StatusNotFound, one(kind)+"NotFound", "Deleted "+one(kind)+" not found: "+r.PathValue("name"), "")
			return
		}
		reply(w, http.StatusOK, (*v.gone(kind))[i].describe(v, kind))
	}
}

// recoverDeleted brings something back, and with a certificate its key and its
// secret. Microsoft does not say in which words the real one refuses to bring
// those two back by themselves.
func (a *Azure) recoverDeleted(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, d := a.kept(w, r, kind)
		if d == nil {
			return
		}
		last := d.Versions[len(d.Versions)-1]
		if time.Since(d.At) < a.Settling {
			fail(w, http.StatusConflict, "Conflict", one(kind)+" "+d.Name+" is currently being deleted.", "ObjectIsBeingDeleted")
			return
		}
		if last.Managed {
			fail(w, http.StatusForbidden, "Forbidden", "Operation \"recover\" is not allowed on a managed "+strings.ToLower(one(kind))+".", "")
			return
		}
		for _, part := range with(kind) {
			if i := v.deleted(part, d.Name); i >= 0 {
				o := (*v.gone(part))[i].Object
				o.back = time.Now()
				*v.live(part) = append(*v.live(part), o)
				*v.gone(part) = slices.Delete(*v.gone(part), i, i+1)
			}
		}
		answer := describe(v, kind, d.Object, last, true)
		if kind == "keys" {
			answer = map[string]any{"key": map[string]any{"kid": answer["kid"]}, "attributes": answer["attributes"]}
		}
		reply(w, http.StatusOK, answer)
	}
}

// purgeDeleted removes something deleted for good, at once, and with a
// certificate its key and its secret. Microsoft does not say in which words the
// real one refuses that where a vault is protected, or for those two alone.
func (a *Azure) purgeDeleted(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, d := a.kept(w, r, kind)
		switch {
		case d == nil:
		case v.Protected:
			fail(w, http.StatusForbidden, "Forbidden", "The vault has purge protection, so the "+strings.ToLower(one(kind))+" cannot be purged.", "")
		case d.Versions[len(d.Versions)-1].Managed:
			fail(w, http.StatusForbidden, "Forbidden", "Operation \"purge\" is not allowed on a managed "+strings.ToLower(one(kind))+".", "")
		default:
			for _, part := range with(kind) {
				if i := v.deleted(part, d.Name); i >= 0 {
					*v.gone(part) = slices.Delete(*v.gone(part), i, i+1)
				}
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}
}

// manage checks what Azure checks before it changes a vault's settings.
func (a *Azure) manage(version, action string, do func(http.ResponseWriter, *http.Request, *Vault)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v := a.vault(r.PathValue("name"))
		scope, _, _ := strings.Cut(r.URL.Path, "/providers/Microsoft.Authorization/")
		scope = strings.TrimSuffix(scope, "/accessPolicies/"+r.PathValue("kind"))
		switch {
		case tenantOf(r) == "":
			fail(w, http.StatusUnauthorized, "AuthenticationFailed", "Authentication failed. The 'Authorization' header is missing.", "")
		case r.URL.Query().Get("api-version") < version:
			fail(w, http.StatusBadRequest, "InvalidApiVersionParameter", "The api-version '"+r.URL.Query().Get("api-version")+"' is invalid.", "")
		case v == nil || !strings.EqualFold(scope, v.ID()):
			fail(w, http.StatusNotFound, "ResourceNotFound", "The Resource '"+scope+"' was not found.", "")
		case r.Method != http.MethodGet && (v.Fixed || v.Manages != nil && !a.may(v, action)):
			fail(w, http.StatusForbidden, "AuthorizationFailed", "The client '"+User+"' with object id '"+ObjectID+"' does not have authorization to perform action '"+action+"' over scope '"+scope+"' or the scope is invalid. If access was recently granted, please refresh your credentials.", "")
		default:
			do(w, r, v)
		}
	}
}

func (a *Azure) readVault(w http.ResponseWriter, _ *http.Request, v *Vault) {
	properties := map[string]any{"enableRbacAuthorization": v.RBAC, "vaultUri": "https://" + v.Name + ".vault.azure.net/"}
	properties["tenantId"], properties["accessPolicies"] = cmp.Or(v.Tenant, Tenant), v.policies()
	if v.PublicAccess != "" {
		properties["publicNetworkAccess"] = v.PublicAccess
	}
	if v.Network != nil {
		properties["networkAcls"] = v.Network
	}
	// Azure leaves out the days of vaults from before they could be chosen, and
	// protection against purging unless it is on.
	properties["enableSoftDelete"] = !v.Forgets
	if v.Keeps > 0 {
		properties["softDeleteRetentionInDays"] = v.Keeps
	}
	if v.Protected {
		properties["enablePurgeProtection"] = true
	}
	reply(w, http.StatusOK, map[string]any{"id": v.ID(), "name": v.Name, "type": "Microsoft.KeyVault/vaults", "location": v.Location, "properties": properties})
}

// changeVault only knows how to change the firewall, which it replaces as a
// whole.
func (a *Azure) changeVault(w http.ResponseWriter, r *http.Request, v *Vault) {
	var body map[string]map[string]map[string]any
	d := json.NewDecoder(r.Body)
	d.UseNumber() // or big numbers would not survive
	if err := d.Decode(&body); err != nil || len(body) != 1 || len(body["properties"]) != 1 || body["properties"]["networkAcls"] == nil {
		fail(w, http.StatusBadRequest, "BadRequest", "The fake only changes networkAcls.", "")
		return
	}
	network := body["properties"]["networkAcls"]
	rules, _ := network["ipRules"].([]any)
	for _, rule := range rules {
		value := fmt.Sprint(rule.(map[string]any)["value"])
		if p, err := netip.ParsePrefix(value); err != nil || !p.Addr().Is4() || p.Addr().IsPrivate() {
			fail(w, http.StatusBadRequest, "VaultNetworkRulesInvalid", "'"+value+"' is not a public IPv4 address range.", "")
			return
		}
	}
	v.Network, v.changed = network, time.Now()
	a.readVault(w, r, v)
}

func (a *Azure) assignRole(w http.ResponseWriter, r *http.Request, v *Vault) {
	var body struct {
		Properties struct {
			Role      string `json:"roleDefinitionId"`
			Principal string `json:"principalId"`
			Type      string `json:"principalType"`
		} `json:"properties"`
	}
	err := json.NewDecoder(r.Body).Decode(&body)
	role, ok := strings.CutPrefix(body.Properties.Role, "/subscriptions/"+v.SubscriptionID+"/providers/Microsoft.Authorization/roleDefinitions/")
	switch {
	case err != nil || !ok || body.Properties.Principal != ObjectID || body.Properties.Type != "User":
		fail(w, http.StatusBadRequest, "BadRequest", "The fake only gives roles to its user.", "")
	case slices.Contains(v.Roles, role):
		fail(w, http.StatusConflict, "RoleAssignmentExists", "The role assignment already exists.", "")
	default:
		v.Roles, v.changed = append(v.Roles, role), time.Now()
		reply(w, http.StatusCreated, map[string]any{"id": r.URL.Path, "type": "Microsoft.Authorization/roleAssignments", "name": r.PathValue("id"), "properties": body.Properties})
	}
}
