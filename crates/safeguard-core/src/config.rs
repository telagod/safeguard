use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};

use crate::error::Result;

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(default)]
pub struct AppConfig {
    pub addr: String,
    pub proxy_addr: Option<String>,
    pub data_dir: PathBuf,
    pub skill_dir: PathBuf,
    pub max_traffic_mb: u64,
    pub max_workers: usize,
    pub db_cache_mb: u64,
    pub global_proxy: Option<String>,
}

impl Default for AppConfig {
    fn default() -> Self {
        Self {
            addr: "127.0.0.1:8787".to_string(),
            proxy_addr: Some("127.0.0.1:8788".to_string()),
            data_dir: PathBuf::from("./data"),
            skill_dir: PathBuf::from("./skills"),
            max_traffic_mb: 512,
            max_workers: 3,
            db_cache_mb: 64,
            global_proxy: None,
        }
    }
}

impl AppConfig {
    /// Load configuration from `path` (if present) and overlay `SAFEGUARD_*` env vars.
    pub fn load(path: Option<&Path>) -> Result<Self> {
        let mut cfg = if let Some(p) = path
            && p.exists()
        {
            let raw = std::fs::read_to_string(p)?;
            serde_json::from_str::<Self>(&raw)?
        } else {
            let default_path = Path::new("safeguard.json");
            if default_path.exists() {
                let raw = std::fs::read_to_string(default_path)?;
                serde_json::from_str::<Self>(&raw)?
            } else {
                Self::default()
            }
        };

        if let Ok(v) = std::env::var("SAFEGUARD_ADDR")
            && !v.trim().is_empty()
        {
            cfg.addr = v;
        }
        if let Ok(v) = std::env::var("SAFEGUARD_PROXY_ADDR") {
            let t = v.trim();
            cfg.proxy_addr = (!t.is_empty()).then(|| t.to_string());
        }
        if let Ok(v) = std::env::var("SAFEGUARD_DATA_DIR")
            && !v.trim().is_empty()
        {
            cfg.data_dir = PathBuf::from(v);
        }
        if let Ok(v) = std::env::var("SAFEGUARD_SKILL_DIR")
            && !v.trim().is_empty()
        {
            cfg.skill_dir = PathBuf::from(v);
        }
        if let Ok(v) = std::env::var("SAFEGUARD_MAX_TRAFFIC_MB")
            && let Ok(n) = v.parse::<u64>()
        {
            cfg.max_traffic_mb = n;
        }
        if let Ok(v) = std::env::var("SAFEGUARD_MAX_WORKERS")
            && let Ok(n) = v.parse::<usize>()
            && n > 0
        {
            cfg.max_workers = n;
        }
        if let Ok(v) = std::env::var("SAFEGUARD_DB_CACHE_MB")
            && let Ok(n) = v.parse::<u64>()
            && n >= 4
        {
            cfg.db_cache_mb = n;
        }
        if let Ok(v) = std::env::var("SAFEGUARD_GLOBAL_PROXY") {
            let t = v.trim();
            cfg.global_proxy = (!t.is_empty()).then(|| t.to_string());
        }

        Ok(cfg)
    }

    pub fn db_path(&self) -> PathBuf {
        self.data_dir.join("safeguard.db")
    }

    pub fn blob_dir(&self) -> PathBuf {
        self.data_dir.join("blobs")
    }

    pub fn ca_dir(&self) -> PathBuf {
        self.data_dir.join("ca")
    }
}
