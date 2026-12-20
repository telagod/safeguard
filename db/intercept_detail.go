package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// InterceptContextEntry is a bounded, recorded session event, not model reasoning.
type InterceptContextEntry struct {
	Kind      string `json:"kind"`
	Tool      string `json:"tool,omitempty"`
	ToolUseID string `json:"tool_use_id,omitempty"`
	Text      string `json:"text"`
	IsError   bool   `json:"is_error,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// InterceptAudit is captured at review time. It is deliberately excluded from
// polling/list responses; old rows have no audit instead of reconstructed data.
type InterceptAudit struct {
	// Persist the policy applied to this request, even if the rule later changes.
	TimeoutEnabled   *bool                   `json:"timeout_enabled,omitempty"`
	ExpiresAt        *time.Time              `json:"expires_at,omitempty"`
	TimeoutAction    string                  `json:"timeout_action,omitempty"`
	RunID            string                  `json:"run_id,omitempty"`
	ToolUseID        string                  `json:"tool_use_id,omitempty"`
	Correlation      string                  `json:"correlation"` // exact | ambiguous | unavailable
	InputDigest      string                  `json:"input_digest"`
	UserMessage      string                  `json:"user_message"`
	UserTruncated    bool                    `json:"user_truncated,omitempty"`
	Context          []InterceptContextEntry `json:"context"`
	ContextTruncated bool                    `json:"context_truncated,omitempty"`
	CapturedAt       time.Time               `json:"captured_at"`
	ModelFallback    bool                    `json:"model_fallback,omitempty"`
	ModelInput       json.RawMessage         `json:"model_input,omitempty"`
	ModelInputDigest string                  `json:"model_input_digest,omitempty"`
	InitialAction    string                  `json:"initial_action"`
	InitialReason    string                  `json:"initial_reason"`
	EffectiveAction  string                  `json:"effective_action,omitempty"`
	DecisionReason   string                  `json:"decision_reason,omitempty"`
	RuleName         string                  `json:"rule_name,omitempty"`
	ConfigDigest     string                  `json:"config_digest,omitempty"`
	ProfileID        int64                   `json:"profile_id,omitempty"`
	JudgeAnswers     []JudgeAnswer           `json:"judge_answers,omitempty"` // closed-mode judge answers, in question order
	ExecutionStatus  string                  `json:"execution_status"`
	Output           string                  `json:"output,omitempty"`
	OutputTruncated  bool                    `json:"output_truncated,omitempty"`
	ExecutionEndedAt *time.Time              `json:"execution_ended_at,omitempty"`
	// Endpoints is set on the rows of the target gate only (decision_source = target):
	// approval requests, blocks, and the first use of an exemption or pin version.
	Targets []InterceptTarget `json:"targets,omitempty"`
	// MergedAsk marks a destination request that also carries the ask of a rule or of
	// the judge: one row, one decision for both.
	MergedAsk bool `json:"merged_ask,omitempty"`
	// Approver and ApproverAddr record the account and request source: the subject
	// of the session token and the remote address of the request. decided_by keeps
	// the actor class (human).
	Approver        string `json:"approver,omitempty"`
	ApproverAddr    string `json:"approver_addr,omitempty"`
	ApproverSession string `json:"approver_session,omitempty"`
}

// JudgeAnswer is the judge's closed answer to one code-owned question: Answer is
// yes, no or unknown; Evidence is one line of at most 200 runes.
type JudgeAnswer struct {
	ID       string `json:"id"`
	Answer   string `json:"answer"`
	Evidence string `json:"evidence"`
}

// InterceptTarget is one asset destination of a destination approval request: what was
// asked for, the addresses shown to the human, and the pin it relates to.
type InterceptTarget struct {
	Host        string    `json:"host"`
	Port        int       `json:"port"` // 0 = port not declared
	Kind        string    `json:"kind,omitempty"`
	ResolvedIPs []string  `json:"resolved_ips"`
	Resolver    string    `json:"resolver,omitempty"`
	ResolvedAt  time.Time `json:"resolved_at"`
	PinID       int64     `json:"pin_id,omitempty"`
	PinVersion  int       `json:"pin_version,omitempty"`
	PinnedIPs   []string  `json:"pinned_ips,omitempty"`
	Reason      string    `json:"reason,omitempty"` // no_pin | new_ip | revoked
	Outcome     string    `json:"outcome"`          // requested | pinned | denied | pin_match | exempt | rule_blocked | resolve_failed | too_many | gate_unavailable
	// NameOnlyEffective: requested, or used, for traffic that went through a
	// proxy, which chose the address. A pin created from such a request records
	// it; a connection the platform opens itself still compares the addresses.
	NameOnlyEffective bool `json:"name_only_effective,omitempty"`
	// ExemptVoid: a stored exemption names this target, and did not apply because
	// the name resolved to a private, loopback or otherwise local address.
	ExemptVoid bool `json:"exempt_void,omitempty"`
	// RedirectFrom: the origin (host:port) of the redirect hop that led to this
	// destination; empty when the call named the destination itself.
	RedirectFrom string `json:"redirect_from,omitempty"`
}

type InterceptDetail struct {
	InterceptApprovalRow
	Audit *InterceptAudit `json:"audit"`
}

func (d *DB) GetInterceptDetail(id int64) (*InterceptDetail, error) {
	var out InterceptDetail
	var raw []byte
	err := scanInterceptApprovalRow(d.QueryRow(approvalRowSelectWithAudit+` WHERE ip.id=$1`, id), &out.InterceptApprovalRow, &raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out.Audit); err != nil {
			return nil, err
		}
	}
	return &out, nil
}

// ResolveIntercept atomically settles a pending request. A timeout cannot
// overwrite a human decision and repeat decisions cannot rewrite history.
// decidedBy records the settling actor (human | rule | model | system); it is
// supplied by the caller because status alone cannot tell them apart.
func (d *DB) ResolveIntercept(id int64, status, action, reason, decidedBy string) (bool, error) {
	return d.ResolveInterceptBy(id, status, action, reason, decidedBy, "", "")
}

// ResolveInterceptBy is ResolveIntercept for a decision whose author is known:
// approver (subject of the session token) and remoteAddr (address of the
// request) are recorded in the row's audit when non-empty. A row without an
// audit keeps none.
func (d *DB) ResolveInterceptBy(id int64, status, action, reason, decidedBy, approver, remoteAddr string) (bool, error) {
	return d.ResolveReviewedIntercept(id, status, action, reason, decidedBy, approver, remoteAddr, "")
}

// ApprovalActor is supplied by the authenticated HTTP layer. Session is
// a non-authenticating tag for correlating decisions by the same login.
type ApprovalActor struct {
	Subject, RemoteAddr, Session string
}

func (a ApprovalActor) apply(fields map[string]any) {
	if a.Subject != "" {
		fields["approver"] = a.Subject
	}
	if a.RemoteAddr != "" {
		fields["approver_addr"] = a.RemoteAddr
	}
	if a.Subject != "" && a.Session != "" {
		fields["approver_session"] = a.Session
	}
}

// Before a human decision commits, check the version the reviewer saw and
// the persisted deadline. System timeout/cancellation can still close the row.
func (d *DB) ResolveReviewedIntercept(id int64, status, action, reason, decidedBy, approver, remoteAddr, revision string) (bool, error) {
	return d.ResolveReviewedInterceptAs(id, status, action, reason, decidedBy, ApprovalActor{Subject: approver, RemoteAddr: remoteAddr}, revision)
}

func (d *DB) ResolveReviewedInterceptAs(id int64, status, action, reason, decidedBy string, actor ApprovalActor, revision string) (bool, error) {
	switch decidedBy {
	case "human", "rule", "model", "system":
	default:
		return false, fmt.Errorf("decided_by must be human, rule, model or system, got %q", decidedBy)
	}
	execution := "not_executed"
	if action == "allow" {
		execution = "awaiting_result"
	}
	fields := map[string]any{
		"effective_action": action, "decision_reason": reason, "execution_status": execution,
	}
	if decidedBy == "human" {
		actor.apply(fields)
	}
	patch, err := json.Marshal(fields)
	if err != nil {
		return false, err
	}
	r, err := d.Exec(`UPDATE intercept_pending SET status=$2, decided_at=NOW(), decided_by=$5,
		audit=CASE WHEN audit IS NULL AND $5<>'human' THEN NULL ELSE COALESCE(audit,'{}'::jsonb) || $3::jsonb ||
        CASE WHEN $4='allow' AND audit->>'correlation' IS DISTINCT FROM 'exact'
        THEN '{"execution_status":"unknown"}'::jsonb ELSE '{}'::jsonb END END
        WHERE id=$1 AND status='pending' AND ($6='' OR xmin::text=$6)
         AND ($5!='human' OR (target_key IS NULL AND `+approvalUnexpired+`))
         AND (target_key IS NULL OR $4='deny')`, id, status, patch, action, decidedBy, revision)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// CompleteIntercept only updates the exact recorded call after it was allowed.
// A blocked tool_result must never be presented as a failed execution.
func (d *DB) CompleteIntercept(id int64, runID, toolUseID, status, output string, truncated bool) error {
	patch, err := json.Marshal(map[string]any{
		"execution_status": status, "output": output, "output_truncated": truncated,
		"execution_ended_at": time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	_, err = d.Exec(`UPDATE intercept_pending SET audit=audit || $4::jsonb
		WHERE id=$1 AND audit->>'run_id'=$2 AND audit->>'tool_use_id'=$3
		AND audit->>'effective_action'='allow' AND audit->>'execution_status'='awaiting_result'`,
		id, runID, toolUseID, patch)
	return err
}
