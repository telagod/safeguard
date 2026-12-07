use serde_json::{Map, Value};

const SECRET_KEYS: &[&str] = &["secret", "webhook_url", "bot_token", "smtp_pass", "headers"];
const TARGET_KEYS: &[&str] = &["webhook_url", "url", "smtp_host", "chat_id"];

/// Collapse to single line and escape markdown link/image/formatting metacharacters at render exit.
pub fn escape_markdown(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len() + 16);
    for ch in raw.chars() {
        match ch {
            '\r' | '\n' => out.push(' '),
            '\\' | '[' | ']' | '(' | ')' | '!' | '`' | '*' | '_' | '~' | '>' | '#' => {
                out.push('\\');
                out.push(ch);
            }
            c => out.push(c),
        }
    }
    out.trim().to_string()
}

pub fn escape_html(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len() + 16);
    for ch in raw.chars() {
        match ch {
            '&' => out.push_str("&amp;"),
            '<' => out.push_str("&lt;"),
            '>' => out.push_str("&gt;"),
            '"' => out.push_str("&quot;"),
            '\'' => out.push_str("&#39;"),
            c => out.push(c),
        }
    }
    out
}

/// Truncate Telegram HTML safely without leaving dangling UTF-8 bytes, partial `<tag`, or `&ent`.
pub fn truncate_telegram_html(html: &str, max_bytes: usize) -> String {
    if html.len() <= max_bytes {
        return html.to_string();
    }
    let mut cut = max_bytes.min(html.len());
    while cut > 0 && !html.is_char_boundary(cut) {
        cut -= 1;
    }
    let slice = &html[..cut];
    // Avoid cutting inside an HTML tag
    if let Some(open_tag) = slice.rfind('<')
        && slice[open_tag..].find('>').is_none()
    {
        cut = open_tag;
    }
    // Avoid cutting inside an HTML entity like `&amp;`
    let slice2 = &html[..cut];
    if let Some(amp) = slice2.rfind('&')
        && slice2[amp..].find(';').is_none()
        && (cut - amp) <= 10
    {
        cut = amp;
    }
    html[..cut].to_string()
}

pub fn mask_secret(val: &str) -> String {
    let trimmed = val.trim();
    if trimmed.is_empty() {
        return String::new();
    }
    let chars: Vec<char> = trimmed.chars().collect();
    if chars.len() <= 6 {
        return "****".to_string();
    }
    let tail: String = chars[chars.len() - 4..].iter().collect();
    format!("****{tail}")
}

pub fn mask_channel_config(cfg: &Value) -> Value {
    let Some(obj) = cfg.as_object() else {
        return Value::Object(Map::new());
    };
    let mut out = Map::new();
    for (k, v) in obj {
        if k == "headers" && v.is_object() {
            out.insert(k.clone(), Value::String("****(headers)".into()));
        } else if SECRET_KEYS.contains(&k.as_str()) {
            let s = v.as_str().unwrap_or_default();
            out.insert(k.clone(), Value::String(mask_secret(s)));
        } else {
            out.insert(k.clone(), v.clone());
        }
    }
    Value::Object(out)
}

/// Prevent target-swap secret exfiltration:
/// - If any target endpoint changed, secret fields must be explicitly updated or cleared.
/// - Nested `headers` object cannot contain masked sentinel strings.
pub fn merge_channel_config_safe(old_cfg: &Value, new_cfg: &Value) -> Result<Value, String> {
    let old_map = old_cfg.as_object().cloned().unwrap_or_default();
    let new_map = new_cfg
        .as_object()
        .ok_or_else(|| "config_json must be a JSON object".to_string())?;

    if let Some(headers) = new_map.get("headers") {
        if let Some(hobj) = headers.as_object() {
            for (_, hv) in hobj {
                if hv.as_str().is_some_and(|s| s.contains("****")) {
                    return Err("headers object cannot contain masked placeholder".into());
                }
            }
        } else if let Some(hs) = headers.as_str()
            && hs != "****(headers)"
            && !hs.is_empty()
        {
            return Err("headers must be a JSON object".into());
        }
    }

    let target_changed = TARGET_KEYS.iter().any(|tk| {
        let old_v = old_map.get(*tk).and_then(|v| v.as_str()).unwrap_or("");
        let new_v = new_map.get(*tk).and_then(|v| v.as_str()).unwrap_or(old_v);
        !old_v.is_empty() && !new_v.is_empty() && old_v != new_v && !new_v.contains("****")
    });

    let mut merged = Map::new();
    for (k, v) in new_map {
        if SECRET_KEYS.contains(&k.as_str()) {
            let is_masked = v.as_str().is_some_and(|s| s.contains("****"));
            if is_masked {
                if target_changed {
                    return Err(format!(
                        "目标地址已变更，必须显式提供或清空凭据字段 '{k}'"
                    ));
                }
                if let Some(prev) = old_map.get(k) {
                    merged.insert(k.clone(), prev.clone());
                }
            } else if !v.is_null() && v.as_str() != Some("") {
                merged.insert(k.clone(), v.clone());
            }
        } else {
            merged.insert(k.clone(), v.clone());
        }
    }

    // Preserve untouched secret fields ONLY when target endpoint did NOT change
    if !target_changed {
        for sk in SECRET_KEYS {
            if !new_map.contains_key(*sk)
                && let Some(prev) = old_map.get(*sk)
            {
                merged.insert((*sk).to_string(), prev.clone());
            }
        }
    }

    Ok(Value::Object(merged))
}
