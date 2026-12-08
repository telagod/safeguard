use std::path::Path;
use std::time::{SystemTime, UNIX_EPOCH};

use argon2::password_hash::SaltString;
use argon2::{Argon2, PasswordHash, PasswordHasher, PasswordVerifier};
use axum::body::Body;
use axum::extract::State;
use axum::http::{HeaderMap, HeaderValue, Method, Request, StatusCode, header};
use axum::middleware::Next;
use axum::response::{IntoResponse, Response};
use base64::Engine;
use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use hmac::{Hmac, Mac};
use serde::{Deserialize, Serialize};
use sha2::Sha256;

use crate::state::AppState;

type HmacSha256 = Hmac<Sha256>;

pub const AUTH_PASS_KEY: &str = "auth.password_hash";
pub const AUTH_USER_KEY: &str = "auth.username";
pub const AUTH_EPOCH_KEY: &str = "auth.token_epoch";
const JWT_TTL_SECS: i64 = 7 * 24 * 3600;

#[derive(Debug, Deserialize)]
struct JwtHeader {
    alg: String,
    #[serde(default)]
    typ: Option<String>,
}

#[derive(Debug, Serialize, Deserialize)]
struct Claims {
    sub: String,
    iat: i64,
    exp: i64,
    #[serde(default)]
    epoch: u64,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum TokenSource {
    Header,
    Cookie,
    QueryToken,
    QueryTicket,
}

fn fill_os_random(buf: &mut [u8]) -> std::io::Result<()> {
    getrandom::getrandom(buf).map_err(|e| std::io::Error::other(format!("getrandom failed: {e}")))
}

pub fn generate_random_token(num_bytes: usize) -> Result<String, String> {
    let mut buf = vec![0u8; num_bytes.max(16)];
    fill_os_random(&mut buf).map_err(|e| format!("CSPRNG failed: {e}"))?;
    Ok(URL_SAFE_NO_PAD.encode(&buf))
}

pub fn load_or_create_jwt_key(data_dir: &Path) -> std::io::Result<Vec<u8>> {
    std::fs::create_dir_all(data_dir)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = std::fs::set_permissions(data_dir, std::fs::Permissions::from_mode(0o700));
    }
    let path = data_dir.join("jwt.key");
    if path.exists() {
        let raw = std::fs::read(&path)?;
        if raw.len() >= 32 {
            return Ok(raw[..32].to_vec());
        }
    }
    let mut key = [0u8; 32];
    fill_os_random(&mut key)
        .map_err(|e| std::io::Error::other(format!("CSPRNG failed creating jwt.key: {e}")))?;

    #[cfg(unix)]
    {
        use std::io::Write;
        use std::os::unix::fs::OpenOptionsExt;
        let mut f = std::fs::OpenOptions::new()
            .create(true)
            .write(true)
            .truncate(true)
            .mode(0o600)
            .open(&path)?;
        f.write_all(&key)?;
    }
    #[cfg(not(unix))]
    {
        std::fs::write(&path, key)?;
    }
    Ok(key.to_vec())
}

pub fn hash_password(password: &str) -> Result<String, String> {
    let mut entropy = [0u8; 16];
    fill_os_random(&mut entropy)
        .map_err(|e| format!("CSPRNG failed generating password salt: {e}"))?;
    let salt = SaltString::encode_b64(&entropy).map_err(|e| format!("salt encode: {e}"))?;
    Argon2::default()
        .hash_password(password.as_bytes(), &salt)
        .map(|h| h.to_string())
        .map_err(|e| format!("password hash failed: {e}"))
}

pub fn verify_password(password: &str, phc_hash: &str) -> bool {
    let Ok(parsed) = PasswordHash::new(phc_hash) else {
        return false;
    };
    Argon2::default()
        .verify_password(password.as_bytes(), &parsed)
        .is_ok()
}

pub fn sign_jwt(key: &[u8], subject: &str, epoch: u64) -> Result<String, String> {
    let now = now_secs();
    let header_b64 = URL_SAFE_NO_PAD.encode(br#"{"alg":"HS256","typ":"JWT"}"#);
    let claims = Claims {
        sub: subject.to_string(),
        iat: now,
        exp: now + JWT_TTL_SECS,
        epoch,
    };
    let payload_json = serde_json::to_vec(&claims).map_err(|e| e.to_string())?;
    let payload_b64 = URL_SAFE_NO_PAD.encode(&payload_json);
    let signing_input = format!("{header_b64}.{payload_b64}");

    let mut mac = HmacSha256::new_from_slice(key).map_err(|e| e.to_string())?;
    mac.update(signing_input.as_bytes());
    let sig_b64 = URL_SAFE_NO_PAD.encode(mac.finalize().into_bytes());
    Ok(format!("{signing_input}.{sig_b64}"))
}

pub fn verify_jwt(token: &str, key: &[u8], min_epoch: u64) -> bool {
    let mut parts = token.split('.');
    let (Some(hdr), Some(pld), Some(sig), None) =
        (parts.next(), parts.next(), parts.next(), parts.next())
    else {
        return false;
    };
    let Ok(hdr_bytes) = URL_SAFE_NO_PAD.decode(hdr) else {
        return false;
    };
    let Ok(header_obj) = serde_json::from_slice::<JwtHeader>(&hdr_bytes) else {
        return false;
    };
    if header_obj.alg != "HS256" {
        return false;
    }
    if let Some(ref typ) = header_obj.typ
        && !typ.eq_ignore_ascii_case("JWT")
    {
        return false;
    }

    let signing_input = format!("{hdr}.{pld}");
    let Ok(sig_bytes) = URL_SAFE_NO_PAD.decode(sig) else {
        return false;
    };
    let Ok(mut mac) = HmacSha256::new_from_slice(key) else {
        return false;
    };
    mac.update(signing_input.as_bytes());
    if mac.verify_slice(&sig_bytes).is_err() {
        return false;
    }
    let Ok(pld_bytes) = URL_SAFE_NO_PAD.decode(pld) else {
        return false;
    };
    let Ok(claims) = serde_json::from_slice::<Claims>(&pld_bytes) else {
        return false;
    };
    claims.exp > now_secs() && claims.epoch >= min_epoch
}

pub fn extract_token(req: &Request<Body>) -> Option<String> {
    extract_token_with_source(req).and_then(|(tok, src)| match src {
        TokenSource::Header | TokenSource::Cookie => Some(tok),
        TokenSource::QueryToken | TokenSource::QueryTicket => None,
    })
}

pub fn extract_token_with_source(req: &Request<Body>) -> Option<(String, TokenSource)> {
    if let Some(auth) = req
        .headers()
        .get(header::AUTHORIZATION)
        .and_then(|v| v.to_str().ok())
        && let Some(tok) = auth.strip_prefix("Bearer ")
    {
        let trimmed = tok.trim();
        if !trimmed.is_empty() {
            return Some((trimmed.to_string(), TokenSource::Header));
        }
    }
    if let Some(cookie) = req
        .headers()
        .get(header::COOKIE)
        .and_then(|v| v.to_str().ok())
    {
        for kv in cookie.split(';') {
            if let Some((k, v)) = kv.trim().split_once('=')
                && (k == "safeguard_token" || k == "artex_token")
                && !v.trim().is_empty()
            {
                return Some((v.trim().to_string(), TokenSource::Cookie));
            }
        }
    }
    if let Some(q) = req.uri().query() {
        for kv in q.split('&') {
            if let Some((k, v)) = kv.split_once('=') {
                if k == "ticket" && !v.is_empty() {
                    return Some((v.to_string(), TokenSource::QueryTicket));
                }
                if k == "token" && !v.is_empty() {
                    return Some((v.to_string(), TokenSource::QueryToken));
                }
            }
        }
    }
    None
}

fn is_sse_stream_path(path: &str) -> bool {
    matches!(path, "/api/v1/events/stream" | "/api/v1/logs/stream")
}

fn is_mutating_method(m: &Method) -> bool {
    matches!(
        *m,
        Method::POST | Method::PUT | Method::PATCH | Method::DELETE
    )
}

fn extract_origin_host_port(url_like: &str) -> Option<String> {
    let trimmed = url_like.trim();
    let rest = trimmed
        .strip_prefix("http://")
        .or_else(|| trimmed.strip_prefix("https://"))?;
    let auth = rest.split('/').next()?;
    let host_port = auth.rsplit('@').next().unwrap_or(auth);
    if host_port.is_empty() {
        None
    } else {
        Some(host_port.to_ascii_lowercase())
    }
}

fn verify_cookie_same_origin(headers: &HeaderMap) -> bool {
    let Some(host_hdr) = headers
        .get(header::HOST)
        .and_then(|v| v.to_str().ok())
        .map(|s| s.trim().to_ascii_lowercase())
        .filter(|s| !s.is_empty())
    else {
        return false;
    };
    if let Some(origin) = headers.get(header::ORIGIN).and_then(|v| v.to_str().ok()) {
        return extract_origin_host_port(origin).as_deref() == Some(host_hdr.as_str());
    }
    if let Some(referer) = headers.get(header::REFERER).and_then(|v| v.to_str().ok()) {
        return extract_origin_host_port(referer).as_deref() == Some(host_hdr.as_str());
    }
    false
}

pub fn client_key_from_headers(headers: &HeaderMap) -> String {
    if let Some(xff) = headers
        .get("x-forwarded-for")
        .and_then(|v| v.to_str().ok())
        .and_then(|s| s.split(',').next())
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        return xff.to_string();
    }
    if let Some(xri) = headers
        .get("x-real-ip")
        .and_then(|v| v.to_str().ok())
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        return xri.to_string();
    }
    "local".to_string()
}

pub async fn require_auth(
    State(state): State<AppState>,
    req: Request<Body>,
    next: Next,
) -> Response {
    let path = req.uri().path();
    if !path.starts_with("/api/")
        || path == "/api/health"
        || path == "/api/v1/health"
        || matches!(
            path,
            "/api/v1/auth/status" | "/api/v1/auth/init" | "/api/v1/auth/login"
        )
    {
        return next.run(req).await;
    }

    let Some((tok, source)) = extract_token_with_source(&req) else {
        return (
            StatusCode::UNAUTHORIZED,
            axum::Json(serde_json::json!({"error": "未授权"})),
        )
            .into_response();
    };

    match source {
        TokenSource::QueryTicket => {
            if req.method() != Method::GET || !is_sse_stream_path(path) {
                return (
                    StatusCode::UNAUTHORIZED,
                    axum::Json(serde_json::json!({"error": "ticket 仅可用于实时事件流接口"})),
                )
                    .into_response();
            }
            if !state.consume_sse_ticket(&tok) {
                return (
                    StatusCode::UNAUTHORIZED,
                    axum::Json(serde_json::json!({"error": "SSE ticket 无效或已过期"})),
                )
                    .into_response();
            }
        }
        TokenSource::QueryToken => {
            if req.method() != Method::GET || !is_sse_stream_path(path) {
                return (
                    StatusCode::UNAUTHORIZED,
                    axum::Json(serde_json::json!({"error": "不允许通过 URL 查询参数传递认证凭据"})),
                )
                    .into_response();
            }
            if !verify_jwt(&tok, &state.jwt_key, state.current_token_epoch()) {
                return (
                    StatusCode::UNAUTHORIZED,
                    axum::Json(serde_json::json!({"error": "token 无效或已过期"})),
                )
                    .into_response();
            }
        }
        TokenSource::Cookie => {
            if is_mutating_method(req.method()) && !verify_cookie_same_origin(req.headers()) {
                return (
                    StatusCode::FORBIDDEN,
                    axum::Json(serde_json::json!({"error": "跨站 Cookie 写请求被拒绝（请使用 Bearer Token 或同源 Origin）"})),
                )
                    .into_response();
            }
            if !verify_jwt(&tok, &state.jwt_key, state.current_token_epoch()) {
                return (
                    StatusCode::UNAUTHORIZED,
                    axum::Json(serde_json::json!({"error": "token 无效或已过期"})),
                )
                    .into_response();
            }
        }
        TokenSource::Header => {
            if !verify_jwt(&tok, &state.jwt_key, state.current_token_epoch()) {
                return (
                    StatusCode::UNAUTHORIZED,
                    axum::Json(serde_json::json!({"error": "token 无效或已过期"})),
                )
                    .into_response();
            }
        }
    }

    next.run(req).await
}

pub async fn security_headers(req: Request<Body>, next: Next) -> Response {
    let mut resp = next.run(req).await;
    let headers = resp.headers_mut();
    headers
        .entry(header::X_CONTENT_TYPE_OPTIONS)
        .or_insert_with(|| HeaderValue::from_static("nosniff"));
    headers
        .entry(header::X_FRAME_OPTIONS)
        .or_insert_with(|| HeaderValue::from_static("DENY"));
    headers
        .entry(header::REFERRER_POLICY)
        .or_insert_with(|| HeaderValue::from_static("no-referrer"));
    headers
        .entry(header::CONTENT_SECURITY_POLICY)
        .or_insert_with(|| {
            HeaderValue::from_static(
                "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'",
            )
        });
    resp
}

fn now_secs() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}
