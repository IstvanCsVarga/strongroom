package azure

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"syscall"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"

	"github.com/IstvanCsVarga/strongroom/internal/egress"
)

// Reason sorts Azure's errors by what the user can do about them.
type Reason string

const (
	NoRole      Reason = "no-role"      // the vault uses Azure roles and the user lacks one
	NoPolicy    Reason = "no-policy"    // the vault uses access policies and they do not allow the user this
	Firewall    Reason = "firewall"     // the vault does not accept the user's address
	PrivateOnly Reason = "private-only" // the vault only accepts private connections
	WrongTenant Reason = "wrong-tenant" // the vault belongs to another tenant
	Unreachable Reason = "unreachable"  // offline, deleted, or only known to a private network
	Intercepted Reason = "intercepted"  // something on the network answers instead of Azure
	Unsure      Reason = "unsure"       // Azure did not say whether it has made a change, or all of it
	NotFound    Reason = "not-found"
	Exists      Reason = "exists"      // the name is taken
	Deleted     Reason = "deleted"     // the name belongs to something that can be brought back
	NotAllowed  Reason = "not-allowed" // the user may not change who can use the vault
	Disabled    Reason = "disabled"
	NotKept     Reason = "not-kept" // the vault keeps nothing that is deleted
	Throttled   Reason = "throttled"
	SignIn      Reason = "sign-in"    // Azure wants to hear from the user
	NoCLI       Reason = "no-cli"     // the Azure CLI is not installed
	OtherUser   Reason = "other-user" // the Azure CLI is signed in as someone else by now
	// UnknownRole is Strongroom's own no to a role that it has not read for the
	// vault, or not in this session. Reading the vault's roles again helps.
	UnknownRole Reason = "unknown-role"
	Other       Reason = "other"
	// WrongPassword is for a file with a certificate that its password does
	// not open, or that needs one.
	WrongPassword Reason = "wrong-password"
	// NoFile is for an import without a file: none was chosen for the vault,
	// or Strongroom does not keep it any more.
	NoFile Reason = "no-file"
	// NotNow is Strongroom's own no to a dialog that it does not open at this
	// moment: one for a file has just closed, or another question is open.
	// Nobody was asked, and what Strongroom keeps is as it was.
	NotNow Reason = "not-now"
)

type Problem struct {
	Reason  Reason `json:"reason"`
	Message string `json:"message"` // in Azure's words
	Address string `json:"address"` // the user's address as the vault's firewall saw it
	Public  bool   `json:"public"`  // whether the firewall can have a rule for Address
	// Intercepted is for Unsure: whether something on the network has answered
	// in Azure's place, after the change was sent.
	Intercepted bool `json:"intercepted"`
}

// finding is a problem that Strongroom notices by itself.
type finding struct {
	reason  Reason
	message string
}

func (f *finding) Error() string { return f.message }

// retold is an answer of Azure as Strongroom has sorted it, without the
// answer itself: with Strongroom's words in place of Azure's, see unsaid, or
// for many who read one error, see Vaults.
type retold struct{ as Problem }

func (r *retold) Error() string { return r.as.Message }

// errNotAzure comes with an Unsure finding if something on the network has
// answered a change in Azure's place.
var errNotAzure = errors.New("it was not Azure that answered")

var clientAddress = regexp.MustCompile(`Client address:? \(?([0-9A-Fa-f.:]+)`)

// Explain returns nil for a nil error.
func Explain(err error) *Problem {
	if err == nil {
		return nil
	}
	var found *finding
	if errors.As(err, &found) {
		return &Problem{Reason: found.reason, Message: found.message, Intercepted: errors.Is(err, errNotAzure)}
	}
	var again *retold
	if errors.As(err, &again) {
		p := again.as
		return &p
	}
	var refused *azcore.ResponseError
	if errors.As(err, &refused) {
		return explainResponse(refused)
	}
	var intercepted *egress.InterceptedError
	if errors.As(err, &intercepted) {
		return &Problem{Reason: Intercepted, Message: intercepted.Error()}
	}
	if offline(err) {
		return &Problem{Reason: Unreachable, Message: err.Error()}
	}
	return &Problem{Reason: Other, Message: err.Error()}
}

// offline tells whether it was the network that failed. Go says of every error
// of the system whether it is a timeout, as it does of those of the network. So
// a full disk, a file that may not be read and a program that may not run look
// the same at first. The network wraps such an error in one of its own, which
// is then found before it.
func offline(err error) bool {
	var network net.Error
	if errors.As(err, &network) {
		if _, system := network.(syscall.Errno); !system {
			return true
		}
	}
	return errors.Is(err, io.ErrUnexpectedEOF)
}

// errorCode is what Azure calls an error, or empty if it is not from Azure.
// Key Vault and the management API put it in the same place of a JSON answer.
// The SDK is less strict: it also takes what others call an error, from a
// header, from XML and from JSON in other forms.
func errorCode(err error) string {
	var refused *azcore.ResponseError
	if !errors.As(err, &refused) || refused.RawResponse == nil {
		return ""
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if raw, err := runtime.Payload(refused.RawResponse); err == nil {
		_ = json.Unmarshal(raw, &body) // not JSON if a proxy answered
	}
	return body.Error.Code
}

// busy tells whether the answer is that too much is asked of Azure, or that
// Azure is in trouble. That says nothing about what was asked for.
func busy(err error) bool {
	var refused *azcore.ResponseError
	return errors.As(err, &refused) && (refused.StatusCode == http.StatusTooManyRequests || refused.StatusCode >= 500)
}

// inWords is the status of an answer: its number, and Go's words for it if
// Go has any.
func inWords(status int) string {
	return strings.TrimSpace(fmt.Sprintf("%d %s", status, http.StatusText(status)))
}

func explainResponse(refused *azcore.ResponseError) *Problem {
	var body, none struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Inner   struct {
				Code string `json:"code"`
			} `json:"innererror"`
			Details []struct { // where Resource Graph puts what is wrong
				Message string `json:"message"`
			} `json:"details"`
		} `json:"error"`
	}
	if refused.RawResponse != nil {
		if raw, err := runtime.Payload(refused.RawResponse); err == nil {
			_ = json.Unmarshal(raw, &body) // not JSON if a proxy answered
		}
	}
	// Azure's errors have a code. Nobody knows who has sent an answer without
	// one, so nothing of it is read: a stranger can have made up its words,
	// the code inside it and the address that it names.
	if body.Error.Code == "" {
		body = none
	}
	var message strings.Builder
	for _, d := range body.Error.Details {
		message.WriteString(d.Message + "\n")
	}
	message.WriteString(body.Error.Message)
	p := &Problem{Reason: Other, Message: strings.TrimSpace(strings.ReplaceAll(message.String(), "\r\n", "\n"))}
	if p.Message == "" {
		who := "Azure"
		if body.Error.Code == "" {
			who = "something on the way, such as a proxy,"
		}
		p.Message = who + " answered " + inWords(refused.StatusCode)
	}
	if m := clientAddress.FindStringSubmatch(p.Message); m != nil {
		if a, err := netip.ParseAddr(m[1]); err == nil {
			p.Address = a.String()
			p.Public = CheckAddress(p.Address) == nil
		}
	}
	switch inner := body.Error.Inner.Code; {
	case inner == "ForbiddenByRbac":
		p.Reason = NoRole
	case inner == "AccessDenied", inner == "ForbiddenByPolicy": // in no policy, or in one without the permission
		p.Reason = NoPolicy
	case inner == "ForbiddenByConnection":
		p.Reason = PrivateOnly
	case inner == "ForbiddenByFirewall", p.Address != "":
		p.Reason = Firewall
	// The code is the one in Azure's error. The SDK has one of its own, which
	// can also be from a header or from a page that something else has sent.
	case strings.HasSuffix(body.Error.Code, "AuthorizationFailed"): // also for what a rule refers to
		p.Reason = NotAllowed
	case inner == "ObjectIsDeletedButRecoverable":
		p.Reason = Deleted
	case inner == "SoftDeleteNotEnabledForVault":
		p.Reason = NotKept
	case strings.HasSuffix(inner, "Disabled"):
		p.Reason = Disabled
	case strings.HasPrefix(p.Message, "AKV10032"):
		p.Reason = WrongTenant
	// Only Azure knows what is not there, and its errors have a code. A 404 of
	// something on the way says nothing about a vault or what is in it.
	case refused.StatusCode == http.StatusNotFound && body.Error.Code != "":
		p.Reason = NotFound
	case refused.StatusCode == http.StatusTooManyRequests:
		p.Reason = Throttled
	}
	return p
}
