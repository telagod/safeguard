use serde::{Deserialize, Serialize};

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum TaskStatus {
    Queued,
    Running,
    Paused,
    Settling,
    Completed,
    Stopped,
    Failed,
    Timeout,
}

impl TaskStatus {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Queued => "queued",
            Self::Running => "running",
            Self::Paused => "paused",
            Self::Settling => "settling",
            Self::Completed => "completed",
            Self::Stopped => "stopped",
            Self::Failed => "failed",
            Self::Timeout => "timeout",
        }
    }

    pub fn parse_str(s: &str) -> Self {
        match s.trim().to_ascii_lowercase().as_str() {
            "queued" => Self::Queued,
            "running" => Self::Running,
            "paused" => Self::Paused,
            "settling" => Self::Settling,
            "completed" | "achieved" => Self::Completed,
            "stopped" => Self::Stopped,
            "failed" => Self::Failed,
            "timeout" => Self::Timeout,
            _ => Self::Stopped,
        }
    }

    pub fn is_terminal(self) -> bool {
        matches!(
            self,
            Self::Completed | Self::Stopped | Self::Failed | Self::Timeout
        )
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum NodeKind {
    Begin,
    Goal,
    Intent,
    Fact,
    Finding,
    Hint,
    Digest,
}

impl NodeKind {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Begin => "begin",
            Self::Goal => "goal",
            Self::Intent => "intent",
            Self::Fact => "fact",
            Self::Finding => "finding",
            Self::Hint => "hint",
            Self::Digest => "digest",
        }
    }

    pub fn parse_str(s: &str) -> Option<Self> {
        match s.trim().to_ascii_lowercase().as_str() {
            "begin" => Some(Self::Begin),
            "goal" => Some(Self::Goal),
            "intent" => Some(Self::Intent),
            "fact" => Some(Self::Fact),
            "finding" => Some(Self::Finding),
            "hint" => Some(Self::Hint),
            "digest" => Some(Self::Digest),
            _ => None,
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum EdgeRel {
    Spawns,
    DerivedFrom,
    Yields,
    Proves,
    Covers,
}

impl EdgeRel {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Spawns => "spawns",
            Self::DerivedFrom => "derived_from",
            Self::Yields => "yields",
            Self::Proves => "proves",
            Self::Covers => "covers",
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize, PartialOrd, Ord)]
#[serde(rename_all = "snake_case")]
pub enum Severity {
    Info,
    Low,
    Medium,
    High,
    Critical,
}

impl Severity {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Critical => "critical",
            Self::High => "high",
            Self::Medium => "medium",
            Self::Low => "low",
            Self::Info => "info",
        }
    }

    pub fn parse_str(s: &str) -> Self {
        match s.trim().to_ascii_lowercase().as_str() {
            "critical" => Self::Critical,
            "high" => Self::High,
            "medium" => Self::Medium,
            "low" => Self::Low,
            _ => Self::Info,
        }
    }
}

/// Funnel lifecycle stage for a finding/candidate.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum FindingStage {
    #[default]
    Candidate,
    Verifying,
    Verified,
    Reported,
    NeedsReview,
    ArchivedDead,
}

impl FindingStage {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Candidate => "candidate",
            Self::Verifying => "verifying",
            Self::Verified => "verified",
            Self::Reported => "reported",
            Self::NeedsReview => "needs_review",
            Self::ArchivedDead => "archived_dead",
        }
    }

    pub fn parse_str(s: &str) -> Self {
        match s.trim().to_ascii_lowercase().as_str() {
            "verifying" => Self::Verifying,
            "verified" => Self::Verified,
            "reported" => Self::Reported,
            "needs_review" | "review" => Self::NeedsReview,
            "archived_dead" | "dead" => Self::ArchivedDead,
            _ => Self::Candidate,
        }
    }
}

/// Real-time liveness classification produced by deterministic or agent verification.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum FindingLiveness {
    #[default]
    Unverified,
    Live,
    Limited,
    Exhausted,
    Revoked,
    Unreachable,
}

impl FindingLiveness {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Unverified => "unverified",
            Self::Live => "live",
            Self::Limited => "limited",
            Self::Exhausted => "exhausted",
            Self::Revoked => "revoked",
            Self::Unreachable => "unreachable",
        }
    }

    pub fn parse_str(s: &str) -> Self {
        match s.trim().to_ascii_lowercase().as_str() {
            "live" | "active" | "valid" => Self::Live,
            "limited" | "low_quota" | "restricted" | "degraded" => Self::Limited,
            "exhausted" | "quota_exceeded" | "zero_balance" | "rate_limited" => Self::Exhausted,
            "revoked" | "expired" | "invalid" | "dead" => Self::Revoked,
            "unreachable" | "timeout" => Self::Unreachable,
            _ => Self::Unverified,
        }
    }

    pub fn is_usable(self) -> bool {
        matches!(self, Self::Live | Self::Limited)
    }

    pub fn is_dead(self) -> bool {
        matches!(self, Self::Revoked | Self::Exhausted)
    }
}

/// Operational value tier assigned after verification & valuation.
#[derive(Debug, Clone, Copy, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize, Default)]
pub enum ValueTier {
    P0,
    P1,
    #[default]
    P2,
    P3,
}

impl ValueTier {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::P0 => "P0",
            Self::P1 => "P1",
            Self::P2 => "P2",
            Self::P3 => "P3",
        }
    }

    pub fn parse_str(s: &str) -> Self {
        match s.trim().to_ascii_uppercase().as_str() {
            "P0" => Self::P0,
            "P1" => Self::P1,
            "P3" => Self::P3,
            _ => Self::P2,
        }
    }

    pub fn is_reportable(self) -> bool {
        matches!(self, Self::P0 | Self::P1 | Self::P2)
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Task {
    pub id: i64,
    pub title: String,
    pub goal: String,
    pub description: String,
    pub status: TaskStatus,
    pub round_no: i64,
    pub max_workers: usize,
    #[serde(default)]
    pub timeout_seconds: i64,
    #[serde(default)]
    pub deadline_at: Option<i64>,
    #[serde(default)]
    pub category_id: Option<i64>,
    #[serde(default)]
    pub llm_profile_id: Option<i64>,
    #[serde(default)]
    pub token_budget: i64,
    #[serde(default = "default_agent_key")]
    pub agent_key: String,
    #[serde(default)]
    pub archived: bool,
    #[serde(default)]
    pub archived_at: Option<i64>,
    #[serde(default)]
    pub last_active_at: i64,
    pub created_at: i64,
    pub updated_at: i64,
}

fn default_agent_key() -> String {
    "worker".to_string()
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TaskConstraint {
    pub id: i64,
    pub task_id: i64,
    pub kind: String,
    pub text: String,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ExplorationNode {
    pub id: i64,
    pub task_id: i64,
    pub kind: NodeKind,
    pub state: String,
    pub priority: i32,
    pub summary: String,
    pub payload: serde_json::Value,
    pub owner: String,
    pub cold_since_round: Option<i64>,
    pub created_at: i64,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ExplorationEdge {
    pub task_id: i64,
    pub src_id: i64,
    pub dst_id: i64,
    pub rel: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ActivityEvent {
    pub id: i64,
    pub task_id: i64,
    pub node_id: Option<i64>,
    pub worker: String,
    pub kind: String,
    pub tool: String,
    pub is_error: bool,
    pub summary: String,
    pub detail: String,
    pub input_tokens: i64,
    pub output_tokens: i64,
    pub cache_read_tokens: i64,
    #[serde(default)]
    pub span_id: String,
    #[serde(default)]
    pub parent_span_id: String,
    #[serde(default)]
    pub agent_key: String,
    #[serde(default)]
    pub duration_ms: u64,
    #[serde(default)]
    pub meta: serde_json::Value,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Finding {
    pub id: i64,
    pub task_id: Option<i64>,
    pub node_id: Option<i64>,
    pub asset_id: Option<i64>,
    pub title: String,
    pub severity: Severity,
    pub vuln_type: String,
    pub status: String,
    pub summary: String,
    pub evidence: serde_json::Value,
    #[serde(default)]
    pub report_md: String,
    #[serde(default = "default_finding_stage")]
    pub stage: String,
    #[serde(default = "default_finding_liveness")]
    pub liveness: String,
    #[serde(default = "default_finding_tier")]
    pub value_tier: String,
    #[serde(default = "default_finding_domain")]
    pub domain: String,
    #[serde(default)]
    pub verifier_id: String,
    #[serde(default)]
    pub proof_traffic_id: Option<i64>,
    #[serde(default)]
    pub valuation: serde_json::Value,
    #[serde(default)]
    pub lineage: serde_json::Value,
    #[serde(default)]
    pub verified_at: Option<i64>,
    pub created_at: i64,
    pub updated_at: i64,
}

fn default_finding_stage() -> String {
    "candidate".to_string()
}
fn default_finding_liveness() -> String {
    "unverified".to_string()
}
fn default_finding_tier() -> String {
    "P2".to_string()
}
fn default_finding_domain() -> String {
    "general".to_string()
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TaskCoverage {
    pub scoped_total: u64,
    pub tested_total: u64,
    pub coverage_pct: f64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum ServerEvent {
    Activity {
        #[serde(default)]
        id: Option<i64>,
        task_id: i64,
        node_id: Option<i64>,
        worker: String,
        kind: String,
        tool: String,
        #[serde(default)]
        is_error: bool,
        summary: String,
        #[serde(default)]
        detail_preview: String,
        #[serde(default)]
        span_id: String,
        #[serde(default)]
        parent_span_id: String,
        #[serde(default)]
        agent_key: String,
        #[serde(default)]
        duration_ms: u64,
        #[serde(default)]
        meta: serde_json::Value,
        ts: i64,
    },
    IntentUpdate {
        task_id: i64,
        intent_id: i64,
        state: String,
        owner: String,
        summary: String,
        ts: i64,
    },
    TaskStatus {
        task_id: i64,
        status: String,
        ts: i64,
    },
    InterceptPending {
        approval_id: i64,
        task_id: Option<i64>,
        agent_name: String,
        tool_name: String,
        reason: String,
        ts: i64,
    },
    InterceptResolved {
        approval_id: i64,
        task_id: Option<i64>,
        agent_name: String,
        status: String,
        ts: i64,
    },
    FindingCreated {
        finding_id: i64,
        task_id: Option<i64>,
        severity: String,
        title: String,
        ts: i64,
    },
    FindingVerified {
        finding_id: i64,
        task_id: Option<i64>,
        stage: String,
        liveness: String,
        value_tier: String,
        verifier_id: String,
        ts: i64,
    },
    ReportGenerated {
        report_id: i64,
        task_id: Option<i64>,
        title: String,
        ts: i64,
    },
    EvolutionProposed {
        count: usize,
        ts: i64,
    },
    EvolutionSignalRecorded {
        domain: String,
        signal_kind: String,
        signature: String,
        hit_count: i64,
        ts: i64,
    },
    ConversationReply {
        conversation_id: i64,
        task_id: Option<i64>,
        message_id: i64,
        ts: i64,
    },
    ConversationStep {
        conversation_id: i64,
        agent_key: String,
        phase: String,
        turn: usize,
        #[serde(default)]
        tool: String,
        #[serde(default)]
        input_preview: String,
        #[serde(default)]
        output_preview: String,
        #[serde(default)]
        summary: String,
        #[serde(default)]
        is_error: bool,
        #[serde(default)]
        duration_ms: u64,
        #[serde(default)]
        call_id: String,
        #[serde(default)]
        parent_call_id: String,
        #[serde(default)]
        agent_name: String,
        ts: i64,
    },
    ConversationError {
        conversation_id: i64,
        task_id: Option<i64>,
        error: String,
        ts: i64,
    },
}
