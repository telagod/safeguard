package enrich

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/telagod/safeguard/egress"
)

// SetProxyGuard installs a preflight proxy-isolation check invoked before
// HTTP probes run.
func (e *Engine) SetProxyGuard(fn func(context.Context) error) {
	if e == nil {
		return
	}
	e.proxyGuard = fn
}

// sandboxProxyClient builds an HTTP probe client that always dials through
// proxyFn and never falls back to direct dialing.
func sandboxProxyClient(proxyFn func() string) *http.Client {
	tr := &http.Transport{
		TLSClientConfig:     &tls.Config{InsecureSkipVerify: true},
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: httpTimeout,
		Proxy: func(*http.Request) (*url.URL, error) {
			if proxyFn == nil {
				return nil, errors.New("enrich blocked: proxy provider unavailable")
			}
			raw := strings.TrimSpace(proxyFn())
			if raw == "" {
				return nil, errors.New("enrich blocked: configured proxy is empty")
			}
			u, err := url.Parse(raw)
			if err != nil || u.Host == "" {
				return nil, errors.New("enrich blocked: invalid configured proxy")
			}
			return u, nil
		},
	}
	return &http.Client{
		Transport:     egress.Dynamic("enrich", tr),
		Timeout:       httpTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
