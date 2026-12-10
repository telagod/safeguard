use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use dashmap::DashMap;
use serde::Serialize;
use tokio::process::{Child, Command};
use tokio::sync::watch;
use tracing::{debug, info, warn};

const MIB: u64 = 1024 * 1024;
const GIB: u64 = 1024 * MIB;

#[derive(Debug, Clone, Serialize)]
pub struct SandboxStats {
    pub cgroup_v2_active: bool,
    pub bwrap_active: bool,
    pub cgroup_root: Option<String>,
    pub active_execs: usize,
    pub active_shells: usize,
    pub total_spawned: u64,
    pub total_reaped: u64,
    pub total_escaped_killed: u64,
    pub total_output_flood_killed: u64,
}

/// Detect once whether Linux `bwrap` (bubblewrap) unprivileged mount-namespace isolation works.
pub fn bwrap_available() -> bool {
    #[cfg(target_os = "linux")]
    {
        if std::env::var("SAFEGUARD_DISABLE_BWRAP").as_deref() == Ok("1") {
            return false;
        }
        static PROBE: std::sync::OnceLock<bool> = std::sync::OnceLock::new();
        *PROBE.get_or_init(|| {
            std::process::Command::new("bwrap")
                .args(["--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--", "true"])
                .stdout(std::process::Stdio::null())
                .stderr(std::process::Stdio::null())
                .status()
                .is_ok_and(|s| s.success())
        })
    }
    #[cfg(not(target_os = "linux"))]
    {
        false
    }
}

/// Build a `sh -c <cmd>` command with scrubbed environment variables and (on Linux with `bwrap`)
/// read-only host filesystem isolation that hides `data_dir` (`safeguard.db`, `jwt.key`, `ca.key`)
/// while granting read-write access strictly to `ws_root` (with disk-backed `/tmp` scratch isolation).
pub fn build_sandboxed_shell_command(
    shell_cmd: &str,
    ws_root: &Path,
    data_dir: Option<&Path>,
    proxy_addr: Option<&str>,
    ca_pem: Option<&Path>,
    extra_envs: &[(String, String)],
) -> Command {
    build_sandboxed_shell_command_scoped(
        shell_cmd, ws_root, None, data_dir, proxy_addr, ca_pem, extra_envs,
    )
}

pub fn build_sandboxed_shell_command_scoped(
    shell_cmd: &str,
    ws_root: &Path,
    scratch_scope: Option<&str>,
    data_dir: Option<&Path>,
    proxy_addr: Option<&str>,
    ca_pem: Option<&Path>,
    extra_envs: &[(String, String)],
) -> Command {
    let ws_canon = std::fs::canonicalize(ws_root).unwrap_or_else(|_| ws_root.to_path_buf());
    let ws_tmp = if let Some(sc) = scratch_scope.filter(|s| !s.trim().is_empty()) {
        ws_canon
            .join(".tmp")
            .join(crate::workspace::sanitize_scratch_scope(sc))
    } else {
        ws_canon.join(".tmp")
    };
    let _ = std::fs::create_dir_all(&ws_tmp);

    let ca_canon = ca_pem.and_then(|ca| std::fs::canonicalize(ca).ok());
    let dd_canon = data_dir.map(|dd| std::fs::canonicalize(dd).unwrap_or_else(|_| dd.to_path_buf()));
    let bwrap_on = bwrap_available();
    let under_system_tmp = ws_canon.starts_with("/tmp")
        || ca_canon.as_ref().is_some_and(|p| p.starts_with("/tmp"))
        || dd_canon.as_ref().is_some_and(|p| p.starts_with("/tmp"));

    let mut command = if bwrap_on {
        let mut c = Command::new("bwrap");
        c.args(["--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc"]);
        if under_system_tmp {
            c.args(["--tmpfs", "/tmp"]);
        }
        // Hide Safeguard's data directory (DB, jwt.key, ca.key) completely from child processes.
        if let Some(ref dd) = dd_canon {
            c.arg("--tmpfs").arg(dd);
        }
        // Re-bind only the task workspace writable (and CA cert read-only if present inside data_dir).
        c.arg("--bind").arg(&ws_canon).arg(&ws_canon);
        if let Some(ref ca) = ca_canon {
            c.arg("--ro-bind").arg(ca).arg(ca);
        }
        // Hide user home dotfiles (~/.ssh, ~/.config, ~/.aws, etc.) when HOME != ws_canon.
        if let Ok(home) = std::env::var("HOME")
            && !home.trim().is_empty()
            && !ws_canon.starts_with(&home)
        {
            c.arg("--tmpfs").arg(&home);
        }
        // Outside /tmp-based tests, bind disk-backed scoped `.tmp` onto `/tmp` so host tmpfs RAM
        // is never consumed by worker downloads or artifacts.
        if !under_system_tmp {
            c.arg("--bind").arg(&ws_tmp).arg("/tmp");
        }
        c.arg("--chdir").arg(&ws_canon);
        c.arg("--die-with-parent");
        c.args(["--", "sh", "-c", shell_cmd]);
        c
    } else {
        let mut c = Command::new("sh");
        c.arg("-c").arg(shell_cmd).current_dir(&ws_canon);
        c
    };

    // Scrub host environment to prevent leaking host API tokens/secrets.
    command.env_clear();
    let safe_path = std::env::var("PATH")
        .unwrap_or_else(|_| "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin".into());
    let tmpdir_env: &Path = if bwrap_on && !under_system_tmp {
        Path::new("/tmp")
    } else {
        &ws_tmp
    };
    command
        .env("PATH", safe_path)
        .env("HOME", &ws_canon)
        .env("TMPDIR", tmpdir_env)
        .env("LANG", "C.UTF-8")
        .env("TERM", "xterm-256color")
        .env("NO_PROXY", "")
        .env("no_proxy", "");

    if let Some(proxy) = proxy_addr {
        let p = if proxy.starts_with("http") {
            proxy.to_string()
        } else {
            format!("http://{proxy}")
        };
        command
            .env("HTTP_PROXY", &p)
            .env("HTTPS_PROXY", &p)
            .env("http_proxy", &p)
            .env("https_proxy", &p);
    }
    if let Some(ca) = ca_pem {
        command
            .env("SSL_CERT_FILE", ca)
            .env("REQUESTS_CA_BUNDLE", ca)
            .env("CURL_CA_BUNDLE", ca)
            .env("NODE_EXTRA_CA_CERTS", ca);
    }
    for (k, v) in extra_envs {
        command.env(k, v);
    }
    command
}

#[derive(Debug, Clone, Copy)]
pub struct ExecLimits {
    pub pids_max: u64,
    pub memory_max_bytes: u64,
    pub swap_max_bytes: u64,
    pub cpu_quota_pct: u32,
}

impl ExecLimits {
    pub fn for_command() -> Self {
        let host_ram = host_mem_total_bytes();
        let mem = (host_ram / 4).clamp(256 * MIB, 1536 * MIB);
        Self {
            pids_max: 96,
            memory_max_bytes: mem,
            swap_max_bytes: 512 * MIB,
            cpu_quota_pct: 200,
        }
    }

    pub fn for_task() -> Self {
        let host_ram = host_mem_total_bytes();
        let mem = (host_ram.saturating_mul(55) / 100).clamp(768 * MIB, 4 * GIB);
        let cpus = std::thread::available_parallelism()
            .map(|n| n.get() as u32)
            .unwrap_or(2);
        let quota = cpus.saturating_sub(1).saturating_mul(100).clamp(200, 400);
        Self {
            pids_max: 512,
            memory_max_bytes: mem,
            swap_max_bytes: GIB,
            cpu_quota_pct: quota,
        }
    }

    pub fn for_shell() -> Self {
        let host_ram = host_mem_total_bytes();
        let mem = (host_ram / 6).clamp(128 * MIB, 512 * MIB);
        Self {
            pids_max: 32,
            memory_max_bytes: mem,
            swap_max_bytes: 256 * MIB,
            cpu_quota_pct: 100,
        }
    }
}

fn host_mem_total_bytes() -> u64 {
    #[cfg(target_os = "linux")]
    {
        if let Ok(txt) = std::fs::read_to_string("/proc/meminfo") {
            for line in txt.lines() {
                if let Some(rest) = line.strip_prefix("MemTotal:")
                    && let Some(kb_str) = rest.split_whitespace().next()
                    && let Ok(kb) = kb_str.parse::<u64>()
                {
                    return kb.saturating_mul(1024);
                }
            }
        }
    }
    4 * GIB
}

pub async fn wait_cancelled(rx: &mut watch::Receiver<bool>) {
    if *rx.borrow() {
        return;
    }
    loop {
        if rx.changed().await.is_err() {
            std::future::pending::<()>().await;
        }
        if *rx.borrow() {
            return;
        }
    }
}

#[derive(Debug)]
pub struct ActiveExec {
    pub exec_id: u64,
    pub task_id: i64,
    pub intent_id: Option<i64>,
    pub is_shell: bool,
    pub token: String,
    pub pgid: i32,
    pub cgroup_dir: Option<PathBuf>,
    reaped: AtomicBool,
}

#[cfg(target_os = "linux")]
#[derive(Debug, Clone)]
struct CgroupV2Manager {
    exec_root: PathBuf,
}

#[cfg(target_os = "linux")]
impl CgroupV2Manager {
    fn detect_and_init() -> Option<Self> {
        let cgroup_txt = std::fs::read_to_string("/proc/self/cgroup").ok()?;
        let rel = cgroup_txt.lines().find_map(|line| {
            let rest = line.strip_prefix("0::")?;
            Some(rest.trim())
        })?;
        if rel.is_empty() || rel == "/" {
            return None;
        }
        let rel_trimmed = rel.trim_start_matches('/');
        let unit_dir = PathBuf::from("/sys/fs/cgroup").join(rel_trimmed);
        let in_service_leaf = unit_dir.file_name().is_some_and(|n| n == "service");
        let base_dir = if in_service_leaf {
            unit_dir.parent()?.to_path_buf()
        } else {
            if !rel_trimmed.ends_with(".service") && !only_self_in_procs(&unit_dir) {
                return None;
            }
            unit_dir.clone()
        };

        if !base_dir.join("cgroup.procs").exists() || !base_dir.join("cgroup.controllers").exists() {
            return None;
        }

        let service_dir = base_dir.join("service");
        let exec_root = base_dir.join("exec");
        if std::fs::create_dir_all(&service_dir).is_err() {
            return None;
        }
        if std::fs::create_dir_all(&exec_root).is_err() {
            return None;
        }

        if unit_dir == base_dir
            && std::fs::write(service_dir.join("cgroup.procs"), format!("{}\n", std::process::id()))
                .is_err()
        {
            return None;
        }

        enable_subtree_controllers(&base_dir);
        enable_subtree_controllers(&exec_root);

        // Sweep any leftover sub-cgroups from an unclean crash/restart.
        if let Ok(entries) = std::fs::read_dir(&exec_root) {
            let mut swept_procs = 0u64;
            let mut swept_dirs = 0u64;
            for entry in entries.flatten() {
                let p = entry.path();
                if p.is_dir() {
                    swept_procs += kill_cgroup_tree(&p);
                    swept_dirs += 1;
                }
            }
            if swept_dirs > 0 || swept_procs > 0 {
                info!(
                    swept_dirs,
                    swept_procs, "swept stale cgroup trees from previous run"
                );
            }
        }

        Some(Self { exec_root })
    }

    fn prepare_exec_cgroup(
        &self,
        task_id: i64,
        exec_id: u64,
        limits: &ExecLimits,
    ) -> Option<(PathBuf, std::fs::File)> {
        let task_dir = self.exec_root.join(format!("task-{task_id}"));
        if std::fs::create_dir_all(&task_dir).is_err() {
            return None;
        }
        enable_subtree_controllers(&task_dir);
        apply_cgroup_limits(&task_dir, &ExecLimits::for_task());

        let run_dir = task_dir.join(format!("run-{exec_id}"));
        if std::fs::create_dir_all(&run_dir).is_err() {
            return None;
        }
        apply_cgroup_limits(&run_dir, limits);

        let procs_file = std::fs::OpenOptions::new()
            .write(true)
            .open(run_dir.join("cgroup.procs"))
            .ok()?;
        Some((run_dir, procs_file))
    }

    fn kill_task_cgroup(&self, task_id: i64) -> u64 {
        let task_dir = self.exec_root.join(format!("task-{task_id}"));
        if task_dir.exists() {
            kill_cgroup_tree(&task_dir)
        } else {
            0
        }
    }

    fn remove_task_cgroup(&self, task_id: i64) {
        let task_dir = self.exec_root.join(format!("task-{task_id}"));
        if task_dir.exists() {
            let _ = kill_cgroup_tree(&task_dir);
        }
    }
}

#[cfg(target_os = "linux")]
fn only_self_in_procs(dir: &Path) -> bool {
    let Ok(txt) = std::fs::read_to_string(dir.join("cgroup.procs")) else {
        return false;
    };
    let me = std::process::id();
    let pids: Vec<u32> = txt
        .split_whitespace()
        .filter_map(|s| s.parse::<u32>().ok())
        .collect();
    !pids.is_empty() && pids.iter().all(|&p| p == me)
}

#[cfg(target_os = "linux")]
fn enable_subtree_controllers(dir: &Path) {
    let Ok(avail) = std::fs::read_to_string(dir.join("cgroup.controllers")) else {
        return;
    };
    let present: Vec<&str> = avail.split_whitespace().collect();
    let subtree = dir.join("cgroup.subtree_control");
    for ctrl in ["pids", "memory", "cpu"] {
        if present.contains(&ctrl) {
            let _ = std::fs::write(&subtree, format!("+{ctrl}\n"));
        }
    }
}

#[cfg(target_os = "linux")]
fn apply_cgroup_limits(dir: &Path, limits: &ExecLimits) {
    let _ = std::fs::write(dir.join("pids.max"), format!("{}\n", limits.pids_max));
    let _ = std::fs::write(dir.join("memory.max"), format!("{}\n", limits.memory_max_bytes));
    let _ = std::fs::write(dir.join("memory.swap.max"), format!("{}\n", limits.swap_max_bytes));
    let period_us: u64 = 100_000;
    let quota_us = (u64::from(limits.cpu_quota_pct).max(10) * period_us) / 100;
    let _ = std::fs::write(dir.join("cpu.max"), format!("{quota_us} {period_us}\n"));
}

#[cfg(target_os = "linux")]
fn read_non_self_pids(procs_path: &Path) -> Vec<i32> {
    let me = std::process::id() as i32;
    let Ok(txt) = std::fs::read_to_string(procs_path) else {
        return Vec::new();
    };
    txt.split_whitespace()
        .filter_map(|s| s.parse::<i32>().ok())
        .filter(|&pid| pid > 1 && pid != me)
        .collect()
}

#[cfg(target_os = "linux")]
fn kill_cgroup_tree(dir: &Path) -> u64 {
    if !dir.exists() {
        return 0;
    }

    let mut total_killed = 0u64;
    if let Ok(entries) = std::fs::read_dir(dir) {
        for entry in entries.flatten() {
            let p = entry.path();
            if p.is_dir() {
                total_killed += kill_cgroup_tree(&p);
            }
        }
    }

    let procs_path = dir.join("cgroup.procs");
    let initial_pids = read_non_self_pids(&procs_path);
    total_killed += initial_pids.len() as u64;

    let kill_path = dir.join("cgroup.kill");
    let kill_ok = std::fs::write(&kill_path, b"1\n").is_ok();
    if !kill_ok {
        for &pid in &initial_pids {
            unsafe {
                libc::kill(pid, libc::SIGKILL);
            }
        }
    }

    for _ in 0..20 {
        let rem = read_non_self_pids(&procs_path);
        if rem.is_empty() {
            break;
        }
        for &pid in &rem {
            unsafe {
                libc::kill(pid, libc::SIGKILL);
            }
        }
        std::thread::sleep(Duration::from_millis(15));
    }

    for _ in 0..10 {
        match std::fs::remove_dir(dir) {
            Ok(()) => break,
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => break,
            Err(_) => std::thread::sleep(Duration::from_millis(15)),
        }
    }

    total_killed
}

pub struct ProcessSupervisor {
    instance_id: String,
    next_exec_id: AtomicU64,
    #[cfg(target_os = "linux")]
    cgroup: Option<CgroupV2Manager>,
    active: DashMap<u64, Arc<ActiveExec>>,
    total_spawned: AtomicU64,
    total_reaped: AtomicU64,
    total_escaped_killed: AtomicU64,
    total_output_flood_killed: AtomicU64,
}

impl Default for ProcessSupervisor {
    fn default() -> Self {
        Self::new_fallback()
    }
}

impl ProcessSupervisor {
    pub fn init() -> Self {
        let instance_id = gen_instance_id();
        #[cfg(target_os = "linux")]
        let cgroup = CgroupV2Manager::detect_and_init();
        #[cfg(target_os = "linux")]
        if let Some(ref cg) = cgroup {
            info!(
                cgroup_root = %cg.exec_root.display(),
                bwrap_active = bwrap_available(),
                "process sandbox initialized with Linux cgroup v2 atomic isolation"
            );
        } else {
            info!(
                bwrap_active = bwrap_available(),
                "process sandbox initialized in PGID + /proc environ fallback mode"
            );
        }
        Self {
            instance_id,
            next_exec_id: AtomicU64::new(1),
            #[cfg(target_os = "linux")]
            cgroup,
            active: DashMap::new(),
            total_spawned: AtomicU64::new(0),
            total_reaped: AtomicU64::new(0),
            total_escaped_killed: AtomicU64::new(0),
            total_output_flood_killed: AtomicU64::new(0),
        }
    }

    pub fn new_fallback() -> Self {
        Self {
            instance_id: gen_instance_id(),
            next_exec_id: AtomicU64::new(1),
            #[cfg(target_os = "linux")]
            cgroup: None,
            active: DashMap::new(),
            total_spawned: AtomicU64::new(0),
            total_reaped: AtomicU64::new(0),
            total_escaped_killed: AtomicU64::new(0),
            total_output_flood_killed: AtomicU64::new(0),
        }
    }

    pub fn spawn_managed(
        &self,
        cmd: &mut Command,
        task_id: i64,
        intent_id: Option<i64>,
        is_shell: bool,
        limits: ExecLimits,
    ) -> std::io::Result<(Child, Arc<ActiveExec>)> {
        let exec_id = self.next_exec_id.fetch_add(1, Ordering::Relaxed);
        let token = format!("{}-t{task_id}-e{exec_id}", self.instance_id);

        cmd.env("SAFEGUARD_INSTANCE_ID", &self.instance_id)
            .env("SAFEGUARD_TASK_ID", task_id.to_string())
            .env("SAFEGUARD_EXEC_ID", &token);
        if let Some(iid) = intent_id {
            cmd.env("SAFEGUARD_INTENT_ID", iid.to_string());
        }

        #[cfg(target_os = "linux")]
        let cg_prep = self
            .cgroup
            .as_ref()
            .and_then(|cg| cg.prepare_exec_cgroup(task_id, exec_id, &limits));
        #[cfg(not(target_os = "linux"))]
        let cg_prep: Option<(PathBuf, std::fs::File)> = {
            let _ = limits;
            None
        };

        #[cfg(unix)]
        let raw_fd: libc::c_int = {
            use std::os::fd::AsRawFd;
            cg_prep.as_ref().map(|(_, f)| f.as_raw_fd()).unwrap_or(-1)
        };
        let cg_dir = cg_prep.as_ref().map(|(d, _)| d.clone());

        #[cfg(unix)]
        unsafe {
            // SAFETY: only async-signal-safe syscalls (setsid, write) are executed in pre_exec.
            cmd.pre_exec(move || {
                libc::setsid();
                if raw_fd >= 0 {
                    let wr = libc::write(raw_fd, b"0\n".as_ptr().cast(), 2);
                    if wr < 0 {
                        return Err(std::io::Error::last_os_error());
                    }
                }
                Ok(())
            });
        }

        let spawn_res = cmd.spawn();
        drop(cg_prep);

        let child = match spawn_res {
            Ok(c) => c,
            Err(e) => {
                #[cfg(target_os = "linux")]
                if let Some(ref d) = cg_dir {
                    let _ = std::fs::remove_dir(d);
                }
                return Err(e);
            }
        };

        let pgid = child.id().map(|pid| pid as i32).unwrap_or(0);
        let handle = Arc::new(ActiveExec {
            exec_id,
            task_id,
            intent_id,
            is_shell,
            token,
            pgid,
            cgroup_dir: cg_dir,
            reaped: AtomicBool::new(false),
        });
        self.active.insert(exec_id, handle.clone());
        self.total_spawned.fetch_add(1, Ordering::Relaxed);
        Ok((child, handle))
    }

    pub fn reap_exec_sync(
        &self,
        handle: &ActiveExec,
        graceful: bool,
        post_exit_sweep: bool,
    ) -> u64 {
        if handle.reaped.swap(true, Ordering::AcqRel) {
            return 0;
        }
        self.active.remove(&handle.exec_id);

        let mut killed = 0u64;

        #[cfg(unix)]
        if graceful && handle.pgid > 1 && unsafe { libc::kill(-handle.pgid, 0) == 0 } {
            unsafe {
                libc::kill(-handle.pgid, libc::SIGTERM);
            }
            for _ in 0..4 {
                std::thread::sleep(Duration::from_millis(25));
                if unsafe { libc::kill(-handle.pgid, 0) != 0 } {
                    break;
                }
            }
        }

        #[cfg(target_os = "linux")]
        if let Some(ref dir) = handle.cgroup_dir {
            killed += kill_cgroup_tree(dir);
        }

        #[cfg(unix)]
        if handle.pgid > 1 && unsafe { libc::kill(-handle.pgid, 0) == 0 } {
            if handle.cgroup_dir.is_none() {
                killed += 1;
            }
            unsafe {
                libc::kill(-handle.pgid, libc::SIGKILL);
            }
        }

        #[cfg(target_os = "linux")]
        if handle.cgroup_dir.is_none() {
            killed += sweep_proc_by_env("SAFEGUARD_EXEC_ID", &handle.token);
        }

        self.total_reaped.fetch_add(1, Ordering::Relaxed);
        if post_exit_sweep && killed > 0 {
            self.total_escaped_killed
                .fetch_add(killed, Ordering::Relaxed);
            warn!(
                task_id = handle.task_id,
                exec_id = handle.exec_id,
                escaped_killed = killed,
                "reaped detached descendant processes after foreground command exit"
            );
        }
        killed
    }

    pub async fn reap_exec(
        self: &Arc<Self>,
        handle: Arc<ActiveExec>,
        graceful: bool,
        post_exit_sweep: bool,
    ) -> u64 {
        let sup = self.clone();
        tokio::task::spawn_blocking(move || sup.reap_exec_sync(&handle, graceful, post_exit_sweep))
            .await
            .unwrap_or(0)
    }

    pub async fn reap_intent(self: &Arc<Self>, intent_id: i64) -> u64 {
        let handles: Vec<Arc<ActiveExec>> = self
            .active
            .iter()
            .filter(|e| e.value().intent_id == Some(intent_id))
            .map(|e| e.value().clone())
            .collect();
        let sup = self.clone();
        tokio::task::spawn_blocking(move || {
            let mut total = 0u64;
            for h in handles {
                total += sup.reap_exec_sync(&h, false, false);
            }
            #[cfg(target_os = "linux")]
            if sup.cgroup.is_none() {
                total += sweep_proc_by_two_envs(
                    "SAFEGUARD_INSTANCE_ID",
                    &sup.instance_id,
                    "SAFEGUARD_INTENT_ID",
                    &intent_id.to_string(),
                );
            }
            total
        })
        .await
        .unwrap_or(0)
    }

    pub async fn reap_task(self: &Arc<Self>, task_id: i64) -> u64 {
        let handles: Vec<Arc<ActiveExec>> = self
            .active
            .iter()
            .filter(|e| e.value().task_id == task_id)
            .map(|e| e.value().clone())
            .collect();
        let sup = self.clone();
        tokio::task::spawn_blocking(move || {
            let mut total = 0u64;
            for h in handles {
                total += sup.reap_exec_sync(&h, false, false);
            }
            #[cfg(target_os = "linux")]
            if let Some(ref cg) = sup.cgroup {
                total += cg.kill_task_cgroup(task_id);
            }
            #[cfg(target_os = "linux")]
            {
                total += sweep_proc_by_two_envs(
                    "SAFEGUARD_INSTANCE_ID",
                    &sup.instance_id,
                    "SAFEGUARD_TASK_ID",
                    &task_id.to_string(),
                );
            }
            total
        })
        .await
        .unwrap_or(0)
    }

    pub async fn reap_all(self: &Arc<Self>) -> u64 {
        let handles: Vec<Arc<ActiveExec>> =
            self.active.iter().map(|e| e.value().clone()).collect();
        let sup = self.clone();
        tokio::task::spawn_blocking(move || {
            let mut total = 0u64;
            for h in handles {
                total += sup.reap_exec_sync(&h, false, false);
            }
            #[cfg(target_os = "linux")]
            if let Some(ref cg) = sup.cgroup
                && let Ok(entries) = std::fs::read_dir(&cg.exec_root)
            {
                for entry in entries.flatten() {
                    let p = entry.path();
                    if p.is_dir() {
                        total += kill_cgroup_tree(&p);
                    }
                }
            }
            #[cfg(target_os = "linux")]
            {
                total += sweep_proc_by_env("SAFEGUARD_INSTANCE_ID", &sup.instance_id);
            }
            total
        })
        .await
        .unwrap_or(0)
    }

    pub fn remove_task_cgroup(&self, task_id: i64) {
        #[cfg(target_os = "linux")]
        if let Some(ref cg) = self.cgroup {
            cg.remove_task_cgroup(task_id);
        }
        #[cfg(not(target_os = "linux"))]
        let _ = task_id;
    }

    pub fn record_output_flood(&self) {
        self.total_output_flood_killed
            .fetch_add(1, Ordering::Relaxed);
    }

    pub fn stats(&self, active_shells: usize) -> SandboxStats {
        #[cfg(target_os = "linux")]
        let (cgroup_v2_active, cgroup_root) = (
            self.cgroup.is_some(),
            self.cgroup
                .as_ref()
                .map(|c| c.exec_root.display().to_string()),
        );
        #[cfg(not(target_os = "linux"))]
        let (cgroup_v2_active, cgroup_root) = (false, None);

        SandboxStats {
            cgroup_v2_active,
            bwrap_active: bwrap_available(),
            cgroup_root,
            active_execs: self.active.len(),
            active_shells,
            total_spawned: self.total_spawned.load(Ordering::Relaxed),
            total_reaped: self.total_reaped.load(Ordering::Relaxed),
            total_escaped_killed: self.total_escaped_killed.load(Ordering::Relaxed),
            total_output_flood_killed: self.total_output_flood_killed.load(Ordering::Relaxed),
        }
    }
}

pub struct ExecDropGuard {
    supervisor: Arc<ProcessSupervisor>,
    handle: Arc<ActiveExec>,
}

impl ExecDropGuard {
    pub fn new(supervisor: Arc<ProcessSupervisor>, handle: Arc<ActiveExec>) -> Self {
        Self { supervisor, handle }
    }

    pub async fn reap_now(self, graceful: bool, post_exit_sweep: bool) -> u64 {
        self.supervisor
            .reap_exec(self.handle.clone(), graceful, post_exit_sweep)
            .await
    }
}

impl Drop for ExecDropGuard {
    fn drop(&mut self) {
        let _ = self.supervisor.reap_exec_sync(&self.handle, false, false);
    }
}

fn gen_instance_id() -> String {
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    format!("sg-{}-{:x}", std::process::id(), nanos & 0xffff_ffff)
}

#[cfg(target_os = "linux")]
fn environ_has_kv(raw: &[u8], key: &[u8], val: &[u8]) -> bool {
    for entry in raw.split(|&b| b == 0) {
        if let Some(rest) = entry.strip_prefix(key)
            && rest.first() == Some(&b'=')
            && &rest[1..] == val
        {
            return true;
        }
    }
    false
}

#[cfg(target_os = "linux")]
fn sweep_proc_by_env(key: &str, val: &str) -> u64 {
    sweep_proc_matching(|raw| environ_has_kv(raw, key.as_bytes(), val.as_bytes()))
}

#[cfg(target_os = "linux")]
fn sweep_proc_by_two_envs(k1: &str, v1: &str, k2: &str, v2: &str) -> u64 {
    sweep_proc_matching(|raw| {
        environ_has_kv(raw, k1.as_bytes(), v1.as_bytes())
            && environ_has_kv(raw, k2.as_bytes(), v2.as_bytes())
    })
}

#[cfg(target_os = "linux")]
fn sweep_proc_matching<F>(pred: F) -> u64
where
    F: Fn(&[u8]) -> bool,
{
    let me = std::process::id() as i32;
    let mut total_killed = 0u64;

    for round in 0..3 {
        let mut round_killed = 0u64;
        let Ok(entries) = std::fs::read_dir("/proc") else {
            break;
        };
        for entry in entries.flatten() {
            let name = entry.file_name();
            let Some(pid_str) = name.to_str() else {
                continue;
            };
            let Ok(pid) = pid_str.parse::<i32>() else {
                continue;
            };
            if pid <= 1 || pid == me {
                continue;
            }
            let Ok(raw) = std::fs::read(entry.path().join("environ")) else {
                continue;
            };
            if pred(&raw) {
                debug!(pid, round, "killing escaped process matched by Safeguard env");
                unsafe {
                    libc::kill(pid, libc::SIGKILL);
                }
                round_killed += 1;
            }
        }
        total_killed += round_killed;
        if round_killed == 0 {
            break;
        }
        std::thread::sleep(Duration::from_millis(20));
    }

    total_killed
}
