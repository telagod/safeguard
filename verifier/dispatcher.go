package verifier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

const (
	defaultPoolWorkers     = 16
	defaultPerHostMax      = 3
	defaultCacheTTL        = 10 * time.Minute
	defaultCacheMaxEntries = 4096
)

// Job represents one async verification request (either live or sweep).
type Job struct {
	Candidate   CandidateContext
	ForceKey    string
	YAMLSpecs   []*YAMLVerifierSpec
	BuiltinMap  map[string]bool
	OnCompleted func(Outcome)
}

type cacheEntry struct {
	expires time.Time
	outcome Outcome
}

// Dispatcher runs Stage 1 + Stage 2 verification concurrently across dual worker pools
// (live findings + historical funnel sweeps) with per-host rate limiting and TTL caching.
type Dispatcher struct {
	clientFn             HTTPClientProvider
	allowLoopback        bool
	proxyIsolationActive func() bool

	liveCh  chan Job
	sweepCh chan Job

	hostMu   sync.Mutex
	hostSems map[string]chan struct{}
	cacheMu  sync.Mutex
	cache    map[string]cacheEntry
	stopOnce sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup
}

// NewDispatcher starts 16 live-probe workers and 16 historical-sweep workers.
func NewDispatcher(clientFn HTTPClientProvider, proxyIsolationActive func() bool, allowLoopback bool) *Dispatcher {
	d := &Dispatcher{
		clientFn:             clientFn,
		allowLoopback:        allowLoopback,
		proxyIsolationActive: proxyIsolationActive,
		liveCh:               make(chan Job, 256),
		sweepCh:              make(chan Job, 512),
		hostSems:             make(map[string]chan struct{}),
		cache:                make(map[string]cacheEntry),
		stopCh:               make(chan struct{}),
	}
	for i := 0; i < defaultPoolWorkers; i++ {
		d.wg.Add(2)
		go d.workerLoop(d.liveCh)
		go d.workerLoop(d.sweepCh)
	}
	return d
}

// Close gracefully stops worker pools after draining queued channels.
func (d *Dispatcher) Close() {
	d.stopOnce.Do(func() {
		close(d.stopCh)
	})
	d.wg.Wait()
}

// EnqueueLive non-blockingly submits a live finding verification job.
func (d *Dispatcher) EnqueueLive(job Job) bool {
	select {
	case <-d.stopCh:
		return false
	case d.liveCh <- job:
		return true
	default:
		return false
	}
}

// EnqueueSweep submits a historical sweep verification job.
func (d *Dispatcher) EnqueueSweep(job Job) bool {
	select {
	case <-d.stopCh:
		return false
	case d.sweepCh <- job:
		return true
	default:
		return false
	}
}

func (d *Dispatcher) workerLoop(ch <-chan Job) {
	defer d.wg.Done()
	for {
		select {
		case <-d.stopCh:
			return
		case job := <-ch:
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			out := d.VerifyNow(ctx, job.Candidate, job.ForceKey, job.YAMLSpecs, job.BuiltinMap)
			cancel()
			if job.OnCompleted != nil {
				job.OnCompleted(out)
			}
		}
	}
}

// VerifyNow runs Gate 1 + matching Stage 2 probe synchronously.
// When a finding contains multiple secrets and the primary candidate is rejected or
// lacks a verifier match, up to 5 extra secrets are probed automatically so a live
// sibling key is never shadowed by a dead key.
func (d *Dispatcher) VerifyNow(ctx context.Context, cand CandidateContext, forceKey string, yamlSpecs []*YAMLVerifierSpec, enabledBuiltins map[string]bool) Outcome {
	if cand.RawText == "" && (cand.Title != "" || cand.Summary != "" || cand.Secret != "" || cand.BaseURL != "") {
		dec := EvaluateGate1(cand.FindingID, cand.TaskID, cand.AssetID, cand.VulnType, cand.Title, cand.Summary, cand.Secret+"\n"+cand.Secondary, cand.BaseURL)
		if !dec.Pass && forceKey == "" {
			out := Outcome{
				Matched:     true,
				VerifierKey: "gate1",
				Category:    dec.Context.Domain,
				GateStage:   1,
				Verdict:     VerdictRejected,
				Liveness:    LivenessRevoked,
				ValueTier:   "P3",
				Summary:     dec.Reason,
				Metadata:    map[string]any{"gate1_code": dec.Code},
			}
			ApplyQualificationMetadata(&out, dec.Context.SecretKind)
			return out
		}
		if dec.Context.Secret != "" && cand.Secret == "" {
			cand = dec.Context
		}
	}

	out := d.verifySingle(ctx, cand, forceKey, yamlSpecs, enabledBuiltins)
	if out.Verdict == VerdictConfirmed || strings.TrimSpace(forceKey) != "" || len(cand.ExtraSecrets) == 0 {
		return out
	}
	if out.Verdict == VerdictRejected || !out.Matched {
		limit := min(5, len(cand.ExtraSecrets))
		for _, extra := range cand.ExtraSecrets[:limit] {
			if ctx.Err() != nil {
				break
			}
			sub := cand
			sub.Secret = extra.Secret
			sub.SecretKind = extra.SecretKind
			sub.Secondary = extra.Secondary
			sub.SessionToken = extra.SessionToken
			if extra.BaseURL != "" {
				sub.BaseURL = extra.BaseURL
			}
			sub.ExtraSecrets = nil
			subOut := d.verifySingle(ctx, sub, "", yamlSpecs, enabledBuiltins)
			if subOut.Verdict == VerdictConfirmed {
				meta := make(map[string]any, len(subOut.Metadata)+2)
				for k, v := range subOut.Metadata {
					meta[k] = v
				}
				meta["multi_secret_matched"] = true
				if sha := SecretSHA16(sub.Secret); sha != "" {
					meta["verified_secret_sha16"] = sha
				}
				subOut.Metadata = meta
				return subOut
			}
		}
	}
	return out
}

func (d *Dispatcher) verifySingle(ctx context.Context, cand CandidateContext, forceKey string, yamlSpecs []*YAMLVerifierSpec, enabledBuiltins map[string]bool) Outcome {
	// Determine target verifier: forced key -> builtin -> YAML pack.
	var selectedYAML *YAMLVerifierSpec
	builtinKey := ""
	force := strings.TrimSpace(forceKey)
	if force != "" {
		if isBuiltinKey(force) {
			builtinKey = force
		} else {
			for _, sp := range yamlSpecs {
				if sp.ID == force {
					selectedYAML = sp
					break
				}
			}
		}
	} else {
		builtinKey = SelectBuiltinVerifier(cand, enabledBuiltins)
		if builtinKey == "" {
			for _, sp := range yamlSpecs {
				if sp.MatchesCandidate(cand) {
					selectedYAML = sp
					break
				}
			}
		}
	}

	if builtinKey == "" && selectedYAML == nil {
		out := Outcome{
			Matched:     false,
			VerifierKey: force,
			Category:    firstNonEmpty(cand.Domain, "general"),
			GateStage:   1,
			Verdict:     VerdictInconclusive,
			Liveness:    LivenessUnverified,
			ValueTier:   "P2",
			Summary:     "No matching Stage-2 verifier pack for this finding context",
		}
		ApplyQualificationMetadata(&out, cand.SecretKind)
		return out
	}

	vKey := builtinKey
	if vKey == "" && selectedYAML != nil {
		vKey = selectedYAML.ID
	}

	cacheKey := cacheDigest(vKey, cand.Secret, cand.Secondary, cand.BaseURL, cand.TargetHost, cand.TargetPort) + "\x00" + strings.ToLower(cand.Provider) + "\x00" + strings.ToLower(cand.SecretKind)
	if force == "" {
		if cached, ok := d.getCache(cacheKey); ok {
			return cached
		}
	}

	host := firstNonEmpty(cand.TargetHost, "api.global")
	sem := d.hostSemaphore(host)
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return Outcome{Matched: true, VerifierKey: vKey, GateStage: 2, Verdict: VerdictError, Liveness: LivenessUnreachable, Summary: ctx.Err().Error()}
	}

	iso := false
	if d.proxyIsolationActive != nil {
		iso = d.proxyIsolationActive()
	}

	var out Outcome
	if builtinKey != "" {
		out = RunBuiltinVerifier(ctx, builtinKey, cand, d.clientFn, d.allowLoopback, iso)
	} else {
		out = selectedYAML.Execute(ctx, cand, d.clientFn, d.allowLoopback)
	}
	if cand.Secret != "" && out.Verdict == VerdictConfirmed {
		if sha := SecretSHA16(cand.Secret); sha != "" {
			meta := make(map[string]any, len(out.Metadata)+1)
			for k, v := range out.Metadata {
				meta[k] = v
			}
			meta["verified_secret_sha16"] = sha
			out.Metadata = meta
		}
	}
	if out.Matched {
		ApplyQualificationMetadata(&out, cand.SecretKind)
	}
	if out.Matched && (out.Verdict == VerdictConfirmed || out.Verdict == VerdictRejected) {
		d.putCache(cacheKey, out)
	}
	return out
}

func isBuiltinKey(k string) bool {
	if k == "aws_aksk" {
		return true
	}
	for _, b := range BuiltinVerifiers {
		if b.Key == k {
			return true
		}
	}
	return false
}

func (d *Dispatcher) hostSemaphore(host string) chan struct{} {
	host = strings.ToLower(strings.TrimSpace(host))
	d.hostMu.Lock()
	defer d.hostMu.Unlock()
	if s, ok := d.hostSems[host]; ok {
		return s
	}
	s := make(chan struct{}, defaultPerHostMax)
	d.hostSems[host] = s
	return s
}

func (d *Dispatcher) getCache(key string) (Outcome, bool) {
	now := time.Now()
	d.cacheMu.Lock()
	defer d.cacheMu.Unlock()
	ent, ok := d.cache[key]
	if !ok || now.After(ent.expires) {
		if ok {
			delete(d.cache, key)
		}
		return Outcome{}, false
	}
	return ent.outcome, true
}

func (d *Dispatcher) putCache(key string, out Outcome) {
	// Never cache transient network/proxy failures or inconclusive results:
	// caching "unreachable" hid recoverable credentials for 10 minutes.
	if out.Liveness != LivenessLive && out.Liveness != LivenessRevoked {
		return
	}
	now := time.Now()
	d.cacheMu.Lock()
	defer d.cacheMu.Unlock()
	if len(d.cache) >= defaultCacheMaxEntries {
		for k, v := range d.cache {
			if now.After(v.expires) || len(d.cache) >= defaultCacheMaxEntries {
				delete(d.cache, k)
			}
			if len(d.cache) < defaultCacheMaxEntries*3/4 {
				break
			}
		}
	}
	d.cache[key] = cacheEntry{expires: now.Add(defaultCacheTTL), outcome: out}
}

func cacheDigest(verifierKey, secret, secondary, baseURL, host string, port int) string {
	h := sha256.New()
	_, _ = h.Write([]byte(verifierKey + "\x00" + secret + "\x00" + secondary + "\x00" + baseURL + "\x00" + host + "\x00" + string(rune(port))))
	return hex.EncodeToString(h.Sum(nil))
}
