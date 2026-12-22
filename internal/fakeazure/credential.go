package fakeazure

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
)

// User is the name of the fake's usual user.
const User = "ada@contoso.com"

// Credential gives out tokens that only the fake accepts.
type Credential struct {
	User string // if not the usual one
	// Elsewhere is the user's object ID in every other tenant than the fake's
	// own. Azure knows a person by another one in each tenant. The same one
	// everywhere if it is empty.
	Elsewhere string
}

func (c Credential) GetToken(_ context.Context, o policy.TokenRequestOptions) (azcore.AccessToken, error) {
	tenant, object := cmp.Or(o.TenantID, Tenant), cmp.Or(c.User, ObjectID)
	if tenant != Tenant {
		object = cmp.Or(c.Elsewhere, object)
	}
	claims, err := json.Marshal(map[string]string{"tid": tenant, "oid": object, "upn": cmp.Or(c.User, User)})
	if err != nil {
		return azcore.AccessToken{}, err
	}
	encode := base64.RawURLEncoding.EncodeToString
	return azcore.AccessToken{Token: encode([]byte(`{"alg":"none"}`)) + "." + encode(claims) + ".fake", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

// tenantOf returns the tenant that a request's token is for, if it has one.
func tenantOf(r *http.Request) string {
	tenant, _ := tokenOf(r)
	return tenant
}

// tokenOf returns the tenant that a request's token is for, and the object ID
// that whoever asks has there, if the request has a token.
func tokenOf(r *http.Request) (tenant, object string) {
	parts := strings.Split(r.Header.Get("Authorization"), ".")
	if len(parts) != 3 {
		return "", ""
	}
	var claims struct {
		Tenant string `json:"tid"`
		Object string `json:"oid"`
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(b, &claims) != nil {
		return "", ""
	}
	return claims.Tenant, claims.Object
}
