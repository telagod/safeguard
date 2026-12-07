use std::collections::VecDeque;
use std::sync::Mutex;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{SystemTime, UNIX_EPOCH};

use serde::Serialize;
use tokio::sync::broadcast;

const MAX_LOG_ENTRIES: usize = 500;

#[derive(Debug, Clone, Serialize)]
pub struct ServerLogEntry {
    pub id: u64,
    pub ts: i64,
    pub level: String,
    pub target: String,
    pub message: String,
}

pub struct LogHub {
    next_id: AtomicU64,
    buf: Mutex<VecDeque<ServerLogEntry>>,
    tx: broadcast::Sender<ServerLogEntry>,
}

impl Default for LogHub {
    fn default() -> Self {
        Self::new()
    }
}

impl LogHub {
    pub fn new() -> Self {
        let (tx, _) = broadcast::channel(256);
        Self {
            next_id: AtomicU64::new(1),
            buf: Mutex::new(VecDeque::with_capacity(MAX_LOG_ENTRIES)),
            tx,
        }
    }

    pub fn push(&self, level: &str, target: &str, message: impl Into<String>) {
        let now = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_secs() as i64)
            .unwrap_or(0);
        let entry = ServerLogEntry {
            id: self.next_id.fetch_add(1, Ordering::Relaxed),
            ts: now,
            level: level.to_ascii_lowercase(),
            target: target.to_string(),
            message: message.into(),
        };
        {
            let mut guard = self.buf.lock().expect("log hub lock");
            if guard.len() >= MAX_LOG_ENTRIES {
                guard.pop_front();
            }
            guard.push_back(entry.clone());
        }
        let _ = self.tx.send(entry);
    }

    pub fn recent(&self, limit: usize) -> Vec<ServerLogEntry> {
        let cap = limit.clamp(1, MAX_LOG_ENTRIES);
        let guard = self.buf.lock().expect("log hub lock");
        guard.iter().rev().take(cap).cloned().collect()
    }

    pub fn subscribe(&self) -> broadcast::Receiver<ServerLogEntry> {
        self.tx.subscribe()
    }
}
