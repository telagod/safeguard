package intercept

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrInvalidJudgeConfig identifies invalid policy data without reflecting the
// supplied value in an API error, approval prompt or audit entry.
var ErrInvalidJudgeConfig = errors.New("invalid review configuration")

// ValidApprovalTimeout permits the default (zero) and whole seconds that
// fit in time.Duration. Check before multiplying seconds by a nanosecond unit.
func ValidApprovalTimeout(seconds int) bool {
	return seconds >= 0 && int64(seconds) <= math.MaxInt64/int64(time.Second)
}

func (c JudgeConfig) validateBounds() error {
	switch {
	case c.ProfileID < 0:
		return fmt.Errorf("%w for profile_id", ErrInvalidJudgeConfig)
	case !ValidApprovalTimeout(c.TimeoutSeconds):
		return fmt.Errorf("%w for timeout_seconds", ErrInvalidJudgeConfig)
	case !ValidApprovalTimeout(c.AskTimeoutSeconds):
		return fmt.Errorf("%w for ask_timeout_seconds", ErrInvalidJudgeConfig)
	}
	return nil
}

// GetJudgeConfigContext takes a single snapshot. Never treat a storage failure
// as the explicit setting "judge disabled".
func (i *Interceptor) GetJudgeConfigContext(ctx context.Context) (JudgeConfig, error) {
	return i.getJudgeConfigContext(ctx, false)
}

func (i *Interceptor) getJudgeConfigContext(ctx context.Context, toolExecution bool) (JudgeConfig, error) {
	if i == nil || i.db == nil {
		return JudgeConfig{}, errors.New("judge settings unavailable")
	}
	values, err := i.db.SettingsSnapshot(ctx,
		settingJudgeEnabled, settingJudgeMode, settingJudgeProfileID, settingJudgePrompt,
		settingJudgeTimeoutSecs, settingJudgeFailAction, settingJudgeAskTimeoutSecs,
		settingJudgeAskTimeoutAction, settingJudgeScopeReview, settingWorkerPublicEgressNoApproval)
	if err != nil {
		return JudgeConfig{}, err
	}
	// Disabled tool review has no dependency on a profile or its model options.
	// Management still validates the full stored configuration so errors remain visible.
	if toolExecution && values[settingJudgeEnabled] != "true" && values[settingJudgeEnabled] != "1" {
		return JudgeConfig{}, nil
	}
	return resolveJudgeConfig(values)
}

func resolveJudgeConfig(values map[string]string) (JudgeConfig, error) {
	// Only absent keys and explicit zero select defaults. A corrupt profile
	// reference must never silently select the active profile.
	number := func(key string, bits int, def int64) (int64, error) {
		v, ok := values[key]
		if !ok {
			return def, nil
		}
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, bits)
		if err != nil {
			return 0, fmt.Errorf("%w for %s", ErrInvalidJudgeConfig, key)
		}
		if n == 0 {
			return def, nil
		}
		return n, nil
	}
	profileID, err := number(settingJudgeProfileID, 64, 0)
	if err != nil {
		return JudgeConfig{}, err
	}
	timeout, err := number(settingJudgeTimeoutSecs, strconv.IntSize, defaultJudgeTimeoutSecs)
	if err != nil {
		return JudgeConfig{}, err
	}
	askTimeout, err := number(settingJudgeAskTimeoutSecs, strconv.IntSize, defaultJudgeAskTimeoutSecs)
	if err != nil {
		return JudgeConfig{}, err
	}
	choice := func(key, def string, allowed ...string) string {
		v := strings.TrimSpace(values[key])
		if slices.Contains(allowed, v) {
			return v
		}
		return def
	}
	flag := func(key string, def bool) bool {
		v, ok := values[key]
		if !ok {
			return def
		}
		return v == "true" || v == "1"
	}
	prompt := values[settingJudgePrompt]
	if usesDefaultJudgePrompt(prompt) {
		prompt = DefaultJudgePrompt
	}
	cfg := JudgeConfig{
		Enabled:                      flag(settingJudgeEnabled, false),
		Mode:                         choice(settingJudgeMode, JudgeModeClosed, JudgeModeClosed, JudgeModeFreeform),
		ProfileID:                    profileID,
		Prompt:                       prompt,
		TimeoutSeconds:               int(timeout),
		FailAction:                   choice(settingJudgeFailAction, defaultJudgeFailAction, "allow", "ask", "deny"),
		AskTimeoutSeconds:            int(askTimeout),
		AskTimeoutAction:             choice(settingJudgeAskTimeoutAction, defaultJudgeAskTimeoutAction, "allow", "deny"),
		ScopeReviewEnabled:           flag(settingJudgeScopeReview, false),
		WorkerPublicEgressNoApproval: !WorkerPublicEgressEnvDisabled() && flag(settingWorkerPublicEgressNoApproval, false),
	}
	if err := cfg.validateBounds(); err != nil {
		return JudgeConfig{}, err
	}
	return cfg, nil
}

// GetJudgeConfig is the convenience getter for callers without a request.
// Execution and management paths use GetJudgeConfigContext to handle errors.
func (i *Interceptor) GetJudgeConfig() JudgeConfig {
	cfg, err := i.GetJudgeConfigContext(context.Background())
	if err != nil {
		return JudgeConfig{}
	}
	return cfg
}

// JudgeConfigUpdate preserves the public-egress switch when an older client
// omits it. A partial update must not write a stale copy of that switch.
type JudgeConfigUpdate struct {
	JudgeConfig
	WorkerPublicEgressNoApproval *bool `json:"worker_public_egress_no_approval"`
}

func (i *Interceptor) SetJudgeConfig(c JudgeConfig) error {
	return i.UpdateJudgeConfig(context.Background(), JudgeConfigUpdate{JudgeConfig: c, WorkerPublicEgressNoApproval: &c.WorkerPublicEgressNoApproval})
}

func (i *Interceptor) UpdateJudgeConfig(ctx context.Context, c JudgeConfigUpdate) error {
	if err := c.validateBounds(); err != nil {
		return err
	}
	if i == nil || i.db == nil {
		return errors.New("judge settings unavailable")
	}
	prompt := c.Prompt
	if usesDefaultJudgePrompt(prompt) {
		prompt = ""
	}
	changes := map[string]string{
		settingJudgeEnabled:          strconv.FormatBool(c.Enabled),
		settingJudgeMode:             c.Mode,
		settingJudgeProfileID:        strconv.FormatInt(c.ProfileID, 10),
		settingJudgePrompt:           prompt,
		settingJudgeTimeoutSecs:      strconv.Itoa(c.TimeoutSeconds),
		settingJudgeFailAction:       c.FailAction,
		settingJudgeAskTimeoutSecs:   strconv.Itoa(c.AskTimeoutSeconds),
		settingJudgeAskTimeoutAction: c.AskTimeoutAction,
		settingJudgeScopeReview:      strconv.FormatBool(c.ScopeReviewEnabled),
	}
	if c.WorkerPublicEgressNoApproval != nil {
		changes[settingWorkerPublicEgressNoApproval] = strconv.FormatBool(*c.WorkerPublicEgressNoApproval)
	}
	defer i.InvalidateJudgeCache()
	return i.db.SetSettingsAtomic(ctx, changes)
}
