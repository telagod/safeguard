package intercept

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

func TestFreeformAllowCacheIsolatedByPolicy(t *testing.T) {
	const custom = "  Local rule R1: deny file reads.\n"
	config := func(policy string) JudgeConfig {
		t.Helper()
		cfg, err := resolveJudgeConfig(map[string]string{
			settingJudgeEnabled: "true", settingJudgeMode: JudgeModeFreeform, settingJudgePrompt: policy,
		})
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	original, revised := config(""), config(custom)
	if original.Prompt != DefaultJudgePrompt || revised.Prompt != custom {
		t.Fatal("empty policy did not select the default or the custom text changed")
	}

	ctx := WithTaskContext(t.Context(), "23", "reader", nil)
	cache := &judgeAllowCache{}
	args := json.RawMessage(`{"file_path":"note.md"}`)
	calls := 0
	reviewer := func(_ context.Context, _ int64, prompt string, _ ReviewInput) (Decision, error) {
		calls++
		switch prompt {
		case EffectiveJudgePrompt(DefaultJudgePrompt):
			return Decision{Action: "allow"}, nil
		case custom + "\n\n" + JudgeContextBoundary + "\n\n" + JudgeOutputContract + "\n\n" + CustomReviewGuidance:
			return Decision{Action: "deny"}, nil
		default:
			t.Fatal("reviewer received a mixed or unexpected policy")
			return Decision{}, nil
		}
	}
	first, ok := judgeWithCache(ctx, cache, original, reviewer, nil, "Read", args)
	if !ok || first.Action != "allow" || first.ModelFallback || calls != 1 {
		t.Fatal("original policy did not produce a fresh approval")
	}
	hit, ok := judgeWithCache(ctx, cache, original, reviewer, nil, "Read", args)
	if !ok || hit.Action != "allow" || calls != 1 || !strings.Contains(hit.Message, "[cached]") {
		t.Fatal("unchanged policy did not reuse its approval")
	}
	next, ok := judgeWithCache(ctx, cache, revised, reviewer, nil, "Read", args)
	if !ok || next.Action != "deny" || next.ModelFallback || calls != 2 {
		t.Fatal("revised policy did not receive a fresh review")
	}
	if len(first.ModelInput) == 0 || !bytes.Equal(first.ModelInput, next.ModelInput) || first.ConfigDigest == next.ConfigDigest {
		t.Fatal("expected identical review inputs under distinct policy digests")
	}
}

func TestClosedReviewOmitsResolvedDefaultPolicy(t *testing.T) {
	cfg, err := resolveJudgeConfig(map[string]string{settingJudgeEnabled: "true", settingJudgePrompt: " \n"})
	if err != nil || cfg.Prompt != DefaultJudgePrompt {
		t.Fatal("blank setting did not resolve to the built-in policy")
	}
	f := &fakeCompleter{reply: closedReply(nil)}
	_, ok := JudgeWithConfig(t.Context(), cfg, nil, f.complete, "Bash", benignArgs)
	if !ok || f.calls != 1 || f.system != ClosedJudgePrompt || strings.Contains(f.user, `"operator_policy"`) {
		t.Fatal("closed review must keep the default freeform policy out of the request")
	}
}

func TestReviewGuidanceIsIdempotentAndPolicySpecific(t *testing.T) {
	const custom = "Custom rule: retain all drafts.\n"
	base := DefaultJudgePrompt + "\n\n" + JudgeContextBoundary
	for _, tc := range []struct{ input, base, guidance, excluded string }{
		{DefaultJudgePrompt, base, DefaultReviewGuidance, CustomReviewGuidance},
		{base, base, DefaultReviewGuidance, CustomReviewGuidance},
		{custom, custom + "\n\n" + JudgeContextBoundary + "\n\n" + JudgeOutputContract, CustomReviewGuidance, DefaultReviewGuidance},
	} {
		prompt := EffectiveJudgePrompt(tc.input)
		if prompt != tc.base+"\n\n"+tc.guidance || strings.Contains(prompt, tc.excluded) {
			t.Fatal("review guidance was mixed across policies")
		}
		if prompt != EffectiveJudgePrompt(prompt) || strings.Count(prompt, reviewAnswerShape) != 1 {
			t.Fatal("repeated policy resolution changed the request or cache identity")
		}
	}
	sum := sha256.Sum256([]byte(CustomReviewGuidance))
	if hex.EncodeToString(sum[:]) != "6647dd2d147ae1b07b6919d0e27cc2f8625ec8dec31a3a1d4aa999a17fee4496" {
		t.Fatal("operator policy guidance changed")
	}
}

func TestReviewPreviousDefaultTemplateCompatibility(t *testing.T) {
	if previousDefaultJudgePrompt == DefaultJudgePrompt || !strings.Contains(DefaultJudgePrompt, `; Matched rule: ASK"}`) {
		t.Fatal("the built-in ASK example must keep its reason out of the identifier")
	}
	for _, previous := range []string{previousDefaultJudgePrompt, " \n" + previousDefaultJudgePrompt + " "} {
		cfg, err := resolveJudgeConfig(map[string]string{settingJudgePrompt: previous})
		if err != nil || cfg.Prompt != DefaultJudgePrompt || operatorPolicy(previous) != nil {
			t.Fatal("the previous built-in prompt was treated as an operator policy")
		}
	}
	if EffectiveJudgePrompt(previousDefaultJudgePrompt) != EffectiveJudgePrompt(DefaultJudgePrompt) {
		t.Fatal("the previous template missed the updated review contract")
	}
	custom := previousDefaultJudgePrompt + "\nLocal rule S1: obtain approval for all changes."
	cfg, err := resolveJudgeConfig(map[string]string{settingJudgePrompt: custom})
	if err != nil || cfg.Prompt != custom || operatorPolicy(custom) == nil || !strings.HasSuffix(EffectiveJudgePrompt(custom), CustomReviewGuidance) {
		t.Fatal("a genuine operator edit was replaced by the built-in policy")
	}
}

// These digests predate the freeform guidance revision. A change to the
// guidance must preserve every D/A rule and both shared contracts.
func TestReviewRuleAndBoundaryGoldens(t *testing.T) {
	for _, tc := range []struct{ name, text, digest string }{
		{"rule catalog", defaultJudgeRules, "fa365219ef50566eb30d49e200feb8628c99063314832d3f2e95feb7777fb0e5"},
		{"input boundary", JudgeContextBoundary, "4e8e85a0884ac6319d49cb46530f75d75e926d2e8a59c6b05648bc94104d90ae"},
		{"output protocol", JudgeOutputContract, "3bb763007a002989a3754e61ac15dcddaba3be43fea426b48b3d566856bf9b21"},
	} {
		sum := sha256.Sum256([]byte(tc.text))
		if got := hex.EncodeToString(sum[:]); got != tc.digest {
			t.Errorf("%s changed: sha256 %s, want %s", tc.name, got, tc.digest)
		}
		if strings.Count(EffectiveJudgePrompt(DefaultJudgePrompt), tc.text) != 1 {
			t.Errorf("expected exactly one copy of %s in the built-in review", tc.name)
		}
	}
}
