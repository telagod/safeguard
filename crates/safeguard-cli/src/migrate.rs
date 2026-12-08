use std::collections::{HashMap, HashSet};
use std::path::Path;

use anyhow::{Context, Result};
use safeguard_core::asset::{
    AssetInput, AssetKind, AssetProps, ScopeKind, canonical_asset_key,
};
use safeguard_core::exploration::{Severity, TaskStatus};
use safeguard_storage::Storage;
use safeguard_storage::assets::BatchUpsertOptions;
use safeguard_storage::exploration::NewFinding;
use safeguard_storage::guard::SaveInterceptRule;
use safeguard_storage::llm::SaveLlmProfile;
use safeguard_storage::mcp::SaveMcpServer;
use safeguard_storage::platform_ext::SaveAssetBlockRule;
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value, json};

const ASSET_CHUNK_SIZE: usize = 2000;
const ALLOWED_SETTINGS: [&str; 8] = [
    "global_proxy",
    "fofa.email",
    "fofa.key",
    "scopesentry.base_url",
    "scopesentry.api_key",
    "shodan.base_url",
    "shodan.key",
    "notify_public_base_url",
];
const OVERRIDABLE_AGENT_KEYS: [&str; 4] = ["planner", "worker", "mainagent", "retester"];

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgExportBundle {
    pub companies: Vec<PgCompany>,
    pub company_scopes: Vec<PgCompanyScope>,
    pub assets: Vec<PgAsset>,
    pub task_categories: Vec<PgTaskCategory>,
    pub tasks: Vec<PgTask>,
    pub task_constraints: Vec<PgTaskConstraint>,
    pub task_scopes: Vec<PgTaskScope>,
    pub task_assets: Vec<PgTaskAsset>,
    pub findings: Vec<PgFinding>,
    pub llm_profiles: Vec<PgLlmProfile>,
    pub intercept_rules: Vec<PgInterceptRule>,
    pub asset_intercept_rules: Vec<PgAssetBlockRule>,
    pub mcp_servers: Vec<PgMcpServer>,
    pub agent_prompts: Vec<PgAgentPrompt>,
    pub settings: Vec<PgSetting>,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgCompany {
    pub id: i64,
    pub name: String,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgCompanyScope {
    pub company_id: i64,
    pub kind: String,
    pub domain: String,
    pub net: String,
    pub value: String,
    pub raw: String,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgAsset {
    pub id: i64,
    #[serde(rename = "type")]
    pub kind: String,
    pub company_id: Option<i64>,
    pub domain: String,
    pub root_domain: String,
    pub ip: String,
    pub port: i64,
    pub icp: String,
    pub record_type: String,
    pub record_value: Vec<String>,
    pub bundle_id: String,
    pub app_name: String,
    pub url: String,
    pub service_type: String,
    pub service_name: String,
    pub favicon_mmh3: String,
    pub status_code: i64,
    pub content_length: Option<i64>,
    pub page_title: String,
    pub technologies: Vec<String>,
    pub method: String,
    pub extra: Value,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgTaskCategory {
    pub id: i64,
    pub name: String,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgTask {
    pub id: i64,
    pub name: String,
    pub category_id: Option<i64>,
    pub description: String,
    pub goal: String,
    pub status: String,
    pub llm_profile_id: Option<i64>,
    pub timeout_seconds: i64,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgTaskConstraint {
    pub task_id: i64,
    pub kind: String,
    pub text: String,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgTaskScope {
    pub task_id: i64,
    pub kind: String,
    pub domain: String,
    pub net: String,
    pub value: String,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgTaskAsset {
    pub task_id: i64,
    pub asset_id: i64,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgFinding {
    pub id: i64,
    pub task_id: Option<i64>,
    pub vulnclass: String,
    pub name: String,
    pub severity: String,
    pub summary: String,
    pub evidence: String,
    pub asset_ids: Value,
    pub status: String,
    pub report: String,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgLlmProfile {
    pub id: i64,
    pub name: String,
    pub format: String,
    pub base_url: String,
    pub proxy: String,
    pub model: String,
    pub api_key: String,
    pub rate_per_second: f64,
    pub rate_per_minute: f64,
    pub context_window_k: i32,
    pub is_default: bool,
    pub priority: i32,
    pub pool_exclude: bool,
    pub streaming: bool,
    pub max_tokens: i32,
    pub max_tokens_field: String,
    pub session_header_key: String,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgInterceptRule {
    pub name: String,
    pub enabled: bool,
    pub priority: i32,
    pub match_target: String,
    pub match_type: String,
    pub pattern: String,
    pub action: String,
    pub message: String,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgAssetBlockRule {
    pub name: String,
    pub enabled: bool,
    pub kind: String,
    pub pattern: String,
    pub note: String,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgMcpServer {
    pub name: String,
    pub transport: String,
    pub url: String,
    pub enabled: bool,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgAgentPrompt {
    pub agent_key: String,
    pub template_text: String,
    pub note: String,
}

#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct PgSetting {
    pub key: String,
    pub value: String,
}

#[derive(Debug, Default, Serialize)]
pub struct MigrateReport {
    pub companies: usize,
    pub company_scopes: usize,
    pub assets_inserted: usize,
    pub assets_updated: usize,
    pub assets_skipped: usize,
    pub llm_profiles: usize,
    pub task_categories: usize,
    pub tasks: usize,
    pub task_constraints: usize,
    pub task_scopes: usize,
    pub task_asset_links: usize,
    pub findings: usize,
    pub intercept_rules_added: usize,
    pub asset_blacklist_rules: usize,
    pub mcp_servers: usize,
    pub mcp_skipped_stdio: usize,
    pub agent_prompts: usize,
    pub settings_copied: usize,
    pub settings_skipped: usize,
}

pub fn run_pg_json_migration(storage: &Storage, file: &Path) -> Result<MigrateReport> {
    let raw = std::fs::read_to_string(file)
        .with_context(|| format!("read PG export JSON {}", file.display()))?;
    let bundle: PgExportBundle =
        serde_json::from_str(&raw).context("parse PG export JSON bundle")?;
    import_pg_bundle(storage, bundle)
}

pub fn import_pg_bundle(storage: &Storage, bundle: PgExportBundle) -> Result<MigrateReport> {
    let mut rep = MigrateReport::default();

    // 1. Companies
    let mut company_map: HashMap<i64, i64> = HashMap::new();
    for c in bundle.companies {
        let name = c.name.trim();
        if name.is_empty() {
            continue;
        }
        if let Ok(created) = storage.create_company(name) {
            company_map.insert(c.id, created.id);
            rep.companies += 1;
        }
    }

    // 2. Company Scopes
    for cs in bundle.company_scopes {
        let Some(&new_cid) = company_map.get(&cs.company_id) else {
            continue;
        };
        let Ok(kind) = ScopeKind::parse_str(&cs.kind) else {
            continue;
        };
        let val = first_non_empty(&[&cs.domain, &cs.net, &cs.value, &cs.raw]);
        if !val.is_empty() && storage.add_company_scope(new_cid, kind, &val).is_ok() {
            rep.company_scopes += 1;
        }
    }

    // 3. Assets in chunks (re-mapping company_id and recording old_aid -> new_aid)
    let mut asset_map: HashMap<i64, i64> = HashMap::with_capacity(bundle.assets.len());
    let mut chunk_old_ids: Vec<i64> = Vec::with_capacity(ASSET_CHUNK_SIZE);
    let mut chunk_inputs: Vec<AssetInput> = Vec::with_capacity(ASSET_CHUNK_SIZE);

    for a in bundle.assets {
        let Some(input) = pg_asset_to_input(&a, &company_map) else {
            rep.assets_skipped += 1;
            continue;
        };
        if canonical_asset_key(&input).is_err() {
            rep.assets_skipped += 1;
            continue;
        }
        chunk_old_ids.push(a.id);
        chunk_inputs.push(input);

        if chunk_inputs.len() >= ASSET_CHUNK_SIZE {
            flush_asset_chunk(storage, &mut chunk_old_ids, &mut chunk_inputs, &mut asset_map, &mut rep)?;
        }
    }
    if !chunk_inputs.is_empty() {
        flush_asset_chunk(storage, &mut chunk_old_ids, &mut chunk_inputs, &mut asset_map, &mut rep)?;
    }
    if rep.company_scopes > 0 {
        let _ = storage.reattribute_assets();
    }

    // 4. LLM Profiles
    let mut llm_map: HashMap<i64, i64> = HashMap::new();
    for p in bundle.llm_profiles {
        let fmt = match p.format.trim().to_ascii_lowercase().as_str() {
            "responses" | "openai-responses" => "openai-responses",
            "anthropic" => "anthropic",
            _ => "openai",
        };
        let req = SaveLlmProfile {
            id: None,
            name: p.name.clone(),
            format: fmt.into(),
            base_url: p.base_url,
            proxy: p.proxy,
            model: p.model,
            api_key: p.api_key,
            rate_per_second: p.rate_per_second,
            rate_per_minute: p.rate_per_minute,
            context_window_k: p.context_window_k.max(4),
            max_tokens: p.max_tokens.max(0),
            max_tokens_field: p.max_tokens_field,
            session_header_key: p.session_header_key,
            priority: p.priority,
            pool_exclude: p.pool_exclude,
            is_default: p.is_default,
            streaming: p.streaming,
            error_rules_json: "[]".into(),
            timeout_secs: 180,
            temperature: None,
            reasoning_effort: String::new(),
            prompt_cache_mode: "auto".into(),
            extra_headers_json: "{}".into(),
            extra_body_json: "{}".into(),
            input_modalities_json: r#"["text"]"#.into(),
            reasoning_efforts_json: String::new(),
        };
        if let Ok(saved) = storage.save_llm_profile(&req) {
            llm_map.insert(p.id, saved.id);
            rep.llm_profiles += 1;
        }
    }

    // 5. Task Categories
    let mut cat_map: HashMap<i64, i64> = HashMap::new();
    for c in bundle.task_categories {
        let name = c.name.trim();
        if name.is_empty() {
            continue;
        }
        if let Ok(saved) = storage.create_task_category(name) {
            cat_map.insert(c.id, saved.id);
            rep.task_categories += 1;
        }
    }

    // 6. Tasks (legacy running/created tasks are safely parked in Paused status)
    let mut task_map: HashMap<i64, i64> = HashMap::new();
    for t in bundle.tasks {
        let title = if t.name.trim().is_empty() {
            format!("Legacy Task #{}", t.id)
        } else {
            t.name.trim().to_string()
        };
        let goal = if t.goal.trim().is_empty() {
            if t.description.trim().is_empty() {
                title.clone()
            } else {
                t.description.trim().to_string()
            }
        } else {
            t.goal.trim().to_string()
        };
        let created = storage.create_task_with_timeout(
            &title,
            &goal,
            t.description.trim(),
            3,
            &[],
            t.timeout_seconds.max(0),
        )?;
        let new_cat = t.category_id.and_then(|id| cat_map.get(&id).copied());
        if new_cat.is_some() {
            let _ = storage.update_task_metadata(
                created.id,
                None,
                None,
                None,
                None,
                None,
                None,
                Some(new_cat),
            );
        }
        let new_llm = t.llm_profile_id.and_then(|id| llm_map.get(&id).copied());
        if new_llm.is_some() {
            let _ = storage.set_task_llm_profile(created.id, new_llm);
        }
        let safe_status = match t.status.trim().to_ascii_lowercase().as_str() {
            "done" | "completed" => TaskStatus::Completed,
            "failed" => TaskStatus::Failed,
            "timeout" => TaskStatus::Timeout,
            _ => TaskStatus::Paused,
        };
        let _ = storage.update_task_status(created.id, safe_status);
        task_map.insert(t.id, created.id);
        rep.tasks += 1;
    }

    // 7. Task Constraints
    for tc in bundle.task_constraints {
        let Some(&new_tid) = task_map.get(&tc.task_id) else {
            continue;
        };
        if !tc.text.trim().is_empty()
            && storage
                .add_task_constraint(new_tid, tc.kind.trim(), tc.text.trim())
                .is_ok()
        {
            rep.task_constraints += 1;
        }
    }

    // 8. Task Scopes
    for ts in bundle.task_scopes {
        let Some(&new_tid) = task_map.get(&ts.task_id) else {
            continue;
        };
        let val = first_non_empty(&[&ts.domain, &ts.net, &ts.value]);
        if !val.is_empty()
            && storage
                .add_task_scope(new_tid, ts.kind.trim(), &val)
                .is_ok()
        {
            rep.task_scopes += 1;
        }
    }

    // 9. Task Assets links (batched per task)
    let mut grouped_links: HashMap<i64, Vec<i64>> = HashMap::new();
    for ta in bundle.task_assets {
        if let (Some(&new_tid), Some(&new_aid)) = (task_map.get(&ta.task_id), asset_map.get(&ta.asset_id)) {
            grouped_links.entry(new_tid).or_default().push(new_aid);
        }
    }
    for (new_tid, aids) in grouped_links {
        if let Ok(added) = storage.attach_task_assets(new_tid, &aids) {
            rep.task_asset_links += added;
        }
    }

    // 10. Findings
    for f in bundle.findings {
        let title = if f.name.trim().is_empty() {
            format!("Legacy Finding #{}", f.id)
        } else {
            f.name.trim().to_string()
        };
        let new_tid = f.task_id.and_then(|id| task_map.get(&id).copied());
        let first_aid = f
            .asset_ids
            .as_array()
            .and_then(|arr| arr.first())
            .and_then(|v| v.as_i64())
            .and_then(|old_aid| asset_map.get(&old_aid).copied());
        let evidence = if f.evidence.trim().is_empty() {
            Value::Null
        } else {
            serde_json::from_str::<Value>(&f.evidence)
                .unwrap_or_else(|_| json!({ "raw": f.evidence }))
        };
        let created = storage.create_finding(&NewFinding {
            task_id: new_tid,
            node_id: None,
            asset_id: first_aid,
            title,
            severity: Severity::parse_str(&f.severity),
            vuln_type: f.vulnclass.trim().to_string(),
            summary: f.summary.trim().to_string(),
            evidence,
        })?;
        let st = match f.status.trim().to_ascii_lowercase().as_str() {
            "confirmed" | "verified" => "confirmed",
            "fixed" | "closed" => "fixed",
            "false_positive" | "fp" => "false_positive",
            "ignored" => "ignored",
            _ => "open",
        };
        if st != "open" {
            let _ = storage.update_finding_status(created.id, st);
        }
        if !f.report.trim().is_empty() {
            let _ = storage.update_finding_report(created.id, &f.report);
        }
        rep.findings += 1;
    }

    // 11. Guard Intercept Rules (skip duplicates by name)
    let existing_rules: HashSet<String> = storage
        .list_intercept_rules()?
        .into_iter()
        .map(|r| r.name)
        .collect();
    for r in bundle.intercept_rules {
        let name = r.name.trim();
        if name.is_empty() || existing_rules.contains(name) {
            continue;
        }
        let rule = SaveInterceptRule {
            name: name.to_string(),
            enabled: r.enabled,
            priority: r.priority,
            match_target: if r.match_target.trim().is_empty() {
                "tool_input".into()
            } else {
                r.match_target
            },
            match_type: if r.match_type.trim().is_empty() {
                "string".into()
            } else {
                r.match_type
            },
            pattern: r.pattern,
            action: if r.action.trim().is_empty() {
                "deny".into()
            } else {
                r.action
            },
            message: r.message,
            timeout_enabled: true,
            timeout_seconds: 60,
            timeout_action: "deny".into(),
        };
        if storage.create_intercept_rule(&rule).is_ok() {
            rep.intercept_rules_added += 1;
        }
    }

    // 12. Global Asset Blacklist Rules
    for (idx, bl) in bundle.asset_intercept_rules.into_iter().enumerate() {
        let pat = bl.pattern.trim();
        if pat.is_empty() {
            continue;
        }
        let kind = match bl.kind.trim().to_ascii_lowercase().as_str() {
            "fuzzy_domain" | "domain" => "domain",
            "ip" => "ip",
            "cidr" => "cidr",
            "url" => "url",
            _ => "domain",
        };
        let name = if bl.name.trim().is_empty() {
            format!("legacy-bl-{}", idx + 1)
        } else {
            bl.name.trim().to_string()
        };
        if storage
            .create_asset_block_rule(&SaveAssetBlockRule {
                name,
                enabled: bl.enabled,
                kind: kind.into(),
                pattern: pat.to_string(),
                reason: bl.note,
            })
            .is_ok()
        {
            rep.asset_blacklist_rules += 1;
        }
    }

    // 13. MCP Servers (HTTP/SSE only; skip local stdio servers cleanly)
    for m in bundle.mcp_servers {
        let tr = m.transport.trim().to_ascii_lowercase();
        if !matches!(tr.as_str(), "http" | "sse") {
            rep.mcp_skipped_stdio += 1;
            continue;
        }
        if storage
            .save_mcp_server(&SaveMcpServer {
                name: m.name,
                transport: tr,
                url: m.url,
                headers_json: "{}".into(),
                enabled: m.enabled,
            })
            .is_ok()
        {
            rep.mcp_servers += 1;
        }
    }

    // 14. Agent Prompts
    for ap in bundle.agent_prompts {
        let k = ap.agent_key.trim().to_ascii_lowercase();
        if OVERRIDABLE_AGENT_KEYS.contains(&k.as_str())
            && !ap.template_text.trim().is_empty()
            && storage
                .save_agent_prompt(&k, &ap.template_text, "", &ap.note)
                .is_ok()
        {
            rep.agent_prompts += 1;
        }
    }

    // 15. Safe Settings (explicitly skip auth.password_hash bcrypt & internal seed flags)
    for s in bundle.settings {
        let k = s.key.trim();
        if ALLOWED_SETTINGS.contains(&k) && !s.value.trim().is_empty() {
            storage.set_setting(k, s.value.trim())?;
            rep.settings_copied += 1;
        } else {
            rep.settings_skipped += 1;
        }
    }

    Ok(rep)
}

fn flush_asset_chunk(
    storage: &Storage,
    old_ids: &mut Vec<i64>,
    inputs: &mut Vec<AssetInput>,
    asset_map: &mut HashMap<i64, i64>,
    rep: &mut MigrateReport,
) -> Result<()> {
    let batch = storage.upsert_assets_batch(
        inputs,
        &BatchUpsertOptions {
            link_parents: true,
            ..Default::default()
        },
    )?;
    rep.assets_inserted += batch.inserted;
    rep.assets_updated += batch.updated;
    for (old_id, new_id) in old_ids.drain(..).zip(batch.asset_ids) {
        asset_map.insert(old_id, new_id);
    }
    inputs.clear();
    Ok(())
}

fn pg_asset_to_input(a: &PgAsset, company_map: &HashMap<i64, i64>) -> Option<AssetInput> {
    let kind = AssetKind::parse_str(&a.kind).ok()?;
    let clean_ip = a
        .ip
        .trim()
        .split('/')
        .next()
        .unwrap_or("")
        .trim()
        .to_string();
    let host = match kind {
        AssetKind::Service | AssetKind::Endpoint => {
            first_non_empty(&[&a.url, &a.domain, &clean_ip, &a.root_domain])
        }
        AssetKind::Ip => first_non_empty(&[&clean_ip, &a.domain]),
        AssetKind::App => first_non_empty(&[&a.bundle_id, &a.app_name, &a.domain, &a.url]),
        _ => first_non_empty(&[&a.domain, &a.root_domain, &a.url, &clean_ip]),
    };
    if host.is_empty() {
        return None;
    }
    let proto_or_method = if kind == AssetKind::Endpoint {
        a.method.trim().to_string()
    } else {
        a.service_type.trim().to_string()
    };
    let mut extra = Map::new();
    if let Value::Object(obj) = &a.extra {
        for (k, v) in obj {
            extra.insert(k.clone(), v.clone());
        }
    }

    Some(AssetInput {
        kind,
        host,
        ip: clean_ip,
        port: a.port.clamp(0, u16::MAX as i64) as u16,
        proto_or_method,
        path: String::new(),
        status_code: a.status_code.clamp(0, u16::MAX as i64) as u16,
        title: a.page_title.trim().to_string(),
        company_id: a.company_id.and_then(|id| company_map.get(&id).copied()),
        props: AssetProps {
            root_domain: a.root_domain.trim().to_string(),
            icp: a.icp.trim().to_string(),
            record_type: a.record_type.trim().to_string(),
            record_value: a.record_value.clone(),
            technologies: a.technologies.clone(),
            content_length: a.content_length,
            favicon_mmh3: a.favicon_mmh3.trim().to_string(),
            bundle_id: a.bundle_id.trim().to_string(),
            app_name: a.app_name.trim().to_string(),
            service_name: a.service_name.trim().to_string(),
            extra,
        },
        ..Default::default()
    })
}

fn first_non_empty(parts: &[&str]) -> String {
    parts
        .iter()
        .map(|s| s.trim())
        .find(|s| !s.is_empty())
        .unwrap_or("")
        .to_string()
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::{SystemTime, UNIX_EPOCH};

    #[test]
    fn imports_synthetic_pg_bundle_safely() {
        let nanos = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let dir = std::env::temp_dir().join(format!("safeguard_mig_{nanos}"));
        let st = Storage::open(&dir, 8, 8).unwrap();

        let bundle: PgExportBundle = serde_json::from_value(json!({
            "companies": [{ "id": 10, "name": "Acme Corp" }],
            "company_scopes": [{ "company_id": 10, "kind": "domain", "domain": "acme.example" }],
            "assets": [
                {
                    "id": 1001,
                    "type": "service",
                    "company_id": 10,
                    "domain": "api.acme.example",
                    "ip": "203.0.113.9/32",
                    "port": 443,
                    "url": "https://api.acme.example:443/",
                    "service_type": "https",
                    "status_code": 200,
                    "page_title": "Acme Portal",
                    "technologies": ["Nginx"]
                },
                {
                    "id": 1002,
                    "type": "endpoint",
                    "domain": "",
                    "url": "",
                    "method": "GET"
                }
            ],
            "llm_profiles": [{
                "id": 5,
                "name": "primary-anthropic",
                "format": "anthropic",
                "model": "claude-sonnet",
                "base_url": "https://api.anthropic.com",
                "api_key": "dummy_test_key",
                "is_default": true
            }],
            "task_categories": [{ "id": 3, "name": "External Audit" }],
            "tasks": [{
                "id": 77,
                "name": "Active PG Scan",
                "category_id": 3,
                "goal": "Check API auth",
                "status": "running",
                "llm_profile_id": 5,
                "timeout_seconds": 600
            }],
            "task_constraints": [{ "task_id": 77, "kind": "deny", "text": "No DoS" }],
            "task_scopes": [{ "task_id": 77, "kind": "subdomain", "domain": "api.acme.example" }],
            "task_assets": [{ "task_id": 77, "asset_id": 1001 }],
            "findings": [{
                "id": 99,
                "task_id": 77,
                "vulnclass": "auth-bypass",
                "name": "Open Admin",
                "severity": "high",
                "summary": "Unauth access",
                "evidence": "{\"path\":\"/admin\"}",
                "asset_ids": [1001],
                "status": "verified",
                "report": "# Report"
            }],
            "asset_intercept_rules": [{ "name": "", "enabled": true, "kind": "fuzzy_domain", "pattern": "prod.acme.example", "note": "prod" }],
            "mcp_servers": [
                { "name": "ScopeSentry", "transport": "http", "url": "http://127.0.0.1:9999/mcp", "enabled": true },
                { "name": "local-browser", "transport": "stdio", "url": "", "enabled": true }
            ],
            "agent_prompts": [
                { "agent_key": "worker", "template_text": "Custom worker instruction", "note": "pg" },
                { "agent_key": "key_push", "template_text": "Ignored custom role", "note": "pg" }
            ],
            "settings": [
                { "key": "auth.password_hash", "value": "$2a$14$bcryptignored" },
                { "key": "global_proxy", "value": "http://127.0.0.1:8888" }
            ]
        }))
        .unwrap();

        let rep = import_pg_bundle(&st, bundle).unwrap();
        assert_eq!(rep.companies, 1);
        assert_eq!(rep.assets_inserted, 1);
        assert_eq!(rep.assets_skipped, 1);
        assert_eq!(rep.tasks, 1);
        assert_eq!(rep.findings, 1);
        assert_eq!(rep.asset_blacklist_rules, 1);
        assert_eq!(rep.mcp_servers, 1);
        assert_eq!(rep.mcp_skipped_stdio, 1);
        assert_eq!(rep.agent_prompts, 1);
        assert_eq!(rep.settings_copied, 1);
        assert_eq!(rep.settings_skipped, 1);

        // Ensure legacy running task is parked as Paused so preview never auto-attacks
        let tasks = st.list_tasks().unwrap();
        assert_eq!(tasks[0].status, TaskStatus::Paused);
        // Ensure bcrypt password hash was NOT copied
        assert!(st.get_setting("auth.password_hash").unwrap().is_none());
        // Ensure Finding preserved confirmed status & report
        let fs = st.list_findings(Some(tasks[0].id), 10).unwrap();
        assert_eq!(fs[0].status, "confirmed");
        assert_eq!(fs[0].report_md, "# Report");

        let _ = std::fs::remove_dir_all(&dir);
    }
}
