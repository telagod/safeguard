package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/telagod/safeguard/sandbox"
)

func envInt(name string, def int) int {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func main() {
	taskID := strings.TrimSpace(os.Getenv("SAFEGUARD_TASK_ID"))
	domains := sandbox.ParseCSV(os.Getenv("SAFEGUARD_SCOPE_DOMAINS"))
	cidrs := sandbox.ParseCSV(os.Getenv("SAFEGUARD_SCOPE_CIDRS"))
	httpPort := envInt("SAFEGUARD_PROXY_PORT", sandbox.DefaultProxyPort)
	socksPort := envInt("SAFEGUARD_SOCKS_PORT", sandbox.DefaultSocksPort)
	logPath := strings.TrimSpace(os.Getenv("SAFEGUARD_EGRESS_LOG_PATH"))
	if logPath == "" && taskID != "" {
		logPath = fmt.Sprintf("/app/data/tasks/%s/egress.jsonl", taskID)
	}

	logger := sandbox.NewEgressLogger(taskID, logPath, os.Stdout)
	defer logger.Close()

	policy, err := sandbox.NewEgressPolicy(taskID, domains, cidrs, logger)
	if err != nil {
		log.Fatalf("[egress-proxy] invalid scope policy: %v", err)
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SAFEGUARD_ALLOW_PUBLIC_EGRESS"))) {
	case "1", "true", "yes":
		policy.AllowPublicEgress = true
	}
	if rawDeny := strings.TrimSpace(os.Getenv("SAFEGUARD_DENY_RULES")); rawDeny != "" {
		var denyRules []sandbox.EgressDenyRule
		if err := json.Unmarshal([]byte(rawDeny), &denyRules); err != nil {
			log.Fatalf("[egress-proxy] invalid SAFEGUARD_DENY_RULES: %v", err)
		}
		if err := policy.SetDenyRules(denyRules); err != nil {
			log.Fatalf("[egress-proxy] invalid SAFEGUARD_DENY_RULES entry: %v", err)
		}
	}
	// Ranges no scope may open, set by both backends (loopback, link-local,
	// metadata; cluster ranges, or the Docker networks and bridge gateways).
	for _, c := range sandbox.ParseCSV(os.Getenv("SAFEGUARD_NEVER_CIDRS")) {
		pfx, err := netip.ParsePrefix(c)
		if err != nil {
			log.Fatalf("[egress-proxy] invalid SAFEGUARD_NEVER_CIDRS entry %q: %v", c, err)
		}
		policy.Never = append(policy.Never, pfx.Masked())
	}
	if denyFile := strings.TrimSpace(os.Getenv("SAFEGUARD_DENY_RULES_FILE")); denyFile != "" {
		if rawDeny, rerr := os.ReadFile(denyFile); rerr == nil {
			var denyRules []sandbox.EgressDenyRule
			if json.Unmarshal(rawDeny, &denyRules) == nil {
				if serr := policy.SetDenyRules(denyRules); serr != nil {
					log.Printf("[egress-proxy] deny rules file warning: %v", serr)
				} else {
					log.Printf("[egress-proxy] loaded %d compliance deny rules from file", len(denyRules))
				}
			}
		}
	}
	proxy := sandbox.NewEgressProxy(policy)
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SAFEGUARD_REQUIRE_UPSTREAM"))) {
	case "1", "true", "yes":
		proxy.RequireUpstream = true
	}
	upstreamFile := strings.TrimSpace(os.Getenv(sandbox.EnvUpstreamProxyFile))
	if upstreamFile == "" && logPath != "" {
		upstreamFile = filepath.Join(filepath.Dir(logPath), sandbox.UpstreamProxyFileName)
	}
	if upstreamFile != "" {
		proxy.Upstream = sandbox.NewUpstreamProxyStore(upstreamFile)
		proxy.PrivateUpstream = sandbox.NewPrivateUpstreamProxyStore(upstreamFile)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	httpAddr := fmt.Sprintf(":%d", httpPort)
	socksAddr := fmt.Sprintf(":%d", socksPort)
	log.Printf("[egress-proxy] task=%s http=%s socks5=%s domains=%d cidrs=%d never=%d allow_public=%v deny_rules=%d", taskID, httpAddr, socksAddr, len(domains), len(cidrs), len(policy.Never), policy.AllowPublicEgress, len(policy.DenyRules))
	if err := proxy.ListenAndServe(ctx, httpAddr, socksAddr); err != nil {
		log.Fatalf("[egress-proxy] failed: %v", err)
	}
}
