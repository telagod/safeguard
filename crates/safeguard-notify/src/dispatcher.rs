use std::sync::Arc;
use std::sync::atomic::{AtomicI64, Ordering};
use std::time::Duration;

use dashmap::DashMap;
use reqwest::Client;
use safeguard_storage::Storage;
use safeguard_storage::notify::{NotifyChannel, NotifyEvent, severity_rank};
use serde_json::{Value, json};
use tokio::sync::watch;
use tracing::{info, warn};

use crate::channels::{build_no_redirect_client, send_channel_message};
use crate::format::escape_markdown;

const DIGEST_MAX_BYTES: usize = 3500;
const LEASE_SECS: i64 = 120;
const LAST_EVENT_SETTING_KEY: &str = "notify.last_event_id";

struct Bucket {
    tokens: f64,
    last_refill_secs: i64,
}

pub struct NotifyDispatcher {
    storage: Arc<Storage>,
    client: Client,
    last_event_id: AtomicI64,
    buckets: DashMap<i64, Bucket>,
}

impl NotifyDispatcher {
    pub fn new(storage: Arc<Storage>) -> Self {
        let initial_last_id = storage
            .get_setting(LAST_EVENT_SETTING_KEY)
            .ok()
            .flatten()
            .and_then(|s| s.trim().parse::<i64>().ok())
            .unwrap_or(0);
        Self {
            storage,
            client: build_no_redirect_client(),
            last_event_id: AtomicI64::new(initial_last_id),
            buckets: DashMap::new(),
        }
    }

    pub fn spawn(self: Arc<Self>) -> watch::Sender<bool> {
        let (tx, mut rx) = watch::channel(false);
        tokio::spawn(async move {
            let mut interval = tokio::time::interval(Duration::from_secs(3));
            loop {
                tokio::select! {
                    _ = rx.changed() => {
                        if *rx.borrow() {
                            break;
                        }
                    }
                    _ = interval.tick() => {
                        self.tick_once().await;
                    }
                }
            }
        });
        tx
    }

    pub async fn tick_once(&self) {
        if self
            .storage
            .get_setting("notify_enabled")
            .ok()
            .flatten()
            .as_deref()
            == Some("0")
        {
            return;
        }
        self.materialize_events();
        let Ok(channels) = self.storage.list_notify_channels() else {
            return;
        };
        let active_ids: std::collections::HashSet<i64> = channels.iter().map(|c| c.id).collect();
        self.buckets.retain(|k, _| active_ids.contains(k));
        for ch in channels {
            if !ch.enabled {
                continue;
            }
            if let Err(e) = self.process_channel(&ch).await {
                warn!(channel = %ch.name, error = %e, "notify channel tick error");
            }
        }
    }

    fn materialize_events(&self) {
        let after = self.last_event_id.load(Ordering::Relaxed);
        let Ok(events) = self.storage.list_unmaterialized_notify_events(after) else {
            return;
        };
        if events.is_empty() {
            return;
        }
        let Ok(channels) = self.storage.list_notify_channels() else {
            return;
        };

        let mut max_id = after;
        for ev in events {
            max_id = max_id.max(ev.id);
            self.last_event_id.store(max_id, Ordering::Relaxed);
            for ch in &channels {
                if ch.enabled && event_matches_channel(&ev, ch) {
                    let _ = self.storage.insert_notify_delivery(ev.id, ch.id);
                }
            }
        }
        if max_id > after {
            let _ = self
                .storage
                .set_setting(LAST_EVENT_SETTING_KEY, &max_id.to_string());
        }
    }

    fn refund_budget(&self, channel_id: i64, rate_per_min: i32, unused: usize) {
        if rate_per_min <= 0 || unused == 0 {
            return;
        }
        let cap = (rate_per_min as f64).max(1.0);
        if let Some(mut entry) = self.buckets.get_mut(&channel_id) {
            entry.tokens = (entry.tokens + unused as f64).min(cap);
        }
    }

    /// Acquire up to `wanted` token-bucket slots BEFORE claiming DB rows so rate limiting
    /// never burns delivery retry attempts.
    fn take_budget(&self, channel_id: i64, rate_per_min: i32, wanted: usize) -> usize {
        if rate_per_min <= 0 {
            return wanted;
        }
        let now = Storage::now_ts();
        let rate_per_sec = rate_per_min as f64 / 60.0;
        let cap = (rate_per_min as f64).max(1.0);
        let mut entry = self.buckets.entry(channel_id).or_insert(Bucket {
            tokens: cap,
            last_refill_secs: now,
        });
        let elapsed = (now - entry.last_refill_secs).max(0) as f64;
        entry.tokens = (entry.tokens + elapsed * rate_per_sec).min(cap);
        entry.last_refill_secs = now;

        let allowed = (entry.tokens.floor() as usize).min(wanted);
        entry.tokens -= allowed as f64;
        allowed
    }

    async fn process_channel(&self, ch: &NotifyChannel) -> Result<(), String> {
        let cfg: Value = serde_json::from_str(&ch.config_json).unwrap_or_else(|_| json!({}));
        if ch.mode == "digest" {
            let budget = self.take_budget(ch.id, ch.rate_per_min, 1);
            if budget == 0 {
                return Ok(());
            }
            let due = self
                .storage
                .claim_due_deliveries(ch.id, 30, LEASE_SECS)
                .map_err(|e| e.to_string())?;
            if due.is_empty() {
                self.refund_budget(ch.id, ch.rate_per_min, budget);
                return Ok(());
            }

            let mut included = Vec::new();
            let mut deferred = Vec::new();
            let mut lines = Vec::new();
            let mut total_bytes = 0usize;

            for d in due {
                let Ok(ev) = serde_json::from_str::<Value>(&d.event_payload) else {
                    let _ = self
                        .storage
                        .mark_delivery_error(d.id, "invalid event payload JSON", true);
                    continue;
                };
                let sev = ev.get("severity").and_then(|v| v.as_str()).unwrap_or("info");
                let title = ev.get("title").and_then(|v| v.as_str()).unwrap_or("Finding");
                let line = format!("- [{}] {}", escape_markdown(sev), escape_markdown(title));
                if total_bytes + line.len() + 1 > DIGEST_MAX_BYTES && !included.is_empty() {
                    deferred.push(d);
                } else {
                    total_bytes += line.len() + 1;
                    lines.push(line);
                    included.push(d);
                }
            }

            for d in deferred {
                let _ = self.storage.defer_delivery_without_attempt(d.id);
            }
            if included.is_empty() {
                return Ok(());
            }

            let title = format!("Safeguard 漏洞汇总（{} 条）", included.len());
            let body = lines.join("\n");
            let raw_json = json!({
                "event": "digest",
                "count": included.len(),
                "summary": body
            });

            match send_channel_message(&self.client, &ch.kind, &cfg, &title, &body, &raw_json).await
            {
                Ok(()) => {
                    for d in included {
                        let _ = self.storage.mark_delivery_sent(d.id);
                    }
                    info!(channel = %ch.name, "sent digest notification");
                }
                Err(fail) => {
                    for d in included {
                        let _ = self
                            .storage
                            .mark_delivery_error(d.id, &fail.message, fail.permanent);
                    }
                }
            }
        } else {
            let budget = self.take_budget(ch.id, ch.rate_per_min, 5);
            if budget == 0 {
                return Ok(());
            }
            let due = self
                .storage
                .claim_due_deliveries(ch.id, budget, LEASE_SECS)
                .map_err(|e| e.to_string())?;
            if due.len() < budget {
                self.refund_budget(ch.id, ch.rate_per_min, budget - due.len());
            }
            for d in due {
                let Ok(ev) = serde_json::from_str::<Value>(&d.event_payload) else {
                    let _ = self
                        .storage
                        .mark_delivery_error(d.id, "invalid event payload JSON", true);
                    continue;
                };
                let sev = ev.get("severity").and_then(|v| v.as_str()).unwrap_or("info");
                let title_raw = ev.get("title").and_then(|v| v.as_str()).unwrap_or("Finding");
                let summary_raw = ev.get("summary").and_then(|v| v.as_str()).unwrap_or("");
                let title = format!("[{}] {}", sev.to_ascii_uppercase(), title_raw);
                let body = format!(
                    "级别: {}\n摘要: {}",
                    escape_markdown(sev),
                    escape_markdown(summary_raw)
                );

                match send_channel_message(&self.client, &ch.kind, &cfg, &title, &body, &ev).await {
                    Ok(()) => {
                        let _ = self.storage.mark_delivery_sent(d.id);
                    }
                    Err(fail) => {
                        let _ = self
                            .storage
                            .mark_delivery_error(d.id, &fail.message, fail.permanent);
                    }
                }
            }
        }
        Ok(())
    }

    pub async fn send_test(&self, ch: &NotifyChannel) -> Result<(), String> {
        let cfg: Value = serde_json::from_str(&ch.config_json).unwrap_or_else(|_| json!({}));
        let payload = json!({
            "event": "test",
            "channel": ch.name,
            "severity": "info",
            "title": "Safeguard 通知测试消息"
        });
        send_channel_message(
            &self.client,
            &ch.kind,
            &cfg,
            "Safeguard 通知渠道连通性测试",
            "这是一条来自 Safeguard 的测试消息。",
            &payload,
        )
        .await
        .map_err(|e| e.message)
    }
}

pub fn event_matches_channel(ev: &NotifyEvent, ch: &NotifyChannel) -> bool {
    if ev.event_type == "status_changed" && !ch.on_status_change {
        return false;
    }
    let Ok(v) = serde_json::from_str::<Value>(&ev.payload_json) else {
        return false;
    };
    let sev = v.get("severity").and_then(|s| s.as_str()).unwrap_or("info");
    if severity_rank(sev) < severity_rank(&ch.min_severity) {
        return false;
    }

    let haystack = format!(
        "{} {} {}",
        v.get("title").and_then(|s| s.as_str()).unwrap_or(""),
        v.get("vuln_type").and_then(|s| s.as_str()).unwrap_or(""),
        v.get("summary").and_then(|s| s.as_str()).unwrap_or("")
    )
    .to_ascii_lowercase();

    // Exclude keywords take precedence
    for kw in ch
        .exclude_kw
        .split(',')
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        if haystack.contains(&kw.to_ascii_lowercase()) {
            return false;
        }
    }

    let includes: Vec<&str> = ch
        .include_kw
        .split(',')
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .collect();
    if !includes.is_empty()
        && !includes
            .iter()
            .any(|kw| haystack.contains(&kw.to_ascii_lowercase()))
    {
        return false;
    }
    true
}
