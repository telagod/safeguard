package intercept

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestJudgeSettingsAtomicFailureAndOmission(t *testing.T) {
	t.Setenv(envWorkerPublicEgressNoApproval, "")
	d := targetTestDB(t)
	d.SetMaxOpenConns(1)
	d.SetConnMaxLifetime(0)
	d.SetConnMaxIdleTime(0)
	// Deliberately reject a late field, after earlier keys would have
	// been changed by a sequence of independent updates.
	if _, err := d.Exec(`CREATE TEMPORARY TABLE settings (LIKE settings INCLUDING DEFAULTS INCLUDING INDEXES);
ALTER TABLE pg_temp.settings ADD CHECK (key <> 'llm_judge_timeout_seconds' OR value <> '99');
SET search_path TO pg_temp`); err != nil {
		t.Fatal(err)
	}
	i := New(d)
	cfg, err := i.GetJudgeConfigContext(t.Context())
	if err != nil || cfg.Enabled || cfg.Mode != JudgeModeClosed || cfg.ScopeReviewEnabled || cfg.Prompt != DefaultJudgePrompt {
		t.Fatal("model review must require explicit opt-in")
	}
	cfg.Enabled, cfg.ProfileID, cfg.Prompt = true, 13, "policy one"
	cfg.WorkerPublicEgressNoApproval = true
	if err := i.SetJudgeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if !i.IsWorkerPublicEgressNoApproval() {
		t.Fatal("failed to warm switch cache")
	}
	broken := cfg
	broken.ProfileID, broken.Prompt, broken.TimeoutSeconds, broken.WorkerPublicEgressNoApproval = 42, "policy two", 99, false
	if err := i.SetJudgeConfig(broken); err == nil {
		t.Fatal("invalid policy written")
	}
	current, err := i.GetJudgeConfigContext(t.Context())
	if err != nil || current != cfg {
		t.Fatal("failed write left a partial policy")
	}
	broken.TimeoutSeconds = 25
	if err := i.UpdateJudgeConfig(t.Context(), JudgeConfigUpdate{JudgeConfig: broken}); err != nil {
		t.Fatal(err)
	}
	current, err = i.GetJudgeConfigContext(t.Context())
	if err != nil || current.ProfileID != 42 || !current.WorkerPublicEgressNoApproval || !i.IsWorkerPublicEgressNoApproval() {
		t.Fatal("an omitted switch was overwritten")
	}
	if err := i.SetJudgeConfig(broken); err != nil || i.IsWorkerPublicEgressNoApproval() {
		t.Fatal("explicit switch revocation did not invalidate the read cache")
	}
	if v, ok, err := d.GetSettingCached(settingWorkerPublicEgressNoApproval, time.Minute); err != nil || !ok || v != "false" {
		t.Fatal("wrong switch after complete update")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := i.UpdateJudgeConfig(ctx, JudgeConfigUpdate{JudgeConfig: cfg}); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled update not rejected")
	}
	if _, err := i.GetJudgeConfigContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled read looked like default configuration")
	}
	// A storage failure cannot fall through to an automatic allow, even
	// if a decision was cached before the failure.
	f := &fakeCompleter{reply: closedReply(nil)}
	i.SetCompleter(f.complete)
	ctx = WithConvID(t.Context(), 5)
	if dec, ok := i.Judge(ctx, "Read", benignArgs); !ok || dec.Action != "allow" || f.calls != 1 {
		t.Fatal("fixture could not warm allow cache")
	}
	if _, err := d.Exec(`DROP TABLE pg_temp.settings`); err != nil {
		t.Fatal(err)
	}
	if dec, ok := i.Judge(ctx, "Read", benignArgs); !ok || dec.Action != "deny" || !dec.ModelFallback || f.calls != 1 {
		t.Fatal("unavailable policy treated as disabled or previously approved")
	}
}

func TestJudgeSettingsStorageUnavailable(t *testing.T) {
	i := New(nil)
	if _, err := i.GetJudgeConfigContext(t.Context()); err == nil {
		t.Fatal("missing store exposed defaults")
	}
	if err := i.SetJudgeConfig(closedCfg()); err == nil {
		t.Fatal("missing store accepted an update")
	}
	if got, ok := i.Judge(t.Context(), "Read", benignArgs); !ok || got.Action != "deny" {
		t.Fatal("missing store allowed a tool")
	}
}

func TestDisabledJudgeIgnoresUnusedModelOptions(t *testing.T) {
	d := targetTestDB(t)
	d.SetMaxOpenConns(1)
	d.SetConnMaxLifetime(0)
	d.SetConnMaxIdleTime(0)
	if _, err := d.Exec(`CREATE TEMP TABLE settings (LIKE settings INCLUDING DEFAULTS INCLUDING INDEXES); SET search_path TO pg_temp`); err != nil {
		t.Fatal(err)
	}
	i := New(d)
	f := &fakeCompleter{reply: closedReply(nil)}
	i.SetCompleter(f.complete)
	for _, key := range []string{settingJudgeProfileID, settingJudgeTimeoutSecs, settingJudgeAskTimeoutSecs} {
		if _, err := d.Exec(`DELETE FROM settings`); err != nil {
			t.Fatal(err)
		}
		if err := d.SetSetting(key, "invalid"); err != nil {
			t.Fatal(err)
		}
		if got, ok := i.Judge(t.Context(), "Read", benignArgs); ok || got.Action != "" || f.calls != 0 {
			t.Fatalf("disabled judge used %s or called the model: %+v", key, got)
		}
		if _, err := i.GetJudgeConfigContext(t.Context()); !errors.Is(err, ErrInvalidJudgeConfig) {
			t.Fatalf("management did not report invalid stored %s", key)
		}
		if err := d.SetSetting(settingJudgeEnabled, "true"); err != nil {
			t.Fatal(err)
		}
		if got, ok := i.Judge(t.Context(), "Read", benignArgs); !ok || got.Action != "deny" || f.calls != 0 {
			t.Fatalf("enabled judge accepted invalid %s: %+v", key, got)
		}
	}
	if got, ok := JudgeWithConfig(t.Context(), JudgeConfig{ProfileID: -1}, nil, f.complete, "Read", benignArgs); ok || got.Action != "" || f.calls != 0 {
		t.Fatal("disabled explicit configuration validated unused model options")
	}
}

func TestJudgeSettingsNumericBoundaries(t *testing.T) {
	defaults, err := resolveJudgeConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	zero, err := resolveJudgeConfig(map[string]string{
		settingJudgeProfileID: "0", settingJudgeTimeoutSecs: "0", settingJudgeAskTimeoutSecs: "0",
	})
	if err != nil || zero != defaults || zero.ProfileID != 0 || zero.TimeoutSeconds != defaultJudgeTimeoutSecs ||
		zero.AskTimeoutSeconds != defaultJudgeAskTimeoutSecs || approvalTimeout(Decision{}) != time.Minute {
		t.Fatal("zero no longer selects the existing defaults")
	}
	maxSeconds := min(int64(math.MaxInt), math.MaxInt64/int64(time.Second))
	maxText := strconv.FormatInt(maxSeconds, 10)
	limit, err := resolveJudgeConfig(map[string]string{
		settingJudgeProfileID: strconv.FormatInt(math.MaxInt64, 10), settingJudgeTimeoutSecs: maxText, settingJudgeAskTimeoutSecs: maxText,
	})
	if err != nil || limit.ProfileID != math.MaxInt64 || int64(limit.TimeoutSeconds) != maxSeconds ||
		int64(limit.AskTimeoutSeconds) != maxSeconds || approvalTimeout(Decision{TimeoutSeconds: limit.AskTimeoutSeconds}) <= 0 {
		t.Fatal("a representable boundary was rejected")
	}
	invalid := []int{-1}
	if maxSeconds < int64(math.MaxInt) {
		invalid = append(invalid, int(maxSeconds+1))
	}
	for _, secs := range invalid {
		dec := Decision{Action: "ask", TimeoutEnabled: true, TimeoutAction: "allow", TimeoutSeconds: secs}
		if approvalTimeout(dec) != 0 || New(nil).HandleAsk(t.Context(), 0, dec, "Read", benignArgs) {
			t.Fatal("invalid deadline was eligible for a timeout approval")
		}
	}
}

func TestJudgeSettingsRejectUnsafeNumbers(t *testing.T) {
	d := targetTestDB(t)
	d.SetMaxOpenConns(1)
	d.SetConnMaxIdleTime(0)
	d.SetConnMaxLifetime(0)
	if _, err := d.Exec(`CREATE TEMPORARY TABLE settings (LIKE settings INCLUDING DEFAULTS INCLUDING INDEXES); SET search_path TO pg_temp`); err != nil {
		t.Fatal(err)
	}
	i := New(d)
	cfg := closedCfg()
	cfg.AskTimeoutAction = "allow"
	if err := i.SetJudgeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	outOfRange := math.MaxInt64/int64(time.Second) + 1
	invalid := []JudgeConfig{cfg}
	invalid[0].ProfileID = -1
	seconds := []int{-1}
	if outOfRange <= int64(math.MaxInt) {
		seconds = append(seconds, int(outOfRange))
	}
	for _, n := range seconds {
		model, approval := cfg, cfg
		model.TimeoutSeconds, approval.AskTimeoutSeconds = n, n
		invalid = append(invalid, model, approval)
	}
	for _, bad := range invalid {
		if err := i.SetJudgeConfig(bad); !errors.Is(err, ErrInvalidJudgeConfig) {
			t.Fatal("unsafe numeric setting accepted")
		}
		if got, err := i.GetJudgeConfigContext(t.Context()); err != nil || got != cfg {
			t.Fatal("rejected settings changed the prior policy")
		}
	}
	f := &fakeCompleter{reply: closedReply(nil)}
	i.SetCompleter(f.complete)
	ctx := WithConvID(t.Context(), 41)
	if got, ok := i.Judge(ctx, "Read", benignArgs); !ok || got.Action != "allow" || f.calls != 1 {
		t.Fatal("initial policy did not warm the cache")
	}
	for _, tc := range []struct{ key, value string }{
		{settingJudgeProfileID, "-1"},
		{settingJudgeProfileID, "9223372036854775808"},
		{settingJudgeTimeoutSecs, "-1"},
		{settingJudgeTimeoutSecs, strconv.FormatInt(outOfRange, 10)},
		{settingJudgeAskTimeoutSecs, "-1"},
		{settingJudgeAskTimeoutSecs, strconv.FormatInt(outOfRange, 10)},
		{settingJudgeAskTimeoutSecs, "PRIVATE_MALFORMED_VALUE"},
	} {
		old, ok, err := d.GetSetting(tc.key)
		if err != nil || !ok {
			t.Fatal("missing numeric fixture")
		}
		if err := d.SetSetting(tc.key, tc.value); err != nil {
			t.Fatal(err)
		}
		if _, err := i.GetJudgeConfigContext(ctx); !errors.Is(err, ErrInvalidJudgeConfig) || strings.Contains(err.Error(), tc.value) {
			t.Fatal("invalid stored value was accepted or reflected in an error")
		}
		if got, ok := i.Judge(ctx, "Read", benignArgs); !ok || got.Action != "deny" || !got.ModelFallback || f.calls != 1 {
			t.Fatal("unsafe settings reused a cached approval or started a review")
		}
		if err := d.SetSetting(tc.key, old); err != nil {
			t.Fatal(err)
		}
	}
}

func TestJudgeRejectsRetiredInFlightVerdict(t *testing.T) {
	d := targetTestDB(t)
	d.SetMaxOpenConns(1)
	d.SetConnMaxIdleTime(0)
	d.SetConnMaxLifetime(0)
	if _, err := d.Exec(`CREATE TEMPORARY TABLE settings (LIKE settings INCLUDING DEFAULTS INCLUDING INDEXES); SET search_path TO pg_temp`); err != nil {
		t.Fatal(err)
	}
	i := New(d)
	cfg := closedCfg()
	if err := i.SetJudgeConfig(cfg); err != nil {
		t.Fatal(err)
	}
	fresh := &fakeCompleter{reply: closedReply(map[string]string{QDataLoss: "unknown"})}
	i.SetCompleter(func(_ context.Context, _ int64, _, _ string) (string, int64, error) {
		i.SetCompleter(fresh.complete)
		return closedReply(nil), 9, nil
	})
	ctx := WithConvID(t.Context(), 51)
	d1, ok := i.Judge(ctx, "Read", benignArgs)
	if !ok || d1.Action != "deny" || !d1.ModelFallback || len(i.judgeCache.entries) != 0 {
		t.Fatal("old provider published a late verdict")
	}
	if d2, ok := i.Judge(ctx, "Read", benignArgs); !ok || d2.Action != "ask" || fresh.calls != 1 {
		t.Fatal("replacement inherited earlier authorization")
	}
	i.SetCompleter(func(_ context.Context, _ int64, _, _ string) (string, int64, error) {
		cfg.Prompt = "changed during call"
		if err := i.SetJudgeConfig(cfg); err != nil {
			t.Fatal(err)
		}
		return closedReply(nil), 9, nil
	})
	if d3, ok := i.Judge(ctx, "Read", benignArgs); !ok || d3.Action != "deny" || !d3.ModelFallback || len(i.judgeCache.entries) != 0 {
		t.Fatal("old policy published a late verdict")
	}
}
