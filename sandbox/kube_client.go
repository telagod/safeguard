package sandbox

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Container names in the task pods of the Kubernetes backend.
const (
	kubeWorkerName = "worker"
	kubeProxyName  = "egress-proxy"
)

// kubeClient is the minimal Kubernetes API client of the Kubernetes sandbox
// backend: JSON requests on one namespace and pods/exec over WebSocket, with the
// in-cluster service-account token (re-read on every request: bound tokens
// rotate).
type kubeClient struct {
	apiServer string
	tokenPath string
	namespace string
	plainHTTP bool // tests only: http:// API server
	http      *http.Client
	tls       *tls.Config
}

// newKubeClient builds a client for apiServer. An https:// server is verified
// against the CA in caPath. An http:// server is refused unless allowPlainHTTP
// (set only by tests): the token would travel in clear.
func newKubeClient(apiServer, tokenPath, caPath, namespace string, allowPlainHTTP bool) (*kubeClient, error) {
	apiServer = strings.TrimRight(apiServer, "/")
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if !strings.HasPrefix(apiServer, "https://") && !allowPlainHTTP {
		return nil, fmt.Errorf("kubernetes backend: API server %q must use https:// (the service-account token would be sent in clear)", apiServer)
	}
	if strings.HasPrefix(apiServer, "https://") {
		ca, err := os.ReadFile(caPath)
		if err != nil {
			return nil, fmt.Errorf("kubernetes backend: read CA %s: %w", caPath, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(ca) {
			return nil, fmt.Errorf("kubernetes backend: no certificates in %s", caPath)
		}
		tlsCfg.RootCAs = pool
	}
	return &kubeClient{
		apiServer: apiServer,
		tokenPath: tokenPath,
		namespace: namespace,
		plainHTTP: allowPlainHTTP && strings.HasPrefix(apiServer, "http://"),
		tls:       tlsCfg,
		http: &http.Client{
			Transport: &http.Transport{Proxy: nil, TLSClientConfig: tlsCfg},
			Timeout:   30 * time.Second,
			// Never follow a redirect: it could carry the bearer token elsewhere.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func (c *kubeClient) token() (string, error) {
	raw, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return "", fmt.Errorf("%w: read service account token: %v", ErrDockerUnavailable, err)
	}
	return strings.TrimSpace(string(raw)), nil
}

// kubeAPIError carries the HTTP status and the metav1.Status reason of a failed
// API call. The response body is never forwarded: it can echo object specs or
// exec commands.
type kubeAPIError struct {
	Code   int
	Reason string
}

func (e *kubeAPIError) Error() string {
	return fmt.Sprintf("kubernetes API HTTP %d %s", e.Code, e.Reason)
}

var kubeReasonRE = regexp.MustCompile(`^[A-Za-z]{1,64}$`)

func newKubeAPIError(code int, body io.Reader) *kubeAPIError {
	raw, _ := io.ReadAll(io.LimitReader(body, 4096))
	var st struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal(raw, &st)
	if !kubeReasonRE.MatchString(st.Reason) {
		st.Reason = ""
	}
	return &kubeAPIError{Code: code, Reason: st.Reason}
}

func isKubeStatus(err error, code int) bool {
	var ae *kubeAPIError
	return errors.As(err, &ae) && ae.Code == code
}

// Bound the decoded HTTP body, including chunked and compressed responses.
// LIST uses a separate limit, and streams its items to avoid allocating a
// large slice of typed pod structs from many tiny JSON values.
const (
	kubeMaxObjectBytes = 4 << 20
	kubeMaxListBytes   = 32 << 20
	kubeMaxListItems   = 16384
)

type kubeListDecoder interface {
	decodeList(*json.Decoder) error
}

func readKubeResponse(resp *http.Response, out any) error {
	limit := int64(kubeMaxObjectBytes)
	list, isList := out.(kubeListDecoder)
	if isList {
		limit = kubeMaxListBytes
	}
	if resp.ContentLength > limit {
		return errors.New("Kubernetes API response exceeds size limit")
	}
	body := &io.LimitedReader{R: resp.Body, N: limit + 1}
	if out == nil {
		if _, err := io.Copy(io.Discard, body); err != nil {
			return err
		}
	} else {
		dec := json.NewDecoder(body)
		var err error
		if isList {
			err = list.decodeList(dec)
		} else {
			err = dec.Decode(out)
		}
		if err != nil || dec.Decode(new(struct{})) != io.EOF {
			return errors.New("incomplete or ambiguous Kubernetes API response")
		}
	}
	if body.N == 0 {
		return errors.New("Kubernetes API response exceeds size limit")
	}
	return nil
}

func (c *kubeClient) do(ctx context.Context, method, apiPath string, body, out any) error {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.apiServer+apiPath, r)
	if err != nil {
		return err
	}
	tok, err := c.token()
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// The error holds the API URL and namespace: log it, return a generic one.
		if ctx.Err() != nil {
			return fmt.Errorf("kubernetes API request cancelled: %w", ctx.Err())
		}
		log.Printf("[runner] kubernetes API %s %s: %v", method, apiPath, err)
		return fmt.Errorf("%w: kubernetes API request failed", ErrDockerUnavailable)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		ae := newKubeAPIError(resp.StatusCode, resp.Body)
		if ae.Code != http.StatusNotFound && ae.Code != http.StatusConflict {
			// Admission errors may echo environment variables or command data.
			log.Printf("[runner] kubernetes API %s %s: %v", method, apiPath, ae)
		}
		return ae
	}
	return readKubeResponse(resp, out)
}

func (c *kubeClient) nsPath(kind string) string {
	switch kind {
	case "networkpolicies":
		return "/apis/networking.k8s.io/v1/namespaces/" + url.PathEscape(c.namespace) + "/networkpolicies"
	default:
		return "/api/v1/namespaces/" + url.PathEscape(c.namespace) + "/" + kind
	}
}

func (c *kubeClient) create(ctx context.Context, kind string, obj, out any) error {
	return c.do(ctx, http.MethodPost, c.nsPath(kind), obj, out)
}

// deleteObj deletes an object and reports whether it existed. Pods get a 1s
// grace, not 0: a zero grace force-removes the API object before the kubelet has
// stopped the containers, while with a grace the pod stays (terminating) until
// they are dead, so waiting for 404 proves its processes are gone. A non-empty
// uid makes the API server refuse (409) to delete a different object reusing the name.
func (c *kubeClient) deleteObj(ctx context.Context, kind, name, uid string) (bool, error) {
	if uid == "" || name == "" {
		return false, fmt.Errorf("refusing to delete %s without a name and UID", kind)
	}
	body := map[string]any{"propagationPolicy": "Background", "preconditions": map[string]any{"uid": uid}}
	if kind == "pods" {
		body["gracePeriodSeconds"] = 1
	}
	err := c.do(ctx, http.MethodDelete, c.nsPath(kind)+"/"+url.PathEscape(name), body, nil)
	if isKubeStatus(err, http.StatusNotFound) {
		return false, nil
	}
	return err == nil, err
}

// A partial list cannot prove an object absent. Lifecycle operations issue
// unpaginated LIST requests and must reject unexpected continuation tokens.
type kubeInventory[T any] struct {
	Metadata struct {
		Continue  string `json:"continue"`
		Remaining int64  `json:"remainingItemCount"`
	} `json:"metadata"`
	Items []T `json:"items"`
}

func (l kubeInventory[T]) complete() bool {
	return l.Items != nil && l.Metadata.Continue == "" && l.Metadata.Remaining == 0
}

func (l *kubeInventory[T]) decodeList(dec *json.Decoder) error {
	invalid := errors.New("invalid Kubernetes inventory")
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return invalid
	}
	var next kubeInventory[T]
	var metadata bool
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return invalid
		}
		switch key {
		case "metadata":
			if metadata || dec.Decode(&next.Metadata) != nil {
				return invalid
			}
			metadata = true
		case "items":
			if token, err := dec.Token(); next.Items != nil || err != nil || token != json.Delim('[') {
				return invalid
			}
			next.Items = []T{}
			for dec.More() {
				var item T
				if len(next.Items) >= kubeMaxListItems || dec.Decode(&item) != nil {
					return invalid
				}
				next.Items = append(next.Items, item)
			}
			if token, err := dec.Token(); err != nil || token != json.Delim(']') {
				return invalid
			}
		default:
			if dec.Decode(new(json.RawMessage)) != nil {
				return invalid
			}
		}
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') || !next.complete() {
		return invalid
	}
	*l = next
	return nil
}

type kubeMetadataOnly struct {
	Metadata kubeObjectMeta `json:"metadata"`
}

type kubeObjectMeta struct {
	Namespace       string            `json:"namespace,omitempty"`
	OwnerReferences []struct{}        `json:"ownerReferences,omitempty"`
	Name            string            `json:"name"`
	UID             string            `json:"uid,omitempty"`
	ResourceVersion string            `json:"resourceVersion,omitempty"`
	Labels          map[string]string `json:"labels"`
	Annotations     map[string]string `json:"annotations"`
	Deletion        *string           `json:"deletionTimestamp,omitempty"`
}

type kubePod struct {
	Metadata kubeObjectMeta `json:"metadata"`
	Spec     struct {
		Containers []struct {
			Name         string `json:"name"`
			VolumeMounts []struct {
				Name    string `json:"name"`
				Path    string `json:"mountPath"`
				SubPath string `json:"subPath"`
				Expr    string `json:"subPathExpr"`
			} `json:"volumeMounts"`
		} `json:"containers"`
		InitContainers      []struct{} `json:"initContainers"`
		EphemeralContainers []struct{} `json:"ephemeralContainers"`
		Volumes             []struct {
			Name     string `json:"name"`
			EmptyDir *struct {
				Medium string `json:"medium"`
			} `json:"emptyDir"`
			Claim *struct {
				Name string `json:"claimName"`
			} `json:"persistentVolumeClaim"`
		} `json:"volumes"`
	} `json:"spec"`
	Status struct {
		Phase             string `json:"phase"`
		ContainerStatuses []struct {
			Ready bool `json:"ready"`
			State struct {
				Waiting *struct {
					Reason  string `json:"reason"`
					Message string `json:"message"`
				} `json:"waiting"`
				Terminated *struct {
					Reason string `json:"reason"`
				} `json:"terminated"`
			} `json:"state"`
		} `json:"containerStatuses"`
	} `json:"status"`
}

func (c *kubeClient) getPod(ctx context.Context, name string) (*kubePod, error) {
	var p kubePod
	if err := c.do(ctx, http.MethodGet, c.nsPath("pods")+"/"+url.PathEscape(name), nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// kubeExecStatus is the metav1.Status sent on the exec error channel.
type kubeExecStatus struct {
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Details struct {
		Causes []struct {
			Reason  string `json:"reason"`
			Message string `json:"message"`
		} `json:"causes"`
	} `json:"details"`
}

// cappedBuffer keeps the first max bytes written and records truncation.
type cappedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) {
	rem := c.max - c.buf.Len()
	if rem <= 0 {
		if len(p) > 0 {
			c.truncated = true
		}
		return
	}
	if len(p) > rem {
		p = p[:rem]
		c.truncated = true
	}
	c.buf.Write(p)
}

// kubeExecReadLimit caps one exec WebSocket message. The API server forwards
// output in frames of at most a few tens of KiB; a larger frame means a broken or
// hostile peer and fails the exec before its payload is read into memory.
const kubeExecReadLimit = 4 << 20

// podExec runs argv in the pod's worker container over the Kubernetes exec
// WebSocket (channel.k8s.io v5/v4) and returns stdout, stderr and the exit code.
func (c *kubeClient) podExec(ctx context.Context, pod string, argv []string, maxBytes int) (stdout, stderr string, truncated bool, exitCode int, err error) {
	return c.containerExec(ctx, pod, kubeWorkerName, argv, maxBytes)
}

// containerExec runs argv over pods/exec. The API only takes the command as
// command= query parameters, so the URL carries argv (and the env(1) arguments):
// it is never put in an error or a log line, and API error bodies are dropped.
func (c *kubeClient) containerExec(ctx context.Context, pod, container string, argv []string, maxBytes int) (stdout, stderr string, truncated bool, exitCode int, err error) {
	q := url.Values{}
	q.Set("container", container)
	q.Set("stdout", "true")
	q.Set("stderr", "true")
	for _, a := range argv {
		q.Add("command", a)
	}
	u := "wss" + strings.TrimPrefix(c.apiServer, "https")
	if c.plainHTTP && strings.HasPrefix(c.apiServer, "http://") {
		u = "ws" + strings.TrimPrefix(c.apiServer, "http")
	}
	u += c.nsPath("pods") + "/" + url.PathEscape(pod) + "/exec?" + q.Encode()
	tok, err := c.token()
	if err != nil {
		return "", "", false, -1, err
	}
	dialer := websocket.Dialer{
		Proxy:            nil,
		TLSClientConfig:  c.tls,
		HandshakeTimeout: 30 * time.Second,
		Subprotocols:     []string{"v5.channel.k8s.io", "v4.channel.k8s.io"},
	}
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+tok)
	conn, resp, err := dialer.DialContext(ctx, u, hdr)
	if err != nil {
		if resp != nil {
			ae := newKubeAPIError(resp.StatusCode, resp.Body)
			resp.Body.Close()
			if ae.Code == http.StatusNotFound {
				return "", "", false, -1, fmt.Errorf("%w: pod %s", ErrNotFound, pod)
			}
			return "", "", false, -1, ae
		}
		if ctx.Err() != nil {
			return "", "", false, -1, ctx.Err()
		}
		return "", "", false, -1, fmt.Errorf("%w: exec dial to pod %s failed", ErrDockerUnavailable, pod)
	}
	defer conn.Close()
	proto := conn.Subprotocol()
	if proto != "v5.channel.k8s.io" && proto != "v4.channel.k8s.io" {
		return "", "", false, -1, fmt.Errorf("exec: API server negotiated unsupported subprotocol %q", proto)
	}
	conn.SetReadLimit(kubeExecReadLimit)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	out := &cappedBuffer{max: maxBytes}
	errb := &cappedBuffer{max: maxBytes}
	closed := map[byte]bool{}
	var status *kubeExecStatus
	for {
		_, msg, rerr := conn.ReadMessage()
		if rerr != nil {
			if ctx.Err() != nil {
				return out.buf.String(), errb.buf.String(), out.truncated || errb.truncated, -1, ctx.Err()
			}
			if errors.Is(rerr, websocket.ErrReadLimit) {
				return "", "", false, -1, fmt.Errorf("exec: message larger than %d bytes", kubeExecReadLimit)
			}
			break
		}
		if len(msg) == 0 || closed[msg[0]] {
			continue
		}
		switch msg[0] {
		case 1:
			out.Write(msg[1:])
		case 2:
			errb.Write(msg[1:])
		case 3:
			var st kubeExecStatus
			if json.Unmarshal(msg[1:], &st) == nil {
				status = &st
			}
		case 255: // v5 CLOSE: [255, stream]; that stream sends nothing more.
			if proto == "v5.channel.k8s.io" && len(msg) == 2 {
				closed[msg[1]] = true
			}
		}
	}
	res := func(code int, err error) (string, string, bool, int, error) {
		return out.buf.String(), errb.buf.String(), out.truncated || errb.truncated, code, err
	}
	switch {
	case status == nil:
		return res(-1, errors.New("exec stream ended without a status"))
	case status.Status == "Success":
		return res(0, nil)
	case status.Reason == "NonZeroExitCode":
		for _, c := range status.Details.Causes {
			if n, perr := strconv.Atoi(c.Message); c.Reason == "ExitCode" && perr == nil {
				return res(n, nil)
			}
		}
		return res(-1, errors.New("exec failed without an exit code"))
	}
	// status.Message can quote the command: report only the reason.
	reason := status.Reason
	if !kubeReasonRE.MatchString(reason) {
		reason = "unknown"
	}
	return res(-1, fmt.Errorf("exec failed: %s", reason))
}
