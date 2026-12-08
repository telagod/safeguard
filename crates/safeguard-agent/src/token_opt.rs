use std::sync::atomic::{AtomicBool, AtomicU64, AtomicUsize, Ordering};
use std::time::{Duration, Instant};

use dashmap::DashMap;
use safeguard_core::text::truncate_utf8;
use serde::Serialize;

#[derive(Debug)]
pub struct TokenOptConfig {
    planner_idle_skip: AtomicBool,
    tool_output_distill: AtomicBool,
    tool_dedup_enabled: AtomicBool,
    context_fold_chars: AtomicUsize,
}

impl Default for TokenOptConfig {
    fn default() -> Self {
        Self::new()
    }
}

impl TokenOptConfig {
    pub fn new() -> Self {
        Self {
            planner_idle_skip: AtomicBool::new(true),
            tool_output_distill: AtomicBool::new(true),
            tool_dedup_enabled: AtomicBool::new(true),
            context_fold_chars: AtomicUsize::new(128_000),
        }
    }

    pub fn planner_idle_skip(&self) -> bool {
        self.planner_idle_skip.load(Ordering::Relaxed)
    }

    pub fn tool_output_distill(&self) -> bool {
        self.tool_output_distill.load(Ordering::Relaxed)
    }

    pub fn tool_dedup_enabled(&self) -> bool {
        self.tool_dedup_enabled.load(Ordering::Relaxed)
    }

    pub fn context_fold_chars(&self) -> usize {
        self.context_fold_chars.load(Ordering::Relaxed)
    }

    pub fn apply(
        &self,
        planner_idle_skip: bool,
        tool_output_distill: bool,
        tool_dedup_enabled: bool,
        context_fold_chars: usize,
    ) {
        self.planner_idle_skip
            .store(planner_idle_skip, Ordering::Relaxed);
        self.tool_output_distill
            .store(tool_output_distill, Ordering::Relaxed);
        self.tool_dedup_enabled
            .store(tool_dedup_enabled, Ordering::Relaxed);
        self.context_fold_chars
            .store(context_fold_chars.clamp(12_000, 512_000), Ordering::Relaxed);
    }
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct TokenEfficiencySnapshot {
    pub planner_skips: u64,
    pub tool_dedup_hits: u64,
    pub chars_distilled: u64,
    pub context_folds: u64,
    pub intent_dedups: u64,
    pub est_tokens_saved: u64,
}

#[derive(Debug, Default)]
pub struct TokenEfficiencyStats {
    planner_skips: AtomicU64,
    tool_dedup_hits: AtomicU64,
    chars_distilled: AtomicU64,
    context_folds: AtomicU64,
    intent_dedups: AtomicU64,
}

impl TokenEfficiencyStats {
    pub fn inc_planner_skip(&self) {
        self.planner_skips.fetch_add(1, Ordering::Relaxed);
    }

    pub fn inc_tool_dedup(&self) {
        self.tool_dedup_hits.fetch_add(1, Ordering::Relaxed);
    }

    pub fn add_chars_distilled(&self, chars: usize) {
        if chars > 0 {
            self.chars_distilled
                .fetch_add(chars as u64, Ordering::Relaxed);
        }
    }

    pub fn inc_context_fold(&self) {
        self.context_folds.fetch_add(1, Ordering::Relaxed);
    }

    pub fn inc_intent_dedup(&self) {
        self.intent_dedups.fetch_add(1, Ordering::Relaxed);
    }

    pub fn snapshot(&self) -> TokenEfficiencySnapshot {
        let planner_skips = self.planner_skips.load(Ordering::Relaxed);
        let tool_dedup_hits = self.tool_dedup_hits.load(Ordering::Relaxed);
        let chars_distilled = self.chars_distilled.load(Ordering::Relaxed);
        let context_folds = self.context_folds.load(Ordering::Relaxed);
        let intent_dedups = self.intent_dedups.load(Ordering::Relaxed);
        let est_tokens_saved =
            chars_distilled / 3 + planner_skips * 1800 + tool_dedup_hits * 650 + intent_dedups * 2400;
        TokenEfficiencySnapshot {
            planner_skips,
            tool_dedup_hits,
            chars_distilled,
            context_folds,
            intent_dedups,
            est_tokens_saved,
        }
    }
}

#[derive(Debug, Default)]
pub struct ReadToolCache {
    entries: DashMap<(i64, u64), (String, bool, Instant)>,
}

impl ReadToolCache {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn get(&self, task_id: i64, sig: u64, ttl: Duration) -> Option<(String, bool)> {
        let entry = self.entries.get(&(task_id, sig))?;
        if entry.2.elapsed() <= ttl {
            return Some((entry.0.clone(), entry.1));
        }
        drop(entry);
        self.entries.remove(&(task_id, sig));
        None
    }

    pub fn insert(&self, task_id: i64, sig: u64, out: String, is_err: bool) {
        if self.entries.len() >= 512 {
            let cutoff = Duration::from_secs(90);
            self.entries.retain(|_, (_, _, ts)| ts.elapsed() <= cutoff);
            if self.entries.len() >= 512 {
                self.entries.clear();
            }
        }
        self.entries.insert((task_id, sig), (out, is_err, Instant::now()));
    }

    pub fn invalidate_task(&self, task_id: i64) {
        if task_id <= 0 {
            self.entries.clear();
        } else {
            self.entries
                .retain(|(tid, _), _| *tid != task_id && *tid != 0);
        }
    }
}

pub fn strip_ansi_sequences(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len());
    let bytes = raw.as_bytes();
    let mut i = 0;
    let mut chunk_start = 0;
    while i < bytes.len() {
        if bytes[i] == 0x1b {
            if i > chunk_start {
                out.push_str(&raw[chunk_start..i]);
            }
            if i + 1 < bytes.len() && bytes[i + 1] == b'[' {
                // CSI sequence: ESC [ ... final byte 0x40..=0x7E
                i += 2;
                while i < bytes.len() && !(0x40..=0x7E).contains(&bytes[i]) {
                    i += 1;
                }
                if i < bytes.len() {
                    i += 1;
                }
            } else if i + 1 < bytes.len() && bytes[i + 1] == b']' {
                // OSC sequence terminated by BEL (0x07) or ST (ESC \)
                i += 2;
                while i < bytes.len() {
                    if bytes[i] == 0x07 {
                        i += 1;
                        break;
                    }
                    if bytes[i] == 0x1b && i + 1 < bytes.len() && bytes[i + 1] == b'\\' {
                        i += 2;
                        break;
                    }
                    i += 1;
                }
            } else {
                i += 1;
            }
            chunk_start = i;
        } else {
            i += 1;
        }
    }
    if chunk_start < raw.len() {
        out.push_str(&raw[chunk_start..]);
    }
    out
}

fn normalize_cr_and_blanks(s: &str) -> String {
    let mut lines: Vec<String> = Vec::new();
    let mut empty_run = 0usize;
    for raw_line in s.split('\n') {
        let effective = if raw_line.contains('\r') {
            raw_line
                .split('\r')
                .rev()
                .find(|seg| !seg.trim().is_empty())
                .unwrap_or("")
        } else {
            raw_line
        };
        let trimmed_end = effective.trim_end();
        if trimmed_end.is_empty() {
            empty_run += 1;
            if empty_run <= 1 {
                lines.push(String::new());
            }
        } else {
            empty_run = 0;
            lines.push(trimmed_end.to_string());
        }
    }
    lines.join("\n").trim().to_string()
}

fn strip_html_noise(raw: &str) -> String {
    // ASCII case-folding preserves UTF-8 byte lengths 1-to-1 for every valid UTF-8 string.
    let lower = raw.to_ascii_lowercase();
    if !(lower.contains("<html")
        || lower.contains("<!doctype")
        || lower.contains("<script")
        || lower.contains("<style")
        || lower.contains("<svg"))
    {
        return raw.to_string();
    }

    const BLOCKS: [(&str, &str); 4] = [
        ("<script", "</script>"),
        ("<style", "</style>"),
        ("<svg", "</svg>"),
        ("<!--", "-->"),
    ];

    let mut out = String::with_capacity(raw.len());
    let mut pos = 0;
    while pos < lower.len() {
        let rest = &lower[pos..];
        let mut next_hit: Option<(usize, &str)> = None;
        for &(open, close) in &BLOCKS {
            if let Some(rel) = rest.find(open) {
                let valid_open = if open == "<!--" {
                    true
                } else {
                    rest.as_bytes()
                        .get(rel + open.len())
                        .is_none_or(|b| matches!(b, b' ' | b'>' | b'\t' | b'\r' | b'\n' | b'/'))
                };
                if valid_open && next_hit.is_none_or(|(best, _)| rel < best) {
                    next_hit = Some((rel, close));
                }
            }
        }
        let Some((rel, close)) = next_hit else {
            if raw.is_char_boundary(pos) {
                out.push_str(&raw[pos..]);
            }
            break;
        };
        let abs_start = pos + rel;
        if raw.is_char_boundary(pos) && raw.is_char_boundary(abs_start) {
            out.push_str(&raw[pos..abs_start]);
        }
        let after_open = abs_start + 1;
        if let Some(close_rel) = lower[after_open..].find(close) {
            pos = after_open + close_rel + close.len();
        } else {
            break;
        }
    }
    out
}

pub fn distill_tool_output(tool_name: &str, raw: &str, max_chars: usize) -> (String, usize) {
    let orig_chars = raw.chars().count();
    let step1 = strip_ansi_sequences(raw);
    let step2 = strip_html_noise(&step1);
    let cleaned = normalize_cr_and_blanks(&step2);

    let tool_default = match tool_name {
        "Bash" | "web_fetch" => 3_600,
        "workspace_read" | "traffic_blob" => 6_144,
        _ => 4_096,
    };
    let cap = if max_chars > 0 {
        tool_default.min(max_chars).max(256)
    } else {
        tool_default
    };

    let clean_chars = cleaned.chars().count();
    let final_text = if clean_chars <= cap {
        cleaned
    } else {
        let marker = format!(
            "\n...[智能压缩: 原始 {} 字符，已保留首尾关键信息；完整内容已入库，按需用 workspace_read/traffic_blob 切片读取]...\n",
            orig_chars
        );
        let content_budget = cap.saturating_sub(marker.chars().count()).max(180);
        let head_chars = (content_budget * 65) / 100;
        let tail_chars = content_budget.saturating_sub(head_chars);

        let head_end = cleaned
            .char_indices()
            .nth(head_chars)
            .map(|(idx, _)| idx)
            .unwrap_or(cleaned.len());
        let tail_start = cleaned
            .char_indices()
            .rev()
            .nth(tail_chars.saturating_sub(1))
            .map(|(idx, _)| idx)
            .unwrap_or(cleaned.len());

        if head_end >= tail_start {
            truncate_utf8(&cleaned, cap).to_string()
        } else {
            format!("{}{marker}{}", &cleaned[..head_end], &cleaned[tail_start..])
        }
    };

    let saved = orig_chars.saturating_sub(final_text.chars().count());
    (final_text, saved)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn distiller_strips_ansi_html_and_clips_head_tail() {
        let raw = "\x1b[31mERROR\x1b[0m\rprogress 10%\rprogress 100%\n<html><script>alert('huge')</script><style>.x{color:red}</style><body><h1>Login</h1></body></html>";
        let (out, saved) = distill_tool_output("web_fetch", raw, 4096);
        assert!(saved > 0);
        assert!(!out.contains("\x1b["));
        assert!(!out.contains("progress 10%"));
        assert!(out.contains("progress 100%"));
        assert!(!out.contains("alert('huge')"));
        assert!(out.contains("<h1>Login</h1>"));

        let big = format!("HEAD_MARKER_{}_TAIL_MARKER", "A".repeat(12_000));
        let (clipped, saved2) = distill_tool_output("Bash", &big, 6000);
        assert!(saved2 > 8000);
        assert!(clipped.contains("HEAD_MARKER"));
        assert!(clipped.contains("TAIL_MARKER"));
        assert!(clipped.contains("智能压缩"));
    }

    #[test]
    fn read_cache_ttl_and_invalidation() {
        let cache = ReadToolCache::new();
        cache.insert(1, 42, "cached_res".into(), false);
        assert_eq!(
            cache.get(1, 42, Duration::from_secs(60)),
            Some(("cached_res".into(), false))
        );
        cache.invalidate_task(1);
        assert_eq!(cache.get(1, 42, Duration::from_secs(60)), None);
    }
}
