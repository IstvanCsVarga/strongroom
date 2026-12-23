// Package azure finds the user's Key Vaults and reads what is in them.
package azure

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	azlog "github.com/Azure/azure-sdk-for-go/sdk/azcore/log"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resourcegraph/armresourcegraph"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"

	"github.com/IstvanCsVarga/strongroom/internal/auth"
)

// Client works with the vaults one user can reach in one tenant.
type Client struct {
	// Tenant is the one that the user is signed in to. Azure knows them by
	// another object ID in each tenant, so who they are here says nothing about
	// a vault that belongs to another one.
	Tenant auth.TenantID

	// Session is over when the user has signed out, or signed in to something
	// else: a client is for one session, and the user's yes to a change was
	// to a change in that one. Nothing that changes anything leaves after
	// that, see leaving, and what is read before a change ends with it, list
	// or not: see inSession. The error says then that the change was not
	// sent, see Over. A change that is on its way to Azure is left alone, and
	// what Strongroom looks at after Azure's yes to it ends with the session
	// as well: see settling.
	Session context.Context

	cred    azcore.TokenCredential
	client  *http.Client
	options policy.ClientOptions

	mu     sync.Mutex
	vaults map[string]*vaultClient
}

// vaultClient holds on to a vault's SDK clients, because each of them asks the
// vault how to sign in before its first request.
type vaultClient struct {
	secrets      *azsecrets.Client
	keys         *azkeys.Client
	certificates *azcertificates.Client
}

// The SDK writes what Azure answers to the terminal for whoever starts
// Strongroom with AZURE_SDK_GO_LOGGING set, before Strongroom has seen the
// answer, and Azure's no can repeat what it was sent. What Strongroom logs is
// in its own words. The SDK reads that variable as the program starts, and
// looks at what it has read with every request, without a lock. So this is
// taken away here, before there is a request, and not when a client is made.
func init() { azlog.SetListener(nil) }

func New(cred azcore.TokenCredential, client *http.Client) *Client {
	c := &Client{
		Session: context.Background(),
		cred:    cred,
		client:  client,
		options: policy.ClientOptions{
			Cloud:     cloud.AzurePublic,
			Transport: client,
			Retry:     policy.RetryOptions{MaxRetries: 2, RetryDelay: 500 * time.Millisecond, MaxRetryDelay: 10 * time.Second},
			// Shows up in the vault owner's audit log.
			Telemetry: policy.TelemetryOptions{ApplicationID: "strongroom"},
		},
		vaults: map[string]*vaultClient{},
	}
	// The SDK runs these after its own policy, which signs in.
	c.options.PerRetryPolicies = []policy.Policy{leaving{c}}
	return c
}

// Vault is a Key Vault in a subscription the user can see.
type Vault struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Subscription   string `json:"subscription"` // its ID if the user may not read its name
	SubscriptionID string `json:"subscriptionId"`
	ResourceGroup  string `json:"resourceGroup"`
	Location       string `json:"location"`
}

// Taken from Microsoft's samples for Resource Graph. The tests only run it on
// fakes, which do not understand it, so try a change on the real Azure.
const vaultQuery = `resources
| where type =~ 'microsoft.keyvault/vaults'
| join kind=leftouter (resourcecontainers | where type =~ 'microsoft.resources/subscriptions' | project subscriptionId, subscription = name) on subscriptionId
| project id, name, location, resourceGroup, subscriptionId, subscription
| order by id asc`

// Azure sends a hundred vaults to a page, so this many pages are a hundred
// thousand vaults, which nobody has. The number only keeps a list that goes
// on and on from keeping Strongroom, and a change that waits for the list.
const maxVaultPages = 1000

// These are what Vaults says where Azure has answered, and what has come is
// no list of the vaults, or none in time. Unsent adds what that means for a
// change that has waited for it.
var (
	errNoAnswer = &finding{Unreachable, "Azure did not answer in time"}
	errNoList   = &finding{Intercepted, "what came back for the list of your vaults is not a list as Azure sends it"}
	errPart     = &finding{Other, "Azure sent only a part of the list of your vaults, and no way to read the rest"}
	errNoEnd    = &finding{Other, "Azure's list of your vaults did not end"}
)

// Vaults lists every vault in the tenant that the user can see, by name. Azure
// leaves out vaults where the user has only data roles, such as Key Vault
// Secrets User.
//
// A session reads this list for all its calls that wait for it, and a call
// that is given up does not end the read. So the read ends by itself: each
// page of the list has two minutes, and the list has maxVaultPages pages at
// most.
//
// Whoever gets the list goes by the vaults that it has and by those that it
// does not have. So it is all of the list or an error. A page without a list
// is no empty one. At the end of the list, where Azure names no next page, the
// number of rows decides: Azure says with each page how many rows there are
// in all, and the list is a part if fewer have come in all its pages, counted
// as Azure sent them. A vault that comes twice has come once, and the list has
// it once: Azure's rows are told apart by their ID, and the second row is not
// the vault that is missing. Azure also says of a page whether it was cut short, and
// by Microsoft's text on paging it can say so of one that has all there is. So
// that word decides only where the number is missing: the list is whole then
// if the word is "false", and an answer with neither is not Azure's.
//
// A row whose name cannot be a vault's is left out, and an empty list is the
// list of somebody who has no vault.
//
// The error is for all those calls as well, so Azure's no comes as Strongroom
// has sorted it. Every other error is what it was: who has to sign in is told
// by its type.
func (c *Client) Vaults(ctx context.Context) ([]Vault, error) {
	graph, err := armresourcegraph.NewClient(c.cred, c.armOptions())
	if err != nil {
		return nil, err
	}
	vaults, sent := []Vault{}, int64(0) // sent counts the rows as they came
	came := map[string]bool{}           // the IDs of those rows
	options := &armresourcegraph.QueryRequestOptions{ResultFormat: new(armresourcegraph.ResultFormatObjectArray)}
	for pages := 1; ; pages++ {
		page, err := func() (armresourcegraph.ClientResourcesResponse, error) {
			ctx, cancel := context.WithTimeout(ctx, patience)
			defer cancel()
			page, err := graph.Resources(ctx, armresourcegraph.QueryRequest{Query: new(vaultQuery), Options: options}, nil)
			if err != nil && ctx.Err() == context.DeadlineExceeded {
				err = errNoAnswer
			}
			return page, err
		}()
		// Every call that waits for this list asks what went wrong, and the
		// SDK's error reads Azure's answer again each time it is asked. That is
		// not for many at once, so the answer is sorted here, once.
		if refused := (*azcore.ResponseError)(nil); errors.As(err, &refused) {
			return nil, &retold{*explainResponse(refused)}
		}
		if err != nil {
			return nil, err
		}
		if page.Data == nil {
			return nil, errNoList
		}
		raw, err := json.Marshal(page.Data)
		if err != nil {
			return nil, err
		}
		var rows []Vault
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, fmt.Errorf("could not read the list of vaults: %w", err)
		}
		for _, v := range rows {
			if id := strings.ToLower(v.ID); id != "" { // Azure does not go by the case of an ID
				if came[id] {
					continue
				}
				came[id] = true
			}
			sent++
			if _, err := vaultURL(v.Name); err != nil {
				continue
			}
			v.Subscription = cmp.Or(v.Subscription, v.SubscriptionID)
			vaults = append(vaults, v)
		}
		if page.SkipToken == nil || *page.SkipToken == "" {
			switch total, cut := page.TotalRecords, value(page.ResultTruncated); {
			case total != nil && sent < *total, total == nil && cut == armresourcegraph.ResultTruncatedTrue:
				return nil, errPart
			case total == nil && cut != armresourcegraph.ResultTruncatedFalse:
				return nil, errNoList
			}
			break
		}
		if pages == maxVaultPages {
			return nil, errNoEnd
		}
		options.SkipToken = page.SkipToken
	}
	slices.SortFunc(vaults, func(a, b Vault) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	return vaults, nil
}

// Unsent is for the reason why a list of the vaults has not come, and a call
// that has waited for that list with a context from ForChange. Whatever the
// reason is, the call hears as well that its change was not sent, and the
// reason stays what it was. Only an error that tells who has to sign in goes
// back as it is: the window goes by what it is, as after every other change.
func Unsent(ctx context.Context, err error) error {
	if err == nil || ctx.Value(forChangeKey{}) == nil {
		return err
	}
	if need, other := (*auth.SignInRequiredError)(nil), (*auth.OtherUserError)(nil); errors.As(err, &need) || errors.As(err, &other) || errors.Is(err, auth.ErrNoCLI) {
		return err
	}
	switch none, _ := err.(*finding); {
	case none == errNoAnswer:
		return errLate // which says the same, and Late knows it
	case none != nil: // Strongroom's own words
		return &finding{none.reason, none.message + ", so the change was not sent"}
	}
	p := *Explain(err)
	p.Message = "Azure's list of your vaults did not come, so the change was not sent: " + p.Message
	return &retold{p}
}

// Wait is for a call that waits for the list of vaults that its session
// reads. With a context from ForChange all the waiting in wait has two
// minutes, whatever becomes of the read, and the error says so if they are
// over: no list has come in time then, and nothing was sent. The two minutes
// are not for each page, as they are for the read: the call does not read.
// A Wait inside another one ends with the outer one at the latest.
func Wait(ctx context.Context, wait func(context.Context) error) error {
	_, err := inTime(ctx, func(ctx context.Context) (struct{}, error) { return struct{}{}, wait(ctx) })
	return err
}

// ForWaits is ForChange for a call that waits for the list of vaults more
// than once before it changes anything, as a copy does. With this context
// all of its Waits have two minutes together, from now on, and each says
// that Azure did not answer in time if they are over. It is for those waits
// and for nothing else of the call.
func ForWaits(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ForChange(ctx), patience)
}

var (
	vaultName = regexp.MustCompile(`^[A-Za-z](-?[A-Za-z0-9])+$`)
	itemName  = regexp.MustCompile(`^[0-9A-Za-z-]{1,127}$`)
	versionID = regexp.MustCompile(`^([0-9a-f]{32})?$`)
)

// quoted is what the window has named, for an error that says that it is not
// what it should be: in quotes, and no more of it than such a thing can have.
// The window can send megabytes, and an error goes to it and into the log.
func quoted(named string, most int) string {
	if len(named) > most {
		return "what begins with " + strconv.Quote(named[:most])
	}
	return strconv.Quote(named)
}

// vaultURL is the only way to make a vault address, so a name can never point
// to another host.
func vaultURL(name string) (string, error) {
	if len(name) < 3 || len(name) > 24 || !vaultName.MatchString(name) {
		return "", fmt.Errorf("%s is not a Key Vault name", quoted(name, 24))
	}
	return "https://" + strings.ToLower(name) + ".vault.azure.net", nil
}

// CheckVault reports whether name could be a vault.
func CheckVault(name string) error {
	_, err := vaultURL(name)
	return err
}

// VaultURL is a vault's address the way Azure writes it, with a slash at the end.
func VaultURL(name string) (string, error) {
	base, err := vaultURL(name)
	if err != nil {
		return "", err
	}
	return base + "/", nil
}

// CheckItem reports whether name could be an item, and version one of its
// versions. An empty version means the current one.
func CheckItem(name, version string) error {
	if !itemName.MatchString(name) {
		return fmt.Errorf("%s is not a name Key Vault allows", quoted(name, 127))
	}
	if !versionID.MatchString(version) {
		return fmt.Errorf("%q is not a version ID", version)
	}
	return nil
}

// ItemURL is an item's address. Azure uses it as the item's ID.
func ItemURL(vault string, kind Kind, name string) (string, error) {
	base, err := vaultURL(vault)
	if err != nil {
		return "", err
	}
	if err := CheckItem(name, ""); err != nil {
		return "", err
	}
	if kind != Secret && kind != Key && kind != Certificate {
		return "", fmt.Errorf("unknown kind %q", kind)
	}
	return base + "/" + string(kind) + "s/" + name, nil
}

// Tenants lists the tenants the user can switch to.
func (c *Client) Tenants(ctx context.Context) ([]auth.Tenant, error) {
	return auth.Tenants(ctx, c.cred, c.armOptions())
}

func (c *Client) open(vault string) (*vaultClient, error) {
	url, err := vaultURL(vault)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if v, ok := c.vaults[url]; ok {
		return v, nil
	}
	options := c.options
	options.PerCallPolicies = []policy.Policy{stay{strings.TrimPrefix(url, "https://")}, detour{c.client}}
	secrets, err1 := azsecrets.NewClient(url, c.cred, &azsecrets.ClientOptions{ClientOptions: options})
	keys, err2 := azkeys.NewClient(url, c.cred, &azkeys.ClientOptions{ClientOptions: options})
	certificates, err3 := azcertificates.NewClient(url, c.cred, &azcertificates.ClientOptions{ClientOptions: options})
	if err := errors.Join(err1, err2, err3); err != nil {
		return nil, err
	}
	v := &vaultClient{secrets, keys, certificates}
	c.vaults[url] = v
	return v, nil
}

// stay keeps a vault's requests, and with them its token, at the vault. The SDK
// would follow a link to a list's next page anywhere.
type stay struct{ host string }

// pathKey is for the path that a list may not leave.
type pathKey struct{}

func (s stay) Do(r *policy.Request) (*http.Response, error) {
	u := r.Raw().URL
	path, isList := r.Raw().Context().Value(pathKey{}).(string)
	if u.Hostname() != s.host || isList && u.Path != path {
		return nil, fmt.Errorf("%s sent a link to %s%s, which Strongroom does not follow", s.host, u.Host, u.Path)
	}
	// Key Vault's links name port 443, but the SDK's check of sign-in
	// challenges does not expect one.
	u.Host = s.host
	return r.Next()
}

// detour has the next request take a new connection if a vault has refused this
// one for where it came from. The user is told to connect to another network,
// and the open connections would go around it.
type detour struct{ client *http.Client }

func (d detour) Do(r *policy.Request) (*http.Response, error) {
	resp, err := r.Next()
	if err == nil && resp.StatusCode == http.StatusForbidden {
		if p := Explain(runtime.NewResponseError(resp)); p.Reason == Firewall || p.Reason == PrivateOnly {
			d.client.CloseIdleConnections()
		}
	}
	return resp, err
}
