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
    let sem = Arc::new(Semaphore::new(64));
    let mut futs = FuturesUnordered::new();

    for port in clean_ports {
        let sem_c = sem.clone();
        let h = target.to_string();
        futs.push(tokio::spawn(async move {
            let _permit = sem_c.acquire().await.ok()?;
            probe_port(&h, port, per_port).await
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

async fn probe_port(host: &str, port: u16, timeout: Duration) -> Option<OpenPortResult> {
    let mut stream = tokio::time::timeout(timeout, TcpStream::connect((host, port)))
        .await
        .ok()?
        .ok()?;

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
        if stream.write_all(probe).await.is_ok() {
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
