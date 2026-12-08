use serde::{Deserialize, Serialize};
use thiserror::Error;

pub const MAX_ERROR_RULES: usize = 32;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ErrorAction {
    RetrySame,
    Failover,
    Reject,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct ErrorRule {
    pub status: String,
    pub action: ErrorAction,
    #[serde(default)]
    pub hard_failure: bool,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Decision {
    pub action: ErrorAction,
    pub hard: bool,
    pub found: bool,
}

#[derive(Debug, Error)]
#[error("{0}")]
pub struct RuleValidationError(pub String);

pub fn normalize_rules(rules: &[ErrorRule]) -> Result<Vec<ErrorRule>, RuleValidationError> {
    if rules.len() > MAX_ERROR_RULES {
        return Err(RuleValidationError(format!(
            "错误处理规则最多 {MAX_ERROR_RULES} 条"
        )));
    }
    let mut out = Vec::with_capacity(rules.len());
    let mut seen = std::collections::HashSet::with_capacity(rules.len());
    for (idx, rule) in rules.iter().enumerate() {
        let mut key = rule.status.trim().to_ascii_lowercase();
        if key.len() == 3 && key.ends_with("xx") {
            let b = key.as_bytes()[0];
            if !(b'1'..=b'5').contains(&b) {
                return Err(RuleValidationError(format!(
                    "第 {} 条规则的状态码族无效",
                    idx + 1
                )));
            }
        } else {
            let code: u16 = key.parse().map_err(|_| {
                RuleValidationError(format!("第 {} 条规则的状态码无效", idx + 1))
            })?;
            if !(100..=599).contains(&code) {
                return Err(RuleValidationError(format!(
                    "第 {} 条规则的状态码无效",
                    idx + 1
                )));
            }
            key = code.to_string();
        }
        if key == "413" && rule.action != ErrorAction::Reject {
            return Err(RuleValidationError(
                "413 表示请求上下文过长，只能设置为直接报错".to_string(),
            ));
        }
        if !seen.insert(key.clone()) {
            return Err(RuleValidationError(format!("状态码规则 {key} 重复")));
        }
        out.push(ErrorRule {
            status: key,
            action: rule.action,
            hard_failure: rule.hard_failure,
        });
    }
    Ok(out)
}

pub fn decide(rules: &[ErrorRule], status_code: Option<u16>, message: &str) -> Decision {
    let lower = message.to_ascii_lowercase();
    if status_code == Some(413)
        || lower.contains("prompt is too long")
        || lower.contains("input is too long")
        || lower.contains("message is too long")
        || lower.contains("request is too long")
        || lower.contains("context length")
        || lower.contains("context_length")
        || lower.contains("maximum context")
    {
        return Decision {
            action: ErrorAction::Reject,
            hard: false,
            found: true,
        };
    }
    let Some(code) = status_code else {
        return Decision {
            action: ErrorAction::RetrySame,
            hard: false,
            found: false,
        };
    };
    let exact = code.to_string();
    let family = format!("{}xx", code / 100);
    for wanted in [exact.as_str(), family.as_str()] {
        for rule in rules {
            if rule.status.trim().eq_ignore_ascii_case(wanted) {
                return Decision {
                    action: rule.action,
                    hard: rule.hard_failure,
                    found: true,
                };
            }
        }
    }
    Decision {
        action: ErrorAction::RetrySame,
        hard: false,
        found: false,
    }
}

/// Overlay profile-level error rules onto global rules per status key.
pub fn resolve_rules(profile: &[ErrorRule], global: &[ErrorRule]) -> Vec<ErrorRule> {
    if profile.is_empty() {
        return global.to_vec();
    }
    let mut seen = std::collections::HashSet::with_capacity(profile.len() + global.len());
    let mut out = Vec::with_capacity(profile.len() + global.len());
    for list in [profile, global] {
        for r in list {
            let key = r.status.trim().to_ascii_lowercase();
            if seen.insert(key) {
                out.push(r.clone());
            }
        }
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn rejects_413_non_reject_and_applies_overlay() {
        let bad = vec![ErrorRule {
            status: "413".into(),
            action: ErrorAction::Failover,
            hard_failure: false,
        }];
        assert!(normalize_rules(&bad).is_err());

        let global = normalize_rules(&[
            ErrorRule {
                status: "402".into(),
                action: ErrorAction::Failover,
                hard_failure: true,
            },
            ErrorRule {
                status: "5xx".into(),
                action: ErrorAction::RetrySame,
                hard_failure: false,
            },
        ])
        .unwrap();

        let profile = normalize_rules(&[ErrorRule {
            status: "402".into(),
            action: ErrorAction::Failover,
            hard_failure: false,
        }])
        .unwrap();

        let eff = resolve_rules(&profile, &global);
        let d402 = decide(&eff, Some(402), "insufficient quota");
        assert!(d402.found);
        assert_eq!(d402.action, ErrorAction::Failover);
        assert!(!d402.hard);

        let d503 = decide(&eff, Some(503), "upstream down");
        assert!(d503.found);
        assert_eq!(d503.action, ErrorAction::RetrySame);
    }
}
