use std::collections::VecDeque;
use std::path::Path;
use std::process::Stdio;
use std::sync::atomic::{AtomicBool, AtomicI64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use dashmap::DashMap;
use tokio::io::{AsyncReadExt, AsyncWriteExt};
use tokio::process::{Child, ChildStdin, Command};
use tokio::sync::Mutex as AsyncMutex;

const MAX_CONCURRENT_SHELLS: usize = 16;
const RING_BUF_CAP: usize = 64 * 1024;
const IDLE_TTL_SECS: i64 = 600;

struct ShellSession {
    task_id: i64,
    stdin: AsyncMutex<ChildStdin>,
    child: AsyncMutex<Child>,
    output_buf: Arc<Mutex<VecDeque<u8>>>,
    alive: Arc<AtomicBool>,
    last_active: Arc<AtomicI64>,
}

pub struct ShellManager {
    next_id: AtomicI64,
    sessions: DashMap<String, Arc<ShellSession>>,
}

impl Default for ShellManager {
    fn default() -> Self {
        Self::new()
    }
}

impl ShellManager {
    pub fn new() -> Self {
        Self {
            next_id: AtomicI64::new(1),
            sessions: DashMap::new(),
        }
    }

    pub fn reap_idle(&self) {
        let now = now_secs();
        let stale: Vec<String> = self
            .sessions
            .iter()
            .filter_map(|e| {
                let s = e.value();
                if !s.alive.load(Ordering::Relaxed)
                    || now - s.last_active.load(Ordering::Relaxed) > IDLE_TTL_SECS
                {
                    Some(e.key().clone())
                } else {
                    None
                }
            })
            .collect();
        for sid in stale {
            if let Some((_, sess)) = self.sessions.remove(&sid) {
                tokio::spawn(async move {
                    let mut c = sess.child.lock().await;
                    let _ = c.kill().await;
                });
            }
        }
    }

    pub fn close_for_task(&self, task_id: i64) {
        let ids: Vec<String> = self
            .sessions
            .iter()
            .filter_map(|e| (e.value().task_id == task_id).then(|| e.key().clone()))
            .collect();
        for sid in ids {
            if let Some((_, sess)) = self.sessions.remove(&sid) {
                tokio::spawn(async move {
                    let mut c = sess.child.lock().await;
                    let _ = c.kill().await;
                });
            }
        }
    }

    pub async fn open(
        &self,
        task_id: i64,
        command: &str,
        proxy_addr: Option<&str>,
        ca_pem: Option<&Path>,
    ) -> Result<String, String> {
        self.reap_idle();
        if self.sessions.len() >= MAX_CONCURRENT_SHELLS {
            return Err(format!("max concurrent interactive shells ({MAX_CONCURRENT_SHELLS}) reached"));
        }

        let mut cmd = Command::new("sh");
        cmd.arg("-c")
            .arg(command)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .kill_on_drop(true);
        if let Some(proxy) = proxy_addr {
            let p = if proxy.starts_with("http") {
                proxy.to_string()
            } else {
                format!("http://{proxy}")
            };
            cmd.env("HTTP_PROXY", &p).env("HTTPS_PROXY", &p);
        }
        if let Some(ca) = ca_pem {
            cmd.env("SSL_CERT_FILE", ca);
        }

        let mut child = cmd.spawn().map_err(|e| format!("spawn shell: {e}"))?;
        let stdin = child.stdin.take().ok_or("missing stdin")?;
        let stdout = child.stdout.take().ok_or("missing stdout")?;
        let stderr = child.stderr.take().ok_or("missing stderr")?;

        let output_buf = Arc::new(Mutex::new(VecDeque::with_capacity(RING_BUF_CAP)));
        let alive = Arc::new(AtomicBool::new(true));
        let last_active = Arc::new(AtomicI64::new(now_secs()));

        spawn_reader(stdout, output_buf.clone(), alive.clone(), last_active.clone());
        spawn_reader(stderr, output_buf.clone(), alive.clone(), last_active.clone());

        let id_num = self.next_id.fetch_add(1, Ordering::Relaxed);
        let sid = format!("sh-{task_id}-{id_num}");
        self.sessions.insert(
            sid.clone(),
            Arc::new(ShellSession {
                task_id,
                stdin: AsyncMutex::new(stdin),
                child: AsyncMutex::new(child),
                output_buf,
                alive,
                last_active,
            }),
        );
        Ok(sid)
    }

    pub async fn send(&self, session_id: &str, text: &str) -> Result<(), String> {
        let sess = self
            .sessions
            .get(session_id)
            .map(|e| e.value().clone())
            .ok_or_else(|| format!("shell session '{session_id}' not found"))?;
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

    pub async fn read(&self, session_id: &str, wait_ms: u64) -> Result<(String, bool), String> {
        let sess = self
            .sessions
            .get(session_id)
            .map(|e| e.value().clone())
            .ok_or_else(|| format!("shell session '{session_id}' not found"))?;
        sess.last_active.store(now_secs(), Ordering::Relaxed);
        if wait_ms > 0 {
            tokio::time::sleep(Duration::from_millis(wait_ms.min(5000))).await;
        }
        let drained = {
            let mut guard = sess.output_buf.lock().expect("buf lock");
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

    pub async fn close(&self, session_id: &str) -> Result<(), String> {
        let Some((_, sess)) = self.sessions.remove(session_id) else {
            return Err(format!("shell session '{session_id}' not found"));
        };
        sess.alive.store(false, Ordering::Relaxed);
        let mut child = sess.child.lock().await;
        let _ = child.kill().await;
        Ok(())
    }
}

fn spawn_reader<R: tokio::io::AsyncRead + Unpin + Send + 'static>(
    mut reader: R,
    buf: Arc<Mutex<VecDeque<u8>>>,
    alive: Arc<AtomicBool>,
    last_active: Arc<AtomicI64>,
) {
    tokio::spawn(async move {
        let mut tmp = [0u8; 4096];
        loop {
            match reader.read(&mut tmp).await {
                Ok(0) | Err(_) => {
                    alive.store(false, Ordering::Relaxed);
                    break;
                }
                Ok(n) => {
                    last_active.store(now_secs(), Ordering::Relaxed);
                    let mut guard = buf.lock().expect("buf lock");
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
