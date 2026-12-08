use std::path::PathBuf;
use std::time::{Instant, SystemTime, UNIX_EPOCH};

use anyhow::Result;
use safeguard_core::asset::{AssetFilter, AssetInput, AssetKind, AssetProps, ScopeKind};
use safeguard_guard::GuardEngine;
use safeguard_storage::Storage;
use safeguard_storage::assets::BatchUpsertOptions;
use safeguard_storage::traffic::CapturedTraffic;
use serde_json::json;

pub fn run_benchmarks(asset_count: usize, keep_dir: Option<PathBuf>) -> Result<()> {
    let nanos = SystemTime::now().duration_since(UNIX_EPOCH)?.as_nanos();
    let user_supplied_dir = keep_dir.is_some();
    let dir = match keep_dir {
        Some(d) => {
            if d.exists() {
                let mut entries = std::fs::read_dir(&d)?;
                if entries.next().is_some() {
                    anyhow::bail!(
                        "Refusing to run benchmark in non-empty directory '{}' to prevent data loss; pass an empty or non-existent directory.",
                        d.display()
                    );
                }
            }
            d
        }
        None => std::env::temp_dir().join(format!("safeguard_bench_{nanos}")),
    };
    if !user_supplied_dir {
        let _ = std::fs::remove_dir_all(&dir);
    }

    let storage = std::sync::Arc::new(Storage::open(&dir, 64, 64)?);

    // Prepare 100 company scopes (domains + CIDRs) to exercise real ScopeIndex attribution
    for c in 0..20 {
        let comp = storage.create_company(&format!("Tenant-{c}"))?;
        storage.add_company_scope(comp.id, ScopeKind::Domain, &format!("corp{c}.example.net"))?;
        storage.add_company_scope(comp.id, ScopeKind::Cidr, &format!("10.{c}.0.0/16"))?;
    }

    // 1. Bulk Asset Ingestion + Dedup + Scope Attribution
    let mut batch = Vec::with_capacity(asset_count);
    for i in 0..asset_count {
        let tenant = i % 20;
        let uniq = i % ((asset_count * 4) / 5).max(1); // 20% duplicate rate to benchmark dedup
        batch.push(AssetInput {
            kind: AssetKind::Service,
            host: format!("svc-{uniq}.corp{tenant}.example.net"),
            ip: format!("10.{tenant}.{}.{}", (uniq / 250) % 250, uniq % 250),
            port: 443,
            proto_or_method: "https".into(),
            path: "/".into(),
            status_code: 200,
            title: format!("Service #{uniq}"),
            company_id: None,
            props: AssetProps::default(),
            ..Default::default()
        });
    }

    let t0 = Instant::now();
    let mut total_inserted = 0usize;
    let mut total_updated = 0usize;
    for chunk in batch.chunks(10_000) {
        let rep = storage.upsert_assets_batch(chunk, &BatchUpsertOptions::default())?;
        total_inserted += rep.inserted;
        total_updated += rep.updated;
    }
    storage.checkpoint_wal()?;
    let ingest_elapsed = t0.elapsed();

    let stats_after_assets = storage.stats()?;
    let rss_mb = read_proc_rss_kb().unwrap_or(0) as f64 / 1024.0;
    let throughput = asset_count as f64 / ingest_elapsed.as_secs_f64();
    let bytes_per_unique = stats_after_assets.db_bytes as f64 / stats_after_assets.asset_count.max(1) as f64;

    // 2. Keyset & Filtered Query Latency
    let mut latencies_us = Vec::with_capacity(200);
    let mut cursor: Option<i64> = None;
    for _ in 0..200 {
        let q0 = Instant::now();
        let page = storage.list_assets(&AssetFilter {
            kind: Some(AssetKind::Service),
            cursor_id: cursor,
            limit: Some(50),
            ..Default::default()
        })?;
        latencies_us.push(q0.elapsed().as_micros());
        cursor = page.last().map(|a| a.id);
        if cursor.is_none() {
            break;
        }
    }
    latencies_us.sort_unstable();
    let p50_us = latencies_us.get(latencies_us.len() / 2).copied().unwrap_or(0);
    let p99_us = latencies_us
        .get((latencies_us.len() * 99) / 100)
        .copied()
        .unwrap_or(0);

    // 3. Zstd Content-Addressed Traffic Blob Dedup & Quota Eviction
    let payload_a = vec![b'A'; 32 * 1024];
    let payload_b = serde_json::to_vec(&json!({
        "users": (0..250).map(|i| json!({"id": i, "role": "viewer", "active": true})).collect::<Vec<_>>()
    }))?;
    let mut tbatch = Vec::with_capacity(200);
    let raw_traffic_bytes: usize = 200 * (payload_a.len() + payload_b.len());
    for i in 0..200 {
        tbatch.push(CapturedTraffic {
            ts: 1_700_000_000 + i,
            host: "api.corp0.example.net".into(),
            method: "POST".into(),
            url: format!("https://api.corp0.example.net/v1/query/{i}"),
            status: 200,
            content_type: "application/json".into(),
            req_head: "Host: api.corp0.example.net\r\n".into(),
            req_body: payload_b.clone(),
            resp_head: "HTTP/1.1 200 OK\r\n".into(),
            resp_body: payload_a.clone(),
        });
    }
    let t_tr0 = Instant::now();
    storage.insert_traffic_batch(&tbatch)?;
    let traffic_elapsed = t_tr0.elapsed();
    let traffic_stats = storage.stats()?;
    let compression_ratio =
        raw_traffic_bytes as f64 / traffic_stats.blob_bytes.max(1) as f64;

    // 4. RegexSet Guard Evaluation Throughput
    let guard = GuardEngine::new(storage.clone(), None)?;
    let safe_cmd = json!({"command": "curl -s https://api.corp0.example.net/api/delivery/status?id=42"});
    let unsafe_cmd = json!({"command": "curl -s https://api.corp0.example.net/api/user/delete?id=42"});
    let g_iters = 50_000usize;
    let tg0 = Instant::now();
    for i in 0..g_iters {
        let input = if i % 10 == 0 { &unsafe_cmd } else { &safe_cmd };
        let _ = guard.evaluate_dry_run("Bash", input);
    }
    let guard_elapsed = tg0.elapsed();
    let guard_ops = g_iters as f64 / guard_elapsed.as_secs_f64();
    let guard_ns = guard_elapsed.as_nanos() as f64 / g_iters as f64;

    println!("=== Safeguard Rust Benchmark Report ===");
    println!(
        "Assets ingested : {} total ({} new, {} deduped) in {:.2}ms -> {:.0} assets/sec",
        asset_count,
        total_inserted,
        total_updated,
        ingest_elapsed.as_secs_f64() * 1000.0,
        throughput
    );
    println!(
        "Asset footprint : {} unique rows | DB = {:.2} MiB ({:.1} bytes/asset incl. all indexes) | Process RSS = {:.2} MiB",
        stats_after_assets.asset_count,
        stats_after_assets.db_bytes as f64 / (1024.0 * 1024.0),
        bytes_per_unique,
        rss_mb
    );
    println!("Pagination latency (50 rows/page): p50 = {p50_us} µs, p99 = {p99_us} µs");
    println!(
        "Traffic Zstd+CAS : 200 exchanges ({:.2} MiB raw) -> {} blob objects ({} bytes stored, {:.1}x dedup+zstd ratio) in {:.2}ms",
        raw_traffic_bytes as f64 / (1024.0 * 1024.0),
        traffic_stats.blob_objects,
        traffic_stats.blob_bytes,
        compression_ratio,
        traffic_elapsed.as_secs_f64() * 1000.0
    );
    println!(
        "Guard RegexSet  : {} evaluations in {:.2}ms -> {:.0} ops/sec ({:.0} ns/op)",
        g_iters,
        guard_elapsed.as_secs_f64() * 1000.0,
        guard_ops,
        guard_ns
    );

    if !user_supplied_dir {
        let _ = std::fs::remove_dir_all(&dir);
    } else {
        println!("Benchmark artifacts kept at: {}", dir.display());
    }
    Ok(())
}

fn read_proc_rss_kb() -> Option<u64> {
    let txt = std::fs::read_to_string("/proc/self/status").ok()?;
    for line in txt.lines() {
        if let Some(rest) = line.strip_prefix("VmHWM:") {
            return rest.split_whitespace().next()?.parse().ok();
        }
    }
    None
}
