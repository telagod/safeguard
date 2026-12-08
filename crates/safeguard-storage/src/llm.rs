use rusqlite::{OptionalExtension, params};
use serde::{Deserialize, Serialize};

use crate::db::Storage;
use crate::error::{Result, StorageError};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LlmProfile {
    pub id: i64,
    pub name: String,
    pub format: String,
    pub base_url: String,
    pub proxy: String,
    pub model: String,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub api_key: String,
    #[serde(default)]
    pub api_key_hint: String,
    pub rate_per_second: f64,
    pub rate_per_minute: f64,
    pub context_window_k: i32,
    pub max_tokens: i32,
    pub max_tokens_field: String,
    pub session_header_key: String,
    pub priority: i32,
    pub pool_exclude: bool,
    pub is_default: bool,
    pub streaming: bool,
    pub error_rules_json: String,
    #[serde(default = "default_timeout_secs")]
    pub timeout_secs: i32,
    #[serde(default)]
    pub temperature: Option<f64>,
    #[serde(default)]
    pub reasoning_effort: String,
    #[serde(default = "default_prompt_cache_mode")]
    pub prompt_cache_mode: String,
    #[serde(default = "default_empty_obj_json")]
    pub extra_headers_json: String,
    #[serde(default = "default_empty_obj_json")]
    pub extra_body_json: String,
    #[serde(default = "default_modalities_json")]
    pub input_modalities_json: String,
    #[serde(default)]
    pub reasoning_efforts_json: String,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct SaveLlmProfile {
    pub id: Option<i64>,
    pub name: String,
    pub format: String,
    #[serde(default)]
    pub base_url: String,
    #[serde(default)]
    pub proxy: String,
    pub model: String,
    #[serde(default)]
    pub api_key: String,
    #[serde(default)]
    pub rate_per_second: f64,
    #[serde(default)]
    pub rate_per_minute: f64,
    #[serde(default = "default_ctx_k")]
    pub context_window_k: i32,
    #[serde(default)]
    pub max_tokens: i32,
    #[serde(default)]
    pub max_tokens_field: String,
    #[serde(default)]
    pub session_header_key: String,
    #[serde(default)]
    pub priority: i32,
    #[serde(default)]
    pub pool_exclude: bool,
    #[serde(default)]
    pub is_default: bool,
    #[serde(default = "default_true")]
    pub streaming: bool,
    #[serde(default = "default_rules_json")]
    pub error_rules_json: String,
    #[serde(default = "default_timeout_secs")]
    pub timeout_secs: i32,
    #[serde(default)]
    pub temperature: Option<f64>,
    #[serde(default)]
    pub reasoning_effort: String,
    #[serde(default = "default_prompt_cache_mode")]
    pub prompt_cache_mode: String,
    #[serde(default = "default_empty_obj_json")]
    pub extra_headers_json: String,
    #[serde(default = "default_empty_obj_json")]
    pub extra_body_json: String,
    #[serde(default = "default_modalities_json")]
    pub input_modalities_json: String,
    #[serde(default)]
    pub reasoning_efforts_json: String,
}

fn default_ctx_k() -> i32 {
    128
}
fn default_true() -> bool {
    true
}
fn default_rules_json() -> String {
    "[]".to_string()
}
fn default_timeout_secs() -> i32 {
    180
}
fn default_prompt_cache_mode() -> String {
    "auto".to_string()
}
fn default_empty_obj_json() -> String {
    "{}".to_string()
}
fn default_modalities_json() -> String {
    r#"["text"]"#.to_string()
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct LlmHealthRow {
    pub profile_id: i64,
    pub fails: i32,
    pub trips: i32,
    pub open_until: i64,
    pub last_error: String,
    pub last_at: i64,
}

impl Storage {
    pub fn save_llm_profile(&self, p: &SaveLlmProfile) -> Result<LlmProfile> {
        let fmt = p.format.trim().to_ascii_lowercase();
        if !matches!(fmt.as_str(), "openai" | "anthropic" | "openai-responses") {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput(format!("invalid llm format: {}", p.format)),
            ));
        }
        let name = p.name.trim();
        let model = p.model.trim();
        if name.is_empty() || model.is_empty() {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput("name and model are required".into()),
            ));
        }
        let timeout_secs = if p.timeout_secs <= 0 {
            180
        } else {
            p.timeout_secs.clamp(10, 900)
        };
        if let Some(t) = p.temperature
            && (!t.is_finite() || !(0.0..=2.0).contains(&t))
        {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput(
                    "temperature must be between 0.0 and 2.0".into(),
                ),
            ));
        }
        let reasoning_effort = p.reasoning_effort.trim().to_ascii_lowercase();
        if !matches!(
            reasoning_effort.as_str(),
            "" | "off" | "minimal" | "low" | "medium" | "high" | "xhigh" | "max"
        ) {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput(format!(
                    "invalid reasoning_effort: {}",
                    p.reasoning_effort
                )),
            ));
        }
        let input_modalities_json = if p.input_modalities_json.trim().is_empty() {
            r#"["text"]"#.to_string()
        } else {
            let arr: Vec<String> = serde_json::from_str(&p.input_modalities_json).map_err(|e| {
                StorageError::Core(safeguard_core::CoreError::InvalidInput(format!(
                    "input_modalities_json invalid: {e}"
                )))
            })?;
            let mut norm = Vec::with_capacity(2);
            for m in arr {
                let low = m.trim().to_ascii_lowercase();
                if !matches!(low.as_str(), "text" | "image") {
                    return Err(StorageError::Core(
                        safeguard_core::CoreError::InvalidInput(format!(
                            "unsupported input modality: {m}"
                        )),
                    ));
                }
                if !norm.contains(&low) {
                    norm.push(low);
                }
            }
            if norm.is_empty() {
                return Err(StorageError::Core(
                    safeguard_core::CoreError::InvalidInput(
                        "input_modalities_json must include at least one modality".into(),
                    ),
                ));
            }
            serde_json::to_string(&norm).unwrap_or_else(|_| r#"["text"]"#.into())
        };
        let reasoning_efforts_json = if p.reasoning_efforts_json.trim().is_empty() {
            String::new()
        } else {
            let map: serde_json::Map<String, serde_json::Value> =
                serde_json::from_str(&p.reasoning_efforts_json).map_err(|e| {
                    StorageError::Core(safeguard_core::CoreError::InvalidInput(format!(
                        "reasoning_efforts_json invalid: {e}"
                    )))
                })?;
            let mut has_non_off = false;
            let mut norm = serde_json::Map::new();
            for (k, v) in map {
                let lk = k.trim().to_ascii_lowercase();
                if !matches!(
                    lk.as_str(),
                    "off" | "minimal" | "low" | "medium" | "high" | "xhigh" | "max"
                ) {
                    return Err(StorageError::Core(
                        safeguard_core::CoreError::InvalidInput(format!(
                            "invalid reasoning_efforts level: {k}"
                        )),
                    ));
                }
                if lk == "off" {
                    match &v {
                        serde_json::Value::Null => {
                            norm.insert(lk, serde_json::Value::Null);
                        }
                        serde_json::Value::String(s) => {
                            norm.insert(lk, serde_json::Value::String(s.trim().to_string()));
                        }
                        _ => {
                            return Err(StorageError::Core(
                                safeguard_core::CoreError::InvalidInput(
                                    "reasoning_efforts['off'] must be null or string".into(),
                                ),
                            ));
                        }
                    }
                } else {
                    let Some(s) = v.as_str().map(str::trim).filter(|s| !s.is_empty()) else {
                        return Err(StorageError::Core(
                            safeguard_core::CoreError::InvalidInput(format!(
                                "reasoning_efforts['{lk}'] requires a non-empty string wire value"
                            )),
                        ));
                    };
                    has_non_off = true;
                    norm.insert(lk, serde_json::Value::String(s.to_string()));
                }
            }
            if !has_non_off {
                return Err(StorageError::Core(
                    safeguard_core::CoreError::InvalidInput(
                        "reasoning_efforts_json must contain at least one non-off level".into(),
                    ),
                ));
            }
            serde_json::to_string(&norm).unwrap_or_default()
        };
        let mut prompt_cache_mode = p.prompt_cache_mode.trim().to_ascii_lowercase();
        if prompt_cache_mode.is_empty() {
            prompt_cache_mode = "auto".to_string();
        }
        if !matches!(prompt_cache_mode.as_str(), "auto" | "on" | "off") {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput(format!(
                    "invalid prompt_cache_mode: {}",
                    p.prompt_cache_mode
                )),
            ));
        }
        let extra_headers_json = if p.extra_headers_json.trim().is_empty() {
            "{}".to_string()
        } else {
            let map: serde_json::Map<String, serde_json::Value> =
                serde_json::from_str(&p.extra_headers_json).map_err(|e| {
                    StorageError::Core(safeguard_core::CoreError::InvalidInput(format!(
                        "extra_headers_json invalid: {e}"
                    )))
                })?;
            if let Some((k, _)) = map.iter().find(|(k, v)| k.trim().is_empty() || !v.is_string()) {
                return Err(StorageError::Core(
                    safeguard_core::CoreError::InvalidInput(format!(
                        "extra_headers_json header '{k}' must be non-empty with string value"
                    )),
                ));
            }
            serde_json::to_string(&map).unwrap_or_else(|_| "{}".into())
        };
        let extra_body_json = if p.extra_body_json.trim().is_empty() {
            "{}".to_string()
        } else {
            let map: serde_json::Map<String, serde_json::Value> =
                serde_json::from_str(&p.extra_body_json).map_err(|e| {
                    StorageError::Core(safeguard_core::CoreError::InvalidInput(format!(
                        "extra_body_json invalid: {e}"
                    )))
                })?;
            serde_json::to_string(&map).unwrap_or_else(|_| "{}".into())
        };
        let rate_per_second = if p.rate_per_second.is_finite() && p.rate_per_second > 0.0 {
            p.rate_per_second.clamp(0.01, 10_000.0)
        } else {
            0.0
        };
        let rate_per_minute = if p.rate_per_minute.is_finite() && p.rate_per_minute > 0.0 {
            p.rate_per_minute.clamp(0.1, 600_000.0)
        } else {
            0.0
        };
        let now = Self::now_ts();
        self.with_writer(|conn| {
            let tx = conn.transaction_with_behavior(rusqlite::TransactionBehavior::Immediate)?;
            if let Some(id) = p.id {
                let exists: bool = tx
                    .query_row(
                        "SELECT EXISTS(SELECT 1 FROM llm_profiles WHERE id = ?1)",
                        [id],
                        |r| r.get(0),
                    )
                    .unwrap_or(false);
                if !exists {
                    return Err(StorageError::NotFound(format!("llm profile {id} not found")));
                }
            }
            if p.is_default {
                tx.execute("UPDATE llm_profiles SET is_default = 0", [])?;
            }
            if let Some(id) = p.id {
                let keep_key = p.api_key.trim().is_empty() || p.api_key.contains("****");
                if keep_key {
                    tx.execute(
                        "UPDATE llm_profiles SET
                            name = ?2, format = ?3, base_url = ?4, proxy = ?5, model = ?6,
                            rate_per_second = ?7, rate_per_minute = ?8, context_window_k = ?9,
                            max_tokens = ?10, max_tokens_field = ?11, session_header_key = ?12,
                            priority = ?13, pool_exclude = ?14, is_default = ?15, streaming = ?16,
                            error_rules_json = ?17, timeout_secs = ?18, temperature = ?19,
                            reasoning_effort = ?20, prompt_cache_mode = ?21,
                            extra_headers_json = ?22, extra_body_json = ?23,
                            input_modalities_json = ?24, reasoning_efforts_json = ?25, updated_at = ?26
                         WHERE id = ?1",
                        params![
                            id, name, fmt, p.base_url.trim(), p.proxy.trim(), model,
                            rate_per_second, rate_per_minute, p.context_window_k,
                            p.max_tokens, p.max_tokens_field.trim(), p.session_header_key.trim(),
                            p.priority, if p.pool_exclude { 1 } else { 0 }, if p.is_default { 1 } else { 0 },
                            if p.streaming { 1 } else { 0 }, p.error_rules_json,
                            timeout_secs, p.temperature, reasoning_effort, prompt_cache_mode,
                            extra_headers_json, extra_body_json,
                            input_modalities_json, reasoning_efforts_json, now
                        ],
                    )?;
                } else {
                    tx.execute(
                        "UPDATE llm_profiles SET
                            name = ?2, format = ?3, base_url = ?4, proxy = ?5, model = ?6,
                            api_key = ?7, rate_per_second = ?8, rate_per_minute = ?9, context_window_k = ?10,
                            max_tokens = ?11, max_tokens_field = ?12, session_header_key = ?13,
                            priority = ?14, pool_exclude = ?15, is_default = ?16, streaming = ?17,
                            error_rules_json = ?18, timeout_secs = ?19, temperature = ?20,
                            reasoning_effort = ?21, prompt_cache_mode = ?22,
                            extra_headers_json = ?23, extra_body_json = ?24,
                            input_modalities_json = ?25, reasoning_efforts_json = ?26, updated_at = ?27
                         WHERE id = ?1",
                        params![
                            id, name, fmt, p.base_url.trim(), p.proxy.trim(), model,
                            p.api_key.trim(), rate_per_second, rate_per_minute, p.context_window_k,
                            p.max_tokens, p.max_tokens_field.trim(), p.session_header_key.trim(),
                            p.priority, if p.pool_exclude { 1 } else { 0 }, if p.is_default { 1 } else { 0 },
                            if p.streaming { 1 } else { 0 }, p.error_rules_json,
                            timeout_secs, p.temperature, reasoning_effort, prompt_cache_mode,
                            extra_headers_json, extra_body_json,
                            input_modalities_json, reasoning_efforts_json, now
                        ],
                    )?;
                }
            } else {
                let effective_key = if p.api_key.contains("****") {
                    ""
                } else {
                    p.api_key.trim()
                };
                tx.execute(
                    "INSERT INTO llm_profiles(
                        name, format, base_url, proxy, model, api_key,
                        rate_per_second, rate_per_minute, context_window_k, max_tokens,
                        max_tokens_field, session_header_key, priority, pool_exclude,
                        is_default, streaming, error_rules_json, timeout_secs, temperature,
                        reasoning_effort, prompt_cache_mode, extra_headers_json, extra_body_json,
                        input_modalities_json, reasoning_efforts_json, updated_at
                    ) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18, ?19, ?20, ?21, ?22, ?23, ?24, ?25, ?26)
                    ON CONFLICT(name) DO UPDATE SET
                        format = excluded.format, base_url = excluded.base_url, proxy = excluded.proxy,
                        model = excluded.model,
                        api_key = CASE WHEN excluded.api_key != '' THEN excluded.api_key ELSE llm_profiles.api_key END,
                        rate_per_second = excluded.rate_per_second, rate_per_minute = excluded.rate_per_minute,
                        context_window_k = excluded.context_window_k, max_tokens = excluded.max_tokens,
                        max_tokens_field = excluded.max_tokens_field, session_header_key = excluded.session_header_key,
                        priority = excluded.priority, pool_exclude = excluded.pool_exclude,
                        is_default = excluded.is_default, streaming = excluded.streaming,
                        error_rules_json = excluded.error_rules_json, timeout_secs = excluded.timeout_secs,
                        temperature = excluded.temperature, reasoning_effort = excluded.reasoning_effort,
                        prompt_cache_mode = excluded.prompt_cache_mode, extra_headers_json = excluded.extra_headers_json,
                        extra_body_json = excluded.extra_body_json,
                        input_modalities_json = excluded.input_modalities_json,
                        reasoning_efforts_json = excluded.reasoning_efforts_json,
                        updated_at = excluded.updated_at",
                    params![
                        name, fmt, p.base_url.trim(), p.proxy.trim(), model, effective_key,
                        rate_per_second, rate_per_minute, p.context_window_k, p.max_tokens,
                        p.max_tokens_field.trim(), p.session_header_key.trim(), p.priority,
                        if p.pool_exclude { 1 } else { 0 }, if p.is_default { 1 } else { 0 },
                        if p.streaming { 1 } else { 0 }, p.error_rules_json,
                        timeout_secs, p.temperature, reasoning_effort, prompt_cache_mode,
                        extra_headers_json, extra_body_json,
                        input_modalities_json, reasoning_efforts_json, now
                    ],
                )?;
            }

            let saved = tx.query_row(
                "SELECT id, name, format, base_url, proxy, model, api_key, rate_per_second,
                        rate_per_minute, context_window_k, max_tokens, max_tokens_field,
                        session_header_key, priority, pool_exclude, is_default, streaming,
                        error_rules_json, timeout_secs, temperature, reasoning_effort,
                        prompt_cache_mode, extra_headers_json, extra_body_json,
                        input_modalities_json, reasoning_efforts_json, updated_at
                 FROM llm_profiles WHERE name = ?1",
                [name],
                scan_llm_profile,
            )?;
            tx.commit()?;
            Ok(saved)
        })
    }

    pub fn list_llm_profiles(&self, include_secrets: bool) -> Result<Vec<LlmProfile>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, format, base_url, proxy, model, api_key, rate_per_second,
                        rate_per_minute, context_window_k, max_tokens, max_tokens_field,
                        session_header_key, priority, pool_exclude, is_default, streaming,
                        error_rules_json, timeout_secs, temperature, reasoning_effort,
                        prompt_cache_mode, extra_headers_json, extra_body_json,
                        input_modalities_json, reasoning_efforts_json, updated_at
                 FROM llm_profiles
                 ORDER BY is_default DESC, priority DESC, id ASC",
            )?;
            let rows = stmt.query_map([], |r| {
                let mut prof = scan_llm_profile(r)?;
                if !include_secrets {
                    prof.api_key.clear();
                    prof.proxy = mask_proxy_userinfo(&prof.proxy);
                    prof.extra_headers_json = mask_secret_headers_json(&prof.extra_headers_json);
                }
                Ok(prof)
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn activate_llm_profile(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            tx.execute("UPDATE llm_profiles SET is_default = 0", [])?;
            let changed = tx.execute("UPDATE llm_profiles SET is_default = 1 WHERE id = ?1", [id])?;
            tx.commit()?;
            Ok(changed > 0)
        })
    }

    pub fn delete_llm_profile(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            Ok(conn.execute("DELETE FROM llm_profiles WHERE id = ?1", [id])? > 0)
        })
    }

    pub fn upsert_llm_health(&self, h: &LlmHealthRow) -> Result<()> {
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO llm_profile_health(profile_id, fails, trips, open_until, last_error, last_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6)
                 ON CONFLICT(profile_id) DO UPDATE SET
                   fails = excluded.fails, trips = excluded.trips, open_until = excluded.open_until,
                   last_error = excluded.last_error, last_at = excluded.last_at",
                params![h.profile_id, h.fails, h.trips, h.open_until, h.last_error, h.last_at],
            )?;
            Ok(())
        })
    }

    pub fn delete_llm_health(&self, profile_id: i64) -> Result<()> {
        self.with_writer(|conn| {
            conn.execute(
                "DELETE FROM llm_profile_health WHERE profile_id = ?1",
                [profile_id],
            )?;
            Ok(())
        })
    }

    pub fn list_llm_health(&self) -> Result<Vec<LlmHealthRow>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT profile_id, fails, trips, open_until, last_error, last_at FROM llm_profile_health",
            )?;
            let rows = stmt.query_map([], |r| {
                Ok(LlmHealthRow {
                    profile_id: r.get(0)?,
                    fails: r.get(1)?,
                    trips: r.get(2)?,
                    open_until: r.get(3)?,
                    last_error: r.get(4)?,
                    last_at: r.get(5)?,
                })
            })?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_llm_profile(&self, id: i64) -> Result<Option<LlmProfile>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, name, format, base_url, proxy, model, api_key, rate_per_second,
                        rate_per_minute, context_window_k, max_tokens, max_tokens_field,
                        session_header_key, priority, pool_exclude, is_default, streaming,
                        error_rules_json, timeout_secs, temperature, reasoning_effort,
                        prompt_cache_mode, extra_headers_json, extra_body_json,
                        input_modalities_json, reasoning_efforts_json, updated_at
                 FROM llm_profiles WHERE id = ?1",
                [id],
                scan_llm_profile,
            )
            .optional()
            .map_err(Into::into)
        })
    }
}

pub fn mask_proxy_userinfo(raw: &str) -> String {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return String::new();
    }
    let Some((scheme, rest)) = trimmed.split_once("://") else {
        return trimmed.to_string();
    };
    let (auth, tail) = match rest.find('/') {
        Some(pos) => (&rest[..pos], &rest[pos..]),
        None => (rest, ""),
    };
    if let Some((_userinfo, hostport)) = auth.rsplit_once('@') {
        return format!("{scheme}://****:****@{hostport}{tail}");
    }
    trimmed.to_string()
}

pub fn mask_secret_headers_json(raw: &str) -> String {
    let trimmed = raw.trim();
    if trimmed.is_empty() || trimmed == "{}" {
        return "{}".to_string();
    }
    let Ok(mut map) = serde_json::from_str::<serde_json::Map<String, serde_json::Value>>(trimmed)
    else {
        return "{}".to_string();
    };
    for (k, v) in map.iter_mut() {
        let kl = k.to_ascii_lowercase();
        let is_sensitive = kl.contains("auth")
            || kl.contains("key")
            || kl.contains("token")
            || kl.contains("secret")
            || kl.contains("cookie")
            || kl.contains("pass");
        if is_sensitive
            && let Some(s) = v.as_str()
            && !s.trim().is_empty()
        {
            *v = serde_json::Value::String(mask_key(s));
        }
    }
    serde_json::to_string(&map).unwrap_or_else(|_| "{}".to_string())
}

fn mask_key(raw: &str) -> String {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return String::new();
    }
    let chars: Vec<char> = trimmed.chars().collect();
    if chars.len() <= 6 {
        return "****".to_string();
    }
    let head: String = chars[..3].iter().collect();
    let tail: String = chars[chars.len() - 4..].iter().collect();
    format!("{head}****{tail}")
}

fn scan_llm_profile(r: &rusqlite::Row<'_>) -> rusqlite::Result<LlmProfile> {
    let api_key: String = r.get(6)?;
    let hint = mask_key(&api_key);
    Ok(LlmProfile {
        id: r.get(0)?,
        name: r.get(1)?,
        format: r.get(2)?,
        base_url: r.get(3)?,
        proxy: r.get(4)?,
        model: r.get(5)?,
        api_key,
        api_key_hint: hint,
        rate_per_second: r.get(7)?,
        rate_per_minute: r.get(8)?,
        context_window_k: r.get(9)?,
        max_tokens: r.get(10)?,
        max_tokens_field: r.get(11)?,
        session_header_key: r.get(12)?,
        priority: r.get(13)?,
        pool_exclude: r.get::<_, i64>(14)? != 0,
        is_default: r.get::<_, i64>(15)? != 0,
        streaming: r.get::<_, i64>(16)? != 0,
        error_rules_json: r.get(17)?,
        timeout_secs: r.get(18)?,
        temperature: r.get(19)?,
        reasoning_effort: r.get(20)?,
        prompt_cache_mode: r.get(21)?,
        extra_headers_json: r.get(22)?,
        extra_body_json: r.get(23)?,
        input_modalities_json: r.get(24)?,
        reasoning_efforts_json: r.get(25)?,
        updated_at: r.get(26)?,
    })
}
