use serde_json::{Map, Value};

const SECRET_KEYS: &[&str] = &["secret", "webhook_url", "bot_token", "smtp_pass", "headers"];
const TARGET_KEYS: &[&str] = &[
    "webhook_url",
    "url",
    "api_base",
    "smtp_host",
    "smtp_port",
    "starttls",
    "chat_id",
];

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
    let mut out = html[..cut].to_string();
    // Track open Telegram HTML tags in a LIFO stack so closing tags are properly nested.
    let mut stack: Vec<&'static str> = Vec::new();
    let bytes = out.as_bytes();
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'<'
            && let Some(rel_end) = out[i..].find('>')
        {
            let tag_body = out[i + 1..i + rel_end].trim();
            if let Some(closing) = tag_body.strip_prefix('/') {
                let name = closing.trim().to_ascii_lowercase();
                if let Some(pos) = stack.iter().rposition(|t| *t == name) {
                    stack.truncate(pos);
                }
            } else if !tag_body.ends_with('/') {
                let name = tag_body
                    .split_whitespace()
                    .next()
                    .unwrap_or("")
                    .to_ascii_lowercase();
                let tracked = match name.as_str() {
                    "pre" => Some("pre"),
                    "code" => Some("code"),
                    "b" => Some("b"),
                    "i" => Some("i"),
                    "a" => Some("a"),
                    _ => None,
                };
                if let Some(t) = tracked {
                    stack.push(t);
                }
            }
            i += rel_end + 1;
            continue;
        }
        i += 1;
    }
    while let Some(tag) = stack.pop() {
        out.push_str("</");
        out.push_str(tag);
        out.push('>');
    }
    out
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
        } else if k == "url" {
            let s = v.as_str().unwrap_or_default();
            if s.contains('?') || s.contains('@') {
                out.insert(k.clone(), Value::String(mask_secret(s)));
            } else {
                out.insert(k.clone(), v.clone());
            }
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
        let is_secret_target = SECRET_KEYS.contains(tk);
        let old_val = old_map.get(*tk);
        let Some(new_val) = new_map.get(*tk) else {
            return false;
        };
        // Only secret target fields (`webhook_url`) may carry a masked placeholder when unchanged.
        if is_secret_target && new_val.as_str().is_some_and(|s| s.contains("****")) {
            return false;
        }
        // Empty -> non-empty addition (e.g. adding `webhook_url` over existing `url`) also changes target!
        let old_norm = old_val.map(normalize_target_val).unwrap_or_default();
        let new_norm = normalize_target_val(new_val);
        if new_norm.is_empty() {
            return false;
        }
        old_norm != new_norm
    });

    // Reject masked sentinel strings on non-secret target fields to prevent confusion.
    for tk in TARGET_KEYS {
        if !SECRET_KEYS.contains(tk)
            && *tk != "url"
            && new_map
                .get(*tk)
                .and_then(|v| v.as_str())
                .is_some_and(|s| s.contains("****"))
        {
            return Err(format!("目标字段 '{tk}' 不能包含脱敏占位符"));
        }
    }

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

fn normalize_target_val(v: &Value) -> String {
    match v {
        Value::Null => String::new(),
        Value::String(s) => s.trim().to_string(),
        other => other.to_string(),
    }
}
