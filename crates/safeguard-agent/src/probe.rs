use std::sync::Arc;
use std::time::Duration;

use futures_util::stream::{FuturesUnordered, StreamExt};
use safeguard_core::asset::{AssetInput, AssetKind, AssetProps};
use safeguard_storage::Storage;
use safeguard_storage::assets::BatchUpsertOptions;
use serde::Serialize;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::net::TcpStream;
use tokio::sync::Semaphore;

const MAX_PORTS_PER_CALL: usize = 256;

#[derive(Debug, Clone, Serialize)]
pub struct OpenPortResult {
    pub port: u16,
    pub protocol: String,
    pub banner: String,
}

pub async fn tcp_probe_host(
    storage: &Arc<Storage>,
    task_id: i64,
    owner_node_id: Option<i64>,
    host: &str,
    ports: &[u16],
    timeout_ms: u64,
) -> Result<Vec<OpenPortResult>, String> {
    let target = host.trim();
    if target.is_empty() {
        return Err("host is empty".into());
    }
    // Resolve DNS once and enforce both global AssetBlacklistIndex and task_scopes allowlist.
    let clean_host = target.trim_matches(|c| c == '[' || c == ']');
    let mut resolved_ips = Vec::new();
    if let Some(ip) = safeguard_core::scope::parse_ip_flexible(clean_host) {
        resolved_ips.push(ip);
    } else if let Ok(Ok(addrs)) =
        tokio::time::timeout(Duration::from_secs(3), tokio::net::lookup_host((clean_host, 80))).await
    {
        for a in addrs {
            resolved_ips.push(a.ip());
        }
    }
    if let Some(hit) = storage
        .blacklist_index()
        .check_host_and_ips(clean_host, &resolved_ips, None)
    {
        return Err(format!(
            "Blocked by Safeguard Asset Blacklist ({}): {}",
            hit.name, hit.pattern
        ));
    }
    if task_id > 0
        && let Ok(scope_idx) = storage.build_task_scope_index(task_id)
        && !scope_idx.is_allowed(clean_host, &resolved_ips)
    {
        return Err(format!(
            "target '{target}' is outside authorized task scope (task #{task_id})"
        ));
    }

    let clean_ports: Vec<u16> = ports
        .iter()
        .copied()
        .filter(|&p| p > 0)
        .take(MAX_PORTS_PER_CALL)
        .collect();
    if clean_ports.is_empty() {
        return Err("ports list is empty".into());
    }

    let per_port = Duration::from_millis(timeout_ms.clamp(100, 10_000));
    let sem = Arc::new(Semaphore::new(32));
    let mut futs = FuturesUnordered::new();

    for port in clean_ports {
        let sem_c = sem.clone();
        let h = target.to_string();
        let ips_c = resolved_ips.clone();
        futs.push(tokio::spawn(async move {
            let _permit = sem_c.acquire().await.ok()?;
            probe_port(&h, &ips_c, port, per_port).await
        }));
    }

    let mut open = Vec::new();
    while let Some(res) = futs.next().await {
        if let Ok(Some(item)) = res {
            open.push(item);
        }
    }
    open.sort_by_key(|r| r.port);

    if !open.is_empty() {
        let inputs: Vec<AssetInput> = open
            .iter()
            .map(|r| AssetInput {
                kind: AssetKind::Service,
                host: target.to_string(),
                ip: String::new(),
                port: r.port,
                proto_or_method: r.protocol.clone(),
                path: "/".into(),
                status_code: 0,
                title: r.banner.clone(),
                company_id: None,
                props: AssetProps {
                    service_name: r.protocol.clone(),
                    ..Default::default()
                },
                ..Default::default()
            })
            .collect();
        let _ = storage.upsert_assets_batch(
            &inputs,
            &BatchUpsertOptions {
                task_id: Some(task_id),
                source_node_id: owner_node_id,
                link_parents: true,
                ..Default::default()
            },
        );
    }

    Ok(open)
}

async fn probe_port(
    host: &str,
    resolved_ips: &[std::net::IpAddr],
    port: u16,
    timeout: Duration,
) -> Option<OpenPortResult> {
    let mut stream = if !resolved_ips.is_empty() {
        let addrs: Vec<std::net::SocketAddr> = resolved_ips
            .iter()
            .map(|&ip| std::net::SocketAddr::new(ip, port))
            .collect();
        tokio::time::timeout(timeout, TcpStream::connect(addrs.as_slice()))
            .await
            .ok()?
            .ok()?
    } else {
        tokio::time::timeout(timeout, TcpStream::connect((host, port)))
            .await
            .ok()?
            .ok()?
    };

    let mut buf = [0u8; 512];
    let mut n = tokio::time::timeout(Duration::from_millis(350), stream.read(&mut buf))
        .await
        .ok()
        .and_then(|r| r.ok())
        .unwrap_or(0);

    if n == 0 {
        let probe: &[u8] = match port {
            6379 => b"PING\r\n",
            1883 => &[0x10, 0x0c, 0x00, 0x04, b'M', b'Q', b'T', b'T', 0x04, 0x02, 0x00, 0x0a, 0x00, 0x00],
            _ => b"HEAD / HTTP/1.0\r\n\r\n",
        };
        if tokio::time::timeout(Duration::from_millis(500), stream.write_all(probe))
            .await
            .ok()
            .and_then(|r| r.ok())
            .is_some()
        {
            n = tokio::time::timeout(Duration::from_millis(350), stream.read(&mut buf))
                .await
                .ok()
                .and_then(|r| r.ok())
                .unwrap_or(0);
        }
    }

    let banner_raw = String::from_utf8_lossy(&buf[..n]);
    let banner: String = banner_raw
        .chars()
        .map(|c| if c.is_control() { ' ' } else { c })
        .take(120)
        .collect::<String>()
        .trim()
        .to_string();

    let protocol = classify_protocol(port, &banner, &buf[..n]);
    Some(OpenPortResult {
        port,
        protocol,
        banner,
    })
}

fn classify_protocol(port: u16, banner: &str, raw: &[u8]) -> String {
    let upper = banner.to_ascii_uppercase();
    if upper.starts_with("SSH-") {
        return "ssh".into();
    }
    if upper.starts_with("HTTP/") {
        return if port == 443 || port == 8443 {
            "https".into()
        } else {
            "http".into()
        };
    }
    if upper.contains("+PONG") || upper.contains("REDIS") {
        return "redis".into();
    }
    if upper.starts_with("220 ") && (port == 21 || upper.contains("FTP")) {
        return "ftp".into();
    }
    if upper.starts_with("220 ") && (port == 25 || port == 587 || upper.contains("SMTP")) {
        return "smtp".into();
    }
    if raw.starts_with(&[0x20, 0x02]) || port == 1883 || port == 8883 {
        return "mqtt".into();
    }
    match port {
        80 | 8000 | 8080 | 8787 => "http".into(),
        443 | 8443 => "https".into(),
        22 => "ssh".into(),
        23 => "telnet".into(),
        445 => "smb".into(),
        502 => "modbus".into(),
        3306 => "mysql".into(),
        3389 => "rdp".into(),
        5432 => "postgres".into(),
        6379 => "redis".into(),
        27017 => "mongodb".into(),
        _ => "tcp".into(),
    }
}
