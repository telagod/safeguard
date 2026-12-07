use axum::Json;
use axum::body::Body;
use axum::extract::State;
use axum::http::{Request, StatusCode};
use axum::response::IntoResponse;
use serde::Deserialize;
use serde_json::json;

use crate::auth::{
    AUTH_PASS_KEY, AUTH_USER_KEY, extract_token, hash_password, sign_jwt, verify_jwt,
    verify_password,
};
use crate::state::AppState;

#[derive(Deserialize)]
pub struct InitReq {
    #[serde(default)]
    pub username: Option<String>,
    pub password: String,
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

pub async fn status(State(state): State<AppState>) -> impl IntoResponse {
    match state.storage.get_setting(AUTH_PASS_KEY) {
        Ok(v) => Json(json!({ "initialized": v.is_some_and(|s| !s.is_empty()) })).into_response(),
        Err(e) => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}

pub async fn init(State(state): State<AppState>, Json(req): Json<InitReq>) -> impl IntoResponse {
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
    let hash = match hash_password(&req.password) {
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
            match sign_jwt(&state.jwt_key, &username) {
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

pub async fn login(State(state): State<AppState>, Json(req): Json<LoginReq>) -> impl IntoResponse {
    if !state.login_limiter.check_allowed() {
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

    // Always verify Argon2id hash so timing does not enumerate usernames.
    let pass_ok = verify_password(&req.password, &stored);
    if !user_ok || !pass_ok {
        state.login_limiter.record_failure();
        return (
            StatusCode::UNAUTHORIZED,
            Json(json!({ "error": "用户名或密码错误" })),
        )
            .into_response();
    }
    state.login_limiter.reset();
    match sign_jwt(&state.jwt_key, &effective_user) {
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
    req: Request<Body>,
) -> impl IntoResponse {
    let Some(tok) = extract_token(&req) else {
        return (
            StatusCode::UNAUTHORIZED,
            Json(json!({ "error": "未授权" })),
        )
            .into_response();
    };
    if !verify_jwt(&tok, &state.jwt_key) {
        return (
            StatusCode::UNAUTHORIZED,
            Json(json!({ "error": "token 无效或已过期" })),
        )
            .into_response();
    }

    let bytes = match axum::body::to_bytes(req.into_body(), 64 * 1024).await {
        Ok(b) => b,
        Err(_) => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": "请求格式错误" })),
            )
                .into_response();
        }
    };
    let body: ChangePasswordReq = match serde_json::from_slice(&bytes) {
        Ok(b) => b,
        Err(_) => {
            return (
                StatusCode::BAD_REQUEST,
                Json(json!({ "error": "请求格式错误" })),
            )
                .into_response();
        }
    };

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
    if !verify_password(&body.old_password, &stored) {
        return (
            StatusCode::UNAUTHORIZED,
            Json(json!({ "error": "当前密码错误" })),
        )
            .into_response();
    }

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
        let new_hash = match hash_password(&body.new_password) {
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

    Json(json!({ "ok": true })).into_response()
}
