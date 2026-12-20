package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// allowLocalTargets decides whether delivering messages to loopback / link-local
// addresses is allowed.
//
// Default is deny. Loopback and link-local addresses can reach sensitive
// endpoints such as local admin ports and cloud metadata services.
//
// However, a "local SMTP relay" (postfix on 127.0.0.1:25) is a common setup for
// self-hosted email, and an across-the-board ban would strand people. So there
// is an explicit escape hatch instead of a hardcoded allowance:
// set SAFEGUARD_NOTIFY_ALLOW_LOCAL=1 to allow it.
//
// It is exported as AllowLocalTargetsEnv so tests can turn it on explicitly —
// many test cases in this package and the server package use httptest fake
// receivers on 127.0.0.1, and without turning it on they would all be stopped by
// the guard.
const AllowLocalTargetsEnv = "SAFEGUARD_NOTIFY_ALLOW_LOCAL"

func allowLocalTargets() bool {
	v := strings.TrimSpace(os.Getenv(AllowLocalTargetsEnv))
	return v == "1" || strings.EqualFold(v, "true")
}

// isBlockedDialIP reports whether the destination IP belongs to the ranges "not
// allowed for delivery by default".
//
// Only loopback, link-local (including the cloud metadata 169.254.169.254),
// unspecified, and multicast are rejected. RFC1918 private networks are **not**
// rejected: self-hosted Mattermost / SMTP relays on an intranet are very common
// legitimate uses, and blocking them too would make the feature flat-out
// unusable in real environments. This trade-off is deliberate — the protection
// must stop the truly sensitive endpoints without killing normal deployments along
// the way.
func isBlockedDialIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// IPv4-mapped IPv6 (::ffff:127.0.0.1) must be converted back to IPv4 before
	// the check, otherwise it bypasses it.
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

// blockInternalDial is the Control hook of the http.Transport dialer, checking
// the destination address **when the connection is established**.
//
// Why at dial time instead of only validating when the configuration is saved:
// this is the final point of enforcement. It covers both ways of bypassing
// configuration-time validation, including DNS changes between validation
// and delivery or between connections.
func blockInternalDial(_, address string, _ syscall.RawConn) error {
	if allowLocalTargets() {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("cannot parse destination address %q", host)
	}
	if isBlockedDialIP(ip) {
		return fmt.Errorf("refusing to deliver to loopback/link-local address %s (if you really need to deliver to a local service, set %s=1)", ip, AllowLocalTargetsEnv)
	}
	return nil
}

// notifyTransport adds only a dial guard on top of the default Transport. Clone
// keeps all of the default tuning (connection pool, HTTP/2, timeouts, proxy,
// etc.), avoiding changing other behaviors just to add one check.
var notifyTransport = func() *http.Transport {
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Transport{}
	}
	clone := t.Clone()
	// Clone keeps ProxyFromEnvironment. The dial would then be to the proxy, so
	// blockInternalDial would see the proxy address and a link-local destination
	// could still be reached through it. Notifications go direct.
	clone.Proxy = nil
	clone.DialContext = (&net.Dialer{Timeout: 10 * time.Second, Control: blockInternalDial}).DialContext
	return clone
}()

// A notification may have reached the receiver before a redirect response.
// Support just one existing convention: a 307 adding the final slash to a
// replayable POST. Check the wire representation before net/http parses the
// Location. Even a malformed Location can contain a credential or be echoed by
// a parsing error. Exact comparison also rejects dot segments and empty '#'.
func slashRedirect(req *http.Request, resp *http.Response) bool {
	u := req.URL
	if resp.StatusCode != http.StatusTemporaryRedirect || req.Response != nil ||
		req.Method != http.MethodPost || req.GetBody == nil || req.ContentLength <= 0 ||
		u.User != nil || u.Fragment != "" || u.Opaque != "" || u.Host == "" ||
		(u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	locations := resp.Header.Values("Location")
	path := u.EscapedPath()
	if len(locations) != 1 || path == "" || strings.HasPrefix(path, "//") || strings.HasSuffix(u.Path, "/") {
		return false
	}
	target := path + "/"
	if u.ForceQuery || u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	return locations[0] == target || locations[0] == u.Scheme+"://"+u.Host+target
}

type deliveryTransport struct{ *http.Transport }

type blockedRedirect int

func (status blockedRedirect) Error() string {
	return fmt.Sprintf("delivery unconfirmed (HTTP %d redirect blocked)", int(status))
}

func (t deliveryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.Transport.RoundTrip(req)
	if err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400 && !slashRedirect(req, resp) {
		resp.Body.Close()
		return nil, blockedRedirect(resp.StatusCode)
	}
	return resp, err
}

// httpClient is the client shared by all channel deliveries.
//
// It deliberately does **not** reuse the project's global egress proxy (the
// server-side GlobalProxy): that proxy is for traffic to assessment
// targets, often an unstable tunnel, and notification availability should not be
// hostage to jitter in the destination network. IM pushes go direct. The timeout is
// 15 seconds — a peer slower than that is effectively down.
//
// Recheck the resolved URL and body before sending the one allowed request.
var httpClient = &http.Client{
	Timeout:   15 * time.Second,
	Transport: deliveryTransport{notifyTransport},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) != 1 || req.Response == nil || !slashRedirect(via[0], req.Response) {
			return errors.New("delivery unconfirmed (redirect blocked)")
		}
		from, to := via[0].URL, req.URL
		if req.Method != http.MethodPost || req.Body == nil || req.Body == http.NoBody ||
			req.ContentLength != via[0].ContentLength || to.User != nil || to.Fragment != "" ||
			to.Scheme != from.Scheme || to.Host != from.Host || to.EscapedPath() != from.EscapedPath()+"/" ||
			to.RawQuery != from.RawQuery || to.ForceQuery != from.ForceQuery {
			return errors.New("delivery unconfirmed (redirect changed request)")
		}
		// net/http generates a Referer containing the original path and query.
		req.Header.Del("Referer")
		return nil
	},
}

// respBodyLimit caps how much of the response body is read. An abnormal peer may
// return oversized content. Platform acknowledgements must fit in this limit.
const respBodyLimit = 8 << 10

type deliveryReply struct {
	body       []byte
	redirected bool
}

// A rejection from the second endpoint cannot establish what the first did.
// Never let a platform-level rejection authorize another POST in that case.
func (r *deliveryReply) rejection(err error) error {
	if r.redirected {
		return fmt.Errorf("delivery unconfirmed after redirect (%v)", err)
	}
	return err
}

// doJSON sends one request and returns the response body (length-capped).
//
// A nil payload sends an empty body (for GET or platforms that do not require a
// body). Key-value pairs in headers are appended verbatim, for the generic
// webhook's custom headers.
//
// A failure after request transmission can leave delivery uncertain.
// Identify only explicit rejections and pre-send failures as retryable.
func doJSON(ctx context.Context, method, url string, headers map[string]string, payload any) (*deliveryReply, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			// A serialization failure is a local bug (wrong config field type);
			// retrying will not make it better.
			return nil, Permanent(fmt.Errorf("failed to build request body: %w", err))
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		// Invalid URL — most likely the user mistyped the address; a permanent
		// failure. err must not be passed through here either: url.Parse's error
		// text contains the full address.
		return nil, Permanent(fmt.Errorf("invalid request URL: %s", redactRequestTarget(url)))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := *httpClient
	redirected := false
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		redirected = true
		return httpClient.CheckRedirect(req, via)
	}
	resp, err := client.Do(req)
	if err != nil {
		// A *url.Error can include both the full address and peer text such as
		// a malformed status line. Keep only locally generated diagnostics.
		var blocked blockedRedirect
		if errors.As(err, &blocked) {
			return nil, blocked
		}
		// Only an initial dial failure proves that no request reached the peer.
		var op *net.OpError
		if !redirected && errors.As(err, &op) && op.Op == "dial" {
			return nil, retryableRejection{fmt.Errorf("request failed: %s", redactTransportError(err))}
		}
		return nil, errors.New("request failed (delivery unconfirmed)")
	}
	defer resp.Body.Close()
	// Never copy response text into delivery history. Peers can echo the
	// endpoint, headers, and message in any error, including a rate limit.
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, respBodyLimit+1))
		if readErr != nil || len(raw) > respBodyLimit {
			return nil, fmt.Errorf("delivery unconfirmed (HTTP %d incomplete or oversized response)", resp.StatusCode)
		}
		return &deliveryReply{body: raw, redirected: redirected}, nil
	}
	// A timeout can follow successful acceptance. Only a rate limit is
	// an explicit transient rejection.
	if !redirected && resp.StatusCode == http.StatusTooManyRequests {
		return nil, retryableRejection{fmt.Errorf("peer rate limit (HTTP %d)", resp.StatusCode)}
	}
	if redirected || resp.StatusCode < 400 || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500 {
		return nil, fmt.Errorf("delivery unconfirmed (HTTP %d)", resp.StatusCode)
	}
	return nil, Permanent(fmt.Errorf("peer rejected the request (HTTP %d)", resp.StatusCode))
}

// redactRequestTarget compresses a delivery address into "scheme://host/…" for
// error messages.
//
// This is the package's only address redaction convention, deliberately made
// **crude enough**: everything except scheme and host is dropped. The reason is
// that there is no "generic and safe" way to tell which part of a URL is the
// credential:
//
//	DingTalk  credential in query            /robot/send?access_token=xxx
//	WeCom     credential in query            /cgi-bin/webhook/send?key=xxx
//	Feishu    credential in the **last path segment** /open-apis/bot/v2/hook/<hook_id>
//	Telegram  credential in the **middle of the path** /bot<token>/sendMessage
//
// "Keeping only the useful parts" means patching per channel, and missing any
// one of them is a credential leak. Keeping the host is already enough for
// troubleshooting (DNS failures, connection failures, certificate problems can
// all be located), and which bot it is can be told from the masked tail hint in
// the channel configuration.
//
// On parse failure a fixed placeholder is returned — the raw string is never
// echoed back.
func redactRequestTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "(unparseable address)"
	}
	return u.Scheme + "://" + u.Host + "/…"
}

// redactTransportError strips the address from a transport-layer error, keeping
// only the underlying cause.
//
// A *url.Error is structured as {Op, URL, Err}, and Error() prints the URL along
// with it. Here the Err field is taken explicitly, bypassing its Error() — more
// reliable than string replacement after the fact, because replacement has to
// cope correctly with all the URL-encoded/escaped variants and is easy to get
// wrong.
func redactTransportError(err error) string {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		host := ""
		if u, parseErr := url.Parse(uerr.URL); parseErr == nil {
			host = u.Host
		}
		if uerr.Err != nil {
			return fmt.Sprintf("%s %s: %s", uerr.Op, host, uerr.Err)
		}
		return fmt.Sprintf("%s %s: unknown error", uerr.Op, host)
	}
	// Non-*url.Error errors (such as the ones returned by the redirect policy)
	// can also carry addresses; redact them uniformly.
	return redactURLsInText(err.Error())
}

// redactURLsInText replaces http(s) addresses appearing in a piece of text with
// their redacted form.
//
// A fallback for errors whose structured fields are unavailable (redirect policy
// errors, custom errors from third-party libraries). Only http/https prefixes
// are recognized, split on whitespace and quotes — addresses never contain
// either.
func redactURLsInText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		rest := s[i:]
		if strings.HasPrefix(rest, "http://") || strings.HasPrefix(rest, "https://") {
			end := len(rest)
			if j := strings.IndexAny(rest, " \t\n\"'"); j >= 0 {
				end = j
			}
			b.WriteString(redactRequestTarget(rest[:end]))
			i += end
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// The helpers below let the inbound chat bridge (package chatbridge) talk to the
// same chat platforms with the same protections as delivery: the dial guard,
// the redirect policy and the credential-safe error text. They are wrappers,
// not copies, so a fix to the guard reaches both directions at once.

// NewGuardedClient returns a client with the delivery dial guard and redirect
// policy and its own timeout. Long polling needs a timeout longer than the
// 15 seconds a delivery gets.
func NewGuardedClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     httpClient.Transport,
		CheckRedirect: httpClient.CheckRedirect,
	}
}

// RedactTransportError returns the text of a transport error with any URL
// reduced to scheme and host, so a credential carried in the URL never
// reaches a log line or an API response.
func RedactTransportError(err error) string { return redactTransportError(err) }

// ValidateEndpointURL checks a configured platform address the way the
// channels do: http(s) only, a host, and no loopback or link-local literal.
func ValidateEndpointURL(raw string) error { return validateHTTPURL(raw) }

// AllowLocalTargets reports whether SAFEGUARD_NOTIFY_ALLOW_LOCAL is set, the
// explicit opt-in for local and test endpoints.
func AllowLocalTargets() bool { return allowLocalTargets() }
