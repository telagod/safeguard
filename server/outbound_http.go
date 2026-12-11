package server

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/telagod/safeguard/traffic"
)

var reQueryAuthParam = regexp.MustCompile(`(?i)([?&](?:key|email)=)[^&\s"]+`)

// sanitizeQueryAuthErr strips raw or URL-encoded credentials from outbound query errors.
func sanitizeQueryAuthErr(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	for _, secret := range secrets {
		s := strings.TrimSpace(secret)
		if s == "" {
			continue
		}
		msg = strings.ReplaceAll(msg, s, "[REDACTED]")
		if enc := url.QueryEscape(s); enc != "" && enc != s {
			msg = strings.ReplaceAll(msg, enc, "[REDACTED]")
		}
	}
	msg = reQueryAuthParam.ReplaceAllString(msg, "${1}REDACTED")
	return errors.New(msg)
}

// outboundHTTPClient builds an HTTP client obeying per-integration proxy overrides
// and global proxy isolation, failing closed when isolation is active without a
// healthy proxy.
func (s *Server) outboundHTTPClient(storedProxy string, proxyOverride *string, timeout time.Duration) (*http.Client, error) {
	if timeout <= 0 {
		timeout = 25 * time.Second
	}
	var globalProxy string
	isolationActive := false
	if s != nil && s.m != nil {
		globalProxy = strings.TrimSpace(s.m.GlobalProxy())
		isolationActive = s.m.IsProxyIsolationActive()
	}

	var proxyRaw string
	if proxyOverride != nil {
		trimmed := strings.TrimSpace(*proxyOverride)
		if isMaskedSecret(trimmed) {
			proxyRaw = strings.TrimSpace(storedProxy)
		} else {
			proxyRaw = trimmed
		}
	} else {
		proxyRaw = strings.TrimSpace(storedProxy)
	}
	usingDedicatedProxy := proxyRaw != ""
	if !usingDedicatedProxy {
		proxyRaw = globalProxy
	}

	if !usingDedicatedProxy && isolationActive && s != nil && s.proxyRotator != nil {
		if st := s.proxyRotator.IsolationStatus(); st.Status == "unavailable" {
			msg := strings.TrimSpace(st.Error)
			if msg == "" {
				msg = "configured egress proxy is unavailable"
			}
			return nil, errors.New("proxy isolation active: " + msg)
		}
	}

	var proxyFn func(*http.Request) (*url.URL, error)
	if proxyRaw != "" {
		pu, err := traffic.ValidateProxyURL(proxyRaw)
		if err != nil {
			return nil, err
		}
		proxyFn = http.ProxyURL(pu)
	} else if isolationActive {
		return nil, errors.New("proxy isolation active: no healthy global proxy configured")
	}

	tr := &http.Transport{
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: timeout,
		Proxy:               proxyFn,
	}
	return &http.Client{Transport: tr, Timeout: timeout}, nil
}
