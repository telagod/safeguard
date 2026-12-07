use axum::Json;
use axum::body::Body;
use axum::extract::State;
use axum::http::{Request, StatusCode};
use axum::response::IntoResponse;
use serde::Deserialize;
use serde_json::json;

use crate::auth::{
    AUTH_PASS_KEY, extract_token, hash_password, sign_jwt, verify_jwt, verify_password,
};
use crate::state::AppState;

#[derive(Deserialize)]
pub struct InitReq {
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
    pub new_password: String,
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
        Ok(true) => match sign_jwt(&state.jwt_key) {
            Ok(tok) => Json(json!({ "token": tok })).into_response(),
            Err(e) => (
                StatusCode::INTERNAL_SERVER_ERROR,
                Json(json!({ "error": e })),
            )
                .into_response(),
        },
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
    if let Some(u) = req.username.as_deref()
        && u != "SAFEGUARD"
        && u != "ARTEX"
    {
        state.login_limiter.record_failure();
        return (
            StatusCode::UNAUTHORIZED,
            Json(json!({ "error": "用户名或密码错误" })),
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
    if !verify_password(&req.password, &stored) {
        state.login_limiter.record_failure();
        return (
            StatusCode::UNAUTHORIZED,
            Json(json!({ "error": "用户名或密码错误" })),
        )
            .into_response();
    }
    state.login_limiter.reset();
    match sign_jwt(&state.jwt_key) {
        Ok(tok) => Json(json!({ "token": tok })).into_response(),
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
    if body.new_password.chars().count() < 8 {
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
    match state.storage.set_setting(AUTH_PASS_KEY, &new_hash) {
        Ok(()) => Json(json!({ "ok": true })).into_response(),
        Err(e) => (
            StatusCode::INTERNAL_SERVER_ERROR,
            Json(json!({ "error": e.to_string() })),
        )
            .into_response(),
    }
}
