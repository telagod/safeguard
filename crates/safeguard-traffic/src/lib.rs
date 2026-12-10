pub mod ca;
pub mod proxy;

pub use ca::CertAuthority;
pub use proxy::{TrafficProxyHandle, start_proxy, start_proxy_with_bypass};

#[cfg(test)]
mod tests {
    use super::*;
    use axum::{Router, routing::post};
    use safeguard_storage::Storage;
    use safeguard_storage::traffic::TrafficFilter;
    use std::sync::Arc;
    use std::time::{Duration, SystemTime, UNIX_EPOCH};

    fn temp_dir(tag: &str) -> std::path::PathBuf {
        let nanos = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        std::env::temp_dir().join(format!("safeguard_traffic_{tag}_{nanos}"))
    }

    #[tokio::test]
    async fn proxy_forwards_and_records_large_body_with_fts() {
        #[allow(deprecated)]
        let _ = rustls::crypto::ring::default_provider().install_default();
        let dir = temp_dir("proxy");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());

        // Ephemeral target HTTP server
        let app = Router::new().route(
            "/echo",
            post(|body: String| async move { format!("echo:{body}:{}", "Z".repeat(6000)) }),
        );
        let target_listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let target_addr = target_listener.local_addr().unwrap();
        tokio::spawn(async move {
            let _ = axum::serve(target_listener, app).await;
        });

        let handle = start_proxy("127.0.0.1:0", dir.join("ca"), st.clone())
            .await
            .unwrap();
        assert!(handle.ca_pem_path.exists());

        let proxy_url = format!("http://{}", handle.listen_addr);
        let client = reqwest::Client::builder()
            .proxy(reqwest::Proxy::http(&proxy_url).unwrap())
            .build()
            .unwrap();

        let resp = client
            .post(format!("http://{target_addr}/echo"))
            .body("needle_payload_xyz")
            .send()
            .await
            .unwrap();
        assert_eq!(resp.status().as_u16(), 200);
        let text = resp.text().await.unwrap();
        assert!(text.starts_with("echo:needle_payload_xyz:"));

        // Allow background batcher to flush
        tokio::time::sleep(Duration::from_millis(120)).await;
        let rows = st
            .list_traffic(&TrafficFilter {
                query: Some("needle_payload_xyz".into()),
                ..Default::default()
            })
            .unwrap();
        assert_eq!(rows.len(), 1);
        assert_eq!(rows[0].status, 200);
        assert!(rows[0].resp_len > 6000);

        handle.shutdown();
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn connect_passthrough_handles_bypass_and_non_tls_tunnels() {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};

        #[allow(deprecated)]
        let _ = rustls::crypto::ring::default_provider().install_default();
        let dir = temp_dir("passthrough");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());

        let echo_listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let echo_addr = echo_listener.local_addr().unwrap();
        tokio::spawn(async move {
            for _ in 0..2 {
                if let Ok((mut sock, _)) = echo_listener.accept().await {
                    tokio::spawn(async move {
                        let mut buf = [0u8; 64];
                        if let Ok(n) = sock.read(&mut buf).await
                            && n > 0
                        {
                            let _ = sock.write_all(&buf[..n]).await;
                        }
                    });
                }
            }
        });

        // 1. Explicit bypass rule matches authority
        let h_bypass = start_proxy_with_bypass(
            "127.0.0.1:0",
            dir.join("ca1"),
            st.clone(),
            vec![echo_addr.to_string()],
        )
        .await
        .unwrap();
        let mut s1 = tokio::net::TcpStream::connect(h_bypass.listen_addr)
            .await
            .unwrap();
        s1.write_all(
            format!("CONNECT {echo_addr} HTTP/1.1\r\nHost: {echo_addr}\r\n\r\n").as_bytes(),
        )
        .await
        .unwrap();
        let mut head = [0u8; 128];
        let hn = s1.read(&mut head).await.unwrap();
        assert!(std::str::from_utf8(&head[..hn]).unwrap().contains("200 OK"));
        s1.write_all(b"PING-BYPASS\n").await.unwrap();
        let mut resp1 = [0u8; 32];
        let rn1 = s1.read(&mut resp1).await.unwrap();
        assert_eq!(&resp1[..rn1], b"PING-BYPASS\n");
        h_bypass.shutdown();

        // 2. Non-TLS byte sniff auto-passthrough without bypass config
        let h_sniff = start_proxy_with_bypass("127.0.0.1:0", dir.join("ca2"), st, vec![])
            .await
            .unwrap();
        let mut s2 = tokio::net::TcpStream::connect(h_sniff.listen_addr)
            .await
            .unwrap();
        s2.write_all(
            format!("CONNECT {echo_addr} HTTP/1.1\r\nHost: {echo_addr}\r\n\r\n").as_bytes(),
        )
        .await
        .unwrap();
        let hn2 = s2.read(&mut head).await.unwrap();
        assert!(std::str::from_utf8(&head[..hn2]).unwrap().contains("200 OK"));
        s2.write_all(b"PING-RAW\n").await.unwrap();
        let mut resp2 = [0u8; 32];
        let rn2 = s2.read(&mut resp2).await.unwrap();
        assert_eq!(&resp2[..rn2], b"PING-RAW\n");
        h_sniff.shutdown();

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn proxy_hard_blocks_blacklisted_targets_with_403() {
        use tokio::io::{AsyncReadExt, AsyncWriteExt};

        #[allow(deprecated)]
        let _ = rustls::crypto::ring::default_provider().install_default();
        let dir = temp_dir("blacklist_403");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());
        st.create_asset_block_rule(&safeguard_storage::platform_ext::SaveAssetBlockRule {
            name: "block-loopback".into(),
            enabled: true,
            kind: "ip".into(),
            pattern: "127.0.0.1".into(),
            reason: "redline".into(),
        })
        .unwrap();

        let h = start_proxy("127.0.0.1:0", dir.join("ca"), st).await.unwrap();
        let client = reqwest::Client::builder()
            .proxy(reqwest::Proxy::http(format!("http://{}", h.listen_addr)).unwrap())
            .build()
            .unwrap();
        let r_http = client.get("http://127.0.0.1:9999/secret").send().await.unwrap();
        assert_eq!(r_http.status().as_u16(), 403);

        let mut raw = tokio::net::TcpStream::connect(h.listen_addr).await.unwrap();
        raw.write_all(b"CONNECT 127.0.0.1:443 HTTP/1.1\r\nHost: 127.0.0.1:443\r\n\r\n")
            .await
            .unwrap();
        let mut buf = [0u8; 256];
        let n = raw.read(&mut buf).await.unwrap();
        let txt = std::str::from_utf8(&buf[..n]).unwrap();
        assert!(txt.contains("403"), "expected 403 CONNECT block, got: {txt}");

        h.shutdown();
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[tokio::test]
    async fn upstream_proxy_407_trips_breaker_and_falls_back_to_direct() {
        use axum::routing::get;
        use tokio::io::{AsyncReadExt, AsyncWriteExt};

        #[allow(deprecated)]
        let _ = rustls::crypto::ring::default_provider().install_default();
        let dir = temp_dir("upstream_407");
        let st = Arc::new(Storage::open(&dir, 8, 8).unwrap());

        let target_app = Router::new().route("/ok", get(|| async { "direct_fallback_ok" }));
        let target_listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let target_addr = target_listener.local_addr().unwrap();
        tokio::spawn(async move {
            let _ = axum::serve(target_listener, target_app).await;
        });

        let mock_proxy_listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let mock_proxy_addr = mock_proxy_listener.local_addr().unwrap();
        tokio::spawn(async move {
            while let Ok((mut sock, _)) = mock_proxy_listener.accept().await {
                tokio::spawn(async move {
                    let mut buf = [0u8; 512];
                    let _ = sock.read(&mut buf).await;
                    let _ = sock
                        .write_all(
                            b"HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm=\"Restricted\"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
                        )
                        .await;
                });
            }
        });

        let handle = start_proxy("127.0.0.1:0", dir.join("ca"), st.clone())
            .await
            .unwrap();
        let dirty_proxy = format!("http://baduser:secretpass@{mock_proxy_addr}");
        handle.set_upstream_proxy(Some(&dirty_proxy)).unwrap();

        let redacted = proxy::redact_proxy_secrets(&format!("upstream error via {dirty_proxy}/path"));
        assert!(!redacted.contains("secretpass"));
        assert!(!redacted.contains("baduser"));
        assert!(redacted.contains("***@"));

        let client = reqwest::Client::builder()
            .proxy(reqwest::Proxy::http(format!("http://{}", handle.listen_addr)).unwrap())
            .build()
            .unwrap();
        let resp = client
            .get(format!("http://{target_addr}/ok"))
            .send()
            .await
            .unwrap();
        assert_eq!(resp.status().as_u16(), 200);
        assert_eq!(resp.text().await.unwrap(), "direct_fallback_ok");
        assert!(handle.upstream_proxy_fallback_active());
        assert!(handle.upstream_proxy_fallbacks() >= 1);

        tokio::time::sleep(Duration::from_millis(120)).await;
        let rows = st.list_traffic(&TrafficFilter::default()).unwrap();
        assert_eq!(rows.len(), 1);
        assert_eq!(rows[0].status, 200);

        handle.shutdown();
        let _ = std::fs::remove_dir_all(&dir);
    }
}
