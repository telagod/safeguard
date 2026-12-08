use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use futures_util::StreamExt;
use reqwest::Client;
use safeguard_storage::Storage;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use tokio::io::AsyncWriteExt;
use tokio::sync::watch;
use tracing::{error, info, warn};

pub const SETTING_UPDATE_REPO: &str = "system.update_repo";
pub const DEFAULT_UPDATE_REPO: &str = "telagod/safeguard";
const MAX_UPDATE_ARCHIVE_BYTES: u64 = 256 * 1024 * 1024; // 256 MiB hard safety cap

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct UpdateSnapshot {
    pub current_version: String,
    pub platform: String,
    pub asset_name: String,
    pub repo: String,
    pub in_container: bool,
    pub can_self_update: bool,
    pub cannot_update_reason: String,
    pub executable_path: String,
    pub phase: String,
    pub progress_pct: u8,
    pub downloaded_bytes: u64,
    pub total_bytes: u64,
    pub message: String,
    pub latest_version: Option<String>,
    pub has_update: bool,
    pub release_url: Option<String>,
    pub release_notes: String,
    pub published_at: Option<String>,
    pub download_url: Option<String>,
    pub checksums_url: Option<String>,
    pub last_checked_at: i64,
    pub error: Option<String>,
}

#[derive(Deserialize)]
struct GhRelease {
    tag_name: String,
    #[serde(default)]
    html_url: String,
    #[serde(default)]
    body: Option<String>,
    #[serde(default)]
    published_at: Option<String>,
    #[serde(default)]
    assets: Vec<GhAsset>,
}

#[derive(Deserialize)]
struct GhAsset {
    name: String,
    browser_download_url: String,
}

pub struct UpdateManager {
    storage: Arc<Storage>,
    state: Mutex<UpdateSnapshot>,
    busy: AtomicBool,
    restart_tx: watch::Sender<bool>,
}

impl UpdateManager {
    pub fn new(storage: Arc<Storage>) -> Self {
        let (restart_tx, _) = watch::channel(false);
        let initial = build_base_snapshot(&storage);
        Self {
            storage,
            state: Mutex::new(initial),
            busy: AtomicBool::new(false),
            restart_tx,
        }
    }

    pub fn subscribe_restart(&self) -> watch::Receiver<bool> {
        self.restart_tx.subscribe()
    }

    pub fn snapshot(&self) -> UpdateSnapshot {
        self.state
            .lock()
            .unwrap_or_else(|e| e.into_inner())
            .clone()
    }

    pub fn set_repo(&self, repo: &str) -> Result<UpdateSnapshot, String> {
        let clean = validate_repo_slug(repo)?;
        self.storage
            .set_setting(SETTING_UPDATE_REPO, &clean)
            .map_err(|e| e.to_string())?;
        let mut guard = self.state.lock().unwrap_or_else(|e| e.into_inner());
        guard.repo = clean;
        Ok(guard.clone())
    }

    pub async fn check_update(
        &self,
        repo_override: Option<&str>,
        proxy_url: Option<&str>,
    ) -> Result<UpdateSnapshot, String> {
        let repo = if let Some(r) = repo_override.map(str::trim).filter(|s| !s.is_empty()) {
            validate_repo_slug(r)?
        } else {
            self.snapshot().repo
        };
        let asset_name = current_asset_name();

        {
            let mut g = self.state.lock().unwrap_or_else(|e| e.into_inner());
            if g.phase == "downloading" || g.phase == "verifying" || g.phase == "installing" {
                return Ok(g.clone());
            }
            g.repo = repo.clone();
            g.phase = "checking".into();
            g.message = format!("正在查询 GitHub Releases ({repo})...");
            g.error = None;
        }

        let client = build_update_client(proxy_url, Duration::from_secs(20))?;
        let api_url = format!("https://api.github.com/repos/{repo}/releases/latest");
        let mut req = client
            .get(&api_url)
            .header("Accept", "application/vnd.github+json")
            .header("X-GitHub-Api-Version", "2022-11-28");
        if let Ok(tok) = std::env::var("SAFEGUARD_GITHUB_TOKEN")
            && !tok.trim().is_empty()
        {
            req = req.bearer_auth(tok.trim());
        }

        let resp = match req.send().await {
            Ok(r) => r,
            Err(e) => {
                let msg = format!("连接 GitHub Releases 失败: {e}");
                self.set_error(msg.clone());
                return Err(msg);
            }
        };

        if resp.status() == reqwest::StatusCode::NOT_FOUND {
            let now = now_ts();
            let mut g = self.state.lock().unwrap_or_else(|e| e.into_inner());
            g.phase = "up_to_date".into();
            g.has_update = false;
            g.latest_version = None;
            g.last_checked_at = now;
            g.message = format!("仓库 {repo} 尚未发布正式 Release 版本");
            g.error = None;
            return Ok(g.clone());
        }

        if !resp.status().is_success() {
            let status = resp.status();
            let body = resp.text().await.unwrap_or_default();
            let snippet: String = body.chars().take(180).collect();
            let msg = format!("GitHub API 返回 HTTP {status}: {snippet}");
            self.set_error(msg.clone());
            return Err(msg);
        }

        let rel: GhRelease = match resp.json().await {
            Ok(r) => r,
            Err(e) => {
                let msg = format!("解析 Release 元数据失败: {e}");
                self.set_error(msg.clone());
                return Err(msg);
            }
        };

        let latest_clean = rel.tag_name.trim().trim_start_matches('v').to_string();
        let current = env!("CARGO_PKG_VERSION").to_string();
        let has_update = compare_semver(&latest_clean, &current).is_gt();
        let matched_asset = rel.assets.iter().find(|a| a.name == asset_name);
        let checksums_asset = rel.assets.iter().find(|a| a.name == "SHA256SUMS");

        let now = now_ts();
        let mut g = self.state.lock().unwrap_or_else(|e| e.into_inner());
        g.latest_version = Some(latest_clean.clone());
        g.has_update = has_update;
        g.release_url = (!rel.html_url.is_empty()).then_some(rel.html_url);
        g.release_notes = rel.body.unwrap_or_default().chars().take(6000).collect();
        g.published_at = rel.published_at;
        g.download_url = matched_asset.map(|a| a.browser_download_url.clone());
        g.checksums_url = checksums_asset.map(|a| a.browser_download_url.clone());
        g.last_checked_at = now;
        g.error = None;
        g.progress_pct = 0;
        g.downloaded_bytes = 0;
        g.total_bytes = 0;
        if has_update {
            g.phase = "available".into();
            g.message = if g.download_url.is_some() {
                format!("发现新版本 v{latest_clean}（当前 v{current}）")
            } else {
                format!("发现新版本 v{latest_clean}，但未找到当前平台产物 ({asset_name})")
            };
        } else {
            g.phase = "up_to_date".into();
            g.message = format!("当前已是最新版本 v{current}");
        }
        Ok(g.clone())
    }

    pub fn start_apply_update(
        self: &Arc<Self>,
        proxy_url: Option<String>,
        force: bool,
    ) -> Result<UpdateSnapshot, String> {
        let snap = self.snapshot();
        if !snap.can_self_update {
            return Err(if snap.cannot_update_reason.is_empty() {
                "当前运行环境不支持应用内替换二进制".into()
            } else {
                snap.cannot_update_reason
            });
        }
        if !snap.has_update && !force {
            return Err("当前没有可安装的新版本，请先执行「检查更新」".into());
        }
        let download_url = snap
            .download_url
            .clone()
            .ok_or_else(|| format!("未找到当前平台 ({}) 的发布包下载地址", snap.asset_name))?;
        let checksums_url = snap.checksums_url.clone();
        let asset_name = snap.asset_name.clone();
        let target_version = snap
            .latest_version
            .clone()
            .unwrap_or_else(|| "latest".into());

        if self
            .busy
            .compare_exchange(false, true, Ordering::SeqCst, Ordering::SeqCst)
            .is_err()
        {
            return Ok(self.snapshot());
        }

        {
            let mut g = self.state.lock().unwrap_or_else(|e| e.into_inner());
            g.phase = "downloading".into();
            g.progress_pct = 5;
            g.downloaded_bytes = 0;
            g.total_bytes = 0;
            g.error = None;
            g.message = format!("正在下载 v{target_version} ({asset_name})...");
        }

        let this = self.clone();
        tokio::spawn(async move {
            let res = this
                .run_apply_pipeline(
                    &download_url,
                    checksums_url.as_deref(),
                    &asset_name,
                    &target_version,
                    proxy_url.as_deref(),
                )
                .await;
            this.busy.store(false, Ordering::SeqCst);
            if let Err(err) = res {
                error!(error = %err, "in-app hot update failed");
                this.set_error(err);
            }
        });

        Ok(self.snapshot())
    }

    async fn run_apply_pipeline(
        &self,
        download_url: &str,
        checksums_url: Option<&str>,
        asset_name: &str,
        target_version: &str,
        proxy_url: Option<&str>,
    ) -> Result<(), String> {
        let exe_path =
            std::env::current_exe().map_err(|e| format!("无法定位当前可执行文件: {e}"))?;
        let exe_dir = exe_path
            .parent()
            .ok_or_else(|| "无法解析当前可执行文件目录".to_string())?
            .to_path_buf();

        let client = build_update_client(proxy_url, Duration::from_secs(300))?;

        // 1. Download archive with streaming progress + SHA-256 hashing
        let archive_tmp = exe_dir.join(format!(".safeguard-update-{}.tmp", now_ts()));
        let resp = client
            .get(download_url)
            .send()
            .await
            .map_err(|e| format!("下载发布包失败: {e}"))?;
        if !resp.status().is_success() {
            return Err(format!("下载发布包返回 HTTP {}", resp.status()));
        }
        let total = resp.content_length().unwrap_or(0);
        if total > MAX_UPDATE_ARCHIVE_BYTES {
            return Err(format!("发布包体积超限 ({total} bytes)"));
        }

        let mut file = tokio::fs::File::create(&archive_tmp)
            .await
            .map_err(|e| format!("创建临时下载文件失败: {e}"))?;
        let mut hasher = Sha256::new();
        let mut downloaded: u64 = 0;

        let mut stream = resp.bytes_stream();
        while let Some(chunk_res) = stream.next().await {
            let chunk = match chunk_res {
                Ok(c) => c,
                Err(e) => {
                    let _ = tokio::fs::remove_file(&archive_tmp).await;
                    return Err(format!("读取下载流失败: {e}"));
                }
            };
            downloaded = downloaded.saturating_add(chunk.len() as u64);
            if downloaded > MAX_UPDATE_ARCHIVE_BYTES {
                let _ = tokio::fs::remove_file(&archive_tmp).await;
                return Err("发布包下载体积超过 256 MiB 安全上限".into());
            }
            hasher.update(&chunk);
            if let Err(e) = file.write_all(&chunk).await {
                let _ = tokio::fs::remove_file(&archive_tmp).await;
                return Err(format!("写入临时文件失败: {e}"));
            }
            let pct = if total > 0 {
                (10 + ((downloaded as f64 / total as f64) * 65.0) as u8).min(75)
            } else {
                45
            };
            let mut g = self.state.lock().unwrap_or_else(|e| e.into_inner());
            g.downloaded_bytes = downloaded;
            g.total_bytes = total;
            g.progress_pct = pct;
        }
        file.flush()
            .await
            .map_err(|e| format!("刷盘临时文件失败: {e}"))?;
        drop(file);

        let actual_sha = format!("{:x}", hasher.finalize());

        // 2. Verify SHA-256 against SHA256SUMS
        {
            let mut g = self.state.lock().unwrap_or_else(|e| e.into_inner());
            g.phase = "verifying".into();
            g.progress_pct = 80;
            g.message = "正在校验 SHA-256 完整性...".into();
        }

        if let Some(cs_url) = checksums_url {
            let cs_resp = client
                .get(cs_url)
                .send()
                .await
                .map_err(|e| format!("拉取 SHA256SUMS 失败: {e}"))?;
            if !cs_resp.status().is_success() {
                let _ = tokio::fs::remove_file(&archive_tmp).await;
                return Err(format!("拉取 SHA256SUMS 返回 HTTP {}", cs_resp.status()));
            }
            let cs_text = cs_resp
                .text()
                .await
                .map_err(|e| format!("读取 SHA256SUMS 失败: {e}"))?;
            let expected = parse_sha256sums(&cs_text, asset_name).ok_or_else(|| {
                let _ = std::fs::remove_file(&archive_tmp);
                format!("SHA256SUMS 中未找到 {asset_name} 的校验值")
            })?;
            if !expected.eq_ignore_ascii_case(&actual_sha) {
                let _ = tokio::fs::remove_file(&archive_tmp).await;
                return Err(format!(
                    "SHA-256 校验不匹配！期望 {expected}，实际 {actual_sha}"
                ));
            }
            info!(asset = %asset_name, sha256 = %actual_sha, "update archive SHA-256 verified");
        } else {
            warn!("release has no SHA256SUMS asset; proceeding with binary smoke test only");
        }

        // 3. Extract, smoke-test & atomic swap
        {
            let mut g = self.state.lock().unwrap_or_else(|e| e.into_inner());
            g.phase = "installing".into();
            g.progress_pct = 88;
            g.message = "正在解压、验证二进制并执行原子替换...".into();
        }

        let stage_dir = exe_dir.join(format!(".safeguard-stage-{}", now_ts()));
        let archive_clone = archive_tmp.clone();
        let stage_clone = stage_dir.clone();
        let exe_clone = exe_path.clone();

        let swap_res = tokio::task::spawn_blocking(move || -> Result<String, String> {
            let res = extract_verify_and_swap(&archive_clone, &stage_clone, &exe_clone);
            let _ = std::fs::remove_file(&archive_clone);
            let _ = std::fs::remove_dir_all(&stage_clone);
            res
        })
        .await
        .map_err(|e| format!("安装线程异常: {e}"))?;

        let verified_ver_out = swap_res?;
        info!(
            target_version = %target_version,
            smoke_output = %verified_ver_out,
            exe = %exe_path.display(),
            "new binary verified and atomically installed"
        );

        // 4. Signal graceful hot-restart
        {
            let mut g = self.state.lock().unwrap_or_else(|e| e.into_inner());
            g.phase = "restarting".into();
            g.progress_pct = 100;
            g.message = format!(
                "v{target_version} 已校验并原子替换完成，正在平滑热重启服务..."
            );
        }

        tokio::time::sleep(Duration::from_millis(800)).await;
        let _ = self.restart_tx.send(true);
        Ok(())
    }

    fn set_error(&self, msg: String) {
        let mut g = self.state.lock().unwrap_or_else(|e| e.into_inner());
        g.phase = "error".into();
        g.error = Some(msg.clone());
        g.message = msg;
    }
}

fn extract_verify_and_swap(
    archive_path: &Path,
    stage_dir: &Path,
    exe_path: &Path,
) -> Result<String, String> {
    std::fs::create_dir_all(stage_dir).map_err(|e| format!("创建临时解压目录失败: {e}"))?;

    let status = std::process::Command::new("tar")
        .arg("-xzf")
        .arg(archive_path)
        .arg("-C")
        .arg(stage_dir)
        .status()
        .map_err(|e| format!("调用 tar 解压失败: {e}"))?;
    if !status.success() {
        return Err(format!("tar 解压失败，退出码: {status}"));
    }

    let bin_name = if cfg!(windows) {
        "safeguard.exe"
    } else {
        "safeguard"
    };
    let extracted_bin = find_binary_in_stage(stage_dir, bin_name)
        .ok_or_else(|| format!("发布包中未找到 {bin_name} 可执行文件"))?;

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&extracted_bin, std::fs::Permissions::from_mode(0o755))
            .map_err(|e| format!("设置执行权限失败: {e}"))?;
    }

    // Smoke-test the new binary before touching the live executable!
    let smoke = std::process::Command::new(&extracted_bin)
        .arg("--version")
        .output()
        .map_err(|e| format!("新二进制自检运行失败: {e}"))?;
    if !smoke.status.success() {
        let stderr = String::from_utf8_lossy(&smoke.stderr);
        return Err(format!("新二进制 --version 自检失败: {stderr}"));
    }
    let ver_stdout = String::from_utf8_lossy(&smoke.stdout).trim().to_string();
    if !ver_stdout.to_ascii_lowercase().contains("safeguard") {
        return Err(format!("新二进制版本输出异常: {ver_stdout}"));
    }

    // Move staged binary next to target executable so rename is atomic on same mount
    let parent = exe_path
        .parent()
        .ok_or_else(|| "无法获取可执行文件父目录".to_string())?;
    let staged_sibling = parent.join(".safeguard.new");
    std::fs::copy(&extracted_bin, &staged_sibling)
        .map_err(|e| format!("复制新二进制到同目录失败: {e}"))?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&staged_sibling, std::fs::Permissions::from_mode(0o755))
            .map_err(|e| format!("设置新二进制权限失败: {e}"))?;
    }

    // Best-effort backup of previous executable for instant manual rollback if ever needed
    let backup_path = parent.join(".safeguard.bak");
    let _ = std::fs::copy(exe_path, &backup_path);

    // Atomic replacement (on Linux/Unix, renaming over a running binary unlinks old inode cleanly)
    std::fs::rename(&staged_sibling, exe_path).map_err(|e| {
        let _ = std::fs::remove_file(&staged_sibling);
        format!("原子替换可执行文件失败: {e}")
    })?;

    Ok(ver_stdout)
}

fn find_binary_in_stage(dir: &Path, bin_name: &str) -> Option<PathBuf> {
    let direct = dir.join(bin_name);
    if direct.is_file() {
        return Some(direct);
    }
    if let Ok(entries) = std::fs::read_dir(dir) {
        for entry in entries.flatten() {
            let p = entry.path();
            if p.is_dir() {
                let candidate = p.join(bin_name);
                if candidate.is_file() {
                    return Some(candidate);
                }
            }
        }
    }
    None
}

fn build_base_snapshot(storage: &Storage) -> UpdateSnapshot {
    let repo = std::env::var("SAFEGUARD_UPDATE_REPO")
        .ok()
        .and_then(|s| validate_repo_slug(&s).ok())
        .or_else(|| {
            storage
                .get_setting(SETTING_UPDATE_REPO)
                .ok()
                .flatten()
                .and_then(|s| validate_repo_slug(&s).ok())
        })
        .unwrap_or_else(|| DEFAULT_UPDATE_REPO.to_string());

    let in_container = detect_in_container();
    let exe_path = std::env::current_exe().ok();
    let executable_path = exe_path
        .as_ref()
        .map(|p| p.display().to_string())
        .unwrap_or_default();

    let (can_self_update, cannot_update_reason) = if cfg!(windows) {
        (
            false,
            "Windows 平台暂不支持运行中热替换，请下载新版 ZIP 覆盖重启".to_string(),
        )
    } else if in_container {
        (
            false,
            "当前运行在容器环境中，建议通过镜像拉取升级：docker compose pull && docker compose up -d"
                .to_string(),
        )
    } else if let Some(ref p) = exe_path {
        if is_dir_writable(p.parent()) {
            (true, String::new())
        } else {
            (
                false,
                format!(
                    "当前进程对二进制目录 ({}) 无写权限，请使用具有权限的运行账户或通过 systemd/脚本升级",
                    p.parent()
                        .map(|d| d.display().to_string())
                        .unwrap_or_default()
                ),
            )
        }
    } else {
        (false, "无法定位当前可执行文件路径".to_string())
    };

    UpdateSnapshot {
        current_version: env!("CARGO_PKG_VERSION").to_string(),
        platform: current_platform_slug(),
        asset_name: current_asset_name(),
        repo,
        in_container,
        can_self_update,
        cannot_update_reason,
        executable_path,
        phase: "idle".to_string(),
        progress_pct: 0,
        downloaded_bytes: 0,
        total_bytes: 0,
        message: "点击「检查更新」获取最新 Release 版本".to_string(),
        latest_version: None,
        has_update: false,
        release_url: None,
        release_notes: String::new(),
        published_at: None,
        download_url: None,
        checksums_url: None,
        last_checked_at: 0,
        error: None,
    }
}

fn detect_in_container() -> bool {
    if std::env::var("SAFEGUARD_IN_CONTAINER")
        .ok()
        .is_some_and(|v| matches!(v.trim().to_ascii_lowercase().as_str(), "1" | "true" | "yes"))
    {
        return true;
    }
    Path::new("/.dockerenv").exists() || Path::new("/run/.containerenv").exists()
}

fn is_dir_writable(dir: Option<&Path>) -> bool {
    let Some(d) = dir else {
        return false;
    };
    let probe = d.join(format!(".safeguard-write-probe-{}", std::process::id()));
    match std::fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .open(&probe)
    {
        Ok(_) => {
            let _ = std::fs::remove_file(&probe);
            true
        }
        Err(_) => false,
    }
}

fn build_update_client(proxy_url: Option<&str>, timeout: Duration) -> Result<Client, String> {
    let mut builder = Client::builder()
        .user_agent(format!("safeguard/{}", env!("CARGO_PKG_VERSION")))
        .timeout(timeout)
        .redirect(reqwest::redirect::Policy::limited(6));
    if let Some(p) = proxy_url.map(str::trim).filter(|s| !s.is_empty()) {
        let proxy = reqwest::Proxy::all(p).map_err(|e| format!("代理配置无效: {e}"))?;
        builder = builder.proxy(proxy);
    }
    builder
        .build()
        .map_err(|e| format!("初始化 HTTP 客户端失败: {e}"))
}

pub fn current_platform_slug() -> String {
    let os = match std::env::consts::OS {
        "macos" => "darwin",
        other => other,
    };
    let arch = match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        other => other,
    };
    format!("{os}-{arch}")
}

pub fn current_asset_name() -> String {
    let ext = if cfg!(windows) { "zip" } else { "tar.gz" };
    format!("safeguard-{}.{ext}", current_platform_slug())
}

pub fn validate_repo_slug(raw: &str) -> Result<String, String> {
    let s = raw.trim().trim_matches('/');
    let Some((owner, repo)) = s.split_once('/') else {
        return Err("仓库格式必须为 owner/repo（例如 telagod/safeguard）".into());
    };
    let valid_part = |p: &str| {
        !p.is_empty()
            && p.len() <= 80
            && !p.contains("..")
            && p.bytes()
                .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'-' | b'_' | b'.'))
    };
    if !valid_part(owner) || !valid_part(repo) || repo.contains('/') {
        return Err("仓库名称包含非法字符，仅允许 owner/repo 格式".into());
    }
    Ok(format!("{owner}/{repo}"))
}

pub fn compare_semver(a: &str, b: &str) -> std::cmp::Ordering {
    let parse = |s: &str| -> ([u64; 3], bool) {
        let trimmed = s.trim().trim_start_matches(['v', 'V']);
        let (core, has_pre) = match trimmed.split_once('-') {
            Some((c, _)) => (c, true),
            None => (trimmed, false),
        };
        let mut nums = [0u64; 3];
        for (idx, part) in core.split('.').take(3).enumerate() {
            nums[idx] = part.parse::<u64>().unwrap_or(0);
        }
        (nums, has_pre)
    };
    let (na, pre_a) = parse(a);
    let (nb, pre_b) = parse(b);
    match na.cmp(&nb) {
        std::cmp::Ordering::Equal => {
            // Release (no pre-release suffix) is newer than pre-release of same version
            match (pre_a, pre_b) {
                (false, true) => std::cmp::Ordering::Greater,
                (true, false) => std::cmp::Ordering::Less,
                _ => std::cmp::Ordering::Equal,
            }
        }
        ord => ord,
    }
}

pub fn parse_sha256sums(content: &str, asset_name: &str) -> Option<String> {
    for line in content.lines() {
        let trimmed = line.trim();
        if trimmed.is_empty() || trimmed.starts_with('#') {
            continue;
        }
        let mut parts = trimmed.split_whitespace();
        let hash = parts.next()?;
        let fname = parts.next()?.trim_start_matches('*');
        let base = Path::new(fname)
            .file_name()
            .and_then(|s| s.to_str())
            .unwrap_or(fname);
        if (base == asset_name || fname == asset_name)
            && hash.len() == 64
            && hash.bytes().all(|b| b.is_ascii_hexdigit())
        {
            return Some(hash.to_ascii_lowercase());
        }
    }
    None
}

fn now_ts() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::cmp::Ordering;

    #[test]
    fn semver_comparison_handles_tags_and_prereleases() {
        assert_eq!(compare_semver("v0.2.0", "0.1.0"), Ordering::Greater);
        assert_eq!(compare_semver("0.10.0", "0.2.9"), Ordering::Greater);
        assert_eq!(compare_semver("v1.0.0", "1.0.0"), Ordering::Equal);
        assert_eq!(compare_semver("0.2.0-rc1", "0.2.0"), Ordering::Less);
        assert_eq!(compare_semver("0.2.0", "0.2.0-rc1"), Ordering::Greater);
        assert_eq!(compare_semver("0.1.0", "0.1.1"), Ordering::Less);
    }

    #[test]
    fn sha256sums_parser_matches_exact_asset_only() {
        let sample = "\
aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  safeguard-linux-amd64.tar.gz
bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb *dist/safeguard-darwin-arm64.tar.gz
";
        assert_eq!(
            parse_sha256sums(sample, "safeguard-linux-amd64.tar.gz").as_deref(),
            Some("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
        );
        assert_eq!(
            parse_sha256sums(sample, "safeguard-darwin-arm64.tar.gz").as_deref(),
            Some("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
        );
        assert!(parse_sha256sums(sample, "safeguard-linux-arm64.tar.gz").is_none());
    }

    #[test]
    fn repo_slug_validation_blocks_ssrf_and_traversal() {
        assert_eq!(
            validate_repo_slug("telagod/safeguard").unwrap(),
            "telagod/safeguard"
        );
        assert!(validate_repo_slug("https://evil.com/a/b").is_err());
        assert!(validate_repo_slug("../etc/passwd").is_err());
        assert!(validate_repo_slug("onlyone").is_err());
        assert!(validate_repo_slug("a/b/c").is_err());
    }
}
