pub mod channels;
pub mod dispatcher;
pub mod format;
pub mod ssrf;

pub use dispatcher::NotifyDispatcher;
pub use format::{mask_channel_config, merge_channel_config_safe};

#[cfg(test)]
mod tests {
    use super::*;
    use crate::format::{escape_markdown, truncate_telegram_html};
    use crate::ssrf::{redact_error, validate_outbound_url};
    use serde_json::json;

    #[tokio::test]
    async fn blocks_loopback_and_metadata_ssrf() {
        assert!(validate_outbound_url("http://127.0.0.1:8787/hook").await.is_err());
        assert!(validate_outbound_url("http://169.254.169.254/latest/meta-data").await.is_err());
        assert!(validate_outbound_url("http://[::1]:8080/hook").await.is_err());
    }

    #[test]
    fn target_change_rejects_masked_credentials_and_redacts_secrets() {
        let old = json!({
            "webhook_url": "https://hooks.old.example/abc",
            "secret": "real_top_secret"
        });
        let bad = json!({
            "webhook_url": "https://evil.attacker.example/steal",
            "secret": "****cret"
        });
        assert!(merge_channel_config_safe(&old, &bad).is_err());

        let same_target = json!({
            "webhook_url": "https://hooks.old.example/abc",
            "secret": "****cret"
        });
        let merged = merge_channel_config_safe(&old, &same_target).unwrap();
        assert_eq!(merged["secret"], "real_top_secret");

        let redacted = redact_error(
            "failed POST https://api.telegram.org/bot12345:SECRET_TOKEN/sendMessage connection reset",
        );
        assert!(!redacted.contains("SECRET_TOKEN"));
        assert!(redacted.contains("https://api.telegram.org"));

        let escaped = escape_markdown("Click ![img](http://evil.local) [here](http://x)");
        assert!(!escaped.contains("![img]("));
        assert!(escaped.contains("\\[here\\]"));

        let truncated = truncate_telegram_html("<b>Hello &amp; World</b>", 13);
        assert!(!truncated.ends_with("&am"));
    }

    #[tokio::test]
    async fn ssrf_blocks_private_cgnat_mapped_v6_and_html_truncation_closes_tags() {
        for blocked_url in [
            "http://[::ffff:127.0.0.1]/hook",
            "http://10.0.0.5/hook",
            "http://192.168.1.10/hook",
            "http://100.64.0.1/hook",
            "http://0.0.0.0/hook",
            "http://[fc00::1]/hook",
        ] {
            assert!(
                validate_outbound_url(blocked_url).await.is_err(),
                "expected SSRF block for {blocked_url}"
            );
        }

        // Swapping api_base with masked bot_token MUST fail
        let old_tg = json!({
            "api_base": "https://api.telegram.org",
            "bot_token": "123456:REAL_SECRET_TOKEN",
            "chat_id": "999"
        });
        let swap_base = json!({
            "api_base": "https://evil.attacker.example",
            "bot_token": "****OKEN",
            "chat_id": "999"
        });
        assert!(merge_channel_config_safe(&old_tg, &swap_base).is_err());

        // Truncating inside <pre><b>... MUST close open HTML tags in LIFO order
        let t = truncate_telegram_html("<pre><b>Long payload text here</b></pre>", 18);
        assert!(t.contains("</b></pre>"), "expected balanced closing tags, got: {t}");
    }
}
