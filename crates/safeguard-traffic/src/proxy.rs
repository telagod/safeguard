use std::collections::{HashMap, HashSet};
use std::net::{IpAddr, SocketAddr};
use std::path::PathBuf;
use std::pin::Pin;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::task::{Context, Poll};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use arc_swap::ArcSwap;
use bytes::Bytes;
use http::{HeaderMap, HeaderName, HeaderValue, Method, Request, Response, StatusCode};
use http_body_util::{BodyExt, Full, Limited};
use hyper::body::Incoming;
use hyper::server::conn::http1;
use hyper::service::service_fn;
use hyper_util::rt::TokioIo;
use reqwest::Client;
use safeguard_storage::Storage;
use safeguard_storage::traffic::CapturedTraffic;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt, ReadBuf};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::{Semaphore, mpsc, watch};
use tokio::task::JoinHandle;
use tokio_rustls::TlsAcceptor;
use tracing::{debug, warn};

use crate::ca::CertAuthority;

const CAPTURE_CHANNEL_CAP: usize = 512;
const MAX_CAPTURE_BODY_BYTES: usize = 4 * 1024 * 1024;
const MAX_PROXY_BODY_BYTES: usize = 16 * 1024 * 1024;
const MAX_CONCURRENT_CONNS: usize = 256;
const MAX_FAILED_MITM_HOSTS: usize = 128;
const FAILED_MITM_TTL: Duration = Duration::from_secs(600);
const BATCH_WRITE_SIZE: usize = 64;
const UPSTREAM_PROXY_BREAKER_MS: u64 = 5 * 60 * 1000;
const UPSTREAM_WARN_INTERVAL_MS: u64 = 30 * 1000;

fn now_epoch_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

pub fn redact_proxy_secrets(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len());
    let mut rest = raw;
    while let Some(scheme_pos) = rest.find("://") {
        let split_at = scheme_pos + 3;
        out.push_str(&rest[..split_at]);
        rest = &rest[split_at..];
        let auth_end = rest
            .find(|c: char| {
                c == '/'
                    || c == '?'
                    || c == '#'
                    || c.is_whitespace()
                    || c == ')'
                    || c == ']'
                    || c == '"'
            })
            .unwrap_or(rest.len());
        let authority = &rest[..auth_end];
        if let Some(at_pos) = authority.rfind('@') {
            out.push_str("***@");
            out.push_str(&authority[at_pos + 1..]);
        } else {
            out.push_str(authority);
        }
        rest = &rest[auth_end..];
    }
    out.push_str(rest);
    out
}

struct UpstreamState {
    configured: ArcSwap<Client>,
    direct: Client,
    has_proxy: AtomicBool,
    breaker_until_ms: AtomicU64,
    fallback_count: AtomicU64,
    last_warn_ms: AtomicU64,
}

impl UpstreamState {
    fn new(configured: Client, direct: Client, has_proxy: bool) -> Self {
        Self {
            configured: ArcSwap::from_pointee(configured),
            direct,
            has_proxy: AtomicBool::new(has_proxy),
            breaker_until_ms: AtomicU64::new(0),
            fallback_count: AtomicU64::new(0),
            last_warn_ms: AtomicU64::new(0),
        }
    }

    fn should_use_proxy(&self) -> bool {
        self.has_proxy.load(Ordering::Acquire)
            && now_epoch_ms() >= self.breaker_until_ms.load(Ordering::Acquire)
    }

    fn is_fallback_active(&self) -> bool {
        self.has_proxy.load(Ordering::Acquire)
            && now_epoch_ms() < self.breaker_until_ms.load(Ordering::Acquire)
    }

    fn trip_breaker(&self) -> u64 {
        let until = now_epoch_ms().saturating_add(UPSTREAM_PROXY_BREAKER_MS);
        self.breaker_until_ms.store(until, Ordering::Release);
        self.fallback_count.fetch_add(1, Ordering::Relaxed) + 1
    }

    fn should_log_warn(&self) -> bool {
        let now = now_epoch_ms();
        let prev = self.last_warn_ms.load(Ordering::Acquire);
        if now.saturating_sub(prev) < UPSTREAM_WARN_INTERVAL_MS {
            return false;
        }
        self.last_warn_ms
            .compare_exchange(prev, now, Ordering::AcqRel, Ordering::Acquire)
            .is_ok()
    }
}

pub struct TrafficProxyHandle {
    pub listen_addr: SocketAddr,
    pub ca_pem_path: PathBuf,
    upstream: Arc<UpstreamState>,
    capture_enabled: Arc<AtomicBool>,
    dropped_captures: Arc<AtomicU64>,
    shutdown_tx: watch::Sender<bool>,
    accept_handle: Mutex<Option<JoinHandle<()>>>,
    writer_handle: Mutex<Option<JoinHandle<()>>>,
}

impl TrafficProxyHandle {
    pub fn shutdown(&self) {
        let _ = self.shutdown_tx.send(true);
    }

    pub async fn shutdown_and_flush(&self) {
        let _ = self.shutdown_tx.send(true);
        let ah = self
            .accept_handle
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .take();
        if let Some(h) = ah {
            let _ = tokio::time::timeout(Duration::from_secs(2), h).await;
        }
        let wh = self
            .writer_handle
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .take();
        if let Some(h) = wh {
            let _ = tokio::time::timeout(Duration::from_secs(5), h).await;
        }
    }

    pub fn dropped_captures(&self) -> u64 {
        self.dropped_captures.load(Ordering::Relaxed)
    }

    pub fn upstream_proxy_fallback_active(&self) -> bool {
        self.upstream.is_fallback_active()
    }

    pub fn upstream_proxy_fallbacks(&self) -> u64 {
        self.upstream.fallback_count.load(Ordering::Relaxed)
    }

    pub fn set_upstream_proxy(&self, proxy: Option<&str>) -> Result<(), String> {
        let clean = match proxy {
            Some(raw) => validate_proxy_url(raw)?,
            None => None,
        };
        let client = build_upstream_client(clean.as_deref())?;
        self.upstream.configured.store(Arc::new(client));
        self.upstream.has_proxy.store(clean.is_some(), Ordering::Release);
        self.upstream.breaker_until_ms.store(0, Ordering::Release);
        Ok(())
    }

    pub fn set_capture_enabled(&self, enabled: bool) {
        self.capture_enabled.store(enabled, Ordering::Relaxed);
    }

    pub fn capture_enabled(&self) -> bool {
        self.capture_enabled.load(Ordering::Relaxed)
    }
}

pub fn validate_proxy_url(raw: &str) -> Result<Option<String>, String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Ok(None);
    }
    let lower = trimmed.to_ascii_lowercase();
    if !lower.starts_with("http://")
        && !lower.starts_with("https://")
        && !lower.starts_with("socks5://")
        && !lower.starts_with("socks5h://")
    {
        return Err("代理地址必须以 http://、https://、socks5:// 或 socks5h:// 开头".into());
    }
    reqwest::Proxy::all(trimmed).map_err(|e| format!("无效代理地址: {e}"))?;
    Ok(Some(trimmed.to_string()))
}

pub fn build_upstream_client(global_proxy: Option<&str>) -> Result<Client, String> {
    let verify_tls = std::env::var("SAFEGUARD_PROXY_VERIFY_TLS").as_deref() == Ok("1");
    let mut builder = Client::builder()
        .danger_accept_invalid_certs(!verify_tls)
        .redirect(reqwest::redirect::Policy::none())
        .timeout(Duration::from_secs(60));
    if let Some(p) = global_proxy.map(str::trim).filter(|s| !s.is_empty()) {
        let proxy = reqwest::Proxy::all(p).map_err(|e| format!("upstream proxy: {e}"))?;
        builder = builder.proxy(proxy);
    } else {
        builder = builder.no_proxy();
    }
    builder.build().map_err(|e| format!("upstream client: {e}"))
}

struct ProxyFilterState {
    bypass_hosts: Vec<String>,
    failed_mitm: Mutex<HashMap<String, Instant>>,
    auth_token: Option<String>,
}

fn should_bypass(state: &ProxyFilterState, host: &str, authority: &str) -> bool {
    let h_lower = host.trim().to_ascii_lowercase();
    let a_lower = authority.trim().to_ascii_lowercase();
    {
        let mut failed = state
            .failed_mitm
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        if let Some(&ts) = failed.get(&h_lower) {
            if ts.elapsed() < FAILED_MITM_TTL {
                return true;
            }
            failed.remove(&h_lower);
        }
    }
    for pat in &state.bypass_hosts {
        let p = pat.trim().to_ascii_lowercase();
        if p.is_empty() {
            continue;
        }
        if p == "*" || p == h_lower || p == a_lower {
            return true;
        }
        if let Some(suffix) = p.strip_prefix("*.") {
            if h_lower == suffix || h_lower.ends_with(&format!(".{suffix}")) {
                return true;
            }
        } else if let Some(suffix) = p.strip_prefix('.')
            && (h_lower == suffix || h_lower.ends_with(&p))
        {
            return true;
        }
    }
    false
}

fn record_failed_mitm(state: &ProxyFilterState, host: &str) {
    let mut failed = state
        .failed_mitm
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    let now = Instant::now();
    failed.retain(|_, ts| now.saturating_duration_since(*ts) < FAILED_MITM_TTL);
    if failed.len() >= MAX_FAILED_MITM_HOSTS
        && let Some(oldest_key) = failed
            .iter()
            .min_by_key(|(_, ts)| *ts)
            .map(|(k, _)| k.clone())
    {
        failed.remove(&oldest_key);
    }
    failed.insert(host.to_ascii_lowercase(), now);
}

struct PrefixedIo<T> {
    prefix: Vec<u8>,
    pos: usize,
    inner: T,
}

impl<T> PrefixedIo<T> {
    fn new(inner: T, prefix: Vec<u8>) -> Self {
        Self {
            prefix,
            pos: 0,
            inner,
        }
    }
}

impl<T: AsyncRead + Unpin> AsyncRead for PrefixedIo<T> {
    fn poll_read(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        buf: &mut ReadBuf<'_>,
    ) -> Poll<std::io::Result<()>> {
        if self.pos < self.prefix.len() {
            let avail = self.prefix.len() - self.pos;
            let take = avail.min(buf.remaining());
            buf.put_slice(&self.prefix[self.pos..self.pos + take]);
            self.pos += take;
            return Poll::Ready(Ok(()));
        }
        Pin::new(&mut self.inner).poll_read(cx, buf)
    }
}

impl<T: AsyncWrite + Unpin> AsyncWrite for PrefixedIo<T> {
    fn poll_write(
        mut self: Pin<&mut Self>,
        cx: &mut Context<'_>,
        data: &[u8],
    ) -> Poll<std::io::Result<usize>> {
        Pin::new(&mut self.inner).poll_write(cx, data)
    }

    fn poll_flush(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<std::io::Result<()>> {
        Pin::new(&mut self.inner).poll_flush(cx)
    }

    fn poll_shutdown(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<std::io::Result<()>> {
        Pin::new(&mut self.inner).poll_shutdown(cx)
    }
}

pub async fn start_proxy(
    bind_addr: &str,
    ca_dir: PathBuf,
    storage: Arc<Storage>,
) -> Result<TrafficProxyHandle, String> {
    let bypass_hosts = std::env::var("SAFEGUARD_PROXY_BYPASS")
        .unwrap_or_default()
        .split(',')
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string)
        .collect();
    start_proxy_with_bypass(bind_addr, ca_dir, storage, bypass_hosts).await
}

pub async fn start_proxy_with_bypass(
    bind_addr: &str,
    ca_dir: PathBuf,
    storage: Arc<Storage>,
    bypass_hosts: Vec<String>,
) -> Result<TrafficProxyHandle, String> {
    let ca = Arc::new(CertAuthority::load_or_create(&ca_dir)?);
    let ca_pem_path = ca.ca_pem_path().to_path_buf();
    let auth_token = std::env::var("SAFEGUARD_PROXY_TOKEN")
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let filter = Arc::new(ProxyFilterState {
        bypass_hosts,
        failed_mitm: Mutex::new(HashMap::new()),
        auth_token,
    });

    let listener = TcpListener::bind(bind_addr)
        .await
        .map_err(|e| format!("bind traffic proxy {bind_addr}: {e}"))?;
    let listen_addr = listener
        .local_addr()
        .map_err(|e| format!("local_addr: {e}"))?;
    if !listen_addr.ip().is_loopback() && filter.auth_token.is_none() {
        warn!(
            addr = %listen_addr,
            "traffic proxy bound to non-loopback address without SAFEGUARD_PROXY_TOKEN"
        );
    }

    let direct_client = build_upstream_client(None)?;
    let configured_client = build_upstream_client(None)?;
    let upstream = Arc::new(UpstreamState::new(configured_client, direct_client, false));
    let capture_enabled = Arc::new(AtomicBool::new(true));
    let dropped_captures = Arc::new(AtomicU64::new(0));
    let conn_sem = Arc::new(Semaphore::new(MAX_CONCURRENT_CONNS));

    let (tx, rx) = mpsc::channel::<CapturedTraffic>(CAPTURE_CHANNEL_CAP);
    let (shutdown_tx, mut shutdown_rx) = watch::channel(false);

    // Background storage batcher + quota pruner
    let st_bg = storage.clone();
    let writer_handle = tokio::spawn(async move {
        run_capture_writer(st_bg, rx).await;
    });

    let storage_loop = storage.clone();
    let upstream_loop = upstream.clone();
    let cap_loop = capture_enabled.clone();
    let drop_loop = dropped_captures.clone();
    let accept_handle = tokio::spawn(async move {
        loop {
            tokio::select! {
                _ = shutdown_rx.changed() => {
                    if *shutdown_rx.borrow() {
                        break;
                    }
                }
                accept_res = listener.accept() => {
                    match accept_res {
                        Ok((stream, _)) => {
                            let Ok(permit) = conn_sem.clone().try_acquire_owned() else {
                                warn!("traffic proxy connection limit reached; rejecting connection");
                                drop(stream);
                                continue;
                            };
                            let ca_c = ca.clone();
                            let up_c = upstream_loop.clone();
                            let cap_c = cap_loop.clone();
                            let tx_c = tx.clone();
                            let flt_c = filter.clone();
                            let st_c = storage_loop.clone();
                            let dr_c = drop_loop.clone();
                            tokio::spawn(async move {
                                let _permit = permit;
                                if let Err(e) = serve_connection(stream, ca_c, flt_c, st_c, up_c, cap_c, tx_c, dr_c).await {
                                    debug!("proxy conn closed: {e}");
                                }
                            });
                        }
                        Err(e) => {
                            warn!("proxy accept error: {e}");
                            tokio::time::sleep(Duration::from_millis(50)).await;
                        }
                    }
                }
            }
        }
    });

    Ok(TrafficProxyHandle {
        listen_addr,
        ca_pem_path,
        upstream,
        capture_enabled,
        dropped_captures,
        shutdown_tx,
        accept_handle: Mutex::new(Some(accept_handle)),
        writer_handle: Mutex::new(Some(writer_handle)),
    })
}

async fn run_capture_writer(storage: Arc<Storage>, mut rx: mpsc::Receiver<CapturedTraffic>) {
    let mut batch = Vec::with_capacity(BATCH_WRITE_SIZE);
    let mut writes_since_prune = 0usize;

    loop {
        let first = rx.recv().await;
        let Some(item) = first else {
            break;
        };
        batch.push(item);
        while batch.len() < BATCH_WRITE_SIZE {
            match rx.try_recv() {
                Ok(more) => batch.push(more),
                Err(_) => break,
            }
        }
        let st = storage.clone();
        let to_insert = std::mem::take(&mut batch);
        let n = to_insert.len();
        let _ = tokio::task::spawn_blocking(move || {
            let _ = st.insert_traffic_batch(&to_insert);
        })
        .await;

        writes_since_prune += n;
        if writes_since_prune >= 64 {
            writes_since_prune = 0;
            let st_prune = storage.clone();
            let _ = tokio::task::spawn_blocking(move || {
                let _ = st_prune.prune_traffic_to_quota(None);
            })
            .await;
        }
    }
}

#[allow(clippy::too_many_arguments)]
async fn serve_connection(
    stream: TcpStream,
    ca: Arc<CertAuthority>,
    filter: Arc<ProxyFilterState>,
    storage: Arc<Storage>,
    upstream: Arc<UpstreamState>,
    capture_enabled: Arc<AtomicBool>,
    tx: mpsc::Sender<CapturedTraffic>,
    dropped: Arc<AtomicU64>,
) -> Result<(), String> {
    let io = TokioIo::new(stream);
    let svc = service_fn(move |req: Request<Incoming>| {
        let ca_c = ca.clone();
        let flt_c = filter.clone();
        let st_c = storage.clone();
        let up_c = upstream.clone();
        let cap_c = capture_enabled.clone();
        let tx_c = tx.clone();
        let dr_c = dropped.clone();
        async move {
            if let Some(ref expected) = flt_c.auth_token
                && !verify_proxy_auth(req.headers(), expected)
            {
                return Ok(text_response(
                    StatusCode::PROXY_AUTHENTICATION_REQUIRED,
                    "Proxy authentication required",
                ));
            }
            if req.method() == Method::CONNECT {
                handle_connect(req, ca_c, flt_c, st_c, up_c, cap_c, tx_c, dr_c).await
            } else {
                handle_http(req, "http", None, st_c, up_c, cap_c, tx_c, dr_c).await
            }
        }
    });

    http1::Builder::new()
        .timer(hyper_util::rt::TokioTimer::new())
        .header_read_timeout(Duration::from_secs(30))
        .preserve_header_case(true)
        .title_case_headers(true)
        .serve_connection(io, svc)
        .with_upgrades()
        .await
        .map_err(|e| e.to_string())
}

fn verify_proxy_auth(headers: &HeaderMap, expected: &str) -> bool {
    let Some(raw) = headers
        .get(http::header::PROXY_AUTHORIZATION)
        .and_then(|v| v.to_str().ok())
    else {
        return false;
    };
    if let Some(tok) = raw.strip_prefix("Bearer ") {
        return tok.trim() == expected;
    }
    if let Some(b64) = raw.strip_prefix("Basic ") {
        use base64::Engine;
        if let Ok(dec) = base64::engine::general_purpose::STANDARD.decode(b64.trim())
            && let Ok(s) = std::str::from_utf8(&dec)
        {
            let pass = s.split_once(':').map(|(_, p)| p).unwrap_or(s);
            return pass == expected || s == expected;
        }
    }
    false
}

fn text_response(status: StatusCode, body: impl Into<Bytes>) -> Response<Full<Bytes>> {
    Response::builder()
        .status(status)
        .body(Full::new(body.into()))
        .unwrap_or_else(|_| Response::new(Full::new(Bytes::new())))
}

async fn resolve_target_ips(host: &str, port: u16) -> Vec<IpAddr> {
    let clean = host.trim().trim_matches(|c| c == '[' || c == ']');
    if let Some(ip) = safeguard_core::scope::parse_ip_flexible(clean) {
        return vec![ip];
    }
    match tokio::time::timeout(Duration::from_secs(3), tokio::net::lookup_host((clean, port))).await
    {
        Ok(Ok(iter)) => iter.map(|sa| sa.ip()).collect(),
        _ => Vec::new(),
    }
}

fn parse_connect_authority(raw: &str) -> Option<(String, u16, String)> {
    let trimmed = raw.trim();
    let without_user = trimmed
        .rsplit_once('@')
        .map(|(_, after)| after)
        .unwrap_or(trimmed);
    if let Some(rest) = without_user.strip_prefix('[') {
        let (ip, after) = rest.split_once(']')?;
        let port = after
            .strip_prefix(':')
            .and_then(|p| p.parse::<u16>().ok())
            .unwrap_or(443);
        if ip.is_empty() || port == 0 {
            return None;
        }
        Some((ip.to_string(), port, format!("[{ip}]:{port}")))
    } else {
        let (host, port_str) = without_user.rsplit_once(':')?;
        let port = port_str.parse::<u16>().ok()?;
        if host.is_empty() || port == 0 {
            return None;
        }
        Some((host.to_string(), port, format!("{host}:{port}")))
    }
}

#[allow(clippy::too_many_arguments)]
async fn handle_connect(
    req: Request<Incoming>,
    ca: Arc<CertAuthority>,
    filter: Arc<ProxyFilterState>,
    storage: Arc<Storage>,
    upstream: Arc<UpstreamState>,
    capture_enabled: Arc<AtomicBool>,
    tx: mpsc::Sender<CapturedTraffic>,
    dropped: Arc<AtomicU64>,
) -> Result<Response<Full<Bytes>>, hyper::Error> {
    let raw_authority = req
        .uri()
        .authority()
        .map(|a| a.as_str())
        .unwrap_or_default();
    let Some((host, port, authority)) = parse_connect_authority(raw_authority) else {
        return Ok(text_response(StatusCode::BAD_REQUEST, "Invalid CONNECT authority"));
    };

    let resolved_ips = resolve_target_ips(&host, port).await;
    if let Some(hit) = storage
        .blacklist_index()
        .check_host_and_ips(&host, &resolved_ips, None)
    {
        return Ok(text_response(
            StatusCode::FORBIDDEN,
            format!(
                "Blocked by Safeguard Asset Blacklist ({}): {}",
                hit.name, hit.pattern
            ),
        ));
    }

    if should_bypass(&filter, &host, &authority) {
        tokio::spawn(async move {
            let Ok(upgraded) = hyper::upgrade::on(req).await else {
                return;
            };
            let mut io = TokioIo::new(upgraded);
            if let Ok(Ok(mut up)) =
                tokio::time::timeout(Duration::from_secs(15), TcpStream::connect(&authority)).await
            {
                let _ = tokio::io::copy_bidirectional(&mut io, &mut up).await;
            }
        });
        return Ok(text_response(StatusCode::OK, Bytes::new()));
    }

    let tls_cfg_res = ca.server_config_for(&host);

    tokio::spawn(async move {
        let Ok(upgraded) = hyper::upgrade::on(req).await else {
            return;
        };
        let mut io = TokioIo::new(upgraded);
        let mut peek_buf = [0u8; 512];
        let n = match tokio::time::timeout(Duration::from_secs(5), io.read(&mut peek_buf)).await {
            Ok(Ok(n)) if n > 0 => n,
            _ => return,
        };

        // Sniff non-TLS protocol bytes (e.g. raw TCP/SSH/Redis/SOCKS) -> direct passthrough
        if peek_buf[0] != 0x16 {
            if let Ok(Ok(mut up)) =
                tokio::time::timeout(Duration::from_secs(15), TcpStream::connect(&authority)).await
                && up.write_all(&peek_buf[..n]).await.is_ok()
            {
                let _ = tokio::io::copy_bidirectional(&mut io, &mut up).await;
            }
            return;
        }

        let Ok(tls_cfg) = tls_cfg_res else {
            if let Ok(Ok(mut up)) =
                tokio::time::timeout(Duration::from_secs(15), TcpStream::connect(&authority)).await
                && up.write_all(&peek_buf[..n]).await.is_ok()
            {
                let _ = tokio::io::copy_bidirectional(&mut io, &mut up).await;
            }
            return;
        };

        let prefixed = PrefixedIo::new(io, peek_buf[..n].to_vec());
        let acceptor = TlsAcceptor::from(tls_cfg);
        let tls_stream = match tokio::time::timeout(Duration::from_secs(10), acceptor.accept(prefixed)).await {
            Ok(Ok(s)) => s,
            Ok(Err(e)) => {
                debug!("tls mitm handshake failed for {host}: {e}; recording temporary bypass");
                record_failed_mitm(&filter, &host);
                return;
            }
            Err(_) => {
                debug!("tls mitm handshake timed out for {host}");
                return;
            }
        };
        let tls_io = TokioIo::new(tls_stream);
        let auth_clone = authority.clone();
        let st_inner = storage.clone();
        let svc = service_fn(move |inner_req: Request<Incoming>| {
            handle_http(
                inner_req,
                "https",
                Some(auth_clone.clone()),
                st_inner.clone(),
                upstream.clone(),
                capture_enabled.clone(),
                tx.clone(),
                dropped.clone(),
            )
        });
        let _ = http1::Builder::new()
            .timer(hyper_util::rt::TokioTimer::new())
            .header_read_timeout(Duration::from_secs(30))
            .serve_connection(tls_io, svc)
            .await;
    });

    Ok(text_response(StatusCode::OK, Bytes::new()))
}

fn is_upstream_proxy_error(err: &reqwest::Error) -> bool {
    let detail = format!("{err:?} {err}").to_ascii_lowercase();
    detail.contains("407")
        || detail.contains("proxy authentication")
        || detail.contains("tunnel")
        || detail.contains("proxy")
}

async fn send_upstream_once(
    client: &Client,
    req_method: reqwest::Method,
    full_url: &str,
    req_headers: &HeaderMap,
    req_conn_hops: &HashSet<String>,
    body_bytes: &Bytes,
) -> Result<reqwest::Response, reqwest::Error> {
    let mut rb = client.request(req_method, full_url);
    for (k, v) in req_headers {
        let kl = k.as_str().to_ascii_lowercase();
        if is_hop_header(&kl) || req_conn_hops.contains(&kl) || k == http::header::HOST {
            continue;
        }
        rb = rb.header(k.as_str(), v.as_bytes());
    }
    if !body_bytes.is_empty() {
        rb = rb.body(body_bytes.clone());
    }
    rb.send().await
}

#[allow(clippy::too_many_arguments)]
async fn handle_http(
    req: Request<Incoming>,
    scheme: &str,
    default_authority: Option<String>,
    storage: Arc<Storage>,
    upstream: Arc<UpstreamState>,
    capture_enabled: Arc<AtomicBool>,
    tx: mpsc::Sender<CapturedTraffic>,
    dropped: Arc<AtomicU64>,
) -> Result<Response<Full<Bytes>>, hyper::Error> {
    let method = req.method().clone();
    let uri = req.uri().clone();
    let req_headers = req.headers().clone();

    let host_header = req_headers
        .get(http::header::HOST)
        .and_then(|h| h.to_str().ok())
        .map(str::to_string);

    // Inside a CONNECT TLS tunnel (`default_authority` is Some), strictly bind target authority & scheme
    // to the CONNECT tunnel so inner requests cannot hijack host or downgrade https -> http.
    let full_url = if let Some(pinned_auth) = default_authority {
        let pq = uri
            .path_and_query()
            .map(|p| p.as_str())
            .unwrap_or("/");
        format!("{scheme}://{pinned_auth}{pq}")
    } else if uri.scheme().is_some() {
        uri.to_string()
    } else {
        let Some(auth) = uri
            .authority()
            .map(|a| a.as_str().to_string())
            .or(host_header)
            .filter(|a| !a.trim().is_empty())
        else {
            return Ok(text_response(StatusCode::BAD_REQUEST, "Missing Host header"));
        };
        let pq = uri
            .path_and_query()
            .map(|p| p.as_str())
            .unwrap_or("/");
        format!("{scheme}://{auth}{pq}")
    };

    let parsed_url = match reqwest::Url::parse(&full_url) {
        Ok(u) if matches!(u.scheme(), "http" | "https") => u,
        _ => return Ok(text_response(StatusCode::BAD_REQUEST, "Invalid target URL")),
    };
    let host = parsed_url.host_str().unwrap_or_default().to_string();
    let port = parsed_url.port_or_known_default().unwrap_or(80);
    let resolved_ips = resolve_target_ips(&host, port).await;

    if let Some(hit) = storage
        .blacklist_index()
        .check_host_and_ips(&host, &resolved_ips, Some(&full_url))
    {
        return Ok(text_response(
            StatusCode::FORBIDDEN,
            format!(
                "Blocked by Safeguard Asset Blacklist ({}): {}",
                hit.name, hit.pattern
            ),
        ));
    }

    let req_head = format_headers(&req_headers);
    let body_bytes = match Limited::new(req.into_body(), MAX_PROXY_BODY_BYTES)
        .collect()
        .await
    {
        Ok(c) => c.to_bytes(),
        Err(e) => {
            let msg = e.to_string();
            let status = if msg.contains("length limit exceeded") {
                StatusCode::PAYLOAD_TOO_LARGE
            } else {
                StatusCode::BAD_REQUEST
            };
            return Ok(text_response(status, "Invalid or oversized request body"));
        }
    };

    let req_method = reqwest::Method::from_bytes(method.as_str().as_bytes())
        .unwrap_or(reqwest::Method::GET);
    let req_conn_hops = parse_connection_hop_headers(&req_headers);

    let send_res = if upstream.should_use_proxy() {
        let proxy_client = upstream.configured.load_full();
        match send_upstream_once(
            &proxy_client,
            req_method.clone(),
            &full_url,
            &req_headers,
            &req_conn_hops,
            &body_bytes,
        )
        .await
        {
            Ok(r) if r.status() == reqwest::StatusCode::PROXY_AUTHENTICATION_REQUIRED => {
                let fallbacks = upstream.trip_breaker();
                if upstream.should_log_warn() {
                    warn!(
                        target_host = %host,
                        scheme = %scheme,
                        fallbacks,
                        breaker_secs = UPSTREAM_PROXY_BREAKER_MS / 1000,
                        "configured global_proxy returned HTTP 407 Proxy Authentication Required; tripping circuit-breaker and falling back to direct egress"
                    );
                }
                send_upstream_once(
                    &upstream.direct,
                    req_method,
                    &full_url,
                    &req_headers,
                    &req_conn_hops,
                    &body_bytes,
                )
                .await
            }
            Ok(r) => Ok(r),
            Err(e) if is_upstream_proxy_error(&e) || e.is_connect() => {
                let proxy_err_flagged = is_upstream_proxy_error(&e);
                let redacted = redact_proxy_secrets(&e.to_string());
                let direct_res = send_upstream_once(
                    &upstream.direct,
                    req_method,
                    &full_url,
                    &req_headers,
                    &req_conn_hops,
                    &body_bytes,
                )
                .await;
                if proxy_err_flagged || direct_res.is_ok() {
                    let fallbacks = upstream.trip_breaker();
                    if upstream.should_log_warn() {
                        warn!(
                            target_host = %host,
                            scheme = %scheme,
                            fallbacks,
                            breaker_secs = UPSTREAM_PROXY_BREAKER_MS / 1000,
                            error = %redacted,
                            "configured global_proxy upstream request failed; tripping circuit-breaker and falling back to direct egress"
                        );
                    }
                }
                direct_res
            }
            Err(e) => Err(e),
        }
    } else {
        send_upstream_once(
            &upstream.direct,
            req_method,
            &full_url,
            &req_headers,
            &req_conn_hops,
            &body_bytes,
        )
        .await
    };

    let mut resp = match send_res {
        Ok(r) => r,
        Err(e) => {
            let redacted = redact_proxy_secrets(&e.to_string());
            if upstream.should_log_warn() {
                warn!(
                    target_host = %host,
                    scheme = %scheme,
                    error = %redacted,
                    "proxy upstream request failed"
                );
            } else {
                debug!(target_host = %host, error = %redacted, "proxy upstream request failed");
            }
            return Ok(text_response(
                StatusCode::BAD_GATEWAY,
                format!("proxy upstream request failed: {redacted}"),
            ));
        }
    };

    let status = StatusCode::from_u16(resp.status().as_u16()).unwrap_or(StatusCode::BAD_GATEWAY);
    let resp_headers = resp.headers().clone();
    let content_type = resp_headers
        .get(http::header::CONTENT_TYPE)
        .and_then(|v| v.to_str().ok())
        .unwrap_or("")
        .to_string();
    let resp_head = format_headers(&resp_headers);

    let mut resp_buf = Vec::new();
    while let Ok(Some(chunk)) = resp.chunk().await {
        if resp_buf.len().saturating_add(chunk.len()) > MAX_PROXY_BODY_BYTES {
            return Ok(text_response(
                StatusCode::BAD_GATEWAY,
                "upstream response exceeded proxy size cap",
            ));
        }
        resp_buf.extend_from_slice(&chunk);
    }
    let resp_bytes = Bytes::from(resp_buf);

    if capture_enabled.load(Ordering::Relaxed) {
        let cap_req = if body_bytes.len() > MAX_CAPTURE_BODY_BYTES {
            body_bytes[..MAX_CAPTURE_BODY_BYTES].to_vec()
        } else {
            body_bytes.to_vec()
        };
        let cap_resp = if resp_bytes.len() > MAX_CAPTURE_BODY_BYTES {
            resp_bytes[..MAX_CAPTURE_BODY_BYTES].to_vec()
        } else {
            resp_bytes.to_vec()
        };

        if tx
            .try_send(CapturedTraffic {
                ts: Storage::now_ts(),
                host,
                method: method.to_string(),
                url: full_url,
                status: status.as_u16(),
                content_type,
                req_head,
                req_body: cap_req,
                resp_head,
                resp_body: cap_resp,
            })
            .is_err()
        {
            let total_dropped = dropped.fetch_add(1, Ordering::Relaxed) + 1;
            if total_dropped == 1 || total_dropped.is_multiple_of(100) {
                warn!(total_dropped, "traffic capture channel full; dropping records");
            }
        }
    }

    let resp_conn_hops = parse_connection_hop_headers(&resp_headers);
    let mut out = Response::builder().status(status);
    for (k, v) in &resp_headers {
        let kl = k.as_str().to_ascii_lowercase();
        if is_hop_header(&kl)
            || resp_conn_hops.contains(&kl)
            || kl == "content-length"
            || kl == "content-encoding"
        {
            continue;
        }
        if let (Ok(hn), Ok(hv)) = (
            HeaderName::from_bytes(k.as_str().as_bytes()),
            HeaderValue::from_bytes(v.as_bytes()),
        ) {
            out = out.header(hn, hv);
        }
    }
    Ok(out
        .body(Full::new(resp_bytes))
        .unwrap_or_else(|_| text_response(StatusCode::INTERNAL_SERVER_ERROR, "response build error")))
}

fn parse_connection_hop_headers(headers: &HeaderMap) -> HashSet<String> {
    let mut set = HashSet::new();
    for val in headers.get_all(http::header::CONNECTION) {
        if let Ok(s) = val.to_str() {
            for name in s.split(',').map(str::trim).filter(|n| !n.is_empty()) {
                set.insert(name.to_ascii_lowercase());
            }
        }
    }
    set
}

fn format_headers(headers: &HeaderMap) -> String {
    let mut out = String::new();
    for (k, v) in headers {
        out.push_str(k.as_str());
        out.push_str(": ");
        out.push_str(&String::from_utf8_lossy(v.as_bytes()));
        out.push_str("\r\n");
    }
    out
}

fn is_hop_header(name: &str) -> bool {
    matches!(
        name,
        "connection"
            | "proxy-connection"
            | "keep-alive"
            | "proxy-authenticate"
            | "proxy-authorization"
            | "te"
            | "trailers"
            | "transfer-encoding"
            | "upgrade"
    )
}
