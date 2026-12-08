use std::io::Read;
use std::path::{Component, Path, PathBuf};

use serde::{Deserialize, Serialize};

use crate::asset::AssetCategory;
use crate::error::{CoreError, Result};

const MAX_SKILL_READ_BYTES: u64 = 512 * 1024;

pub const SECURITY_DOMAINS: &[&str] = &[
    "ai-llm",
    "cloud-iam",
    "web-api",
    "data-infra",
    "net-iot",
    "general",
];

pub fn normalize_domain(raw: &str) -> &'static str {
    match raw.trim().to_ascii_lowercase().as_str() {
        "ai-llm" | "ai" | "llm" | "genai" => "ai-llm",
        "cloud-iam" | "cloud" | "iam" | "cloud_supply" => "cloud-iam",
        "web-api" | "web" | "api" | "web_app" | "api_service" | "identity_auth" => "web-api",
        "data-infra" | "data" | "db" | "database" | "database_cache" | "remote_admin" | "infra" => {
            "data-infra"
        }
        "net-iot" | "iot" | "net" | "network_infra" | "iot_mobile_client" => "net-iot",
        _ => "general",
    }
}

pub fn domains_for_asset_category(cat: AssetCategory) -> &'static [&'static str] {
    match cat {
        AssetCategory::WebApp => &["web-api", "ai-llm"],
        AssetCategory::ApiService => &["web-api", "ai-llm"],
        AssetCategory::IdentityAuth => &["web-api", "cloud-iam"],
        AssetCategory::CloudSupply => &["cloud-iam", "data-infra"],
        AssetCategory::DatabaseCache => &["data-infra"],
        AssetCategory::RemoteAdmin => &["data-infra", "cloud-iam"],
        AssetCategory::NetworkInfra => &["net-iot", "web-api"],
        AssetCategory::IotMobileClient => &["net-iot", "web-api"],
    }
}

pub fn infer_skill_domain(name: &str, description: &str) -> &'static str {
    let hay = format!("{name} {description}").to_ascii_lowercase();
    if [
        "openai",
        "anthropic",
        "claude",
        "gemini",
        "deepseek",
        "litellm",
        "ollama",
        "vllm",
        "dify",
        "ai-key",
        "llm",
        "openrouter",
    ]
    .iter()
    .any(|k| hay.contains(k))
    {
        return "ai-llm";
    }
    if [
        "aws",
        "azure-ad",
        "github",
        "gitlab",
        "iam",
        "s3",
        "minio",
        "harbor",
        "registry",
        "webhook",
        "cloud",
        "oss",
        "cos",
    ]
    .iter()
    .any(|k| hay.contains(k))
    {
        return "cloud-iam";
    }
    if [
        "redis",
        "mongo",
        "elastic",
        "mysql",
        "postgres",
        "k8s",
        "kubernetes",
        "docker",
        "grafana",
        "prometheus",
        "database",
    ]
    .iter()
    .any(|k| hay.contains(k))
    {
        return "data-infra";
    }
    if [
        "mqtt",
        "iot",
        "satcom",
        "rtsp",
        "modbus",
        "iov",
        "artex",
        "firmware",
        "radio",
    ]
    .iter()
    .any(|k| hay.contains(k))
    {
        return "net-iot";
    }
    if [
        "api-recon",
        "spa",
        "swagger",
        "graphql",
        "playwright",
        "oauth",
        "jwt",
        "actuator",
        "web",
        "http",
        "scopesentry",
    ]
    .iter()
    .any(|k| hay.contains(k))
    {
        return "web-api";
    }
    "general"
}

fn default_skill_domain() -> String {
    "general".to_string()
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SkillMeta {
    pub name: String,
    pub description: String,
    #[serde(default = "default_skill_domain")]
    pub domain: String,
    #[serde(default)]
    pub tags: Vec<String>,
    pub path: String,
}

/// Filter skills to those matching any target domain plus `general` skills.
/// If `domains` is empty, returns all skills.
pub fn filter_skills_for_domains(skills: &[SkillMeta], domains: &[&str]) -> Vec<SkillMeta> {
    if domains.is_empty() {
        return skills.to_vec();
    }
    let normalized: Vec<&'static str> = domains.iter().map(|d| normalize_domain(d)).collect();
    let mut out: Vec<SkillMeta> = skills
        .iter()
        .filter(|s| {
            let sd = normalize_domain(&s.domain);
            sd == "general" || normalized.contains(&sd)
        })
        .cloned()
        .collect();
    if out.is_empty() {
        out = skills.to_vec();
    }
    out
}

fn read_bounded_utf8(path: &Path, max_bytes: u64) -> Result<String> {
    let f = std::fs::File::open(path)?;
    let mut buf = Vec::new();
    f.take(max_bytes + 1).read_to_end(&mut buf)?;
    if buf.len() as u64 > max_bytes {
        return Err(CoreError::InvalidInput(format!(
            "skill file exceeds {} byte limit",
            max_bytes
        )));
    }
    Ok(String::from_utf8_lossy(&buf).into_owned())
}

fn resolve_skill_dir(dir: &Path, name: &str) -> Result<PathBuf> {
    let trimmed = name.trim();
    if trimmed.is_empty()
        || trimmed == "."
        || trimmed == ".."
        || trimmed.contains('/')
        || trimmed.contains('\\')
        || trimmed.contains("..")
    {
        return Err(CoreError::InvalidInput("invalid skill name".into()));
    }
    let canon_root = std::fs::canonicalize(dir)?;
    let direct = dir.join(trimmed);
    if direct.is_dir() {
        let canon = std::fs::canonicalize(&direct)?;
        if !canon.starts_with(&canon_root) || canon == canon_root {
            return Err(CoreError::InvalidInput("skill path escapes skill dir".into()));
        }
        return Ok(canon);
    }
    for meta in load_skills(dir) {
        if meta.name == trimmed
            && let Some(parent) = Path::new(&meta.path).parent()
        {
            let canon = std::fs::canonicalize(parent)?;
            if canon.starts_with(&canon_root) && canon != canon_root {
                return Ok(canon);
            }
        }
    }
    Err(CoreError::NotFound(format!("skill '{trimmed}' not found")))
}

/// Scan `<dir>/*/SKILL.md` and extract YAML frontmatter `name` & `description`.
pub fn load_skills(dir: &Path) -> Vec<SkillMeta> {
    let Ok(canon_root) = std::fs::canonicalize(dir) else {
        return Vec::new();
    };
    let Ok(entries) = std::fs::read_dir(&canon_root) else {
        return Vec::new();
    };
    let mut skills = Vec::new();
    for entry in entries.flatten() {
        let p = entry.path();
        if !p.is_dir() {
            continue;
        }
        let Ok(canon_p) = std::fs::canonicalize(&p) else {
            continue;
        };
        if !canon_p.starts_with(&canon_root) {
            continue;
        }
        let skill_md = canon_p.join("SKILL.md");
        let Ok(canon_md) = std::fs::canonicalize(&skill_md) else {
            continue;
        };
        if !canon_md.starts_with(&canon_p) {
            continue;
        }
        let Ok(content) = read_bounded_utf8(&canon_md, MAX_SKILL_READ_BYTES) else {
            continue;
        };
        let dir_name = p
            .file_name()
            .and_then(|s| s.to_str())
            .unwrap_or_default()
            .to_string();
        let (name, description, domain_opt, tags) = parse_frontmatter(&content, &dir_name);
        let domain = domain_opt
            .map(|d| normalize_domain(&d).to_string())
            .unwrap_or_else(|| infer_skill_domain(&name, &description).to_string());
        skills.push(SkillMeta {
            name,
            description,
            domain,
            tags,
            path: canon_md.display().to_string(),
        });
    }
    skills.sort_by(|a, b| a.name.cmp(&b.name));
    skills
}

/// Read the body of a named skill directory (`<dir>/<name>/SKILL.md`), rejecting path traversal and symlink escapes.
pub fn read_skill_body(dir: &Path, name: &str) -> Result<String> {
    let skill_dir = resolve_skill_dir(dir, name)?;
    let md_path = skill_dir.join("SKILL.md");
    let canon_md = std::fs::canonicalize(&md_path)?;
    if !canon_md.starts_with(&skill_dir) {
        return Err(CoreError::InvalidInput("symlink escape blocked".into()));
    }
    read_bounded_utf8(&canon_md, MAX_SKILL_READ_BYTES)
}

/// List all files inside a skill directory (relative paths), skipping symlinks escaping the skill directory.
pub fn list_skill_files(dir: &Path, name: &str) -> Result<Vec<String>> {
    let skill_dir = resolve_skill_dir(dir, name)?;
    let mut out = Vec::new();
    collect_skill_files(&skill_dir, &skill_dir, &mut out);
    out.sort();
    Ok(out)
}

fn collect_skill_files(root: &Path, cur: &Path, out: &mut Vec<String>) {
    let Ok(entries) = std::fs::read_dir(cur) else {
        return;
    };
    for entry in entries.flatten() {
        let p = entry.path();
        if p.file_name().and_then(|s| s.to_str()).is_some_and(|n| n == "node_modules" || n == ".git") {
            continue;
        }
        let Ok(canon) = std::fs::canonicalize(&p) else {
            continue;
        };
        if !canon.starts_with(root) {
            continue;
        }
        if canon.is_dir() {
            collect_skill_files(root, &canon, out);
        } else if let Ok(rel) = canon.strip_prefix(root) {
            out.push(rel.to_string_lossy().replace('\\', "/"));
        }
    }
}

/// Read a companion file inside a skill directory (e.g. `reference.md`, `scripts/harvest_static.py`).
pub fn read_skill_file(dir: &Path, name: &str, rel_path: &str) -> Result<String> {
    let skill_dir = resolve_skill_dir(dir, name)?;
    let mut clean_rel = PathBuf::new();
    for comp in Path::new(rel_path.trim()).components() {
        match comp {
            Component::Normal(p) => clean_rel.push(p),
            Component::CurDir => {}
            Component::ParentDir | Component::RootDir | Component::Prefix(_) => {
                return Err(CoreError::InvalidInput("path traversal blocked".into()));
            }
        }
    }
    if clean_rel.as_os_str().is_empty() {
        return Err(CoreError::InvalidInput("empty file path".into()));
    }
    let full = skill_dir.join(&clean_rel);
    let canon = std::fs::canonicalize(&full)?;
    if !canon.starts_with(&skill_dir) || !canon.is_file() {
        return Err(CoreError::InvalidInput("symlink escape or non-file blocked".into()));
    }
    read_bounded_utf8(&canon, MAX_SKILL_READ_BYTES)
}

fn parse_frontmatter(raw: &str, fallback_name: &str) -> (String, String, Option<String>, Vec<String>) {
    let mut name = fallback_name.to_string();
    let mut description = String::new();
    let mut domain: Option<String> = None;
    let mut tags: Vec<String> = Vec::new();
    let lines: Vec<&str> = raw.lines().collect();
    if lines.first().map(|s| s.trim()) != Some("---") {
        return (name, description, domain, tags);
    }
    // Require a closing `---` within the first 40 lines; otherwise treat as malformed frontmatter.
    let closing = lines
        .iter()
        .enumerate()
        .skip(1)
        .take(40)
        .find(|(_, l)| l.trim() == "---")
        .map(|(i, _)| i);
    let end = match closing {
        Some(idx) => idx,
        None => lines.len().min(12),
    };
    for line in &lines[1..end] {
        let trimmed = line.trim();
        if trimmed.starts_with('#') {
            continue;
        }
        if let Some((k, v)) = trimmed.split_once(':') {
            let key = k.trim();
            let val = v.trim().trim_matches('"').trim_matches('\'');
            if key == "name" && !val.is_empty() {
                name = val.to_string();
            } else if key == "description" && !val.is_empty() {
                description = val.to_string();
            } else if key == "domain" && !val.is_empty() {
                domain = Some(val.to_string());
            } else if key == "tags" && !val.is_empty() {
                let inner = val.trim_start_matches('[').trim_end_matches(']');
                tags = inner
                    .split(',')
                    .map(|s| s.trim().trim_matches('"').trim_matches('\'').to_string())
                    .filter(|s| !s.is_empty())
                    .collect();
            }
        }
    }
    (name, description, domain, tags)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::path::PathBuf;

    #[test]
    fn loads_repo_skills_and_blocks_traversal() {
        let root = PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("..")
            .join("..")
            .join("skills");
        let list = load_skills(&root);
        assert!(list.iter().any(|s| s.name == "api-recon"));
        assert!(read_skill_body(&root, "../Cargo.toml").is_err());
        let body = read_skill_body(&root, "api-recon").unwrap();
        assert!(body.contains("API Recon"));
    }
}
