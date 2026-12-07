use std::path::Path;

use serde::{Deserialize, Serialize};

use crate::error::{CoreError, Result};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct SkillMeta {
    pub name: String,
    pub description: String,
    pub path: String,
}

/// Scan `<dir>/*/SKILL.md` and extract YAML frontmatter `name` & `description`.
pub fn load_skills(dir: &Path) -> Vec<SkillMeta> {
    let Ok(entries) = std::fs::read_dir(dir) else {
        return Vec::new();
    };
    let mut skills = Vec::new();
    for entry in entries.flatten() {
        let p = entry.path();
        if !p.is_dir() {
            continue;
        }
        let skill_md = p.join("SKILL.md");
        let Ok(content) = std::fs::read_to_string(&skill_md) else {
            continue;
        };
        let dir_name = p
            .file_name()
            .and_then(|s| s.to_str())
            .unwrap_or_default()
            .to_string();
        let (name, description) = parse_frontmatter(&content, &dir_name);
        skills.push(SkillMeta {
            name,
            description,
            path: skill_md.display().to_string(),
        });
    }
    skills.sort_by(|a, b| a.name.cmp(&b.name));
    skills
}

/// Read the body of a named skill directory (`<dir>/<name>/SKILL.md`), rejecting path traversal.
pub fn read_skill_body(dir: &Path, name: &str) -> Result<String> {
    let trimmed = name.trim();
    if trimmed.is_empty()
        || trimmed.contains('/')
        || trimmed.contains('\\')
        || trimmed.contains("..")
    {
        return Err(CoreError::InvalidInput("invalid skill name".into()));
    }

    // Match either directory name or frontmatter `name`.
    let direct = dir.join(trimmed).join("SKILL.md");
    if direct.is_file() {
        return Ok(std::fs::read_to_string(direct)?);
    }

    for meta in load_skills(dir) {
        if meta.name == trimmed {
            return Ok(std::fs::read_to_string(meta.path)?);
        }
    }

    Err(CoreError::NotFound(format!("skill '{trimmed}' not found")))
}

fn parse_frontmatter(raw: &str, fallback_name: &str) -> (String, String) {
    let mut name = fallback_name.to_string();
    let mut description = String::new();
    let lines: Vec<&str> = raw.lines().collect();
    if lines.first().map(|s| s.trim()) != Some("---") {
        return (name, description);
    }
    for line in lines.iter().skip(1) {
        let trimmed = line.trim();
        if trimmed == "---" {
            break;
        }
        if let Some((k, v)) = trimmed.split_once(':') {
            let key = k.trim();
            let val = v.trim().trim_matches('"').trim_matches('\'');
            if key == "name" && !val.is_empty() {
                name = val.to_string();
            } else if key == "description" && !val.is_empty() {
                description = val.to_string();
            }
        }
    }
    (name, description)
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
