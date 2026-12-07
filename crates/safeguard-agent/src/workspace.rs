use std::path::{Component, Path, PathBuf};

use serde::Serialize;

const MAX_READ_BYTES: usize = 32 * 1024;
const MAX_WRITE_BYTES: usize = 1024 * 1024;

#[derive(Debug, Clone, Serialize)]
pub struct WorkspaceEntry {
    pub name: String,
    pub is_dir: bool,
    pub size: u64,
}

pub fn task_workspace_root(data_dir: &Path, task_id: i64) -> PathBuf {
    data_dir.join("workspaces").join(format!("task-{task_id}"))
}

fn resolve_jailed(root: &Path, rel: &str, must_exist: bool) -> Result<PathBuf, String> {
    std::fs::create_dir_all(root).map_err(|e| format!("create workspace: {e}"))?;
    let canon_root = std::fs::canonicalize(root).map_err(|e| format!("canon root: {e}"))?;

    let mut clean_rel = PathBuf::new();
    for comp in Path::new(rel.trim()).components() {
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

    if let Some(parent) = joined.parent() {
        std::fs::create_dir_all(parent).map_err(|e| format!("mkdir: {e}"))?;
        let canon_parent = std::fs::canonicalize(parent).map_err(|e| format!("canon parent: {e}"))?;
        if !canon_parent.starts_with(&canon_root) {
            return Err("symlink escape blocked".into());
        }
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
    let bytes = std::fs::read(&path).map_err(|e| format!("read file: {e}"))?;
    let total = bytes.len();
    let start = offset.min(total);
    let cap = limit.clamp(1, MAX_READ_BYTES);
    let end = (start + cap).min(total);
    let chunk = String::from_utf8_lossy(&bytes[start..end]).into_owned();
    Ok((chunk, total, end < total))
}

pub fn write_file(root: &Path, rel: &str, content: &str) -> Result<usize, String> {
    if content.len() > MAX_WRITE_BYTES {
        return Err(format!("write exceeds {MAX_WRITE_BYTES} bytes cap"));
    }
    let path = resolve_jailed(root, rel, false)?;
    std::fs::write(&path, content.as_bytes()).map_err(|e| format!("write file: {e}"))?;
    Ok(content.len())
}
