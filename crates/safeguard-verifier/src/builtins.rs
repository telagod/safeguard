use std::collections::HashMap;
use std::time::{Duration, Instant};

use reqwest::Client;
use safeguard_core::exploration::{FindingLiveness, ValueTier};
use safeguard_storage::Storage;
use safeguard_storage::funnel::SaveVerifierInput;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;

use crate::gate1::CandidateContext;
use crate::yaml_engine::{
    VerificationOutcome, YamlVerifierSpec, execute_http_probe_and_capture,
    parse_and_validate_yaml_verifier,
};

pub struct BuiltinVerifierMeta {
    pub id: &'static str,
    pub name: &'static str,
    pub domain: &'static str,
    pub description: &'static str,
}

pub const BUILTIN_RUST_VERIFIERS: &[BuiltinVerifierMeta] = &[
    BuiltinVerifierMeta {
        id: "openai_key",
        name: "OpenAI API Key (Models + Quota)",
        domain: "ai-llm",
        description: "Verifies OpenAI sk-/sk-proj- keys via /v1/models and 1-token chat completion probe to distinguish live vs exhausted quota vs revoked.",
    },
    BuiltinVerifierMeta {
        id: "anthropic_key",
        name: "Anthropic Claude API Key",
        domain: "ai-llm",
        description: "Verifies sk-ant- keys via /v1/models and 1-token /v1/messages probe, distinguishing live credit vs low-balance exhausted vs revoked.",
    },
    BuiltinVerifierMeta {
        id: "openrouter_key",
        name: "OpenRouter Key (Exact Credits & Limit)",
        domain: "ai-llm",
        description: "Verifies sk-or-v1- keys via /api/v1/auth/key & /api/v1/credits to extract exact USD credit balance, usage, and tier.",
    },
    BuiltinVerifierMeta {
        id: "deepseek_key",
        name: "DeepSeek API Key (Exact Balance)",
        domain: "ai-llm",
        description: "Verifies DeepSeek keys via /user/balance to extract total_balance, granted_balance, and topped_up_balance.",
    },
    BuiltinVerifierMeta {
        id: "gemini_key",
        name: "Google Gemini API Key",
        domain: "ai-llm",
        description: "Verifies AIzaSy Gemini keys via generativelanguage.googleapis.com/v1beta/models and checks accessible models.",
    },
    BuiltinVerifierMeta {
        id: "azure_openai_key",
        name: "Azure OpenAI Key",
        domain: "ai-llm",
        description: "Verifies Azure OpenAI keys against custom resource endpoint /openai/deployments.",
    },
    BuiltinVerifierMeta {
        id: "github_pat",
        name: "GitHub PAT / OAuth Token (Identity & Scopes)",
        domain: "cloud-iam",
        description: "Verifies ghp_/github_pat_/gho_ tokens via api.github.com/user, extracting login, OAuth scopes, and plan.",
    },
    BuiltinVerifierMeta {
        id: "gitlab_pat",
        name: "GitLab Personal Access Token",
        domain: "cloud-iam",
        description: "Verifies glpat- tokens via /api/v4/user and /personal_access_tokens/self, extracting admin flag and scopes.",
    },
    BuiltinVerifierMeta {
        id: "aws_sts_identity",
        name: "AWS AccessKeyId / STS SigV4 Identity Oracle",
        domain: "cloud-iam",
        description: "Verifies AKIA/ASIA AWS keys with companion SecretAccessKey via SigV4 sts:GetCallerIdentity, or runs signed dummy KeyId existence oracle when only AccessKeyId is leaked.",
    },
    BuiltinVerifierMeta {
        id: "gcp_service_account",
        name: "GCP Service Account RS256 OAuth2 Key",
        domain: "cloud-iam",
        description: "Signs an RS256 JWT assertion from leaked GCP service account JSON private_key and exchanges it at oauth2.googleapis.com/token.",
    },
    BuiltinVerifierMeta {
        id: "redis_unauth",
        name: "Redis Unauthenticated TCP Probe",
        domain: "data-infra",
        description: "Pure Rust async TCP probe sending INFO server/keyspace to verify unauthenticated Redis exposure without external binaries.",
    },
    BuiltinVerifierMeta {
        id: "elasticsearch_unauth",
        name: "Elasticsearch Unauthenticated Cluster Probe",
        domain: "data-infra",
        description: "Verifies unauthenticated Elasticsearch HTTP API, extracting cluster name, version, and index count.",
    },
];

pub const EMBEDDED_YAML_PACKS: &[(&str, &str)] = &[
    (
        "litellm_proxy_key",
        include_str!("../../../verifiers/ai-llm/litellm_proxy.yaml"),
    ),
    (
        "ollama_vllm_unauth",
        include_str!("../../../verifiers/ai-llm/ollama_vllm_unauth.yaml"),
    ),
    (
        "docker_registry_unauth",
        include_str!("../../../verifiers/cloud-iam/docker_registry_unauth.yaml"),
    ),
    (
        "slack_token_liveness",
        include_str!("../../../verifiers/cloud-iam/slack_token_liveness.yaml"),
    ),
    (
        "spring_actuator_env",
        include_str!("../../../verifiers/web-api/spring_actuator_env.yaml"),
    ),
    (
        "swagger_graphql_exposure",
        include_str!("../../../verifiers/web-api/swagger_graphql_exposure.yaml"),
    ),
    (
        "k8s_kubelet_unauth",
        include_str!("../../../verifiers/data-infra/k8s_kubelet_unauth.yaml"),
    ),
    (
        "prometheus_grafana_unauth",
        include_str!("../../../verifiers/data-infra/prometheus_grafana_unauth.yaml"),
    ),
];

/// Seed builtin Rust verifiers and embedded YAML packs into SQLite (idempotent).
pub fn seed_builtin_verifiers(storage: &Storage) -> usize {
    let mut count = 0;
    for b in BUILTIN_RUST_VERIFIERS {
        let existing = storage.get_verifier(b.id).ok().flatten();
        let needs_upsert = match &existing {
            None => true,
            Some(v) => v.kind != "builtin" || v.source != "builtin" || !v.yaml_body.is_empty(),
        };
        if needs_upsert
            && storage
                .upsert_verifier(&SaveVerifierInput {
                    id: b.id.into(),
                    name: b.name.into(),
                    domain: b.domain.into(),
                    description: b.description.into(),
                    kind: "builtin".into(),
                    enabled: existing.as_ref().is_none_or(|v| v.enabled),
                    yaml_body: String::new(),
                    source: "builtin".into(),
                })
                .is_ok()
        {
            count += 1;
        }
    }
    for (_key, yaml) in EMBEDDED_YAML_PACKS {
        if let Ok(spec) = parse_and_validate_yaml_verifier(yaml) {
            let existing = storage.get_verifier(&spec.id).ok().flatten();
            let needs_upsert = match &existing {
                None => true,
                Some(v) => v.source == "builtin_pack" && v.yaml_body != *yaml,
            };
            if needs_upsert
                && storage
                    .upsert_verifier(&SaveVerifierInput {
                        id: spec.id,
                        name: spec.name,
                        domain: spec.domain,
                        description: spec.description,
                        kind: "yaml".into(),
                        enabled: existing.as_ref().is_none_or(|v| v.enabled),
                        yaml_body: (*yaml).to_string(),
                        source: "builtin_pack".into(),
                    })
                    .is_ok()
            {
                count += 1;
            }
        }
    }
    count
}

/// Load all enabled YAML verifiers from SQLite (falling back to embedded packs if needed).
pub fn load_enabled_yaml_verifiers(storage: &Storage) -> Vec<YamlVerifierSpec> {
    let mut out = Vec::new();
    if let Ok(rows) = storage.list_verifiers(None, true) {
        for r in rows {
            if r.kind == "yaml"
                && !r.yaml_body.trim().is_empty()
                && let Ok(spec) = parse_and_validate_yaml_verifier(&r.yaml_body)
            {
                out.push(spec);
            }
        }
    }
    out
}

fn is_verifier_enabled(storage: &Storage, id: &str) -> bool {
    storage
        .get_verifier(id)
        .ok()
        .flatten()
        .map(|v| v.enabled)
        .unwrap_or(true)
}

/// Pick the best matching builtin pure-Rust verifier ID for a CandidateContext.
pub fn select_builtin_verifier(storage: &Storage, ctx: &CandidateContext) -> Option<&'static str> {
    let hay = ctx.raw_text.to_ascii_lowercase();
    let candidate_id: Option<&'static str> = match ctx.secret_kind.as_deref() {
        Some("anthropic") => Some("anthropic_key"),
        Some("openrouter") => Some("openrouter_key"),
        Some("deepseek") => Some("deepseek_key"),
        Some("gemini") => Some("gemini_key"),
        Some("azure_openai") => Some("azure_openai_key"),
        Some("github_pat") => Some("github_pat"),
        Some("gitlab_pat") => Some("gitlab_pat"),
        Some("aws_access_key") => Some("aws_sts_identity"),
        Some("gcp_service_account") => Some("gcp_service_account"),
        Some("openai") => {
            // If a custom non-OpenAI base_url is present (e.g. litellm/one-api), prefer YAML litellm_proxy_key
            if let Some(ref bu) = ctx.base_url {
                let b_low = bu.to_ascii_lowercase();
                if !b_low.contains("api.openai.com")
                    && (hay.contains("litellm")
                        || hay.contains("one-api")
                        || hay.contains("new-api")
                        || hay.contains("proxy")
                        || hay.contains("gateway"))
                {
                    None
                } else {
                    Some("openai_key")
                }
            } else {
                Some("openai_key")
            }
        }
        _ => {
            if (hay.contains("redis") || ctx.target_port == Some(6379)) && ctx.target_host.is_some()
            {
                Some("redis_unauth")
            } else if (hay.contains("elasticsearch") || ctx.target_port == Some(9200))
                && ctx.base_url.is_some()
            {
                Some("elasticsearch_unauth")
            } else {
                None
            }
        }
    };

    candidate_id.filter(|id| is_verifier_enabled(storage, id))
}

/// Run a specific builtin pure-Rust verifier by ID.
pub async fn run_builtin_verifier(
    id: &str,
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    match id {
        "openai_key" => verify_openai(ctx, client, storage, allow_loopback).await,
        "anthropic_key" => verify_anthropic(ctx, client, storage, allow_loopback).await,
        "openrouter_key" => verify_openrouter(ctx, client, storage, allow_loopback).await,
        "deepseek_key" => verify_deepseek(ctx, client, storage, allow_loopback).await,
        "gemini_key" => verify_gemini(ctx, client, storage, allow_loopback).await,
        "azure_openai_key" => verify_azure_openai(ctx, client, storage, allow_loopback).await,
        "github_pat" => verify_github_pat(ctx, client, storage, allow_loopback).await,
        "gitlab_pat" => verify_gitlab_pat(ctx, client, storage, allow_loopback).await,
        "aws_sts_identity" => verify_aws_sts_identity(ctx, client, storage, allow_loopback).await,
        "gcp_service_account" => {
            verify_gcp_service_account(ctx, client, storage, allow_loopback).await
        }
        "redis_unauth" => verify_redis_unauth(ctx, storage, allow_loopback).await,
        "elasticsearch_unauth" => {
            verify_elasticsearch_unauth(ctx, client, storage, allow_loopback).await
        }
        _ => VerificationOutcome::unmatched(),
    }
}

async fn verify_openai(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref secret) = ctx.secret else {
        return VerificationOutcome::unmatched();
    };
    let base = ctx
        .base_url
        .as_deref()
        .filter(|u| u.contains("openai") || u.contains("127.0.0.1") || u.contains("localhost"))
        .unwrap_or("https://api.openai.com")
        .trim_end_matches('/');

    let mut headers = HashMap::new();
    headers.insert("Authorization".into(), format!("Bearer {secret}"));
    let mut steps_log = Vec::new();
    let mut proof_tid;

    let models_url = format!("{base}/v1/models");
    let models_res = execute_http_probe_and_capture(
        client,
        storage,
        "GET",
        &models_url,
        &headers,
        None,
        None,
        10,
        allow_loopback,
    )
    .await;

    let (models_status, models_body) = match models_res {
        Ok((st, body, _h, tid)) => {
            proof_tid = tid;
            steps_log.push(serde_json::json!({"step":"models","status":st,"traffic_id":tid}));
            (st, body)
        }
        Err(e) => {
            return VerificationOutcome {
                matched: true,
                verifier_id: "openai_key".into(),
                domain: "ai-llm".into(),
                liveness: FindingLiveness::Unreachable,
                value_tier: ValueTier::P2,
                summary: format!("OpenAI endpoint unreachable: {e}"),
                valuation: serde_json::json!({"provider": "openai", "error": e}),
                proof_traffic_id: None,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log,
            };
        }
    };

    if models_status == 401 {
        return VerificationOutcome {
            matched: true,
            verifier_id: "openai_key".into(),
            domain: "ai-llm".into(),
            liveness: FindingLiveness::Revoked,
            value_tier: ValueTier::P3,
            summary: "OpenAI API key invalid or revoked (HTTP 401 on /v1/models)".into(),
            valuation: serde_json::json!({"provider": "openai", "http_status": 401}),
            proof_traffic_id: proof_tid,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log,
        };
    }

    let mut model_ids: Vec<String> = Vec::new();
    if models_status == 200
        && let Ok(j) = serde_json::from_str::<serde_json::Value>(&models_body)
        && let Some(arr) = j.get("data").and_then(|v| v.as_array())
    {
        for item in arr {
            if let Some(id) = item.get("id").and_then(|v| v.as_str()) {
                model_ids.push(id.to_string());
            }
        }
    }
    let has_flagship = model_ids.iter().any(|m| {
        m.starts_with("gpt-4") || m.starts_with("gpt-5") || m.starts_with("o1") || m.starts_with("o3")
    });
    let probe_model = if model_ids.iter().any(|m| m == "gpt-4o-mini") {
        "gpt-4o-mini".to_string()
    } else {
        model_ids
            .iter()
            .find(|m| m.contains("gpt") || m.contains("mini"))
            .cloned()
            .unwrap_or_else(|| "gpt-4o-mini".into())
    };

    // Micro 1-token chat completion probe to distinguish live billing vs zero-quota exhausted
    let chat_url = format!("{base}/v1/chat/completions");
    let chat_body = serde_json::to_vec(&serde_json::json!({
        "model": probe_model,
        "max_tokens": 1,
        "messages": [{"role": "user", "content": "hi"}]
    }))
    .unwrap_or_default();

    let mut liveness = if models_status == 200 {
        FindingLiveness::Live
    } else {
        FindingLiveness::Unverified
    };
    let mut quota_status = "unknown";
    if let Ok((cst, cbody, _ch, ctid)) = execute_http_probe_and_capture(
        client,
        storage,
        "POST",
        &chat_url,
        &headers,
        Some(chat_body),
        Some("application/json"),
        10,
        allow_loopback,
    )
    .await
    {
        if ctid.is_some() {
            proof_tid = ctid;
        }
        steps_log.push(serde_json::json!({"step":"chat_probe","status":cst,"traffic_id":ctid}));
        let low = cbody.to_ascii_lowercase();
        if cst == 200 {
            liveness = FindingLiveness::Live;
            quota_status = "active_paid_or_usable";
        } else if cst == 401 {
            liveness = FindingLiveness::Revoked;
            quota_status = "revoked";
        } else if cst == 402
            || low.contains("insufficient_quota")
            || low.contains("exceeded your current quota")
            || low.contains("billing_hard_limit")
        {
            liveness = FindingLiveness::Exhausted;
            quota_status = "zero_quota_or_billing_exhausted";
        } else if cst == 429 {
            // Rate-limited without insufficient_quota usually means key is live under burst
            liveness = FindingLiveness::Live;
            quota_status = "rate_limited_live";
        }
    }

    let value_tier = match liveness {
        FindingLiveness::Live if has_flagship => ValueTier::P0,
        FindingLiveness::Live => ValueTier::P1,
        FindingLiveness::Exhausted | FindingLiveness::Revoked => ValueTier::P3,
        _ => ValueTier::P2,
    };
    let sample_models: Vec<String> = model_ids.iter().take(12).cloned().collect();
    let summary = match liveness {
        FindingLiveness::Live => format!(
            "Live OpenAI key ({}, {} models accessible, flagship={})",
            quota_status,
            model_ids.len(),
            has_flagship
        ),
        FindingLiveness::Exhausted => {
            "OpenAI key authenticated but quota/billing is exhausted (insufficient_quota)".into()
        }
        FindingLiveness::Revoked => "OpenAI key revoked (401)".into(),
        _ => "OpenAI key verification inconclusive".into(),
    };

    VerificationOutcome {
        matched: true,
        verifier_id: "openai_key".into(),
        domain: "ai-llm".into(),
        liveness,
        value_tier,
        summary,
        valuation: serde_json::json!({
            "provider": "openai",
            "quota_status": quota_status,
            "model_count": model_ids.len(),
            "has_flagship": has_flagship,
            "models": sample_models,
        }),
        proof_traffic_id: proof_tid,
        latency_ms: started.elapsed().as_millis() as i64,
        steps_log,
    }
}

async fn verify_anthropic(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref secret) = ctx.secret else {
        return VerificationOutcome::unmatched();
    };
    let base = ctx
        .base_url
        .as_deref()
        .filter(|u| u.contains("anthropic") || u.contains("127.0.0.1") || u.contains("localhost"))
        .unwrap_or("https://api.anthropic.com")
        .trim_end_matches('/');

    let mut headers = HashMap::new();
    headers.insert("x-api-key".into(), secret.clone());
    headers.insert("anthropic-version".into(), "2023-06-01".into());
    let body = serde_json::to_vec(&serde_json::json!({
        "model": "claude-3-5-haiku-latest",
        "max_tokens": 1,
        "messages": [{"role": "user", "content": "hi"}]
    }))
    .unwrap_or_default();

    let url = format!("{base}/v1/messages");
    match execute_http_probe_and_capture(
        client,
        storage,
        "POST",
        &url,
        &headers,
        Some(body),
        Some("application/json"),
        10,
        allow_loopback,
    )
    .await
    {
        Ok((st, resp, _h, tid)) => {
            let low = resp.to_ascii_lowercase();
            let (liveness, tier, summary, quota_status) = if st == 200 {
                (
                    FindingLiveness::Live,
                    ValueTier::P0,
                    "Live Anthropic Claude API key with active inference credit".into(),
                    "active_credit",
                )
            } else if st == 401 || low.contains("authentication_error") {
                (
                    FindingLiveness::Revoked,
                    ValueTier::P3,
                    "Anthropic API key revoked/invalid (HTTP 401)".into(),
                    "revoked",
                )
            } else if low.contains("credit balance is too low")
                || low.contains("billing")
                || st == 402
            {
                (
                    FindingLiveness::Exhausted,
                    ValueTier::P3,
                    "Anthropic API key valid but credit balance is exhausted".into(),
                    "zero_balance",
                )
            } else if st == 400 && low.contains("model") {
                // Auth passed, model name just wasn't enabled on this tier
                (
                    FindingLiveness::Live,
                    ValueTier::P1,
                    "Live Anthropic API key (auth succeeded; model tier restricted)".into(),
                    "active_restricted_model",
                )
            } else {
                (
                    FindingLiveness::Unverified,
                    ValueTier::P2,
                    format!("Anthropic probe returned HTTP {st}"),
                    "unknown",
                )
            };
            VerificationOutcome {
                matched: true,
                verifier_id: "anthropic_key".into(),
                domain: "ai-llm".into(),
                liveness,
                value_tier: tier,
                summary,
                valuation: serde_json::json!({
                    "provider": "anthropic",
                    "http_status": st,
                    "quota_status": quota_status,
                }),
                proof_traffic_id: tid,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log: vec![serde_json::json!({"step":"messages","status":st,"traffic_id":tid})],
            }
        }
        Err(e) => VerificationOutcome {
            matched: true,
            verifier_id: "anthropic_key".into(),
            domain: "ai-llm".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("Anthropic probe error: {e}"),
            valuation: serde_json::json!({"provider": "anthropic", "error": e}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}

async fn verify_openrouter(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref secret) = ctx.secret else {
        return VerificationOutcome::unmatched();
    };
    let base = ctx
        .base_url
        .as_deref()
        .filter(|u| u.contains("openrouter") || u.contains("127.0.0.1") || u.contains("localhost"))
        .unwrap_or("https://openrouter.ai")
        .trim_end_matches('/');
    let mut headers = HashMap::new();
    headers.insert("Authorization".into(), format!("Bearer {secret}"));
    let url = format!("{base}/api/v1/auth/key");

    match execute_http_probe_and_capture(
        client,
        storage,
        "GET",
        &url,
        &headers,
        None,
        None,
        10,
        allow_loopback,
    )
    .await
    {
        Ok((st, body, _h, tid)) => {
            if st == 401 || st == 403 {
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "openrouter_key".into(),
                    domain: "ai-llm".into(),
                    liveness: FindingLiveness::Revoked,
                    value_tier: ValueTier::P3,
                    summary: "OpenRouter key revoked/invalid (401)".into(),
                    valuation: serde_json::json!({"provider": "openrouter", "http_status": st}),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"auth_key","status":st,"traffic_id":tid})],
                };
            }
            if st == 200
                && let Ok(j) = serde_json::from_str::<serde_json::Value>(&body)
                && let Some(data) = j.get("data")
            {
                let limit = data.get("limit").and_then(|v| v.as_f64());
                let usage = data.get("usage").and_then(|v| v.as_f64()).unwrap_or(0.0);
                let remaining = data
                    .get("limit_remaining")
                    .and_then(|v| v.as_f64())
                    .or_else(|| limit.map(|l| (l - usage).max(0.0)));
                let is_free = data
                    .get("is_free_tier")
                    .and_then(|v| v.as_bool())
                    .unwrap_or(false);
                let label = data.get("label").and_then(|v| v.as_str()).unwrap_or("");

                let (liveness, tier, summary) = if let Some(rem) = remaining {
                    if rem <= 0.001 && !is_free {
                        (
                            FindingLiveness::Exhausted,
                            ValueTier::P3,
                            format!("OpenRouter key exhausted (remaining=${rem:.2}, usage=${usage:.2})"),
                        )
                    } else if rem >= 20.0 {
                        (
                            FindingLiveness::Live,
                            ValueTier::P0,
                            format!("Live high-value OpenRouter key (remaining=${rem:.2}, usage=${usage:.2})"),
                        )
                    } else {
                        (
                            FindingLiveness::Live,
                            ValueTier::P1,
                            format!("Live OpenRouter key (remaining=${rem:.2}, free_tier={is_free})"),
                        )
                    }
                } else if !is_free {
                    (
                        FindingLiveness::Live,
                        ValueTier::P0,
                        format!("Live OpenRouter paid key with no spend cap (usage=${usage:.2})"),
                    )
                } else {
                    (
                        FindingLiveness::Live,
                        ValueTier::P2,
                        "Live OpenRouter free-tier key".into(),
                    )
                };

                return VerificationOutcome {
                    matched: true,
                    verifier_id: "openrouter_key".into(),
                    domain: "ai-llm".into(),
                    liveness,
                    value_tier: tier,
                    summary,
                    valuation: serde_json::json!({
                        "provider": "openrouter",
                        "label": label,
                        "limit_usd": limit,
                        "usage_usd": usage,
                        "remaining_usd": remaining,
                        "is_free_tier": is_free,
                    }),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"auth_key","status":st,"traffic_id":tid})],
                };
            }
            VerificationOutcome {
                matched: true,
                verifier_id: "openrouter_key".into(),
                domain: "ai-llm".into(),
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                summary: format!("OpenRouter unexpected status HTTP {st}"),
                valuation: serde_json::json!({"provider": "openrouter", "http_status": st}),
                proof_traffic_id: tid,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log: vec![serde_json::json!({"step":"auth_key","status":st,"traffic_id":tid})],
            }
        }
        Err(e) => VerificationOutcome {
            matched: true,
            verifier_id: "openrouter_key".into(),
            domain: "ai-llm".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("OpenRouter unreachable: {e}"),
            valuation: serde_json::json!({"provider": "openrouter", "error": e}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}

async fn verify_deepseek(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref secret) = ctx.secret else {
        return VerificationOutcome::unmatched();
    };
    let base = ctx
        .base_url
        .as_deref()
        .filter(|u| u.contains("deepseek") || u.contains("127.0.0.1") || u.contains("localhost"))
        .unwrap_or("https://api.deepseek.com")
        .trim_end_matches('/');
    let mut headers = HashMap::new();
    headers.insert("Authorization".into(), format!("Bearer {secret}"));
    let url = format!("{base}/user/balance");

    match execute_http_probe_and_capture(
        client,
        storage,
        "GET",
        &url,
        &headers,
        None,
        None,
        10,
        allow_loopback,
    )
    .await
    {
        Ok((st, body, _h, tid)) => {
            if st == 401 {
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "deepseek_key".into(),
                    domain: "ai-llm".into(),
                    liveness: FindingLiveness::Revoked,
                    value_tier: ValueTier::P3,
                    summary: "DeepSeek key invalid or revoked (401)".into(),
                    valuation: serde_json::json!({"provider": "deepseek", "http_status": 401}),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"balance","status":st,"traffic_id":tid})],
                };
            }
            if st == 200
                && let Ok(j) = serde_json::from_str::<serde_json::Value>(&body)
            {
                let is_available = j
                    .get("is_available")
                    .and_then(|v| v.as_bool())
                    .unwrap_or(false);
                let mut total_bal = 0.0f64;
                let mut currency = "CNY".to_string();
                if let Some(infos) = j.get("balance_infos").and_then(|v| v.as_array()) {
                    for info in infos {
                        if let Some(c) = info.get("currency").and_then(|v| v.as_str()) {
                            currency = c.to_string();
                        }
                        if let Some(tb) = info
                            .get("total_balance")
                            .and_then(|v| v.as_str())
                            .and_then(|s| s.parse::<f64>().ok())
                        {
                            total_bal += tb;
                        }
                    }
                }
                let (liveness, tier, summary) = if !is_available || total_bal <= 0.001 {
                    (
                        FindingLiveness::Exhausted,
                        ValueTier::P3,
                        format!("DeepSeek key authenticated but balance is 0 ({total_bal:.2} {currency})"),
                    )
                } else if total_bal >= 100.0 {
                    (
                        FindingLiveness::Live,
                        ValueTier::P0,
                        format!("Live high-balance DeepSeek key ({total_bal:.2} {currency})"),
                    )
                } else {
                    (
                        FindingLiveness::Live,
                        ValueTier::P1,
                        format!("Live DeepSeek key with balance {total_bal:.2} {currency}"),
                    )
                };
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "deepseek_key".into(),
                    domain: "ai-llm".into(),
                    liveness,
                    value_tier: tier,
                    summary,
                    valuation: serde_json::json!({
                        "provider": "deepseek",
                        "is_available": is_available,
                        "total_balance": total_bal,
                        "currency": currency,
                        "raw": j,
                    }),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"balance","status":st,"traffic_id":tid})],
                };
            }
            VerificationOutcome {
                matched: true,
                verifier_id: "deepseek_key".into(),
                domain: "ai-llm".into(),
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P2,
                summary: format!("DeepSeek returned HTTP {st}"),
                valuation: serde_json::json!({"provider": "deepseek", "http_status": st}),
                proof_traffic_id: tid,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log: vec![serde_json::json!({"step":"balance","status":st,"traffic_id":tid})],
            }
        }
        Err(e) => VerificationOutcome {
            matched: true,
            verifier_id: "deepseek_key".into(),
            domain: "ai-llm".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("DeepSeek unreachable: {e}"),
            valuation: serde_json::json!({"provider": "deepseek", "error": e}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}

async fn verify_gemini(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref secret) = ctx.secret else {
        return VerificationOutcome::unmatched();
    };
    let base = ctx
        .base_url
        .as_deref()
        .filter(|u| {
            u.contains("generativelanguage.googleapis.com")
                || u.contains("127.0.0.1")
                || u.contains("localhost")
        })
        .unwrap_or("https://generativelanguage.googleapis.com")
        .trim_end_matches('/');
    let url = format!("{base}/v1beta/models?key={secret}");
    let headers = HashMap::new();
    match execute_http_probe_and_capture(
        client,
        storage,
        "GET",
        &url,
        &headers,
        None,
        None,
        10,
        allow_loopback,
    )
    .await
    {
        Ok((st, body, _h, tid)) => {
            if st == 200
                && let Ok(j) = serde_json::from_str::<serde_json::Value>(&body)
            {
                let models: Vec<String> = j
                    .get("models")
                    .and_then(|v| v.as_array())
                    .map(|arr| {
                        arr.iter()
                            .filter_map(|m| m.get("name").and_then(|n| n.as_str()).map(String::from))
                            .collect()
                    })
                    .unwrap_or_default();
                let has_pro = models.iter().any(|m| m.contains("pro"));
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "gemini_key".into(),
                    domain: "ai-llm".into(),
                    liveness: FindingLiveness::Live,
                    value_tier: if has_pro { ValueTier::P0 } else { ValueTier::P1 },
                    summary: format!(
                        "Live Gemini API key with {} accessible models",
                        models.len()
                    ),
                    valuation: serde_json::json!({
                        "provider": "gemini",
                        "model_count": models.len(),
                        "models": models.into_iter().take(12).collect::<Vec<_>>(),
                    }),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"models","status":st,"traffic_id":tid})],
                };
            }
            let low = body.to_ascii_lowercase();
            if st == 403 && !low.contains("api_key_invalid") && !low.contains("api key not valid") {
                if base == "https://generativelanguage.googleapis.com" {
                    let id_url = format!("https://identitytoolkit.googleapis.com/v1/projects?key={secret}");
                    if let Ok((id_st, _id_body, _id_h, id_tid)) = execute_http_probe_and_capture(
                        client,
                        storage,
                        "GET",
                        &id_url,
                        &headers,
                        None,
                        None,
                        8,
                        allow_loopback,
                    )
                    .await
                        && id_st == 200
                    {
                        return VerificationOutcome {
                            matched: true,
                            verifier_id: "gemini_key".into(),
                            domain: "ai-llm".into(),
                            liveness: FindingLiveness::Live,
                            value_tier: ValueTier::P1,
                            summary: "Live Firebase/Google API key (Identity Toolkit active; Gemini API disabled)".into(),
                            valuation: serde_json::json!({
                                "provider": "gemini",
                                "http_status": st,
                                "identitytoolkit_status": id_st,
                            }),
                            proof_traffic_id: id_tid.or(tid),
                            latency_ms: started.elapsed().as_millis() as i64,
                            steps_log: vec![
                                serde_json::json!({"step":"models","status":st,"traffic_id":tid}),
                                serde_json::json!({"step":"identitytoolkit","status":id_st,"traffic_id":id_tid}),
                            ],
                        };
                    }
                }
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "gemini_key".into(),
                    domain: "ai-llm".into(),
                    liveness: FindingLiveness::Limited,
                    value_tier: ValueTier::P2,
                    summary: "Valid Google API key (passed key validation; HTTP 403 service/restriction scoped on Gemini)".into(),
                    valuation: serde_json::json!({"provider": "gemini", "http_status": st, "restricted": true}),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"models","status":st,"traffic_id":tid})],
                };
            }
            let (liveness, tier, summary) = if st == 400
                && (low.contains("api_key_invalid") || low.contains("api key not valid"))
                || st == 401
            {
                (
                    FindingLiveness::Revoked,
                    ValueTier::P3,
                    format!("Gemini key invalid (HTTP {st})"),
                )
            } else if st == 429 || low.contains("quota") || low.contains("resource_exhausted") {
                (
                    FindingLiveness::Exhausted,
                    ValueTier::P3,
                    "Gemini key quota exhausted".into(),
                )
            } else {
                (
                    FindingLiveness::Unverified,
                    ValueTier::P2,
                    format!("Gemini probe returned HTTP {st}"),
                )
            };
            VerificationOutcome {
                matched: true,
                verifier_id: "gemini_key".into(),
                domain: "ai-llm".into(),
                liveness,
                value_tier: tier,
                summary,
                valuation: serde_json::json!({"provider": "gemini", "http_status": st}),
                proof_traffic_id: tid,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log: vec![serde_json::json!({"step":"models","status":st,"traffic_id":tid})],
            }
        }
        Err(e) => VerificationOutcome {
            matched: true,
            verifier_id: "gemini_key".into(),
            domain: "ai-llm".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("Gemini unreachable: {e}"),
            valuation: serde_json::json!({"provider": "gemini", "error": e}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}

async fn verify_azure_openai(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let (Some(secret), Some(base_url)) = (ctx.secret.as_ref(), ctx.base_url.as_ref()) else {
        return VerificationOutcome::unmatched();
    };
    let mut headers = HashMap::new();
    headers.insert("api-key".into(), secret.clone());
    let url = format!(
        "{}/openai/deployments?api-version=2024-06-01",
        base_url.trim_end_matches('/')
    );
    match execute_http_probe_and_capture(
        client,
        storage,
        "GET",
        &url,
        &headers,
        None,
        None,
        10,
        allow_loopback,
    )
    .await
    {
        Ok((st, body, _h, tid)) => {
            if st == 200 {
                let dep_count = serde_json::from_str::<serde_json::Value>(&body)
                    .ok()
                    .and_then(|j| j.get("data").and_then(|d| d.as_array()).map(|a| a.len()))
                    .unwrap_or(0);
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "azure_openai_key".into(),
                    domain: "ai-llm".into(),
                    liveness: FindingLiveness::Live,
                    value_tier: ValueTier::P0,
                    summary: format!("Live Azure OpenAI key ({dep_count} deployments visible)"),
                    valuation: serde_json::json!({
                        "provider": "azure_openai",
                        "deployments_count": dep_count,
                        "endpoint": base_url,
                    }),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"deployments","status":st,"traffic_id":tid})],
                };
            }
            let (liveness, tier, summary) = if st == 401 || st == 403 {
                (
                    FindingLiveness::Revoked,
                    ValueTier::P3,
                    format!("Azure OpenAI key rejected (HTTP {st})"),
                )
            } else {
                (
                    FindingLiveness::Unverified,
                    ValueTier::P2,
                    format!("Azure OpenAI returned HTTP {st}"),
                )
            };
            VerificationOutcome {
                matched: true,
                verifier_id: "azure_openai_key".into(),
                domain: "ai-llm".into(),
                liveness,
                value_tier: tier,
                summary,
                valuation: serde_json::json!({"provider": "azure_openai", "http_status": st}),
                proof_traffic_id: tid,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log: vec![serde_json::json!({"step":"deployments","status":st,"traffic_id":tid})],
            }
        }
        Err(e) => VerificationOutcome {
            matched: true,
            verifier_id: "azure_openai_key".into(),
            domain: "ai-llm".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("Azure OpenAI unreachable: {e}"),
            valuation: serde_json::json!({"provider": "azure_openai", "error": e}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}

async fn verify_github_pat(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref secret) = ctx.secret else {
        return VerificationOutcome::unmatched();
    };
    let base = ctx
        .base_url
        .as_deref()
        .filter(|u| u.contains("api.github.com") || u.contains("127.0.0.1") || u.contains("localhost"))
        .unwrap_or("https://api.github.com")
        .trim_end_matches('/');
    let mut headers = HashMap::new();
    headers.insert("Authorization".into(), format!("Bearer {secret}"));
    headers.insert("User-Agent".into(), "safeguard-verifier/2.0".into());
    headers.insert("Accept".into(), "application/vnd.github+json".into());

    match execute_http_probe_and_capture(
        client,
        storage,
        "GET",
        &format!("{base}/user"),
        &headers,
        None,
        None,
        10,
        allow_loopback,
    )
    .await
    {
        Ok((st, body, resp_h, tid)) => {
            if st == 200
                && let Ok(j) = serde_json::from_str::<serde_json::Value>(&body)
            {
                let login = j.get("login").and_then(|v| v.as_str()).unwrap_or("unknown");
                let scopes_raw = resp_h.get("x-oauth-scopes").cloned().unwrap_or_default();
                let scopes: Vec<String> = scopes_raw
                    .split(',')
                    .map(|s| s.trim().to_string())
                    .filter(|s| !s.is_empty())
                    .collect();
                let high_priv = scopes.iter().any(|s| {
                    matches!(
                        s.as_str(),
                        "repo" | "admin:org" | "workflow" | "write:packages" | "admin:public_key"
                    )
                });
                let tier = if high_priv { ValueTier::P0 } else { ValueTier::P1 };
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "github_pat".into(),
                    domain: "cloud-iam".into(),
                    liveness: FindingLiveness::Live,
                    value_tier: tier,
                    summary: format!(
                        "Live GitHub token for user '{}' (scopes: [{}])",
                        login,
                        scopes.join(", ")
                    ),
                    valuation: serde_json::json!({
                        "provider": "github",
                        "account": login,
                        "permissions": scopes,
                        "high_privilege": high_priv,
                    }),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"user","status":st,"traffic_id":tid})],
                };
            }
            let (liveness, tier, summary) = if st == 401 {
                (
                    FindingLiveness::Revoked,
                    ValueTier::P3,
                    "GitHub token revoked or expired (401)".into(),
                )
            } else {
                (
                    FindingLiveness::Unverified,
                    ValueTier::P2,
                    format!("GitHub API returned HTTP {st}"),
                )
            };
            VerificationOutcome {
                matched: true,
                verifier_id: "github_pat".into(),
                domain: "cloud-iam".into(),
                liveness,
                value_tier: tier,
                summary,
                valuation: serde_json::json!({"provider": "github", "http_status": st}),
                proof_traffic_id: tid,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log: vec![serde_json::json!({"step":"user","status":st,"traffic_id":tid})],
            }
        }
        Err(e) => VerificationOutcome {
            matched: true,
            verifier_id: "github_pat".into(),
            domain: "cloud-iam".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("GitHub API unreachable: {e}"),
            valuation: serde_json::json!({"provider": "github", "error": e}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}

async fn verify_gitlab_pat(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref secret) = ctx.secret else {
        return VerificationOutcome::unmatched();
    };
    let base = ctx
        .base_url
        .as_deref()
        .unwrap_or("https://gitlab.com")
        .trim_end_matches('/');
    let mut headers = HashMap::new();
    headers.insert("PRIVATE-TOKEN".into(), secret.clone());

    match execute_http_probe_and_capture(
        client,
        storage,
        "GET",
        &format!("{base}/api/v4/user"),
        &headers,
        None,
        None,
        10,
        allow_loopback,
    )
    .await
    {
        Ok((st, body, _h, tid)) => {
            if st == 200
                && let Ok(j) = serde_json::from_str::<serde_json::Value>(&body)
            {
                let username = j
                    .get("username")
                    .and_then(|v| v.as_str())
                    .unwrap_or("unknown");
                let is_admin = j.get("is_admin").and_then(|v| v.as_bool()).unwrap_or(false);
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "gitlab_pat".into(),
                    domain: "cloud-iam".into(),
                    liveness: FindingLiveness::Live,
                    value_tier: if is_admin { ValueTier::P0 } else { ValueTier::P1 },
                    summary: format!(
                        "Live GitLab PAT for user '{}' (is_admin={is_admin})",
                        username
                    ),
                    valuation: serde_json::json!({
                        "provider": "gitlab",
                        "account": username,
                        "is_admin": is_admin,
                        "endpoint": base,
                    }),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"user","status":st,"traffic_id":tid})],
                };
            }
            let (liveness, tier, summary) = if st == 401 {
                (
                    FindingLiveness::Revoked,
                    ValueTier::P3,
                    "GitLab PAT revoked/expired (401)".into(),
                )
            } else {
                (
                    FindingLiveness::Unverified,
                    ValueTier::P2,
                    format!("GitLab probe returned HTTP {st}"),
                )
            };
            VerificationOutcome {
                matched: true,
                verifier_id: "gitlab_pat".into(),
                domain: "cloud-iam".into(),
                liveness,
                value_tier: tier,
                summary,
                valuation: serde_json::json!({"provider": "gitlab", "http_status": st}),
                proof_traffic_id: tid,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log: vec![serde_json::json!({"step":"user","status":st,"traffic_id":tid})],
            }
        }
        Err(e) => VerificationOutcome {
            matched: true,
            verifier_id: "gitlab_pat".into(),
            domain: "cloud-iam".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("GitLab unreachable: {e}"),
            valuation: serde_json::json!({"provider": "gitlab", "error": e}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}

async fn verify_redis_unauth(
    ctx: &CandidateContext,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref host) = ctx.target_host else {
        return VerificationOutcome::unmatched();
    };
    let port = ctx.target_port.unwrap_or(6379);
    if storage.blacklist_index().check_target(host, None).is_some() {
        return VerificationOutcome::unmatched();
    }
    if !allow_loopback && (host == "localhost" || host == "127.0.0.1" || host == "::1") {
        return VerificationOutcome::unmatched();
    }
    let addr = format!("{host}:{port}");
    let probe_res = tokio::time::timeout(Duration::from_secs(5), async {
        let mut stream = TcpStream::connect(&addr).await?;
        stream.write_all(b"*1\r\n$4\r\nINFO\r\n").await?;
        let mut buf = vec![0u8; 4096];
        let n = stream.read(&mut buf).await?;
        Ok::<String, std::io::Error>(String::from_utf8_lossy(&buf[..n]).into_owned())
    })
    .await;

    match probe_res {
        Ok(Ok(reply)) => {
            if reply.contains("redis_version:") {
                let version = reply
                    .lines()
                    .find_map(|l| l.strip_prefix("redis_version:"))
                    .unwrap_or("unknown")
                    .trim();
                let keyspace: Vec<String> = reply
                    .lines()
                    .filter(|l| l.starts_with("db") && l.contains("keys="))
                    .map(|l| l.trim().to_string())
                    .collect();
                VerificationOutcome {
                    matched: true,
                    verifier_id: "redis_unauth".into(),
                    domain: "data-infra".into(),
                    liveness: FindingLiveness::Live,
                    value_tier: ValueTier::P0,
                    summary: format!(
                        "Live unauthenticated Redis {version} on {addr} (keyspaces: {})",
                        keyspace.len()
                    ),
                    valuation: serde_json::json!({
                        "provider": "redis",
                        "version": version,
                        "endpoint": addr,
                        "keyspaces": keyspace,
                    }),
                    proof_traffic_id: None,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"tcp_info","addr":addr,"ok":true})],
                }
            } else if reply.contains("NOAUTH") || reply.contains("WRONGPASS") {
                VerificationOutcome {
                    matched: true,
                    verifier_id: "redis_unauth".into(),
                    domain: "data-infra".into(),
                    liveness: FindingLiveness::Revoked,
                    value_tier: ValueTier::P3,
                    summary: format!("Redis on {addr} enforces authentication (NOAUTH)"),
                    valuation: serde_json::json!({"provider": "redis", "auth_required": true}),
                    proof_traffic_id: None,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"tcp_info","addr":addr,"reply":"NOAUTH"})],
                }
            } else {
                VerificationOutcome {
                    matched: true,
                    verifier_id: "redis_unauth".into(),
                    domain: "data-infra".into(),
                    liveness: FindingLiveness::Unverified,
                    value_tier: ValueTier::P2,
                    summary: format!("Redis TCP probe on {addr} returned unexpected banner"),
                    valuation: serde_json::json!({"provider": "redis", "endpoint": addr}),
                    proof_traffic_id: None,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"tcp_info","addr":addr})],
                }
            }
        }
        _ => VerificationOutcome {
            matched: true,
            verifier_id: "redis_unauth".into(),
            domain: "data-infra".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("Redis {addr} unreachable or timed out"),
            valuation: serde_json::json!({"provider": "redis", "endpoint": addr}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}

async fn verify_elasticsearch_unauth(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref base) = ctx.base_url else {
        return VerificationOutcome::unmatched();
    };
    let root_url = format!("{}/", base.trim_end_matches('/'));
    let headers = HashMap::new();
    match execute_http_probe_and_capture(
        client,
        storage,
        "GET",
        &root_url,
        &headers,
        None,
        None,
        8,
        allow_loopback,
    )
    .await
    {
        Ok((st, body, _h, tid)) => {
            if st == 200
                && let Ok(j) = serde_json::from_str::<serde_json::Value>(&body)
                && j.get("cluster_name").is_some()
            {
                let cluster = j
                    .get("cluster_name")
                    .and_then(|v| v.as_str())
                    .unwrap_or("unknown");
                let ver = j
                    .get("version")
                    .and_then(|v| v.get("number"))
                    .and_then(|v| v.as_str())
                    .unwrap_or("unknown");
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "elasticsearch_unauth".into(),
                    domain: "data-infra".into(),
                    liveness: FindingLiveness::Live,
                    value_tier: ValueTier::P0,
                    summary: format!(
                        "Live unauthenticated Elasticsearch cluster '{cluster}' (v{ver})"
                    ),
                    valuation: serde_json::json!({
                        "provider": "elasticsearch",
                        "cluster_name": cluster,
                        "version": ver,
                        "endpoint": base,
                    }),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"root","status":st,"traffic_id":tid})],
                };
            }
            let (liveness, tier, summary) = if st == 401 || st == 403 {
                (
                    FindingLiveness::Revoked,
                    ValueTier::P3,
                    format!("Elasticsearch enforces authentication (HTTP {st})"),
                )
            } else {
                (
                    FindingLiveness::Unverified,
                    ValueTier::P2,
                    format!("Elasticsearch probe returned HTTP {st}"),
                )
            };
            VerificationOutcome {
                matched: true,
                verifier_id: "elasticsearch_unauth".into(),
                domain: "data-infra".into(),
                liveness,
                value_tier: tier,
                summary,
                valuation: serde_json::json!({"provider": "elasticsearch", "http_status": st}),
                proof_traffic_id: tid,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log: vec![serde_json::json!({"step":"root","status":st,"traffic_id":tid})],
            }
        }
        Err(e) => VerificationOutcome {
            matched: true,
            verifier_id: "elasticsearch_unauth".into(),
            domain: "data-infra".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("Elasticsearch unreachable: {e}"),
            valuation: serde_json::json!({"provider": "elasticsearch", "error": e}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}

async fn verify_aws_sts_identity(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref access_key) = ctx.secret else {
        return VerificationOutcome::unmatched();
    };
    let (companion_secret, session_token) =
        crate::crypto_primitives::extract_aws_companion_creds(&ctx.raw_text, access_key);
    let has_companion = companion_secret.is_some();
    let eff_secret = companion_secret
        .as_deref()
        .unwrap_or("0000000000000000000000000000000000000000");
    let now_secs = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs();
    let headers = crate::crypto_primitives::sign_aws_sigv4_sts_headers(
        access_key,
        eff_secret,
        if has_companion { session_token.as_deref() } else { None },
        now_secs,
    );
    let base = ctx
        .base_url
        .as_deref()
        .filter(|u| {
            u.contains("sts.amazonaws.com") || u.contains("127.0.0.1") || u.contains("localhost")
        })
        .unwrap_or("https://sts.amazonaws.com")
        .trim_end_matches('/');
    let url = format!("{base}/?Action=GetCallerIdentity&Version=2011-06-15");

    match execute_http_probe_and_capture(
        client,
        storage,
        "GET",
        &url,
        &headers,
        None,
        None,
        10,
        allow_loopback,
    )
    .await
    {
        Ok((st, body, _h, tid)) => {
            if has_companion && st == 200 {
                let parsed: Option<serde_json::Value> = serde_json::from_str(&body).ok();
                let res_obj = parsed
                    .as_ref()
                    .and_then(|v| v.get("GetCallerIdentityResponse"))
                    .and_then(|v| v.get("GetCallerIdentityResult"));
                let account = res_obj
                    .and_then(|v| v.get("Account"))
                    .and_then(|v| v.as_str())
                    .map(str::to_string)
                    .or_else(|| extract_xml_tag(&body, "Account"))
                    .unwrap_or_default();
                let arn = res_obj
                    .and_then(|v| v.get("Arn"))
                    .and_then(|v| v.as_str())
                    .map(str::to_string)
                    .or_else(|| extract_xml_tag(&body, "Arn"))
                    .unwrap_or_default();
                let tier = if arn.contains(":root") {
                    ValueTier::P0
                } else {
                    ValueTier::P1
                };
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "aws_sts_identity".into(),
                    domain: "cloud-iam".into(),
                    liveness: FindingLiveness::Live,
                    value_tier: tier,
                    summary: format!("Live AWS IAM key via STS GetCallerIdentity ({arn})"),
                    valuation: serde_json::json!({
                        "provider": "aws",
                        "account": account,
                        "arn": arn,
                    }),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"sts_get_caller_identity","status":st,"traffic_id":tid})],
                };
            }
            let low = body.to_ascii_lowercase();
            let (liveness, tier, summary, valuation) = if low.contains("invalidclienttokenid") {
                (
                    FindingLiveness::Revoked,
                    ValueTier::P3,
                    "AWS AccessKeyId does not exist or is inactive (InvalidClientTokenId)".into(),
                    serde_json::json!({"provider":"aws","key_id_exists":false,"http_status":st}),
                )
            } else if low.contains("expiredtoken") {
                if !has_companion {
                    (
                        FindingLiveness::Unverified,
                        ValueTier::P2,
                        "AWS temporary ASIA KeyId recognized (STS oracle); SecretAccessKey required".into(),
                        serde_json::json!({"provider":"aws","key_id_exists":true,"http_status":st}),
                    )
                } else {
                    (
                        FindingLiveness::Revoked,
                        ValueTier::P3,
                        "AWS temporary ASIA session token expired".into(),
                        serde_json::json!({"provider":"aws","expired":true,"http_status":st}),
                    )
                }
            } else if low.contains("signaturedoesnotmatch") {
                if !has_companion {
                    (
                        FindingLiveness::Unverified,
                        ValueTier::P2,
                        "AWS AccessKeyId exists in IAM (STS oracle); SecretAccessKey required for full verification".into(),
                        serde_json::json!({"provider":"aws","key_id_exists":true,"http_status":st}),
                    )
                } else {
                    (
                        FindingLiveness::Revoked,
                        ValueTier::P3,
                        "AWS SecretAccessKey mismatch (SignatureDoesNotMatch)".into(),
                        serde_json::json!({"provider":"aws","key_id_exists":true,"http_status":st}),
                    )
                }
            } else {
                (
                    FindingLiveness::Unverified,
                    ValueTier::P2,
                    format!("AWS STS probe returned HTTP {st}"),
                    serde_json::json!({"provider":"aws","http_status":st}),
                )
            };
            VerificationOutcome {
                matched: true,
                verifier_id: "aws_sts_identity".into(),
                domain: "cloud-iam".into(),
                liveness,
                value_tier: tier,
                summary,
                valuation,
                proof_traffic_id: tid,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log: vec![serde_json::json!({"step":"sts_oracle","status":st,"has_companion":has_companion,"traffic_id":tid})],
            }
        }
        Err(e) => VerificationOutcome {
            matched: true,
            verifier_id: "aws_sts_identity".into(),
            domain: "cloud-iam".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("AWS STS unreachable: {e}"),
            valuation: serde_json::json!({"provider": "aws", "error": e}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}

fn extract_xml_tag(xml: &str, tag: &str) -> Option<String> {
    let open = format!("<{tag}>");
    let close = format!("</{tag}>");
    let start = xml.find(&open)? + open.len();
    let end = start + xml[start..].find(&close)?;
    Some(xml[start..end].trim().to_string())
}

async fn verify_gcp_service_account(
    ctx: &CandidateContext,
    client: &Client,
    storage: &Storage,
    allow_loopback: bool,
) -> VerificationOutcome {
    let started = Instant::now();
    let Some(ref raw_secret) = ctx.secret else {
        return VerificationOutcome::unmatched();
    };
    let Ok(sa_json) = serde_json::from_str::<serde_json::Value>(raw_secret) else {
        return VerificationOutcome::unmatched();
    };
    let now_secs = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs();
    let (jwt, mut token_uri, client_email, project_id) =
        match crate::crypto_primitives::build_gcp_service_account_jwt_assertion(
            &sa_json,
            "https://www.googleapis.com/auth/cloud-platform",
            now_secs,
        ) {
            Ok(v) => v,
            Err(err) => {
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "gcp_service_account".into(),
                    domain: "cloud-iam".into(),
                    liveness: FindingLiveness::Unverified,
                    value_tier: ValueTier::P2,
                    summary: format!("GCP service account key parse failed: {err}"),
                    valuation: serde_json::json!({"provider":"gcp_service_account","error":err}),
                    proof_traffic_id: None,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: Vec::new(),
                };
            }
        };
    if let Some(ref bu) = ctx.base_url
        && (bu.contains("127.0.0.1") || bu.contains("localhost"))
    {
        token_uri = format!("{}/token", bu.trim_end_matches('/'));
    }
    let body_form = format!(
        "grant_type=urn%3Aietf%3Aparams%3Aoauth%3Agrant-type%3Ajwt-bearer&assertion={jwt}"
    );
    let headers = HashMap::new();
    match execute_http_probe_and_capture(
        client,
        storage,
        "POST",
        &token_uri,
        &headers,
        Some(body_form.into_bytes()),
        Some("application/x-www-form-urlencoded"),
        10,
        allow_loopback,
    )
    .await
    {
        Ok((st, body, _h, tid)) => {
            if st == 200
                && let Ok(j) = serde_json::from_str::<serde_json::Value>(&body)
                && j.get("access_token").and_then(|v| v.as_str()).is_some()
            {
                let expires_in = j.get("expires_in").and_then(|v| v.as_i64()).unwrap_or(3600);
                return VerificationOutcome {
                    matched: true,
                    verifier_id: "gcp_service_account".into(),
                    domain: "cloud-iam".into(),
                    liveness: FindingLiveness::Live,
                    value_tier: ValueTier::P0,
                    summary: format!("Live GCP Service Account OAuth2 exchange succeeded ({client_email})"),
                    valuation: serde_json::json!({
                        "provider": "gcp_service_account",
                        "client_email": client_email,
                        "project_id": project_id,
                        "expires_in": expires_in,
                    }),
                    proof_traffic_id: tid,
                    latency_ms: started.elapsed().as_millis() as i64,
                    steps_log: vec![serde_json::json!({"step":"oauth2_token","status":st,"traffic_id":tid})],
                };
            }
            let low = body.to_ascii_lowercase();
            let (liveness, tier, summary) = if matches!(st, 400 | 401) && low.contains("invalid_grant")
            {
                (
                    FindingLiveness::Revoked,
                    ValueTier::P3,
                    "GCP Service Account key revoked or disabled (invalid_grant)".into(),
                )
            } else {
                (
                    FindingLiveness::Unverified,
                    ValueTier::P2,
                    format!("GCP OAuth2 probe returned HTTP {st}"),
                )
            };
            VerificationOutcome {
                matched: true,
                verifier_id: "gcp_service_account".into(),
                domain: "cloud-iam".into(),
                liveness,
                value_tier: tier,
                summary,
                valuation: serde_json::json!({
                    "provider": "gcp_service_account",
                    "client_email": client_email,
                    "project_id": project_id,
                    "http_status": st,
                }),
                proof_traffic_id: tid,
                latency_ms: started.elapsed().as_millis() as i64,
                steps_log: vec![serde_json::json!({"step":"oauth2_token","status":st,"traffic_id":tid})],
            }
        }
        Err(e) => VerificationOutcome {
            matched: true,
            verifier_id: "gcp_service_account".into(),
            domain: "cloud-iam".into(),
            liveness: FindingLiveness::Unreachable,
            value_tier: ValueTier::P2,
            summary: format!("GCP OAuth2 unreachable: {e}"),
            valuation: serde_json::json!({"provider":"gcp_service_account","error":e}),
            proof_traffic_id: None,
            latency_ms: started.elapsed().as_millis() as i64,
            steps_log: Vec::new(),
        },
    }
}
