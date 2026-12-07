/// Safe UTF-8 byte-capped prefix slice without panicking on CJK/emoji codepoints.
pub fn truncate_utf8(s: &str, max_bytes: usize) -> &str {
    if s.len() <= max_bytes {
        return s;
    }
    let mut end = max_bytes;
    while end > 0 && !s.is_char_boundary(end) {
        end -= 1;
    }
    &s[..end]
}

/// Safe UTF-8 in-place truncation.
pub fn truncate_utf8_in_place(s: &mut String, max_bytes: usize) {
    if s.len() <= max_bytes {
        return;
    }
    let mut end = max_bytes;
    while end > 0 && !s.is_char_boundary(end) {
        end -= 1;
    }
    s.truncate(end);
}

/// 16-byte BLAKE3 deduplication key for findings within the same task/asset/type/title.
pub fn finding_dedup_hash(
    task_id: Option<i64>,
    asset_id: Option<i64>,
    vuln_type: &str,
    title: &str,
) -> Vec<u8> {
    let mut h = blake3::Hasher::new();
    h.update(&task_id.unwrap_or(0).to_le_bytes());
    h.update(&asset_id.unwrap_or(0).to_le_bytes());
    h.update(vuln_type.trim().to_ascii_lowercase().as_bytes());
    h.update(&[0]);
    h.update(title.trim().to_ascii_lowercase().as_bytes());
    h.finalize().as_bytes()[..16].to_vec()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn utf8_truncation_never_splits_cjk_boundaries() {
        let s = "中文安全测试😀结束";
        for cap in 0..=s.len() + 2 {
            let sliced = truncate_utf8(s, cap);
            assert!(sliced.len() <= cap);
            let mut owned = s.to_string();
            truncate_utf8_in_place(&mut owned, cap);
            assert_eq!(owned, sliced);
        }
    }
}
