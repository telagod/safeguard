use std::collections::HashSet;
use std::net::SocketAddr;
use std::path::PathBuf;
use std::pin::Pin;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::task::{Context, Poll};
use std::time::Duration;

use arc_swap::ArcSwap;

use bytes::Bytes;
use http::{HeaderMap, HeaderName, HeaderValue, Method, Request, Response, StatusCode};
use http_body_util::{BodyExt, Full};
use hyper::body::Incoming;
use hyper::server::conn::http1;
use hyper::service::service_fn;
use hyper_util::rt::TokioIo;
use reqwest::Client;
use safeguard_storage::Storage;
use safeguard_storage::traffic::CapturedTraffic;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt, ReadBuf};
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::{mpsc, watch};
use tokio_rustls::TlsAcceptor;
use tracing::{debug, warn};

use crate::ca::CertAuthority;

const CAPTURE_CHANNEL_CAP: usize = 1024;
const MAX_CAPTURE_BODY_BYTES: usize = 8 * 1024 * 1024;
const BATCH_WRITE_SIZE: usize = 64;

pub struct TrafficProxyHandle {
    pub listen_addr: SocketAddr,
    pub ca_pem_path: PathBuf,
    upstream: Arc<ArcSwap<Client>>,
    capture_enabled: Arc<AtomicBool>,
    shutdown_tx: watch::Sender<bool>,
}

impl TrafficProxyHandle {
    pub fn shutdown(&self) {
        let _ = self.shutdown_tx.send(true);
    }

    pub fn set_upstream_proxy(&self, proxy: Option<&str>) -> Result<(), String> {
        let clean = match proxy {
            Some(raw) => validate_proxy_url(raw)?,
            None => None,
        };
        let client = build_upstream_client(clean.as_deref())?;
        self.upstream.store(Arc::new(client));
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
    let mut builder = Client::builder()
        .danger_accept_invalid_certs(true)
        .redirect(reqwest::redirect::Policy::none())
        .timeout(Duration::from_secs(60));
    if let Some(p) = global_proxy.map(str::trim).filter(|s| !s.is_empty()) {
        let proxy = reqwest::Proxy::all(p).map_err(|e| format!("upstream proxy: {e}"))?;
        builder = builder.proxy(proxy);
    }
    builder.build().map_err(|e| format!("upstream client: {e}"))
}

struct ProxyFilterState {
    bypass_hosts: Vec<String>,
    failed_mitm: Mutex<HashSet<String>>,
}

fn should_bypass(state: &ProxyFilterState, host: &str, authority: &str) -> bool {
    let h_lower = host.trim().to_ascii_lowercase();
    let a_lower = authority.trim().to_ascii_lowercase();
    if state
        .failed_mitm
        .lock()
        .expect("failed_mitm lock")
        .contains(&h_lower)
    {
        return true;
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
    let filter = Arc::new(ProxyFilterState {
        bypass_hosts,
        failed_mitm: Mutex::new(HashSet::new()),
    });

    let listener = TcpListener::bind(bind_addr)
        .await
        .map_err(|e| format!("bind traffic proxy {bind_addr}: {e}"))?;
    let listen_addr = listener
        .local_addr()
        .map_err(|e| format!("local_addr: {e}"))?;

    let upstream = Arc::new(ArcSwap::from_pointee(build_upstream_client(None)?));
    let capture_enabled = Arc::new(AtomicBool::new(true));

    let (tx, rx) = mpsc::channel::<CapturedTraffic>(CAPTURE_CHANNEL_CAP);
    let (shutdown_tx, mut shutdown_rx) = watch::channel(false);

    // Background storage batcher + quota pruner
    let st_bg = storage.clone();
    tokio::spawn(async move {
        run_capture_writer(st_bg, rx).await;
    });

    let storage_loop = storage.clone();
    let upstream_loop = upstream.clone();
    let cap_loop = capture_enabled.clone();
    tokio::spawn(async move {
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
                            let ca_c = ca.clone();
                            let up_c = upstream_loop.clone();
                            let cap_c = cap_loop.clone();
                            let tx_c = tx.clone();
                            let flt_c = filter.clone();
                            let st_c = storage_loop.clone();
                            tokio::spawn(async move {
                                if let Err(e) = serve_connection(stream, ca_c, flt_c, st_c, up_c, cap_c, tx_c).await {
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
        shutdown_tx,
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

async fn serve_connection(
    stream: TcpStream,
    ca: Arc<CertAuthority>,
    filter: Arc<ProxyFilterState>,
    storage: Arc<Storage>,
    upstream: Arc<ArcSwap<Client>>,
    capture_enabled: Arc<AtomicBool>,
    tx: mpsc::Sender<CapturedTraffic>,
) -> Result<(), String> {
    let io = TokioIo::new(stream);
    let svc = service_fn(move |req: Request<Incoming>| {
        let ca_c = ca.clone();
        let flt_c = filter.clone();
        let st_c = storage.clone();
        let up_c = upstream.clone();
        let cap_c = capture_enabled.clone();
        let tx_c = tx.clone();
        async move {
            if req.method() == Method::CONNECT {
                handle_connect(req, ca_c, flt_c, st_c, up_c, cap_c, tx_c).await
            } else {
                handle_http(req, "http", None, st_c, up_c, cap_c, tx_c).await
            }
        }
    });

    http1::Builder::new()
        .preserve_header_case(true)
        .title_case_headers(true)
        .serve_connection(io, svc)
        .with_upgrades()
        .await
        .map_err(|e| e.to_string())
}

async fn handle_connect(
    req: Request<Incoming>,
    ca: Arc<CertAuthority>,
    filter: Arc<ProxyFilterState>,
    storage: Arc<Storage>,
    upstream: Arc<ArcSwap<Client>>,
    capture_enabled: Arc<AtomicBool>,
    tx: mpsc::Sender<CapturedTraffic>,
) -> Result<Response<Full<Bytes>>, hyper::Error> {
    let authority = req.uri().authority().map(|a| a.as_str()).unwrap_or_default().to_string();
    let host = if let Some(rest) = authority.strip_prefix('[') {
        rest.split(']').next().unwrap_or(&authority).to_string()
    } else {
        authority
            .rsplit_once(':')
            .map(|(h, _)| h)
            .unwrap_or(&authority)
            .to_string()
    };

    if let Some(hit) = storage.blacklist_index().check_target(&host, None) {
        return Ok(Response::builder()
            .status(StatusCode::FORBIDDEN)
            .body(Full::new(Bytes::from(format!(
                "Blocked by Safeguard Asset Blacklist ({}): {}",
                hit.name, hit.pattern
            ))))
            .unwrap());
    }

    if should_bypass(&filter, &host, &authority) {
        tokio::spawn(async move {
            let Ok(upgraded) = hyper::upgrade::on(req).await else {
                return;
            };
            let mut io = TokioIo::new(upgraded);
            if let Ok(mut up) = TcpStream::connect(&authority).await {
                let _ = tokio::io::copy_bidirectional(&mut io, &mut up).await;
            }
        });
        return Ok(Response::builder()
            .status(StatusCode::OK)
            .body(Full::new(Bytes::new()))
            .unwrap());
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
            if let Ok(mut up) = TcpStream::connect(&authority).await
                && up.write_all(&peek_buf[..n]).await.is_ok()
            {
                let _ = tokio::io::copy_bidirectional(&mut io, &mut up).await;
            }
            return;
        }

        let Ok(tls_cfg) = tls_cfg_res else {
            if let Ok(mut up) = TcpStream::connect(&authority).await
                && up.write_all(&peek_buf[..n]).await.is_ok()
            {
                let _ = tokio::io::copy_bidirectional(&mut io, &mut up).await;
            }
            return;
        };

        let prefixed = PrefixedIo::new(io, peek_buf[..n].to_vec());
        let acceptor = TlsAcceptor::from(tls_cfg);
        let tls_stream = match acceptor.accept(prefixed).await {
            Ok(s) => s,
            Err(e) => {
                debug!("tls mitm handshake failed for {host}: {e}; recording bypass");
                filter
                    .failed_mitm
                    .lock()
                    .expect("failed_mitm lock")
                    .insert(host.to_ascii_lowercase());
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
            )
        });
        let _ = http1::Builder::new()
            .serve_connection(tls_io, svc)
            .await;
    });

    Ok(Response::builder()
        .status(StatusCode::OK)
        .body(Full::new(Bytes::new()))
        .unwrap())
}

async fn handle_http(
    req: Request<Incoming>,
    scheme: &str,
    default_authority: Option<String>,
    storage: Arc<Storage>,
    upstream: Arc<ArcSwap<Client>>,
    capture_enabled: Arc<AtomicBool>,
    tx: mpsc::Sender<CapturedTraffic>,
) -> Result<Response<Full<Bytes>>, hyper::Error> {
    let method = req.method().clone();
    let uri = req.uri().clone();
    let req_headers = req.headers().clone();

    let host_header = req_headers
        .get(http::header::HOST)
        .and_then(|h| h.to_str().ok())
        .map(str::to_string);

    let full_url = if uri.scheme().is_some() {
        uri.to_string()
    } else {
        let auth = uri
            .authority()
            .map(|a| a.as_str().to_string())
            .or(host_header)
            .or(default_authority)
            .unwrap_or_else(|| "localhost".to_string());
        let pq = uri
            .path_and_query()
            .map(|p| p.as_str())
            .unwrap_or("/");
        format!("{scheme}://{auth}{pq}")
    };

    let host = reqwest::Url::parse(&full_url)
        .ok()
        .and_then(|u| u.host_str().map(str::to_string))
        .unwrap_or_default();

    if let Some(hit) = storage.blacklist_index().check_target(&host, Some(&full_url)) {
        return Ok(Response::builder()
            .status(StatusCode::FORBIDDEN)
            .body(Full::new(Bytes::from(format!(
                "Blocked by Safeguard Asset Blacklist ({}): {}",
                hit.name, hit.pattern
            ))))
            .unwrap());
    }

    let req_head = format_headers(&req_headers);
    let body_bytes = match req.into_body().collect().await {
        Ok(c) => c.to_bytes(),
        Err(_) => Bytes::new(),
    };

    let req_method = reqwest::Method::from_bytes(method.as_str().as_bytes())
        .unwrap_or(reqwest::Method::GET);
    let client = upstream.load_full();
    let mut rb = client.request(req_method, &full_url);
    for (k, v) in &req_headers {
        if is_hop_header(k.as_str()) || k == http::header::HOST {
            continue;
        }
        rb = rb.header(k.as_str(), v.as_bytes());
    }
    if !body_bytes.is_empty() {
        rb = rb.body(body_bytes.clone());
    }

    let resp = match rb.send().await {
        Ok(r) => r,
        Err(e) => {
            return Ok(Response::builder()
                .status(StatusCode::BAD_GATEWAY)
                .body(Full::new(Bytes::from(format!("proxy upstream error: {e}"))))
                .unwrap());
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
    let resp_bytes = resp.bytes().await.unwrap_or_default();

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

        let _ = tx.try_send(CapturedTraffic {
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
        });
    }

    let mut out = Response::builder().status(status);
    for (k, v) in &resp_headers {
        if is_hop_header(k.as_str()) {
            continue;
        }
        if let (Ok(hn), Ok(hv)) = (
            HeaderName::from_bytes(k.as_str().as_bytes()),
            HeaderValue::from_bytes(v.as_bytes()),
        ) {
            out = out.header(hn, hv);
        }
    }
    Ok(out.body(Full::new(resp_bytes)).unwrap())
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
        name.to_ascii_lowercase().as_str(),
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
