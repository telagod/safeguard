use std::sync::{Arc, RwLock};
use std::time::{Duration, Instant};

use dashmap::DashMap;
use reqwest::Client;
use safeguard_core::exploration::{
    Finding, FindingLiveness, FindingStage, ServerEvent, TaskStatus, ValueTier,
};
use safeguard_storage::Storage;
use safeguard_storage::exploration::NewActivity;
use safeguard_storage::funnel::{FindingVerificationUpdate, NewEvolutionSignal};
use tokio::sync::{Semaphore, broadcast, mpsc};

use crate::builtins::{
    load_enabled_yaml_verifiers, run_builtin_verifier, seed_builtin_verifiers,
    select_builtin_verifier,
};
use crate::gate1::{CandidateContext, Gate1Decision, evaluate_gate1};
use crate::yaml_engine::{
    VerificationOutcome, parse_and_validate_yaml_verifier, run_yaml_verifier,
};

const CACHE_TTL_SECS: u64 = 600;
const CACHE_MAX_ENTRIES: usize = 4096;
const DEFAULT_FAST_POOL_CONCURRENCY: usize = 32;
const DEFAULT_PER_HOST_CONCURRENCY: usize = 3;

#[derive(Debug, Clone)]
pub struct DeepRetestRequest {
    pub finding_id: i64,
    pub task_id: Option<i64>,
    pub domain: String,
    pub reason: String,
}

#[derive(Debug, Clone)]
pub struct VerificationJob {
    pub finding_id: i64,
    pub force_verifier_id: Option<String>,
}

/// High-concurrency dual-pool VerificationDispatcher.
/// Workers enqueue candidates without blocking; Stage 2 pure Rust + YAML verifiers run
/// concurrently in the Fast Pool (with Per-Host rate limits & BLAKE3 dedup cache),
/// updating SQLite findings, asset priority feedback, and evolution signals atomically.
pub struct VerificationDispatcher {
    storage: Arc<Storage>,
    client: Client,
    fast_sem: Arc<Semaphore>,
    host_sems: Arc<DashMap<String, Arc<Semaphore>>>,
    cache: Arc<DashMap<[u8; 32], (Instant, VerificationOutcome)>>,
    tx: mpsc::Sender<VerificationJob>,
    deep_tx: Option<mpsc::Sender<DeepRetestRequest>>,
    events: RwLock<Option<broadcast::Sender<ServerEvent>>>,
    allow_loopback: bool,
}

impl VerificationDispatcher {
    pub fn spawn(
        storage: Arc<Storage>,
        proxy_url: Option<&str>,
        deep_tx: Option<mpsc::Sender<DeepRetestRequest>>,
    ) -> Arc<Self> {
        Self::spawn_with_opts(storage, proxy_url, deep_tx, false)
    }

    pub fn spawn_with_opts(
        storage: Arc<Storage>,
        proxy_url: Option<&str>,
        deep_tx: Option<mpsc::Sender<DeepRetestRequest>>,
        allow_loopback: bool,
    ) -> Arc<Self> {
        let seeded = seed_builtin_verifiers(&storage);
        if seeded > 0 {
            tracing::info!(seeded, "seeded builtin & domain YAML verifiers");
        }

        let mut builder = Client::builder()
            .pool_max_idle_per_host(8)
            .connect_timeout(Duration::from_secs(5))
            .timeout(Duration::from_secs(15))
            .redirect(reqwest::redirect::Policy::limited(3))
            .danger_accept_invalid_certs(true)
            .user_agent("Safeguard-Verifier/2.0");
        if let Some(p) = proxy_url.map(str::trim).filter(|s| !s.is_empty()) {
            let normalized = if p.contains("://") {
                p.to_string()
            } else {
                format!("http://{p}")
            };
            if let Ok(proxy) = reqwest::Proxy::all(&normalized) {
                builder = builder.proxy(proxy);
            }
        } else {
            builder = builder.no_proxy();
        }
        let client = builder.build().unwrap_or_else(|_| Client::new());

        let (tx, mut rx) = mpsc::channel::<VerificationJob>(512);
        let dispatcher = Arc::new(Self {
            storage,
            client,
            fast_sem: Arc::new(Semaphore::new(DEFAULT_FAST_POOL_CONCURRENCY)),
            host_sems: Arc::new(DashMap::new()),
            cache: Arc::new(DashMap::new()),
            tx,
            deep_tx,
            events: RwLock::new(None),
            allow_loopback,
        });

        let worker_disp = Arc::clone(&dispatcher);
        if let Ok(handle) = tokio::runtime::Handle::try_current() {
            handle.spawn(async move {
                while let Some(job) = rx.recv().await {
                    let d = Arc::clone(&worker_disp);
                    tokio::spawn(async move {
                        let _ = d
                            .verify_finding_now(job.finding_id, job.force_verifier_id.as_deref())
                            .await;
                    });
                }
            });
        } else {
            // Sync construction fallback (e.g. unit tests outside tokio runtime): keep rx alive in a dedicated lightweight thread if needed
            std::thread::spawn(move || {
                if let Ok(rt) = tokio::runtime::Builder::new_current_thread()
                    .enable_all()
                    .build()
                {
                    rt.block_on(async move {
                        while let Some(job) = rx.recv().await {
                            let d = Arc::clone(&worker_disp);
                            tokio::spawn(async move {
                                let _ = d
                                    .verify_finding_now(
                                        job.finding_id,
                                        job.force_verifier_id.as_deref(),
                                    )
                                    .await;
                            });
                        }
                    });
                }
            });
        }

        dispatcher
    }

    pub fn set_events(&self, events: Option<broadcast::Sender<ServerEvent>>) {
        if let Ok(mut g) = self.events.write() {
            *g = events;
        }
    }

    fn emit_finding_verified(&self, updated: &Finding, outcome: &VerificationOutcome) {
        let bus_opt = self.events.read().ok().and_then(|g| g.clone());
        let now = Storage::now_ts();
        if let Some(tid) = updated.task_id.filter(|&t| t > 0) {
            let tool_name = if outcome.verifier_id.is_empty() {
                "stage2_gate".to_string()
            } else {
                outcome.verifier_id.clone()
            };
            let summary = format!(
                "Stage 2 验活 #{} → {} {} · {}",
                updated.id,
                updated.liveness.to_uppercase(),
                updated.value_tier,
                outcome.summary
            );
            let meta = serde_json::json!({
                "finding_id": updated.id,
                "stage": updated.stage,
                "liveness": updated.liveness,
                "value_tier": updated.value_tier,
                "verifier_id": outcome.verifier_id,
            });
            let act_id = self
                .storage
                .record_activity(&NewActivity {
                    task_id: tid,
                    node_id: updated.node_id,
                    worker: "verifier".into(),
                    kind: "verification".into(),
                    tool: tool_name.clone(),
                    is_error: false,
                    summary: summary.clone(),
                    detail: outcome.summary.clone(),
                    agent_key: "verifier".into(),
                    duration_ms: outcome.latency_ms.max(0) as u64,
                    meta: meta.clone(),
                    ..Default::default()
                })
                .ok()
                .map(|ev| ev.id);
            if let Some(ref bus) = bus_opt {
                let _ = bus.send(ServerEvent::Activity {
                    id: act_id,
                    task_id: tid,
                    node_id: updated.node_id,
                    worker: "verifier".into(),
                    kind: "verification".into(),
                    tool: tool_name,
                    is_error: false,
                    summary,
                    detail_preview: outcome.summary.chars().take(240).collect(),
                    span_id: String::new(),
                    parent_span_id: String::new(),
                    agent_key: "verifier".into(),
                    duration_ms: outcome.latency_ms.max(0) as u64,
                    meta,
                    ts: now,
                });
            }
        }
        if let Some(ref bus) = bus_opt {
            let _ = bus.send(ServerEvent::FindingVerified {
                finding_id: updated.id,
                task_id: updated.task_id,
                stage: updated.stage.clone(),
                liveness: updated.liveness.clone(),
                value_tier: updated.value_tier.clone(),
                verifier_id: outcome.verifier_id.clone(),
                ts: now,
            });
        }
    }

    /// Non-blocking candidate submission from Workers/Tools. Returns true if queued.
    pub fn enqueue(&self, finding_id: i64, force_verifier_id: Option<String>) -> bool {
        self.tx
            .try_send(VerificationJob {
                finding_id,
                force_verifier_id,
            })
            .is_ok()
    }

    fn per_host_semaphore(&self, host: &str) -> Arc<Semaphore> {
        let key = if host.is_empty() {
            "_global".to_string()
        } else {
            host.to_ascii_lowercase()
        };
        self.host_sems
            .entry(key)
            .or_insert_with(|| Arc::new(Semaphore::new(DEFAULT_PER_HOST_CONCURRENCY)))
            .clone()
    }

    fn cache_key(verifier_id: &str, ctx: &CandidateContext) -> [u8; 32] {
        let mut h = blake3::Hasher::new();
        h.update(verifier_id.as_bytes());
        h.update(b"|");
        h.update(ctx.base_url.as_deref().unwrap_or("").as_bytes());
        h.update(b"|");
        h.update(ctx.target_host.as_deref().unwrap_or("").as_bytes());
        h.update(b"|");
        h.update(ctx.secret.as_deref().unwrap_or("").as_bytes());
        *h.finalize().as_bytes()
    }

    fn get_cached(&self, key: &[u8; 32]) -> Option<VerificationOutcome> {
        if let Some(entry) = self.cache.get(key) {
            if entry.0.elapsed() < Duration::from_secs(CACHE_TTL_SECS) {
                return Some(entry.1.clone());
            }
            drop(entry);
            self.cache.remove(key);
        }
        None
    }

    fn put_cached(&self, key: [u8; 32], outcome: &VerificationOutcome) {
        if self.cache.len() >= CACHE_MAX_ENTRIES {
            // Cheap eviction of expired entries
            self.cache
                .retain(|_, (ts, _)| ts.elapsed() < Duration::from_secs(CACHE_TTL_SECS));
            if self.cache.len() >= CACHE_MAX_ENTRIES {
                self.cache.clear();
            }
        }
        self.cache.insert(key, (Instant::now(), outcome.clone()));
    }

    /// Run Gate 1 + Stage 2 deterministic verification immediately for a finding ID,
    /// persist results + asset feedback, and emit evolution signals / Stage 3 deep handoff.
    pub async fn verify_finding_now(
        &self,
        finding_id: i64,
        force_verifier_id: Option<&str>,
    ) -> Result<(Finding, VerificationOutcome), String> {
        self.verify_finding_with_opts(finding_id, force_verifier_id, true)
            .await
    }

    pub async fn verify_finding_with_opts(
        &self,
        finding_id: i64,
        force_verifier_id: Option<&str>,
        allow_deep_handoff: bool,
    ) -> Result<(Finding, VerificationOutcome), String> {
        let finding = self
            .storage
            .get_finding(finding_id)
            .map_err(|e| e.to_string())?
            .ok_or_else(|| format!("finding #{finding_id} not found"))?;

        // Gate 1 check
        let ctx = match evaluate_gate1(&self.storage, &finding) {
            Gate1Decision::Pass(c) => *c,
            Gate1Decision::Reject { reason, code } => {
                let updated = self
                    .storage
                    .update_finding_verification(
                        finding_id,
                        &FindingVerificationUpdate {
                            stage: FindingStage::ArchivedDead,
                            liveness: FindingLiveness::Revoked,
                            value_tier: ValueTier::P3,
                            domain: None,
                            verifier_id: format!("gate1:{code}"),
                            proof_traffic_id: None,
                            valuation: serde_json::json!({
                                "gate1_rejected": true,
                                "code": code,
                                "reason": reason,
                            }),
                            lineage_patch: Some(serde_json::json!({
                                "gate1_code": code,
                                "gate1_reason": reason,
                            })),
                            summary_note: Some(reason.clone()),
                            status_override: Some("false_positive".into()),
                            emit_verified_notification: false,
                        },
                    )
                    .map_err(|e| e.to_string())?
                    .unwrap_or(finding);

                let outcome = VerificationOutcome {
                    matched: true,
                    verifier_id: format!("gate1:{code}"),
                    domain: "general".into(),
                    liveness: FindingLiveness::Revoked,
                    value_tier: ValueTier::P3,
                    summary: reason,
                    valuation: serde_json::json!({"gate1_rejected": true, "code": code}),
                    proof_traffic_id: None,
                    latency_ms: 0,
                    steps_log: Vec::new(),
                };
                self.emit_finding_verified(&updated, &outcome);
                return Ok((updated, outcome));
            }
        };

        let _ = self.storage.mark_finding_verifying(finding_id);

        // Select verifier (explicit override -> builtin Rust -> enabled YAML)
        let outcome = self.execute_stage2(&ctx, force_verifier_id).await;

        // Gate 2 routing & persistence
        if outcome.matched {
            let _ = self.storage.record_verifier_run(
                &outcome.verifier_id,
                outcome.liveness,
                outcome.latency_ms,
            );
            self.maybe_emit_high_noise_signal(&outcome.verifier_id);

            let stage = match outcome.liveness {
                FindingLiveness::Live | FindingLiveness::Limited => FindingStage::Verified,
                FindingLiveness::Revoked | FindingLiveness::Exhausted => FindingStage::ArchivedDead,
                FindingLiveness::Unreachable | FindingLiveness::Unverified => {
                    FindingStage::NeedsReview
                }
            };

            let updated = self
                .storage
                .update_finding_verification(
                    finding_id,
                    &FindingVerificationUpdate {
                        stage,
                        liveness: outcome.liveness,
                        value_tier: outcome.value_tier,
                        domain: Some(outcome.domain.clone()),
                        verifier_id: outcome.verifier_id.clone(),
                        proof_traffic_id: outcome.proof_traffic_id,
                        valuation: outcome.valuation.clone(),
                        lineage_patch: Some(serde_json::json!({
                            "stage2_steps": outcome.steps_log,
                            "latency_ms": outcome.latency_ms,
                        })),
                        summary_note: Some(outcome.summary.clone()),
                        status_override: None,
                        emit_verified_notification: outcome.liveness == FindingLiveness::Live,
                    },
                )
                .map_err(|e| e.to_string())?
                .unwrap_or(finding);

            self.emit_finding_verified(&updated, &outcome);

            // If Stage 2 was inconclusive (unverified), hand off to Stage 3 Deep Retester
            if allow_deep_handoff && stage == FindingStage::NeedsReview {
                self.handoff_deep_retest(
                    finding_id,
                    ctx.task_id,
                    &ctx.domain,
                    "Stage 2 verifier returned inconclusive result",
                );
            }

            return Ok((updated, outcome));
        }

        // No deterministic verifier matched -> record unmatched_verifier evolution signal & handoff to Stage 3
        self.emit_unmatched_signal(&ctx);
        let updated = self
            .storage
            .update_finding_verification(
                finding_id,
                &FindingVerificationUpdate {
                    stage: FindingStage::NeedsReview,
                    liveness: FindingLiveness::Unverified,
                    value_tier: ValueTier::P2,
                    domain: Some(ctx.domain.clone()),
                    verifier_id: String::new(),
                    proof_traffic_id: None,
                    valuation: serde_json::json!({
                        "unmatched_stage2": true,
                        "secret_kind": ctx.secret_kind,
                    }),
                    lineage_patch: Some(serde_json::json!({
                        "stage2_matched": false,
                    })),
                    summary_note: None,
                    status_override: None,
                    emit_verified_notification: false,
                },
            )
            .map_err(|e| e.to_string())?
            .unwrap_or(finding);

        self.emit_finding_verified(&updated, &outcome);

        if allow_deep_handoff {
            self.handoff_deep_retest(
                finding_id,
                ctx.task_id,
                &ctx.domain,
                "No deterministic Stage 2 verifier matched; requires Stage 3 specialist",
            );
        }

        Ok((updated, outcome))
    }

    async fn execute_stage2(
        &self,
        ctx: &CandidateContext,
        force_verifier_id: Option<&str>,
    ) -> VerificationOutcome {
        let host = ctx.target_host.as_deref().unwrap_or("");
        let _fast_permit = match self.fast_sem.acquire().await {
            Ok(p) => p,
            Err(_) => return VerificationOutcome::unmatched(),
        };
        let host_sem = self.per_host_semaphore(host);
        let _host_permit = match host_sem.acquire().await {
            Ok(p) => p,
            Err(_) => return VerificationOutcome::unmatched(),
        };

        // 1. Forced verifier ID (e.g. from Retester's `run_verifier` or UI test)
        if let Some(vid) = force_verifier_id.filter(|s| !s.trim().is_empty()) {
            if let Ok(Some(rec)) = self.storage.get_verifier(vid) {
                if rec.kind == "yaml"
                    && let Ok(spec) = parse_and_validate_yaml_verifier(&rec.yaml_body)
                {
                    return run_yaml_verifier(
                        &spec,
                        ctx,
                        &self.client,
                        &self.storage,
                        self.allow_loopback,
                    )
                    .await;
                }
                return run_builtin_verifier(
                    &rec.id,
                    ctx,
                    &self.client,
                    &self.storage,
                    self.allow_loopback,
                )
                .await;
            }
            return run_builtin_verifier(vid, ctx, &self.client, &self.storage, self.allow_loopback)
                .await;
        }

        // 2. Builtin pure-Rust high-frequency verifier
        if let Some(builtin_id) = select_builtin_verifier(&self.storage, ctx) {
            let ck = Self::cache_key(builtin_id, ctx);
            if let Some(cached) = self.get_cached(&ck) {
                return cached;
            }
            let out = run_builtin_verifier(
                builtin_id,
                ctx,
                &self.client,
                &self.storage,
                self.allow_loopback,
            )
            .await;
            if out.matched {
                self.put_cached(ck, &out);
                return out;
            }
        }

        // 3. Enabled declarative YAML verifiers (prefer matching domain first)
        let mut yaml_specs = load_enabled_yaml_verifiers(&self.storage);
        yaml_specs.sort_by_key(|s| if s.domain == ctx.domain { 0 } else { 1 });
        for spec in yaml_specs {
            if spec.matches_candidate(ctx) {
                let ck = Self::cache_key(&spec.id, ctx);
                if let Some(cached) = self.get_cached(&ck) {
                    return cached;
                }
                let out = run_yaml_verifier(
                    &spec,
                    ctx,
                    &self.client,
                    &self.storage,
                    self.allow_loopback,
                )
                .await;
                if out.matched {
                    self.put_cached(ck, &out);
                    return out;
                }
            }
        }

        VerificationOutcome::unmatched()
    }

    /// Direct ad-hoc verifier invocation (used by `run_verifier` tool & API test endpoint).
    pub async fn run_adhoc(
        &self,
        verifier_id: Option<&str>,
        yaml_override: Option<&str>,
        ctx: &CandidateContext,
    ) -> Result<VerificationOutcome, String> {
        if let Some(yaml) = yaml_override.filter(|s| !s.trim().is_empty()) {
            let spec = parse_and_validate_yaml_verifier(yaml)?;
            return Ok(run_yaml_verifier(
                &spec,
                ctx,
                &self.client,
                &self.storage,
                self.allow_loopback,
            )
            .await);
        }
        Ok(self.execute_stage2(ctx, verifier_id).await)
    }

    fn handoff_deep_retest(&self, finding_id: i64, task_id: Option<i64>, domain: &str, reason: &str) {
        if let Some(tid) = task_id
            && let Ok(Some(t)) = self.storage.get_task(tid)
            && t.status != TaskStatus::Running
        {
            return;
        }
        if let Some(ref dtx) = self.deep_tx {
            let _ = dtx.try_send(DeepRetestRequest {
                finding_id,
                task_id,
                domain: domain.to_string(),
                reason: reason.to_string(),
            });
        }
    }

    fn emit_unmatched_signal(&self, ctx: &CandidateContext) {
        // Skip signaling if a builtin verifier already handles this finding type.
        if select_builtin_verifier(&self.storage, ctx).is_some() {
            return;
        }
        // Strict Signal Hygiene: only emit `unmatched_verifier` for concrete, machine-verifiable
        // credential formats or known non-HTTP infrastructure ports (without an HTTP base_url).
        let sig = if let Some(ref sk) = ctx.secret_kind {
            format!("secret:{sk}")
        } else if let Some(ref s) = ctx.secret {
            let prefix: String = s
                .chars()
                .take_while(|c| c.is_ascii_alphanumeric() || *c == '_' || *c == '-')
                .take(8)
                .collect();
            if prefix.len() >= 3 {
                format!("secret_prefix:{prefix}")
            } else {
                return;
            }
        } else if ctx.base_url.is_none()
            && let Some(port) = ctx.target_port
            && matches!(
                port,
                21 | 22
                    | 23
                    | 25
                    | 110
                    | 143
                    | 389
                    | 445
                    | 873
                    | 1080
                    | 1433
                    | 1521
                    | 1883
                    | 2049
                    | 2181
                    | 2375
                    | 2376
                    | 3306
                    | 3389
                    | 4222
                    | 5432
                    | 5672
                    | 5900
                    | 6333
                    | 6379
                    | 6443
                    | 8883
                    | 9092
                    | 9200
                    | 10250
                    | 11211
                    | 11434
                    | 27017
            )
        {
            format!("service_port:{port}")
        } else {
            return;
        };
        let _ = self.storage.record_evolution_signal(&NewEvolutionSignal {
            domain: ctx.domain.clone(),
            signal_kind: "unmatched_verifier".into(),
            signature: sig.clone(),
            title: format!("缺少确定性验证器: {} ({})", sig, ctx.domain),
            detail: format!(
                "Stage 2 未命中内置或 YAML 验证器，已转交 Stage 3 专家复测。样本标题: {}",
                ctx.title
            ),
            suggested_direction: format!(
                "为领域 `{}` 的 `{sig}` 沉淀声明式 YAML Verifier 或内置验证器，实现 0-Token 自动验活与定级",
                ctx.domain
            ),
            sample_task_id: ctx.task_id,
            sample_finding_id: Some(ctx.finding_id),
            evidence: serde_json::json!({
                "vuln_type": ctx.vuln_type,
                "secret_kind": ctx.secret_kind,
                "target_host": ctx.target_host,
                "target_port": ctx.target_port,
            }),
            est_tokens_savable: 3500,
            linked_proposal_id: None,
        });
    }

    fn maybe_emit_high_noise_signal(&self, verifier_id: &str) {
        if let Ok(Some(rec)) = self.storage.get_verifier(verifier_id)
            && rec.run_count >= 10
        {
            let dead_ratio = (rec.dead_count as f64) / (rec.run_count as f64);
            if dead_ratio >= 0.80 {
                let _ = self.storage.record_evolution_signal(&NewEvolutionSignal {
                    domain: rec.domain.clone(),
                    signal_kind: "high_noise_detector".into(),
                    signature: format!("noisy_verifier:{}", rec.id),
                    title: format!(
                        "高死链率预警: {} ({:.0}% 失效/无额度)",
                        rec.name,
                        dead_ratio * 100.0
                    ),
                    detail: format!(
                        "验证器 `{}` 共执行 {} 次，其中 {} 次为 dead/exhausted，建议收紧上游发现规则或 Gate 1 过滤",
                        rec.id, rec.run_count, rec.dead_count
                    ),
                    suggested_direction: format!(
                        "检查 `{}` 对应领域 Skill 的提取正则，过滤历史废弃样例或静态测试 Key",
                        rec.domain
                    ),
                    sample_task_id: None,
                    sample_finding_id: None,
                    evidence: serde_json::json!({
                        "verifier_id": rec.id,
                        "run_count": rec.run_count,
                        "dead_count": rec.dead_count,
                        "live_count": rec.live_count,
                    }),
                    est_tokens_savable: 1500,
                    linked_proposal_id: None,
                });
            }
        }
    }
}
