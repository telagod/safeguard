use std::path::Path;
use std::time::{SystemTime, UNIX_EPOCH};

use argon2::password_hash::SaltString;
use argon2::{Argon2, PasswordHash, PasswordHasher, PasswordVerifier};
use axum::body::Body;
use axum::extract::State;
use axum::http::{Request, StatusCode, header};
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
const JWT_TTL_SECS: i64 = 7 * 24 * 3600;

#[derive(Debug, Serialize, Deserialize)]
struct Claims {
    sub: String,
    iat: i64,
    exp: i64,
}

pub fn load_or_create_jwt_key(data_dir: &Path) -> std::io::Result<Vec<u8>> {
    std::fs::create_dir_all(data_dir)?;
    let path = data_dir.join("jwt.key");
    if path.exists() {
        let raw = std::fs::read(&path)?;
        if raw.len() >= 32 {
            return Ok(raw[..32].to_vec());
        }
    }
    let mut key = [0u8; 32];
    let mut salt_buf = [0u8; 32];
    for (i, b) in blake3::hash(format!("{:?}-{}", std::time::SystemTime::now(), std::process::id()).as_bytes())
        .as_bytes()
        .iter()
        .enumerate()
    {
        salt_buf[i] = *b;
    }
    // Mix /dev/urandom when available on Unix for cryptographic key material
    if let Ok(mut f) = std::fs::File::open("/dev/urandom") {
        use std::io::Read;
        let _ = f.read_exact(&mut key);
    } else {
        key = salt_buf;
    }

    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        let mut f = std::fs::OpenOptions::new()
            .create(true)
            .write(true)
            .truncate(true)
            .mode(0o600)
            .open(&path)?;
        use std::io::Write;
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
    if let Ok(mut f) = std::fs::File::open("/dev/urandom") {
        use std::io::Read;
        let _ = f.read_exact(&mut entropy);
    } else {
        let h = blake3::hash(
            format!("{:?}-{}", std::time::SystemTime::now(), std::process::id()).as_bytes(),
        );
        entropy.copy_from_slice(&h.as_bytes()[..16]);
    }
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

pub fn sign_jwt(key: &[u8], subject: &str) -> Result<String, String> {
    let now = now_secs();
    let header_b64 = URL_SAFE_NO_PAD.encode(br#"{"alg":"HS256","typ":"JWT"}"#);
    let claims = Claims {
        sub: subject.to_string(),
        iat: now,
        exp: now + JWT_TTL_SECS,
    };
    let payload_json = serde_json::to_vec(&claims).map_err(|e| e.to_string())?;
    let payload_b64 = URL_SAFE_NO_PAD.encode(&payload_json);
    let signing_input = format!("{header_b64}.{payload_b64}");

    let mut mac = HmacSha256::new_from_slice(key).map_err(|e| e.to_string())?;
    mac.update(signing_input.as_bytes());
    let sig_b64 = URL_SAFE_NO_PAD.encode(mac.finalize().into_bytes());
    Ok(format!("{signing_input}.{sig_b64}"))
}

pub fn verify_jwt(token: &str, key: &[u8]) -> bool {
    let mut parts = token.split('.');
    let (Some(hdr), Some(pld), Some(sig), None) =
        (parts.next(), parts.next(), parts.next(), parts.next())
    else {
        return false;
    };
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
    claims.exp > now_secs()
}

pub fn extract_token(req: &Request<Body>) -> Option<String> {
    if let Some(auth) = req
        .headers()
        .get(header::AUTHORIZATION)
        .and_then(|v| v.to_str().ok())
        && let Some(tok) = auth.strip_prefix("Bearer ")
    {
        return Some(tok.trim().to_string());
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
                return Some(v.trim().to_string());
            }
        }
    }
    if let Some(q) = req.uri().query() {
        for kv in q.split('&') {
            if let Some((k, v)) = kv.split_once('=')
                && k == "token"
                && !v.is_empty()
            {
                return Some(v.to_string());
            }
        }
    }
    None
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
        || path.starts_with("/api/v1/auth/")
    {
        return next.run(req).await;
    }
    let Some(tok) = extract_token(&req) else {
        return (
            StatusCode::UNAUTHORIZED,
            axum::Json(serde_json::json!({"error": "未授权"})),
        )
            .into_response();
    };
    if !verify_jwt(&tok, &state.jwt_key) {
        return (
            StatusCode::UNAUTHORIZED,
            axum::Json(serde_json::json!({"error": "token 无效或已过期"})),
        )
            .into_response();
    }
    next.run(req).await
}

fn now_secs() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}
