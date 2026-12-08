use axum::Json;
use axum::extract::State;
use axum::http::{HeaderMap, StatusCode};
use axum::response::IntoResponse;
use serde::Deserialize;
use serde_json::json;

use crate::auth::{
    AUTH_PASS_KEY, AUTH_USER_KEY, client_key_from_headers, hash_password, sign_jwt,
    verify_password,
};
use crate::state::AppState;

#[derive(Deserialize)]
pub struct InitReq {
    #[serde(default)]
    pub username: Option<String>,
    pub password: String,
    #[serde(default)]
    pub init_token: Option<String>,
}

#[derive(Deserialize)]
pub struct LoginReq {
    pub username: Option<String>,
    pub password: String,
}

#[derive(Deserialize)]
pub struct ChangePasswordReq {
    pub old_password: String,
    #[serde(default)]
    pub new_password: String,
    #[serde(default)]
    pub new_username: Option<String>,
}

fn validate_username(raw: &str) -> Result<String, &'static str> {
    let u = raw.trim();
    let len = u.chars().count();
    if !(2..=64).contains(&len)
        || !u
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '_' | '-' | '@'))
    {
        return Err("用户名需为 2-64 位字母、数字或 . _ - @");
    }
    Ok(u.to_string())
}

fn constant_time_eq(a: &[u8], b: &[u8]) -> bool {
    if a.len() != b.len() {
        return false;
    }
    let mut diff = 0u8;
    for (x, y) in a.iter().zip(b.iter()) {
        diff |= x ^ y;
    }
    diff == 0
}

async fn hash_password_blocking(state: &AppState, password: String) -> Result<String, String> {
    let _permit = state
        .argon2_sem
        .acquire()
        .await
        .map_err(|_| "auth worker unavailable".to_string())?;
    tokio::task::spawn_blocking(move || hash_password(&password))
        .await
        .map_err(|e| format!("password hash task failed: {e}"))?
}

async fn verify_password_blocking(
    state: &AppState,
    password: String,
    stored: String,
) -> Result<bool, String> {
    let _permit = state
        .argon2_sem
        .acquire()
        .await
        .map_err(|_| "auth worker unavailable".to_string())?;
    tokio::task::spawn_blocking(move || verify_password(&password, &stored))
        .await
        .map_err(|e| format!("password verify task failed: {e}"))
}

pub async fn status(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.get_setting(AUTH_PASS_KEY) {
        Ok(v) => {
            let initialized = v.is_some_and(|s| !s.is_empty());
            Json(json!({
                "initialized": initialized,
                "init_token_required": !initialized && state.init_bootstrap_token.is_some(),
            }))
            .into_response()
        }
        Err(e) => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn init(
    State(state): State<AppState>,
    headers: HeaderMap,
    Json(req): Json<InitReq>,
) -> impl IntoResponse {
    if let Some(ref expected) = state.init_bootstrap_token {
        let provided = req
            .init_token
            .as_deref()
            .or_else(|| headers.get("x-safeguard-init-token").and_then(|v| v.to_str().ok()))
            .map(str::trim)
            .unwrap_or("");
        if !constant_time_eq(provided.as_bytes(), expected.as_bytes()) {
            return (
                StatusCode::FORBIDDEN,
                Json(json!({ "error": "需要有效的初始化令牌 (init_token / X-Safeguard-Init-Token)" })),
            )
                .into_response();
        }
    }
    let username = match req.username.as_deref() {
        None => "SAFEGUARD".to_string(),
        Some(raw) => match validate_username(raw) {
            Ok(u) => u,
            Err(msg) => {
                return (StatusCode::BAD_REQUEST, Json(json!({ "error": msg }))).into_response();
            }
        },
    };
    if req.password.chars().count() < 8 {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "密码长度至少 8 位" })),
        )
            .into_response();
    }
    let hash = match hash_password_blocking(&state, req.password).await {
        Ok(h) => h,
        Err(e) => {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e })),
            )
                .into_response();
        }
    };
    match state.storage.insert_setting_if_absent(AUTH_PASS_KEY, &hash) {
        Ok(true) => {
            if let Err(e) = state.storage.set_setting(AUTH_USER_KEY, &username) {
                return (
                    StatusCode::INTERNAL_SERVER_ERROR,
                    Json(json!({ "error": e.to_string() })),
                )
                    .into_response();
            }
            match sign_jwt(&state.jwt_key, &username, state.current_token_epoch()) {
                Ok(tok) => Json(json!({ "token": tok, "username": username })).into_response(),
                Err(e) => (
                    StatusCode::INTERNAL_SERVER_ERROR,
                    Json(json!({ "error": e })),
                )
                    .into_response(),
            }
        }
        Ok(false) => (
            StatusCode::FORBIDDEN,
            Json(json!({ "error": "密码已设置" })),
        )
            .into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn login(
    State(state): State<AppState>,
    headers: HeaderMap,
    Json(req): Json<LoginReq>,
) -> impl IntoResponse {
    let client_key = client_key_from_headers(&headers);
    if !state.login_limiter.check_allowed(&client_key) {
        return (
            StatusCode::TOO_MANY_REQUESTS,
            Json(json!({ "error": "登录失败次数过多，请 5 分钟后再试" })),
        )
            .into_response();
    }
    let stored = match state.storage.get_setting(AUTH_PASS_KEY) {
        Ok(Some(h)) if !h.is_empty() => h,
        Ok(_) => {
            return (
                StatusCode::FORBIDDEN,
                Json(json!({ "error": "密码未初始化，请先设置密码" })),
            )
                .into_response();
        }
        Err(e) => {
            return (
                StatusCode::SERVICE_UNAVAILABLE,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    };
    let stored_user = state
        .storage
        .get_setting(AUTH_USER_KEY)
        .ok()
        .flatten()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());

    let provided_user = req.username.as_deref().map(str::trim);
    let (user_ok, effective_user) = match stored_user {
        Some(expected) => (provided_user == Some(expected.as_str()), expected),
        None => {
            let ok = matches!(provided_user, None | Some("SAFEGUARD") | Some("ARTEX"));
            let eff = provided_user
                .filter(|s| !s.is_empty())
                .unwrap_or("SAFEGUARD")
                .to_string();
            (ok, eff)
        }
    };

    // Always verify Argon2id hash off the async executor so timing does not enumerate usernames.
    let pass_ok = match verify_password_blocking(&state, req.password, stored).await {
        Ok(v) => v,
        Err(e) => {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e })),
            )
                .into_response();
        }
    };
    if !user_ok || !pass_ok {
        state.login_limiter.record_failure(&client_key);
        return (
            StatusCode::UNAUTHORIZED,
            Json(json!({ "error": "用户名或密码错误" })),
        )
            .into_response();
    }
    state.login_limiter.reset(&client_key);
    match sign_jwt(&state.jwt_key, &effective_user, state.current_token_epoch()) {
        Ok(tok) => Json(json!({ "token": tok, "username": effective_user })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn change_password(
    State(state): State<AppState>,
    headers: HeaderMap,
    Json(body): Json<ChangePasswordReq>,
) -> impl IntoResponse {
    let client_key = format!("chgpw:{}", client_key_from_headers(&headers));
    if !state.login_limiter.check_allowed(&client_key) {
        return (
            StatusCode::TOO_MANY_REQUESTS,
            Json(json!({ "error": "密码修改校验失败次数过多，请稍后再试" })),
        )
            .into_response();
    }

    let next_user = match body.new_username.as_deref() {
        Some(raw) if !raw.trim().is_empty() => match validate_username(raw) {
            Ok(u) => Some(u),
            Err(msg) => {
                return (StatusCode::BAD_REQUEST, Json(json!({ "error": msg }))).into_response();
            }
        },
        _ => None,
    };
    let has_new_pass = !body.new_password.is_empty();
    if !has_new_pass && next_user.is_none() {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "请填写新用户名或新密码" })),
        )
            .into_response();
    }
    if has_new_pass && body.new_password.chars().count() < 8 {
        return (
            StatusCode::BAD_REQUEST,
            Json(json!({ "error": "新密码长度至少 8 位" })),
        )
            .into_response();
    }

    let stored = match state.storage.get_setting(AUTH_PASS_KEY) {
        Ok(Some(h)) if !h.is_empty() => h,
        Ok(_) => {
            return (
                StatusCode::FORBIDDEN,
                Json(json!({ "error": "密码未初始化，请先设置密码" })),
            )
                .into_response();
        }
        Err(e) => {
            return (
                StatusCode::SERVICE_UNAVAILABLE,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    };
    let old_ok = match verify_password_blocking(&state, body.old_password, stored).await {
        Ok(v) => v,
        Err(e) => {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e })),
            )
                .into_response();
        }
    };
    if !old_ok {
        state.login_limiter.record_failure(&client_key);
        return (
            StatusCode::UNAUTHORIZED,
            Json(json!({ "error": "当前密码错误" })),
        )
            .into_response();
    }
    state.login_limiter.reset(&client_key);

    if let Some(ref u) = next_user
        && let Err(e) = state.storage.set_setting(AUTH_USER_KEY, u)
    {
        return (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response();
    }
    if has_new_pass {
        let new_hash = match hash_password_blocking(&state, body.new_password).await {
            Ok(h) => h,
            Err(e) => {
                return (
                    StatusCode::INTERNAL_SERVER_ERROR,
                    Json(json!({ "error": e })),
                )
                    .into_response();
            }
        };
        if let Err(e) = state.storage.set_setting(AUTH_PASS_KEY, &new_hash) {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e.to_string() })),
            )
                .into_response();
        }
    }

    // Revoke all previously issued tokens immediately on credential update and issue a fresh token.
    let next_epoch = match state.bump_token_epoch() {
        Ok(ep) => ep,
        Err(e) => {
            return (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e })),
            )
                .into_response();
        }
    };
    let effective_user = next_user.unwrap_or_else(|| {
        state
            .storage
            .get_setting(AUTH_USER_KEY)
            .ok()
            .flatten()
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| "SAFEGUARD".to_string())
    });
    let new_token = sign_jwt(&state.jwt_key, &effective_user, next_epoch).ok();

    Json(json!({
        "ok": true,
        "token": new_token,
        "username": effective_user,
    }))
    .into_response()
}

pub async fn logout(State(state): State<AppState>) -> impl IntoResponse {
    match state.bump_token_epoch() {
        Ok(_) => Json(json!({ "ok": true })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}

pub async fn sse_ticket(State(state): State<AppState>) -> impl IntoResponse {
    match state.issue_sse_ticket() {
        Ok(ticket) => Json(json!({ "ticket": ticket, "expires_in": 60 })).into_response(),
        Err(e) => (
            StatusCode::TOO_MANY_REQUESTS,
            Json(json!({ "error": e })),
        )
            .into_response(),
    }
}
