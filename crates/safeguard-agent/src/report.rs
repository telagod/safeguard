use safeguard_core::exploration::{Finding, Severity};
use safeguard_storage::Storage;
use serde_json::json;

pub fn export_findings_report(
    storage: &Storage,
    task_id: Option<i64>,
    format: &str,
) -> Result<(String, String), String> {
    let findings = storage
        .list_findings(task_id, 500)
        .map_err(|e| e.to_string())?;
    let task_title = task_id
        .and_then(|id| storage.get_task(id).ok().flatten())
        .map(|t| t.title)
        .unwrap_or_else(|| "All Tasks".to_string());

    match format.trim().to_ascii_lowercase().as_str() {
        "sarif" => Ok((
            "application/sarif+json; charset=utf-8".into(),
            render_sarif(&findings),
        )),
        "html" => Ok((
            "text/html; charset=utf-8".into(),
            render_html(&task_title, &findings),
        )),
        "markdown" | "md" => Ok((
            "text/markdown; charset=utf-8".into(),
            render_markdown(&task_title, &findings),
        )),
        "json" => Ok((
            "application/json; charset=utf-8".into(),
            serde_json::to_string_pretty(&json!({
                "scope": task_title,
                "total": findings.len(),
                "findings": findings
            }))
            .unwrap_or_default(),
        )),
        other => Err(format!("unsupported export format: {other}")),
    }
}

fn render_sarif(findings: &[Finding]) -> String {
    let mut seen_rules = std::collections::HashSet::new();
    let mut rules: Vec<serde_json::Value> = Vec::new();
    for f in findings {
        let rule_id = if f.vuln_type.trim().is_empty() {
            format!("SG-{}", f.id)
        } else {
            f.vuln_type.trim().to_string()
        };
        if !seen_rules.insert(rule_id.clone()) {
            continue;
        }
        let rule_name: String = rule_id
            .chars()
            .map(|c| if c.is_ascii_alphanumeric() { c } else { '_' })
            .collect();
        rules.push(json!({
            "id": rule_id,
            "name": rule_name,
            "shortDescription": { "text": f.title },
            "properties": { "severity": f.severity.as_str() }
        }));
    }

    let results: Vec<serde_json::Value> = findings
        .iter()
        .map(|f| {
            let level = match f.severity {
                Severity::Critical | Severity::High => "error",
                Severity::Medium => "warning",
                Severity::Low | Severity::Info => "note",
            };
            let rule_id = if f.vuln_type.trim().is_empty() {
                format!("SG-{}", f.id)
            } else {
                f.vuln_type.trim().to_string()
            };
            let uri = f
                .evidence
                .get("url")
                .or_else(|| f.evidence.get("target"))
                .or_else(|| f.evidence.get("endpoint"))
                .and_then(|v| v.as_str())
                .filter(|s| !s.trim().is_empty())
                .map(str::to_string)
                .unwrap_or_else(|| format!("asset://{}", f.asset_id.unwrap_or(f.id)));
            json!({
                "ruleId": rule_id,
                "level": level,
                "message": {
                    "text": format!("[{}] {}: {}", f.severity.as_str().to_uppercase(), f.title, f.summary)
                },
                "locations": [{
                    "physicalLocation": {
                        "artifactLocation": { "uri": uri }
                    }
                }],
                "properties": {
                    "finding_id": f.id,
                    "task_id": f.task_id,
                    "asset_id": f.asset_id,
                    "status": f.status,
                    "evidence": f.evidence
                }
            })
        })
        .collect();

    serde_json::to_string_pretty(&json!({
        "$schema": "https://json.schemastore.org/sarif-2.1.0.json",
        "version": "2.1.0",
        "runs": [{
            "tool": {
                "driver": {
                    "name": "Safeguard",
                    "version": env!("CARGO_PKG_VERSION"),
                    "rules": rules
                }
            },
            "results": results
        }]
    }))
    .unwrap_or_default()
}

fn render_markdown(scope: &str, findings: &[Finding]) -> String {
    let mut out = format!("# Safeguard Security Report — {scope}\n\nTotal findings: {}\n\n", findings.len());
    for f in findings {
        out.push_str(&format!(
            "## [{}] {}\n- **ID**: #{}\n- **Status**: {}\n- **Type**: {}\n- **Summary**: {}\n\n",
            f.severity.as_str().to_uppercase(),
            f.title,
            f.id,
            f.status,
            f.vuln_type,
            f.summary
        ));
    }
    out
}

fn render_html(scope: &str, findings: &[Finding]) -> String {
    let mut rows = String::new();
    for f in findings {
        rows.push_str(&format!(
            "<tr><td>#{}</td><td><span class='sev sev-{}'>{}</span></td><td>{}</td><td>{}</td><td>{}</td><td>{}</td></tr>",
            f.id,
            esc_html(f.severity.as_str()),
            esc_html(&f.severity.as_str().to_uppercase()),
            esc_html(&f.title),
            esc_html(&f.vuln_type),
            esc_html(&f.status),
            esc_html(&f.summary),
        ));
    }
    format!(
        "<!DOCTYPE html><html lang='en'><head><meta charset='utf-8'><title>Safeguard Report</title>\
         <style>body{{font-family:system-ui,sans-serif;background:#0f172a;color:#e2e8f0;padding:24px}}\
         table{{width:100%;border-collapse:collapse;margin-top:16px}}th,td{{border:1px solid #334155;padding:8px 12px;text-align:left}}\
         th{{background:#1e293b}}.sev{{padding:2px 8px;border-radius:4px;font-weight:600;font-size:12px}}\
         .sev-critical{{background:#7f1d1d;color:#fecaca}}.sev-high{{background:#9a3412;color:#fed7aa}}\
         .sev-medium{{background:#854d0e;color:#fef08a}}.sev-low,.sev-info{{background:#1e3a8a;color:#bfdbfe}}</style></head>\
         <body><h1>Safeguard Report — {}</h1><p>Total findings: {}</p>\
         <table><thead><tr><th>ID</th><th>Severity</th><th>Title</th><th>Type</th><th>Status</th><th>Summary</th></tr></thead>\
         <tbody>{}</tbody></table></body></html>",
        esc_html(scope),
        findings.len(),
        rows
    )
}

fn esc_html(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for ch in s.chars() {
        match ch {
            '&' => out.push_str("&amp;"),
            '<' => out.push_str("&lt;"),
            '>' => out.push_str("&gt;"),
            '"' => out.push_str("&quot;"),
            '\'' => out.push_str("&#39;"),
            c => out.push(c),
        }
    }
    out
}
