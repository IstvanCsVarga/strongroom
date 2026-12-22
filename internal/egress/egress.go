// Package egress holds the only HTTP clients Strongroom uses. One reaches the
// Azure services the app needs and refuses every other address, so a forged
// link or vault address cannot carry a token somewhere else. The other one only
// reaches Strongroom's releases, and never has a token.
package egress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
)

// Go's own code for HTTP writes with the standard logger. For whoever starts
// a program with GODEBUG=http2debug set, it writes every request down: the
// token in its header, and the beginning of what is sent, which can be a
// secret, a password or a file with a private key. So the standard logger
// writes nothing in a program that sends requests through here. What
// Strongroom itself has to say on the terminal has a logger of its own.
func init() { log.SetOutput(io.Discard) }

// New returns a client that sends requests for Azure through base.
func New(base http.RoundTripper) *http.Client {
	return &http.Client{
		Transport: &guard{base: base, allowed: allowed, pages: 500},
		// Azure does not redirect, so a redirect is somebody else's doing.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Releases returns a client that sends requests for Strongroom's releases
// through base. GitHub answers them with a redirect to where it has the files.
func Releases(base http.RoundTripper) *http.Client {
	return &http.Client{Transport: &guard{base: base, allowed: hasReleases, pages: 300}}
}

// idle is how long a connection waits for its next request.
const idle = 30 * time.Second

// Transport reaches Azure, through a proxy where the user has to use one. The
// proxy only learns which hosts are contacted, because the encrypted connection
// goes through it to Azure.
func Transport() *http.Transport {
	return &http.Transport{
		Proxy: func(r *http.Request) (*url.URL, error) { return system.pick(r) },
		GetProxyConnectHeader: func(ctx context.Context, proxy *url.URL, _ string) (http.Header, error) {
			waitFor(ctx, proxy)
			return nil, nil
		},
		OnProxyConnectResponse: func(ctx context.Context, proxy *url.URL, to *http.Request, resp *http.Response) error {
			waitFor(ctx, nil)
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			err := fmt.Errorf("the proxy %s said %d %s", proxy.Host, resp.StatusCode, http.StatusText(resp.StatusCode))
			if resp.StatusCode >= 500 {
				return err // it got no answer itself, such as for a vault that is gone
			}
			host, _, _ := strings.Cut(to.Host, ":")
			return &InterceptedError{host, err}
		},
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: time.Minute,
		IdleConnTimeout:       idle,
		ForceAttemptHTTP2:     true,
		// Nobody says so when a connection goes dead, and with HTTP/2 every new
		// request would go there as well.
		HTTP2: &http.HTTP2Config{SendPingTimeout: 10 * time.Second, PingTimeout: 5 * time.Second},
	}
}

// waiting is where a request keeps the proxy that has to let it through, until
// there is an answer that makes sense.
type waiting struct{}

func waitFor(ctx context.Context, proxy *url.URL) {
	if at, ok := ctx.Value(waiting{}).(*atomic.Pointer[url.URL]); ok {
		at.Store(proxy)
	}
}

type guard struct {
	base    http.RoundTripper
	allowed func(*url.URL) bool
	pages   int // the first status that may come with a web page
	mu      sync.Mutex
	old     int64 // when to take new connections, in Unix time, which goes on while the computer sleeps
}

func (g *guard) RoundTrip(r *http.Request) (*http.Response, error) {
	if !g.allowed(r.URL) {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, refusedError(r.URL.Host)
	}
	g.renew()
	start := time.Now()
	resp, err := g.send(r)
	// Whoever gives up sooner than this only wants to see something else by now.
	if err != nil && (!errors.Is(r.Context().Err(), context.Canceled) || time.Since(start) > 2*time.Second) {
		g.CloseIdleConnections()
	}
	return resp, err
}

// renew closes the connections that the network may have left behind, which they
// would not notice: after a failure, and after a while without a request.
func (g *guard) renew() {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now().Unix()
	if now > g.old {
		(&http.Client{Transport: g.base}).CloseIdleConnections()
		system.forget(g.old == 0)
	}
	g.old = now + int64(idle/time.Second)
}

// CloseIdleConnections has the next request take a new connection. Not before,
// because the ones in use may be idle by then.
func (g *guard) CloseIdleConnections() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.old = 0
}

func (g *guard) send(r *http.Request) (*http.Response, error) {
	var at atomic.Pointer[url.URL]
	var connected atomic.Bool // maybe not through at, if another connection was free sooner
	ctx := httptrace.WithClientTrace(context.WithValue(r.Context(), waiting{}, &at), &httptrace.ClientTrace{
		GetConn: func(string) { connected.Store(false) },
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	resp, err := g.base.RoundTrip(r.WithContext(ctx))
	// Anybody on the way can have written what came back before there was a
	// connection, and the names in a certificate. So the errors about them are not
	// shown as they are.
	if proxy := at.Load(); err != nil && proxy != nil && !connected.Load() && r.Context().Err() == nil && !noAnswer(err) {
		return nil, &InterceptedError{r.URL.Hostname(), fmt.Errorf("the proxy %s gave no proper answer", proxy.Host)}
	}
	var untrusted *tls.CertificateVerificationError
	if errors.As(err, &untrusted) {
		return nil, &InterceptedError{r.URL.Hostname(), flaw(untrusted)}
	}
	// Azure answers with JSON, unless one of its own gateways is in trouble, and
	// GitHub with a file, or a page that says where that is.
	if err == nil && resp.StatusCode < g.pages && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		_ = resp.Body.Close()
		return nil, &InterceptedError{r.URL.Hostname(), ErrWebPage}
	}
	return resp, err
}

// noAnswer is for errors that quote nobody, because nothing came back.
func noAnswer(err error) bool {
	var network net.Error
	return errors.As(err, &network) || errors.Is(err, io.ErrUnexpectedEOF)
}

func flaw(err *tls.CertificateVerificationError) error {
	var name x509.HostnameError
	var invalid x509.CertificateInvalidError
	switch {
	case errors.As(err, &name):
		return errors.New("its certificate is for another address")
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return errors.New("its certificate has expired, or the clock of this computer is wrong")
	}
	return errors.New("this computer does not trust its certificate")
}

// ErrWebPage is in an InterceptedError for an answer to a request that was
// sent. Whoever answered may have passed the request on before.
var ErrWebPage = errors.New("a web page came back")

// InterceptedError means that something on the way answered, such as a proxy
// that inspects traffic or the sign-in page of a hotel's network.
type InterceptedError struct {
	Host string
	Err  error
}

func (e *InterceptedError) Error() string {
	return fmt.Sprintf("something answered instead of %s: %v", e.Host, e.Err)
}

func (e *InterceptedError) Unwrap() error { return e.Err }

// NonRetriable tells the Azure SDK that trying again is pointless.
func (*InterceptedError) NonRetriable() {}

type refusedError string

func (e refusedError) Error() string {
	return fmt.Sprintf("refused to contact %s: it is not an address that Strongroom uses for this", string(e))
}

func (refusedError) NonRetriable() {}

var vaultName = regexp.MustCompile(`^[a-z0-9-]+$`)

// hostOf returns the host of an ordinary address, in lower case.
func hostOf(u *url.URL) string {
	if u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return ""
	}
	// ToLower turns letters like İ into plain ones, but their domains are others.
	if strings.ContainsFunc(u.Host, func(r rune) bool { return r > unicode.MaxASCII }) {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func hasReleases(u *url.URL) bool {
	switch hostOf(u) {
	case "github.com":
		return strings.HasPrefix(u.Path, "/IstvanCsVarga/strongroom/releases/") && !strings.Contains(u.Path, "..")
	case "release-assets.githubusercontent.com":
		return true
	}
	return false
}

func allowed(u *url.URL) bool {
	host := hostOf(u)
	if host == "login.microsoftonline.com" || host == "management.azure.com" {
		return true
	}
	name, ok := strings.CutSuffix(host, ".vault.azure.net")
	return ok && vaultName.MatchString(name)
}
