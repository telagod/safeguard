use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use base64::Engine;
use base64::engine::general_purpose::STANDARD;
use hmac::{Hmac, Mac};
use reqwest::Client;
use rustls::ClientConfig;
use rustls::pki_types::ServerName;
use serde_json::{Value, json};
use sha2::Sha256;
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::net::TcpStream;
use tokio_rustls::TlsConnector;

use crate::format::{escape_html, escape_markdown, truncate_telegram_html};
use crate::ssrf::{redact_error, validate_outbound_url};

type HmacSha256 = Hmac<Sha256>;

#[derive(Debug)]
pub struct SendFailure {
    pub message: String,
    pub permanent: bool,
}

pub fn build_no_redirect_client() -> Client {
    Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .timeout(Duration::from_secs(15))
        .build()
        .expect("notify reqwest client")
}

pub async fn send_channel_message(
    client: &Client,
    kind: &str,
    cfg: &Value,
    title: &str,
    markdown_body: &str,
    raw_json_payload: &Value,
) -> Result<(), SendFailure> {
    match kind {
        "dingtalk" => send_dingtalk(client, cfg, title, markdown_body).await,
        "feishu" => send_feishu(client, cfg, title, markdown_body).await,
        "wecom" => send_wecom(client, cfg, title, markdown_body).await,
        "telegram" => send_telegram(client, cfg, title, markdown_body).await,
        "webhook" => send_webhook(client, cfg, raw_json_payload).await,
        "email" => send_email_smtp(cfg, title, markdown_body).await,
        other => Err(SendFailure {
            message: format!("unsupported channel kind: {other}"),
            permanent: true,
        }),
    }
}

async fn post_json(
    client: &Client,
    url: &str,
    headers: Option<&Value>,
    body: &Value,
) -> Result<(), SendFailure> {
    let valid_url = validate_outbound_url(url)
        .await
        .map_err(|e| SendFailure {
            message: redact_error(&e),
            permanent: true,
        })?;

    let mut rb = client.post(valid_url).json(body);
    if let Some(hobj) = headers.and_then(|h| h.as_object()) {
        for (k, v) in hobj {
            if let Some(vs) = v.as_str() {
                rb = rb.header(k, vs);
            }
        }
    }

    let resp = rb.send().await.map_err(|e| SendFailure {
        message: redact_error(&e.to_string()),
        permanent: false,
    })?;
    let status = resp.status().as_u16();
    if resp.status().is_redirection() {
        return Err(SendFailure {
            message: format!("redirect blocked (HTTP {status})"),
            permanent: true,
        });
    }
    if !resp.status().is_success() {
        let text = resp.text().await.unwrap_or_default();
        let snippet: String = text.chars().take(160).collect();
        return Err(SendFailure {
            message: redact_error(&format!("HTTP {status}: {snippet}")),
            permanent: (400..500).contains(&status) && status != 429,
        });
    }
    Ok(())
}

async fn send_dingtalk(
    client: &Client,
    cfg: &Value,
    title: &str,
    body: &str,
) -> Result<(), SendFailure> {
    let base_url = cfg
        .get("webhook_url")
        .and_then(|v| v.as_str())
        .ok_or_else(|| SendFailure {
            message: "dingtalk missing webhook_url".into(),
            permanent: true,
        })?;
    let mut url = base_url.to_string();
    if let Some(secret) = cfg.get("secret").and_then(|v| v.as_str())
        && !secret.is_empty()
    {
        let ts_ms = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_millis();
        let to_sign = format!("{ts_ms}\n{secret}");
        let mut mac = HmacSha256::new_from_slice(secret.as_bytes()).map_err(|e| SendFailure {
            message: e.to_string(),
            permanent: true,
        })?;
        mac.update(to_sign.as_bytes());
        let sign = STANDARD.encode(mac.finalize().into_bytes());
        let sep = if url.contains('?') { '&' } else { '?' };
        url = format!("{url}{sep}timestamp={ts_ms}&sign={}", url_encode(&sign));
    }
    let safe_title = escape_markdown(title);
    let payload = json!({
        "msgtype": "markdown",
        "markdown": {
            "title": safe_title,
            "text": format!("### {safe_title}\n\n{body}")
        }
    });
    post_json(client, &url, None, &payload).await
}

async fn send_feishu(
    client: &Client,
    cfg: &Value,
    title: &str,
    body: &str,
) -> Result<(), SendFailure> {
    let url = cfg
        .get("webhook_url")
        .and_then(|v| v.as_str())
        .ok_or_else(|| SendFailure {
            message: "feishu missing webhook_url".into(),
            permanent: true,
        })?;
    let mut payload = serde_json::Map::new();
    payload.insert("msg_type".into(), json!("interactive"));
    payload.insert(
        "card".into(),
        json!({
            "header": { "title": { "tag": "plain_text", "content": escape_markdown(title) } },
            "elements": [{ "tag": "markdown", "content": body }]
        }),
    );
    if let Some(secret) = cfg.get("secret").and_then(|v| v.as_str())
        && !secret.is_empty()
    {
        let ts = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs();
        let key = format!("{ts}\n{secret}");
        let mac = HmacSha256::new_from_slice(key.as_bytes()).map_err(|e| SendFailure {
            message: e.to_string(),
            permanent: true,
        })?;
        let sign = STANDARD.encode(mac.finalize().into_bytes());
        payload.insert("timestamp".into(), json!(ts.to_string()));
        payload.insert("sign".into(), json!(sign));
    }
    post_json(client, url, None, &Value::Object(payload)).await
}

async fn send_wecom(
    client: &Client,
    cfg: &Value,
    title: &str,
    body: &str,
) -> Result<(), SendFailure> {
    let url = cfg
        .get("webhook_url")
        .and_then(|v| v.as_str())
        .ok_or_else(|| SendFailure {
            message: "wecom missing webhook_url".into(),
            permanent: true,
        })?;
    let safe_title = escape_markdown(title);
    let payload = json!({
        "msgtype": "markdown",
        "markdown": { "content": format!("**{safe_title}**\n{body}") }
    });
    post_json(client, url, None, &payload).await
}

async fn send_telegram(
    client: &Client,
    cfg: &Value,
    title: &str,
    body: &str,
) -> Result<(), SendFailure> {
    let token = cfg
        .get("bot_token")
        .and_then(|v| v.as_str())
        .ok_or_else(|| SendFailure {
            message: "telegram missing bot_token".into(),
            permanent: true,
        })?;
    let chat_id = cfg
        .get("chat_id")
        .and_then(|v| v.as_str())
        .ok_or_else(|| SendFailure {
            message: "telegram missing chat_id".into(),
            permanent: true,
        })?;
    let api_base = cfg
        .get("api_base")
        .and_then(|v| v.as_str())
        .unwrap_or("https://api.telegram.org")
        .trim_end_matches('/');
    let url = format!("{api_base}/bot{token}/sendMessage");
    let raw_html = format!("<b>{}</b>\n<pre>{}</pre>", escape_html(title), escape_html(body));
    let html = truncate_telegram_html(&raw_html, 3900);
    let payload = json!({
        "chat_id": chat_id,
        "text": html,
        "parse_mode": "HTML",
        "disable_web_page_preview": true
    });
    post_json(client, &url, None, &payload).await
}

async fn send_webhook(
    client: &Client,
    cfg: &Value,
    raw_json_payload: &Value,
) -> Result<(), SendFailure> {
    let url = cfg
        .get("webhook_url")
        .or_else(|| cfg.get("url"))
        .and_then(|v| v.as_str())
        .ok_or_else(|| SendFailure {
            message: "webhook missing webhook_url".into(),
            permanent: true,
        })?;
    post_json(client, url, cfg.get("headers"), raw_json_payload).await
}

async fn send_email_smtp(cfg: &Value, title: &str, body: &str) -> Result<(), SendFailure> {
    let host = cfg
        .get("smtp_host")
        .and_then(|v| v.as_str())
        .ok_or_else(|| SendFailure {
            message: "email missing smtp_host".into(),
            permanent: true,
        })?;
    let port = cfg.get("smtp_port").and_then(|v| v.as_u64()).unwrap_or(587) as u16;
    let user = cfg.get("smtp_user").and_then(|v| v.as_str()).unwrap_or("");
    let pass = cfg.get("smtp_pass").and_then(|v| v.as_str()).unwrap_or("");
    let from = cfg.get("from").and_then(|v| v.as_str()).unwrap_or(user);
    let to = cfg
        .get("to")
        .and_then(|v| v.as_str())
        .ok_or_else(|| SendFailure {
            message: "email missing recipient 'to'".into(),
            permanent: true,
        })?;
    let use_tls = cfg.get("starttls").and_then(|v| v.as_bool()).unwrap_or(true);

    if std::env::var("SAFEGUARD_NOTIFY_ALLOW_LOCAL").as_deref() != Ok("1")
        && let Ok(ip) = host.parse()
        && crate::ssrf::is_blocked_ip(ip)
    {
        return Err(SendFailure {
            message: format!("SSRF blocked SMTP host {ip}"),
            permanent: true,
        });
    }

    let stream = TcpStream::connect((host, port))
        .await
        .map_err(|e| SendFailure {
            message: format!("smtp connect {host}:{port}: {e}"),
            permanent: false,
        })?;

    let mut reader = BufReader::new(stream);
    smtp_expect(&mut reader, 220).await?;
    smtp_cmd(&mut reader, "EHLO safeguard.local\r\n", 250).await?;

    if use_tls {
        smtp_cmd(&mut reader, "STARTTLS\r\n", 220).await?;
        let mut root_store = rustls::RootCertStore::empty();
        root_store.extend(webpki_roots::TLS_SERVER_ROOTS.iter().cloned());
        let tls_cfg = ClientConfig::builder()
            .with_root_certificates(root_store)
            .with_no_client_auth();
        let connector = TlsConnector::from(Arc::new(tls_cfg));
        let domain = ServerName::try_from(host.to_string()).map_err(|e| SendFailure {
            message: format!("invalid smtp server name: {e}"),
            permanent: true,
        })?;
        let tls_stream = connector
            .connect(domain, reader.into_inner())
            .await
            .map_err(|e| SendFailure {
                message: format!("smtp STARTTLS failed: {e}"),
                permanent: false,
            })?;
        let mut tls_reader = BufReader::new(tls_stream);
        smtp_finish(&mut tls_reader, user, pass, from, to, title, body).await
    } else {
        smtp_finish(&mut reader, user, pass, from, to, title, body).await
    }
}

async fn smtp_finish<S: tokio::io::AsyncRead + tokio::io::AsyncWrite + Unpin>(
    io: &mut BufReader<S>,
    user: &str,
    pass: &str,
    from: &str,
    to: &str,
    title: &str,
    body: &str,
) -> Result<(), SendFailure> {
    if !user.is_empty() && !pass.is_empty() {
        smtp_cmd(io, "AUTH LOGIN\r\n", 334).await?;
        smtp_cmd(io, &format!("{}\r\n", STANDARD.encode(user)), 334).await?;
        smtp_cmd(io, &format!("{}\r\n", STANDARD.encode(pass)), 235).await?;
    }
    smtp_cmd(io, &format!("MAIL FROM:<{from}>\r\n"), 250).await?;
    smtp_cmd(io, &format!("RCPT TO:<{to}>\r\n"), 250).await?;
    smtp_cmd(io, "DATA\r\n", 354).await?;

    let msg = format!(
        "From: <{from}>\r\nTo: <{to}>\r\nSubject: {title}\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n{body}\r\n.\r\n"
    );
    smtp_cmd(io, &msg, 250).await?;
    let _ = io.get_mut().write_all(b"QUIT\r\n").await;
    Ok(())
}

async fn smtp_cmd<S: tokio::io::AsyncRead + tokio::io::AsyncWrite + Unpin>(
    io: &mut BufReader<S>,
    cmd: &str,
    expected_code: u16,
) -> Result<(), SendFailure> {
    io.get_mut()
        .write_all(cmd.as_bytes())
        .await
        .map_err(|e| SendFailure {
            message: format!("smtp write: {e}"),
            permanent: false,
        })?;
    smtp_expect(io, expected_code).await
}

async fn smtp_expect<S: tokio::io::AsyncRead + tokio::io::AsyncWrite + Unpin>(
    io: &mut BufReader<S>,
    expected_code: u16,
) -> Result<(), SendFailure> {
    let mut line = String::new();
    loop {
        line.clear();
        let n = io.read_line(&mut line).await.map_err(|e| SendFailure {
            message: format!("smtp read: {e}"),
            permanent: false,
        })?;
        if n == 0 {
            return Err(SendFailure {
                message: "smtp unexpected EOF".into(),
                permanent: false,
            });
        }
        let code: u16 = line.get(..3).and_then(|s| s.parse().ok()).unwrap_or(0);
        if line.as_bytes().get(3) == Some(&b'-') {
            continue;
        }
        if code == expected_code {
            return Ok(());
        }
        // 4xx = temporary (grey-listing), 5xx = permanent failure
        return Err(SendFailure {
            message: format!("smtp unexpected {code}: {}", line.trim()),
            permanent: code >= 500,
        });
    }
}

fn url_encode(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len());
    for b in raw.bytes() {
        match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                out.push(b as char);
            }
            other => out.push_str(&format!("%{other:02X}")),
        }
    }
    out
}
