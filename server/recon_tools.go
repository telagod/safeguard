package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/telagod/safeguard/agent"
)

func (s *Server) validateReconURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid http/https url: %q", rawURL)
	}
	if s != nil && s.reconAllowLoopback {
		return nil
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return fmt.Errorf("refusing local/private host %q", host)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return err
	}
	for _, ip := range ips {
		if ip.IP.IsLoopback() || ip.IP.IsPrivate() || ip.IP.IsLinkLocalUnicast() || ip.IP.IsLinkLocalMulticast() || ip.IP.IsUnspecified() {
			return fmt.Errorf("refusing non-public IP %s for %q", ip.IP.String(), host)
		}
	}
	return nil
}

func (s *Server) reconHTTPClient(timeout time.Duration) (*http.Client, error) {
	if s == nil || s.m == nil {
		return &http.Client{Timeout: timeout}, nil
	}
	return s.outboundHTTPClient("", nil, timeout)
}

func (s *Server) toolJSHarvest() actool.CoreTool {
	desc := "Fetch a target web page or JS file via the configured egress proxy, download discovered <script> bundles, and extract API routes, sourcemaps, WebSockets, cloud buckets, and plaintext credential matches."
	schema := objSchema(map[string]any{
		"target_url":  strParam("HTTP/HTTPS target page or JS asset URL to harvest"),
		"max_scripts": map[string]any{"type": "integer", "description": "Maximum script bundles to fetch (default 10, max 25)"},
	}, "target_url")
	return roTool("js_harvest", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var in struct {
			TargetURL  string `json:"target_url"`
			MaxScripts int    `json:"max_scripts"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return actool.Errorf("invalid arguments: " + err.Error()), nil
		}
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		if err := s.validateReconURL(ctx, in.TargetURL); err != nil {
			return actool.Errorf("js_harvest: " + err.Error()), nil
		}
		client, err := s.reconHTTPClient(15 * time.Second)
		if err != nil {
			return actool.Errorf("js_harvest: " + err.Error()), nil
		}
		out, err := agent.HarvestJS(ctx, client, in.TargetURL, in.MaxScripts)
		if err != nil {
			return actool.Errorf("js_harvest: " + err.Error()), nil
		}
		return jsonResult(out)
	})
}

func (s *Server) toolMPASpider() actool.CoreTool {
	desc := "Crawl a multi-page web application (bounded same-host BFS up to 30 pages / depth 3) via the configured egress proxy to inventory pages, titles, HTML forms, links, and embedded API routes."
	schema := objSchema(map[string]any{
		"start_url": strParam("HTTP/HTTPS starting URL for same-host crawl"),
		"max_pages": map[string]any{"type": "integer", "description": "Maximum pages to crawl (default 15, max 30)"},
		"max_depth": map[string]any{"type": "integer", "description": "Maximum link depth (default 2, max 3)"},
	}, "start_url")
	return roTool("mpa_spider", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var in struct {
			StartURL string `json:"start_url"`
			MaxPages int    `json:"max_pages"`
			MaxDepth int    `json:"max_depth"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return actool.Errorf("invalid arguments: " + err.Error()), nil
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := s.validateReconURL(ctx, in.StartURL); err != nil {
			return actool.Errorf("mpa_spider: " + err.Error()), nil
		}
		client, err := s.reconHTTPClient(15 * time.Second)
		if err != nil {
			return actool.Errorf("mpa_spider: " + err.Error()), nil
		}
		out, err := agent.SpiderMPA(ctx, client, in.StartURL, in.MaxPages, in.MaxDepth)
		if err != nil {
			return actool.Errorf("mpa_spider: " + err.Error()), nil
		}
		return jsonResult(out)
	})
}

func (s *Server) toolWaybackCDX() actool.CoreTool {
	desc := "Query the Internet Archive Wayback Machine CDX API via the host egress proxy to enumerate historical URLs for a target domain or URL prefix."
	schema := objSchema(map[string]any{
		"target": strParam("Domain or URL prefix to query in Wayback CDX (e.g. api.example.com)"),
		"limit":  map[string]any{"type": "integer", "description": "Maximum historical records to return (default 50, max 200)"},
	}, "target")
	return roTool("wayback_cdx", desc, schema, func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var in struct {
			Target string `json:"target"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return actool.Errorf("invalid arguments: " + err.Error()), nil
		}
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		client, err := s.reconHTTPClient(20 * time.Second)
		if err != nil {
			return actool.Errorf("wayback_cdx: " + err.Error()), nil
		}
		out, err := agent.QueryWaybackCDX(ctx, client, s.waybackCDXBaseURL, in.Target, in.Limit)
		if err != nil {
			return actool.Errorf("wayback_cdx: " + err.Error()), nil
		}
		return jsonResult(out)
	})
}
