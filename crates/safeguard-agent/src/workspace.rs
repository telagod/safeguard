use std::borrow::Cow;
use std::io::{Read, Seek, SeekFrom};
use std::path::{Component, Path, PathBuf};
use std::time::{Duration, SystemTime};

use serde::Serialize;

const MAX_READ_BYTES: usize = 32 * 1024;
const MAX_WRITE_BYTES: usize = 1024 * 1024;

#[derive(Debug, Clone, Serialize)]
pub struct WorkspaceEntry {
    pub name: String,
    pub is_dir: bool,
    pub size: u64,
}

pub fn sanitize_scratch_scope(raw: &str) -> String {
    let clean: String = raw
        .chars()
        .filter(|c| c.is_ascii_alphanumeric() || *c == '_' || *c == '-')
        .take(64)
        .collect();
    if clean.is_empty() {
        "shared".to_string()
    } else {
        clean
    }
}

pub fn cleanup_workspace_scratch_scope(data_dir: &Path, task_id: i64, scope: &str) {
    let dir = task_workspace_root(data_dir, task_id)
        .join(".tmp")
        .join(sanitize_scratch_scope(scope));
    if dir.exists() {
        let _ = std::fs::remove_dir_all(&dir);
    }
}

pub fn cleanup_workspace_tmp(data_dir: &Path, task_id: i64) {
    let dir = task_workspace_root(data_dir, task_id).join(".tmp");
    if dir.exists() {
        let _ = std::fs::remove_dir_all(&dir);
    }
}

fn path_has_recent_activity(path: &Path, cutoff: SystemTime, depth: u8) -> bool {
    if let Ok(meta) = std::fs::symlink_metadata(path) {
        if let Ok(mtime) = meta.modified()
            && mtime >= cutoff
        {
            return true;
        }
        if meta.is_dir() && depth < 3
            && let Ok(rd) = std::fs::read_dir(path)
        {
            for entry in rd.flatten() {
                if path_has_recent_activity(&entry.path(), cutoff, depth + 1) {
                    return true;
                }
            }
        }
    }
    false
}

pub fn prune_stale_workspace_tmp(data_dir: &Path, max_age: Duration) -> usize {
    let Some(cutoff) = SystemTime::now().checked_sub(max_age) else {
        return 0;
    };
    let workspaces_dir = data_dir.join("workspaces");
    let Ok(ws_entries) = std::fs::read_dir(&workspaces_dir) else {
        return 0;
    };
    let mut removed = 0usize;
    for ws_entry in ws_entries.flatten() {
        let tmp_dir = ws_entry.path().join(".tmp");
        if !tmp_dir.is_dir() {
            continue;
        }
        let Ok(tmp_entries) = std::fs::read_dir(&tmp_dir) else {
            continue;
        };
        for child in tmp_entries.flatten() {
            let p = child.path();
            if !path_has_recent_activity(&p, cutoff, 0) {
                let ok = if p.is_dir() {
                    std::fs::remove_dir_all(&p).is_ok()
                } else {
                    std::fs::remove_file(&p).is_ok()
                };
                if ok {
                    removed += 1;
                }
            }
        }
        if std::fs::read_dir(&tmp_dir)
            .ok()
            .is_some_and(|mut it| it.next().is_none())
        {
            let _ = std::fs::remove_dir(&tmp_dir);
        }
    }
    removed
}

pub fn task_workspace_root(data_dir: &Path, task_id: i64) -> PathBuf {
    data_dir.join("workspaces").join(format!("task-{task_id}"))
}

fn resolve_jailed(root: &Path, rel: &str, must_exist: bool) -> Result<PathBuf, String> {
    std::fs::create_dir_all(root).map_err(|e| format!("create workspace: {e}"))?;
    let canon_root = std::fs::canonicalize(root).map_err(|e| format!("canon root: {e}"))?;

    let trimmed = rel.trim();
    let rel_path: Cow<'_, Path> = if trimmed.is_empty() || trimmed == "/" {
        Cow::Borrowed(Path::new(""))
    } else {
        let p = Path::new(trimmed);
        if p.is_absolute() {
            if let Ok(stripped) = p.strip_prefix(&canon_root) {
                Cow::Borrowed(stripped)
            } else if let Ok(stripped) = p.strip_prefix(root) {
                Cow::Borrowed(stripped)
            } else {
                return Err("path traversal outside task workspace is forbidden".into());
            }
        } else {
            Cow::Borrowed(p)
        }
    };

    let mut clean_rel = PathBuf::new();
    for comp in rel_path.components() {
        match comp {
            Component::Normal(p) => clean_rel.push(p),
            Component::CurDir => {}
            Component::ParentDir | Component::RootDir | Component::Prefix(_) => {
                return Err("path traversal outside task workspace is forbidden".into());
            }
        }
    }

    let joined = canon_root.join(&clean_rel);
    if must_exist {
        let canon = std::fs::canonicalize(&joined).map_err(|e| format!("open path: {e}"))?;
        if !canon.starts_with(&canon_root) {
            return Err("symlink escape blocked".into());
        }
        return Ok(canon);
    }

    // Walk existing ancestor chain BEFORE creating any directories to prevent mkdir through symlinks.
    if let Some(parent) = joined.parent() {
        let mut cur = canon_root.clone();
        if let Ok(rel_parent) = parent.strip_prefix(&canon_root) {
            for comp in rel_parent.components() {
                if let Component::Normal(seg) = comp {
                    cur.push(seg);
                    if let Ok(meta) = std::fs::symlink_metadata(&cur) {
                        if meta.file_type().is_symlink() {
                            return Err("symlink escape blocked in parent directory".into());
                        }
                        let canon_cur =
                            std::fs::canonicalize(&cur).map_err(|e| format!("canon parent: {e}"))?;
                        if !canon_cur.starts_with(&canon_root) {
                            return Err("symlink escape blocked".into());
                        }
                    } else {
                        std::fs::create_dir(&cur).map_err(|e| format!("mkdir: {e}"))?;
                    }
                }
            }
        }
        let canon_parent =
            std::fs::canonicalize(parent).map_err(|e| format!("canon parent: {e}"))?;
        if !canon_parent.starts_with(&canon_root) {
            return Err("symlink escape blocked".into());
        }
    }

    // Reject writing through an existing symlink (including dangling symlinks).
    if let Ok(meta) = std::fs::symlink_metadata(&joined)
        && meta.file_type().is_symlink()
    {
        return Err("refusing to write through symlink inside workspace".into());
    }
    Ok(joined)
}

pub fn is_dir(root: &Path, rel: &str) -> Result<bool, String> {
    let path = resolve_jailed(root, rel, true)?;
    Ok(path.is_dir())
}

pub fn list_dir(root: &Path, rel: &str) -> Result<Vec<WorkspaceEntry>, String> {
    let dir = resolve_jailed(root, rel, true)?;
    let entries = std::fs::read_dir(&dir).map_err(|e| format!("read_dir: {e}"))?;
    let mut out = Vec::new();
    for entry in entries.flatten() {
        let meta = entry.metadata().ok();
        out.push(WorkspaceEntry {
            name: entry.file_name().to_string_lossy().into_owned(),
            is_dir: meta.as_ref().is_some_and(|m| m.is_dir()),
            size: meta.map(|m| m.len()).unwrap_or(0),
        });
    }
    out.sort_by(|a, b| a.name.cmp(&b.name));
    Ok(out)
}

pub fn read_file(root: &Path, rel: &str, offset: usize, limit: usize) -> Result<(String, usize, bool), String> {
    let path = resolve_jailed(root, rel, true)?;
    let meta = std::fs::metadata(&path).map_err(|e| format!("stat file: {e}"))?;
    if !meta.is_file() {
        return Err("workspace_read only supports regular files".into());
    }
    let total = meta.len() as usize;
    let start = offset.min(total);
    let cap = limit.clamp(1, MAX_READ_BYTES);
    let mut file = std::fs::File::open(&path).map_err(|e| format!("open file: {e}"))?;
    file.seek(SeekFrom::Start(start as u64))
        .map_err(|e| format!("seek file: {e}"))?;
    let mut buf = Vec::with_capacity(cap.min(total.saturating_sub(start)));
    file.take(cap as u64)
        .read_to_end(&mut buf)
        .map_err(|e| format!("read file: {e}"))?;
    let end = start + buf.len();
    let chunk = String::from_utf8_lossy(&buf).into_owned();
    Ok((chunk, total, end < total))
}

pub fn write_file(root: &Path, rel: &str, content: &str) -> Result<usize, String> {
    if content.len() > MAX_WRITE_BYTES {
        return Err(format!("write exceeds {MAX_WRITE_BYTES} bytes cap"));
    }
    let path = resolve_jailed(root, rel, false)?;
    #[cfg(unix)]
    {
        use std::io::Write;
        use std::os::unix::fs::OpenOptionsExt;
        let mut f = std::fs::OpenOptions::new()
            .create(true)
            .write(true)
            .truncate(true)
            .custom_flags(libc::O_NOFOLLOW)
            .open(&path)
            .map_err(|e| format!("write file: {e}"))?;
        f.write_all(content.as_bytes())
            .map_err(|e| format!("write file: {e}"))?;
    }
    #[cfg(not(unix))]
    {
        std::fs::write(&path, content.as_bytes()).map_err(|e| format!("write file: {e}"))?;
    }
    Ok(content.len())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn resolve_jailed_normalizes_root_and_workspace_prefix_while_blocking_traversal() {
        let dir = std::env::temp_dir().join(format!(
            "sg_ws_norm_{}",
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        let ws = dir.join("workspaces").join("task-10");
        std::fs::create_dir_all(ws.join("sub")).unwrap();
        write_file(&ws, "sub/a.txt", "hello_ws").unwrap();

        let entries_slash = list_dir(&ws, "/").unwrap();
        assert!(entries_slash.iter().any(|e| e.name == "sub" && e.is_dir));

        let entries_abs = list_dir(&ws, &ws.display().to_string()).unwrap();
        assert!(entries_abs.iter().any(|e| e.name == "sub" && e.is_dir));

        let (chunk, total, _) =
            read_file(&ws, &ws.join("sub/a.txt").display().to_string(), 0, 1024).unwrap();
        assert_eq!(chunk, "hello_ws");
        assert_eq!(total, 8);

        for bad in [
            "/etc",
            "../",
            "/etc/passwd",
            &format!("{}/../secret", ws.display()),
        ] {
            let err = list_dir(&ws, bad).unwrap_err();
            assert_eq!(err, "path traversal outside task workspace is forbidden");
        }
        assert_eq!(
            read_file(&ws, "/etc/passwd", 0, 64).unwrap_err(),
            "path traversal outside task workspace is forbidden"
        );

        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn scratch_scope_cleanup_and_stale_tmp_prune_work() {
        assert_eq!(sanitize_scratch_scope("../intent-42/../../x"), "intent-42x");
        assert_eq!(sanitize_scratch_scope("///"), "shared");

        let dir = std::env::temp_dir().join(format!(
            "sg_ws_prune_{}",
            SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        let scope_dir = task_workspace_root(&dir, 7)
            .join(".tmp")
            .join(sanitize_scratch_scope("intent-9"));
        std::fs::create_dir_all(&scope_dir).unwrap();
        std::fs::write(scope_dir.join("probe.bin"), b"payload").unwrap();
        assert!(scope_dir.exists());

        cleanup_workspace_scratch_scope(&dir, 7, "intent-9");
        assert!(!scope_dir.exists());

        std::fs::create_dir_all(task_workspace_root(&dir, 8).join(".tmp/old_scope")).unwrap();
        std::fs::write(
            task_workspace_root(&dir, 8).join(".tmp/old_scope/f.txt"),
            b"old",
        )
        .unwrap();
        // Fresh files are NOT removed when max_age = 1h
        assert_eq!(prune_stale_workspace_tmp(&dir, Duration::from_secs(3600)), 0);
        // Zero max_age prunes existing scratch entries cleanly
        assert!(prune_stale_workspace_tmp(&dir, Duration::ZERO) >= 1);
        cleanup_workspace_tmp(&dir, 7);

        let _ = std::fs::remove_dir_all(&dir);
    }
}
