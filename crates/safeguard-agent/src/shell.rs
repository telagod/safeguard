use std::collections::VecDeque;
use std::path::Path;
use std::process::Stdio;
use std::sync::atomic::{AtomicBool, AtomicI64, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use dashmap::DashMap;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::process::{Child, ChildStdin};
use tokio::sync::Mutex as AsyncMutex;

use crate::process::{ActiveExec, ExecLimits, ProcessSupervisor};

const MAX_CONCURRENT_SHELLS: usize = 16;
const MAX_SHELLS_PER_TASK: usize = 4;
const RING_BUF_CAP: usize = 64 * 1024;
const IDLE_TTL_SECS: i64 = 300;
const HARD_MAX_LIFETIME_SECS: i64 = 900;

struct ShellSession {
    task_id: i64,
    intent_id: Option<i64>,
    created_at: i64,
    stdin: AsyncMutex<ChildStdin>,
    child: AsyncMutex<Child>,
    exec_handle: Arc<ActiveExec>,
    processes: Arc<ProcessSupervisor>,
    output_buf: Arc<Mutex<VecDeque<u8>>>,
    alive: Arc<AtomicBool>,
    last_active: Arc<AtomicI64>,
}

impl Drop for ShellSession {
    fn drop(&mut self) {
        self.alive.store(false, Ordering::Relaxed);
        let _ = self
            .processes
            .reap_exec_sync(&self.exec_handle, false, false);
    }
}

pub struct ShellManager {
    next_id: AtomicI64,
    sessions: DashMap<String, Arc<ShellSession>>,
    processes: Arc<ProcessSupervisor>,
    reaper_started: AtomicBool,
}

impl Default for ShellManager {
    fn default() -> Self {
        Self::new()
    }
}

impl ShellManager {
    pub fn new() -> Self {
        Self::with_processes(Arc::new(ProcessSupervisor::new_fallback()))
    }

    pub fn with_processes(processes: Arc<ProcessSupervisor>) -> Self {
        Self {
            next_id: AtomicI64::new(1),
            sessions: DashMap::new(),
            processes,
            reaper_started: AtomicBool::new(false),
        }
    }

    pub fn active_count(&self) -> usize {
        self.sessions.len()
    }

    pub fn spawn_reaper(self: &Arc<Self>) {
        if tokio::runtime::Handle::try_current().is_err() {
            return;
        }
        if self
            .reaper_started
            .compare_exchange(false, true, Ordering::AcqRel, Ordering::Acquire)
            .is_err()
        {
            return;
        }
        let weak = Arc::downgrade(self);
        tokio::spawn(async move {
            let mut ticker = tokio::time::interval(Duration::from_secs(15));
            loop {
                ticker.tick().await;
                let Some(mgr) = weak.upgrade() else {
                    break;
                };
                mgr.reap_idle().await;
            }
        });
    }

    async fn terminate_session(&self, sess: Arc<ShellSession>) {
        sess.alive.store(false, Ordering::Relaxed);
        let _ = self
            .processes
            .reap_exec(sess.exec_handle.clone(), true, false)
            .await;
        let mut child = sess.child.lock().await;
        if tokio::time::timeout(Duration::from_millis(500), child.wait())
            .await
            .is_err()
        {
            let _ = child.kill().await;
            let _ = tokio::time::timeout(Duration::from_millis(200), child.wait()).await;
        }
    }

    pub async fn reap_idle(&self) {
        let now = now_secs();
        let stale: Vec<String> = self
            .sessions
            .iter()
            .filter_map(|e| {
                let s = e.value();
                if !s.alive.load(Ordering::Relaxed)
                    || now - s.last_active.load(Ordering::Relaxed) > IDLE_TTL_SECS
                    || now - s.created_at > HARD_MAX_LIFETIME_SECS
                {
                    Some(e.key().clone())
                } else {
                    None
                }
            })
            .collect();
        for sid in stale {
            if let Some((_, sess)) = self.sessions.remove(&sid) {
                self.terminate_session(sess).await;
            }
        }
    }

    pub async fn close_for_intent(&self, intent_id: i64) -> usize {
        let ids: Vec<String> = self
            .sessions
            .iter()
            .filter_map(|e| (e.value().intent_id == Some(intent_id)).then(|| e.key().clone()))
            .collect();
        let mut closed = 0;
        for sid in ids {
            if let Some((_, sess)) = self.sessions.remove(&sid) {
                self.terminate_session(sess).await;
                closed += 1;
            }
        }
        closed
    }

    pub async fn close_for_task(&self, task_id: i64) -> usize {
        let ids: Vec<String> = self
            .sessions
            .iter()
            .filter_map(|e| (e.value().task_id == task_id).then(|| e.key().clone()))
            .collect();
        let mut closed = 0;
        for sid in ids {
            if let Some((_, sess)) = self.sessions.remove(&sid) {
                self.terminate_session(sess).await;
                closed += 1;
            }
        }
        closed
    }

    pub async fn close_all(&self) -> usize {
        let ids: Vec<String> = self.sessions.iter().map(|e| e.key().clone()).collect();
        let mut closed = 0;
        for sid in ids {
            if let Some((_, sess)) = self.sessions.remove(&sid) {
                self.terminate_session(sess).await;
                closed += 1;
            }
        }
        closed
    }

    #[allow(clippy::too_many_arguments)]
    pub async fn open(
        &self,
        task_id: i64,
        intent_id: Option<i64>,
        command: &str,
        work_dir: &Path,
        data_dir: Option<&Path>,
        proxy_addr: Option<&str>,
        ca_pem: Option<&Path>,
    ) -> Result<String, String> {
        self.reap_idle().await;
        if self.sessions.len() >= MAX_CONCURRENT_SHELLS {
            return Err(format!(
                "max concurrent interactive shells ({MAX_CONCURRENT_SHELLS}) reached"
            ));
        }
        let task_shells = self
            .sessions
            .iter()
            .filter(|e| e.value().task_id == task_id)
            .count();
        if task_shells >= MAX_SHELLS_PER_TASK {
            return Err(format!(
                "max interactive shells per task ({MAX_SHELLS_PER_TASK}) reached for task {task_id}"
            ));
        }

        std::fs::create_dir_all(work_dir)
            .map_err(|e| format!("create shell work_dir: {e}"))?;

        let scope = intent_id.map(|id| format!("intent-{id}"));
        let mut cmd = crate::process::build_sandboxed_shell_command_scoped(
            command,
            work_dir,
            scope.as_deref(),
            data_dir,
            proxy_addr,
            ca_pem,
            &[],
        );
        cmd.stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .kill_on_drop(true);

        let (mut child, exec_handle) = self
            .processes
            .spawn_managed(&mut cmd, task_id, intent_id, true, ExecLimits::for_shell())
            .map_err(|e| format!("spawn shell: {e}"))?;
        let stdin = child.stdin.take().ok_or("missing stdin")?;
        let stdout = child.stdout.take().ok_or("missing stdout")?;
        let stderr = child.stderr.take().ok_or("missing stderr")?;

        let output_buf = Arc::new(Mutex::new(VecDeque::with_capacity(RING_BUF_CAP)));
        let alive = Arc::new(AtomicBool::new(true));
        let open_streams = Arc::new(AtomicUsize::new(2));
        let now = now_secs();
        let last_active = Arc::new(AtomicI64::new(now));

        spawn_reader(stdout, output_buf.clone(), alive.clone(), open_streams.clone());
        spawn_reader(stderr, output_buf.clone(), alive.clone(), open_streams);

        let id_num = self.next_id.fetch_add(1, Ordering::Relaxed);
        let sid = format!("sh-{task_id}-{id_num}");
        self.sessions.insert(
            sid.clone(),
            Arc::new(ShellSession {
                task_id,
                intent_id,
                created_at: now,
                stdin: AsyncMutex::new(stdin),
                child: AsyncMutex::new(child),
                exec_handle,
                processes: self.processes.clone(),
                output_buf,
                alive,
                last_active,
            }),
        );
        Ok(sid)
    }

    pub async fn send(&self, task_id: i64, session_id: &str, text: &str) -> Result<(), String> {
        let sess = self
            .sessions
            .get(session_id)
            .map(|e| e.value().clone())
            .ok_or_else(|| format!("shell session '{session_id}' not found"))?;
        if sess.task_id != task_id {
            return Err(format!(
                "shell session '{session_id}' does not belong to task {task_id}"
            ));
        }
        sess.last_active.store(now_secs(), Ordering::Relaxed);
        let mut stdin = sess.stdin.lock().await;
        stdin
            .write_all(text.as_bytes())
            .await
            .map_err(|e| format!("write stdin: {e}"))?;
        if !text.ends_with('\n') {
            let _ = stdin.write_all(b"\n").await;
        }
        let _ = stdin.flush().await;
        Ok(())
    }

    pub async fn read(
        &self,
        task_id: i64,
        session_id: &str,
        wait_ms: u64,
    ) -> Result<(String, bool), String> {
        let sess = self
            .sessions
            .get(session_id)
            .map(|e| e.value().clone())
            .ok_or_else(|| format!("shell session '{session_id}' not found"))?;
        if sess.task_id != task_id {
            return Err(format!(
                "shell session '{session_id}' does not belong to task {task_id}"
            ));
        }
        sess.last_active.store(now_secs(), Ordering::Relaxed);
        if wait_ms > 0 {
            tokio::time::sleep(Duration::from_millis(wait_ms.min(5000))).await;
        }
        let drained = {
            let mut guard = sess.output_buf.lock().unwrap_or_else(|e| e.into_inner());
            let bytes: Vec<u8> = guard.drain(..).collect();
            String::from_utf8_lossy(&bytes).into_owned()
        };
        let is_alive = {
            let mut c = sess.child.lock().await;
            matches!(c.try_wait(), Ok(None))
        };
        if !is_alive {
            sess.alive.store(false, Ordering::Relaxed);
        }
        Ok((drained, is_alive))
    }

    pub async fn close(&self, task_id: i64, session_id: &str) -> Result<(), String> {
        let belongs = self
            .sessions
            .get(session_id)
            .map(|e| e.value().task_id == task_id);
        match belongs {
            None => return Err(format!("shell session '{session_id}' not found")),
            Some(false) => {
                return Err(format!(
                    "shell session '{session_id}' does not belong to task {task_id}"
                ));
            }
            Some(true) => {}
        }
        let Some((_, sess)) = self.sessions.remove(session_id) else {
            return Err(format!("shell session '{session_id}' not found"));
        };
        self.terminate_session(sess).await;
        Ok(())
    }
}

fn spawn_reader<R: tokio::io::AsyncRead + Unpin + Send + 'static>(
    mut reader: R,
    buf: Arc<Mutex<VecDeque<u8>>>,
    alive: Arc<AtomicBool>,
    open_streams: Arc<AtomicUsize>,
) {
    tokio::spawn(async move {
        let mut tmp = [0u8; 4096];
        loop {
            match reader.read(&mut tmp).await {
                Ok(0) | Err(_) => {
                    if open_streams.fetch_sub(1, Ordering::AcqRel) == 1 {
                        alive.store(false, Ordering::Relaxed);
                    }
                    break;
                }
                Ok(n) => {
                    let mut guard = buf.lock().unwrap_or_else(|e| e.into_inner());
                    for &b in &tmp[..n] {
                        if guard.len() >= RING_BUF_CAP {
                            guard.pop_front();
                        }
                        guard.push_back(b);
                    }
                }
            }
        }
    });
}

fn now_secs() -> i64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}
