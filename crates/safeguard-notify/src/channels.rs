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
use crate::ssrf::{SsrfSafeResolver, redact_error, resolve_and_validate_host, validate_outbound_url};

const SMTP_IO_TIMEOUT: Duration = Duration::from_secs(15);
const SMTP_MAX_LINE_BYTES: usize = 16 * 1024;

type HmacSha256 = Hmac<Sha256>;

#[derive(Debug)]
pub struct SendFailure {
    pub message: String,
    pub permanent: bool,
}

pub fn build_no_redirect_client() -> Client {
    Client::builder()
        .dns_resolver(Arc::new(SsrfSafeResolver))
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
        .or_else(|| cfg.get("url"))
        .and_then(|v| v.as_str())
        .filter(|s| !s.trim().is_empty())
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
        .or_else(|| cfg.get("url"))
        .and_then(|v| v.as_str())
        .filter(|s| !s.trim().is_empty())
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
        .or_else(|| cfg.get("url"))
        .and_then(|v| v.as_str())
        .filter(|s| !s.trim().is_empty())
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
    let port_u64 = cfg.get("smtp_port").and_then(|v| v.as_u64()).unwrap_or(587);
    if !(1..=65535).contains(&port_u64) {
        return Err(SendFailure {
            message: format!("invalid smtp_port: {port_u64}"),
            permanent: true,
        });
    }
    let port = port_u64 as u16;
    let user = cfg.get("smtp_user").and_then(|v| v.as_str()).unwrap_or("");
    let pass = cfg.get("smtp_pass").and_then(|v| v.as_str()).unwrap_or("");
    let from = sanitize_smtp_addr(cfg.get("from").and_then(|v| v.as_str()).unwrap_or(user))?;
    let to_raw = cfg
        .get("to")
        .and_then(|v| v.as_str())
        .ok_or_else(|| SendFailure {
            message: "email missing recipient 'to'".into(),
            permanent: true,
        })?;
    let to = sanitize_smtp_addr(to_raw)?;
    let use_tls = cfg.get("starttls").and_then(|v| v.as_bool()).unwrap_or(true);

    let addrs = resolve_and_validate_host(host, port)
        .await
        .map_err(|e| SendFailure {
            message: redact_error(&e),
            permanent: true,
        })?;

    let stream = tokio::time::timeout(SMTP_IO_TIMEOUT, TcpStream::connect(addrs.as_slice()))
        .await
        .map_err(|_| SendFailure {
            message: format!("smtp connect timeout ({host}:{port})"),
            permanent: false,
        })?
        .map_err(|e| SendFailure {
            message: redact_error(&format!("smtp connect {host}:{port}: {e}")),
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
        let tls_stream = tokio::time::timeout(
            SMTP_IO_TIMEOUT,
            connector.connect(domain, reader.into_inner()),
        )
        .await
        .map_err(|_| SendFailure {
            message: "smtp STARTTLS handshake timeout".into(),
            permanent: false,
        })?
        .map_err(|e| SendFailure {
            message: redact_error(&format!("smtp STARTTLS failed: {e}")),
            permanent: false,
        })?;
        let mut tls_reader = BufReader::new(tls_stream);
        // RFC 3207 requires re-issuing EHLO after STARTTLS
        smtp_cmd(&mut tls_reader, "EHLO safeguard.local\r\n", 250).await?;
        smtp_finish(&mut tls_reader, user, pass, &from, &to, title, body).await
    } else {
        smtp_finish(&mut reader, user, pass, &from, &to, title, body).await
    }
}

fn sanitize_smtp_addr(raw: &str) -> Result<String, SendFailure> {
    let trimmed = raw.trim();
    if trimmed.is_empty()
        || trimmed.contains(['\r', '\n', '<', '>', '\0'])
        || trimmed.len() > 254
    {
        return Err(SendFailure {
            message: "invalid SMTP address".into(),
            permanent: true,
        });
    }
    Ok(trimmed.to_string())
}

fn sanitize_smtp_header(raw: &str) -> String {
    raw.chars()
        .map(|c| if matches!(c, '\r' | '\n' | '\0') { ' ' } else { c })
        .collect::<String>()
        .trim()
        .to_string()
}

fn dot_stuff_smtp_body(body: &str) -> String {
    let normalized = body.replace("\r\n", "\n").replace('\r', "\n");
    let mut out = String::with_capacity(normalized.len() + 32);
    for (i, line) in normalized.split('\n').enumerate() {
        if i > 0 {
            out.push_str("\r\n");
        }
        if line.starts_with('.') {
            out.push('.');
        }
        out.push_str(line);
    }
    out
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

    let safe_title = sanitize_smtp_header(title);
    let safe_body = dot_stuff_smtp_body(body);
    let msg = format!(
        "From: <{from}>\r\nTo: <{to}>\r\nSubject: {safe_title}\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n{safe_body}\r\n.\r\n"
    );
    smtp_cmd(io, &msg, 250).await?;
    let _ = tokio::time::timeout(Duration::from_secs(3), io.get_mut().write_all(b"QUIT\r\n")).await;
    Ok(())
}

async fn smtp_cmd<S: tokio::io::AsyncRead + tokio::io::AsyncWrite + Unpin>(
    io: &mut BufReader<S>,
    cmd: &str,
    expected_code: u16,
) -> Result<(), SendFailure> {
    tokio::time::timeout(SMTP_IO_TIMEOUT, io.get_mut().write_all(cmd.as_bytes()))
        .await
        .map_err(|_| SendFailure {
            message: "smtp write timeout".into(),
            permanent: false,
        })?
        .map_err(|e| SendFailure {
            message: redact_error(&format!("smtp write: {e}")),
            permanent: false,
        })?;
    smtp_expect(io, expected_code).await
}

async fn smtp_expect<S: tokio::io::AsyncRead + tokio::io::AsyncWrite + Unpin>(
    io: &mut BufReader<S>,
    expected_code: u16,
) -> Result<(), SendFailure> {
    let mut buf = Vec::with_capacity(256);
    loop {
        buf.clear();
        let n = tokio::time::timeout(SMTP_IO_TIMEOUT, read_line_capped(io, &mut buf, SMTP_MAX_LINE_BYTES))
            .await
            .map_err(|_| SendFailure {
                message: "smtp read timeout".into(),
                permanent: false,
            })?
            .map_err(|e| SendFailure {
                message: redact_error(&format!("smtp read: {e}")),
                permanent: false,
            })?;
        if n == 0 {
            return Err(SendFailure {
                message: "smtp unexpected EOF".into(),
                permanent: false,
            });
        }
        let line = String::from_utf8_lossy(&buf);
        let code: u16 = line.get(..3).and_then(|s| s.parse().ok()).unwrap_or(0);
        if line.as_bytes().get(3) == Some(&b'-') {
            continue;
        }
        if code == expected_code {
            return Ok(());
        }
        // 4xx = temporary (grey-listing), 5xx = permanent failure
        return Err(SendFailure {
            message: redact_error(&format!("smtp unexpected {code}: {}", line.trim())),
            permanent: code >= 500,
        });
    }
}

async fn read_line_capped<S: tokio::io::AsyncRead + Unpin>(
    io: &mut BufReader<S>,
    out: &mut Vec<u8>,
    max_bytes: usize,
) -> std::io::Result<usize> {
    let mut total = 0usize;
    loop {
        let avail = io.fill_buf().await?;
        if avail.is_empty() {
            return Ok(total);
        }
        let (take, done) = match avail.iter().position(|&b| b == b'\n') {
            Some(pos) => (pos + 1, true),
            None => (avail.len(), false),
        };
        if total + take > max_bytes {
            return Err(std::io::Error::new(
                std::io::ErrorKind::InvalidData,
                "smtp response line exceeded cap",
            ));
        }
        out.extend_from_slice(&avail[..take]);
        io.consume(take);
        total += take;
        if done {
            return Ok(total);
        }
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
