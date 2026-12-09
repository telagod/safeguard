use std::collections::HashMap;
use std::time::{SystemTime, UNIX_EPOCH};

use base64::Engine as _;
use base64::engine::general_purpose::{STANDARD, URL_SAFE_NO_PAD};
use regex::Regex;
use ring::digest::{SHA256, digest};
use ring::hmac::{HMAC_SHA1_FOR_LEGACY_USE_ONLY, HMAC_SHA256, Key, sign};
use ring::rand::SystemRandom;
use ring::signature::{RSA_PKCS1_SHA256, RsaKeyPair};
use serde::Serialize;

const EMPTY_PAYLOAD_SHA256: &str =
    "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855";

#[derive(Debug, Clone, Serialize)]
pub struct TotpResult {
    pub code: String,
    pub next_code: String,
    pub seconds_remaining: u64,
    pub seed_bits: usize,
}

fn decode_base32_rfc4648(raw: &str) -> Result<Vec<u8>, String> {
    let mut cleaned = String::with_capacity(raw.len());
    for ch in raw.chars() {
        if ch.is_ascii_whitespace() || ch == '-' || ch == '=' {
            continue;
        }
        let up = ch.to_ascii_uppercase();
        if !matches!(up, 'A'..='Z' | '2'..='7') {
            return Err(format!("invalid Base32 character '{ch}' in TOTP seed"));
        }
        cleaned.push(up);
    }
    if cleaned.is_empty() {
        return Err("empty TOTP seed".into());
    }
    let mut out = Vec::with_capacity((cleaned.len() * 5) / 8);
    let mut buf: u32 = 0;
    let mut bits: u8 = 0;
    for b in cleaned.bytes() {
        let val = match b {
            b'A'..=b'Z' => (b - b'A') as u32,
            b'2'..=b'7' => (b - b'2' + 26) as u32,
            _ => unreachable!(),
        };
        buf = (buf << 5) | val;
        bits += 5;
        if bits >= 8 {
            bits -= 8;
            out.push(((buf >> bits) & 0xff) as u8);
        }
    }
    if out.len() < 10 {
        return Err(format!(
            "TOTP seed too short ({} bits, minimum 80 bits required)",
            out.len() * 8
        ));
    }
    Ok(out)
}

fn percent_decode_basic(s: &str) -> String {
    let bytes = s.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%'
            && i + 2 < bytes.len()
            && let (Some(hi), Some(lo)) = (
                (bytes[i + 1] as char).to_digit(16),
                (bytes[i + 2] as char).to_digit(16),
            )
        {
            out.push(((hi << 4) | lo) as u8);
            i += 3;
            continue;
        }
        out.push(if bytes[i] == b'+' { b' ' } else { bytes[i] });
        i += 1;
    }
    String::from_utf8_lossy(&out).into_owned()
}

fn parse_otpauth_or_seed(raw: &str, default_period: u64, default_digits: u32) -> (String, u64, u32) {
    let trimmed = raw.trim();
    if !trimmed.to_ascii_lowercase().starts_with("otpauth://") {
        return (trimmed.to_string(), default_period, default_digits);
    }
    let Some((_, query)) = trimmed.split_once('?') else {
        return (trimmed.to_string(), default_period, default_digits);
    };
    let mut seed = String::new();
    let mut period = default_period;
    let mut digits = default_digits;
    for pair in query.split('&') {
        if let Some((k, v)) = pair.split_once('=') {
            let kl = k.trim().to_ascii_lowercase();
            let val = percent_decode_basic(v.trim());
            match kl.as_str() {
                "secret" => seed = val,
                "period" => {
                    if let Ok(p) = val.parse::<u64>()
                        && p > 0
                    {
                        period = p;
                    }
                }
                "digits" => {
                    if let Ok(d) = val.parse::<u32>() {
                        digits = d;
                    }
                }
                _ => {}
            }
        }
    }
    (seed, period, digits)
}

fn hotp_sha1(key: &Key, counter: u64, digits: u32) -> String {
    let tag = sign(key, &counter.to_be_bytes());
    let digest_bytes = tag.as_ref();
    let offset = (digest_bytes[digest_bytes.len() - 1] & 0x0f) as usize;
    let bin = (((digest_bytes[offset] as u32) & 0x7f) << 24)
        | ((digest_bytes[offset + 1] as u32) << 16)
        | ((digest_bytes[offset + 2] as u32) << 8)
        | (digest_bytes[offset + 3] as u32);
    let modulus = 10u32.pow(digits);
    format!("{:0width$}", bin % modulus, width = digits as usize)
}

/// Compute current and next RFC 6238 SHA-1 TOTP code from a Base32 seed or `otpauth://` URI.
pub fn compute_totp_rfc6238(
    raw_seed: &str,
    timestamp_secs: Option<u64>,
    period: u64,
    digits: u32,
) -> Result<TotpResult, String> {
    let eff_period_in = if period == 0 { 30 } else { period };
    let eff_digits_in = if digits == 0 { 6 } else { digits };
    let (seed_str, eff_period, raw_digits) =
        parse_otpauth_or_seed(raw_seed, eff_period_in, eff_digits_in);
    let eff_digits = raw_digits.clamp(6, 8);
    let seed_bytes = decode_base32_rfc4648(&seed_str)?;
    let ts = timestamp_secs.unwrap_or_else(|| {
        SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default()
            .as_secs()
    });
    let counter = ts / eff_period;
    let remaining = eff_period - (ts % eff_period);
    let key = Key::new(HMAC_SHA1_FOR_LEGACY_USE_ONLY, &seed_bytes);
    Ok(TotpResult {
        code: hotp_sha1(&key, counter, eff_digits),
        next_code: hotp_sha1(&key, counter + 1, eff_digits),
        seconds_remaining: remaining,
        seed_bits: seed_bytes.len() * 8,
    })
}

/// Extract a Base32 TOTP seed or `otpauth://totp/...` URI from unstructured text/evidence.
pub fn extract_totp_seed_from_text(text: &str) -> Option<String> {
    if let Ok(uri_re) = Regex::new(r#"(?i)otpauth://totp/[^\s"'<>]+"#)
        && let Some(m) = uri_re.find(text)
    {
        return Some(m.as_str().to_string());
    }
    if let Ok(seed_re) = Regex::new(
        r#"(?i)(?:totp_seed|mfa_seed|otp_secret|totp_secret)["'\s:=]+([A-Za-z2-7=]{16,64})"#,
    ) && let Some(caps) = seed_re.captures(text)
        && let Some(m) = caps.get(1)
    {
        return Some(m.as_str().to_string());
    }
    None
}

/// Extract paired AWS `SecretAccessKey` (40 chars) and optional `SessionToken` near `access_key`.
pub fn extract_aws_companion_creds(
    raw_text: &str,
    access_key: &str,
) -> (Option<String>, Option<String>) {
    let mut secret_key = None;
    if let Ok(re) = Regex::new(
        r#"(?is)(?:aws_secret_access_key|secret_access_key|secretaccesskey|aws_secret|secret_key)["'\s:=]+([A-Za-z0-9/+=]{40})(?:[^A-Za-z0-9/+=]|$)"#,
    ) {
        for caps in re.captures_iter(raw_text) {
            if let Some(m) = caps.get(1) {
                let val = m.as_str();
                if val != access_key {
                    secret_key = Some(val.to_string());
                    break;
                }
            }
        }
    }

    let mut session_token = None;
    if let Ok(tok_re) = Regex::new(
        r#"(?is)(?:aws_session_token|session_token|sessiontoken|security_token)["'\s:=]+([A-Za-z0-9/+=]{60,})(?:[^A-Za-z0-9/+=]|$)"#,
    ) && let Some(caps) = tok_re.captures(raw_text)
        && let Some(m) = caps.get(1)
    {
        session_token = Some(m.as_str().to_string());
    }
    (secret_key, session_token)
}

/// Convert UNIX epoch seconds into `(YYYYMMDDTHHMMSSZ, YYYYMMDD)` UTC strings using pure integer calendar math.
pub fn unix_to_amz_date(unix_secs: u64) -> (String, String) {
    let days = (unix_secs / 86_400) as i64;
    let rem = unix_secs % 86_400;
    let hour = rem / 3600;
    let min = (rem % 3600) / 60;
    let sec = rem % 60;

    // Howard Hinnant civil-from-days algorithm (days since 1970-01-01)
    let z = days + 719_468;
    let era = if z >= 0 { z } else { z - 146_096 } / 146_097;
    let doe = (z - era * 146_097) as u64;
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let y = (yoe as i64) + era * 400;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let d = doy - (153 * mp + 2) / 5 + 1;
    let m = if mp < 10 { mp + 3 } else { mp - 9 };
    let year = y + if m <= 2 { 1 } else { 0 };

    let date_stamp = format!("{year:04}{m:02}{d:02}");
    let amz_date = format!("{date_stamp}T{hour:02}{min:02}{sec:02}Z");
    (amz_date, date_stamp)
}

fn hex_lower(bytes: &[u8]) -> String {
    let mut s = String::with_capacity(bytes.len() * 2);
    for b in bytes {
        s.push_str(&format!("{b:02x}"));
    }
    s
}

fn hmac_sha256_raw(key: &[u8], data: &[u8]) -> Vec<u8> {
    let k = Key::new(HMAC_SHA256, key);
    sign(&k, data).as_ref().to_vec()
}

/// Sign an AWS SigV4 `GET sts:GetCallerIdentity` request (`us-east-1`, `sts`).
pub fn sign_aws_sigv4_sts_headers(
    access_key: &str,
    secret_key: &str,
    session_token: Option<&str>,
    unix_secs: u64,
) -> HashMap<String, String> {
    let (amz_date, date_stamp) = unix_to_amz_date(unix_secs);
    let region = "us-east-1";
    let service = "sts";
    let canonical_uri = "/";
    let canonical_qs = "Action=GetCallerIdentity&Version=2011-06-15";

    let (canonical_headers, signed_headers) = if let Some(st) = session_token {
        (
            format!("host:sts.amazonaws.com\nx-amz-date:{amz_date}\nx-amz-security-token:{st}\n"),
            "host;x-amz-date;x-amz-security-token",
        )
    } else {
        (
            format!("host:sts.amazonaws.com\nx-amz-date:{amz_date}\n"),
            "host;x-amz-date",
        )
    };

    let canonical_request = format!(
        "GET\n{canonical_uri}\n{canonical_qs}\n{canonical_headers}\n{signed_headers}\n{EMPTY_PAYLOAD_SHA256}"
    );
    let cr_hash = hex_lower(digest(&SHA256, canonical_request.as_bytes()).as_ref());
    let credential_scope = format!("{date_stamp}/{region}/{service}/aws4_request");
    let string_to_sign =
        format!("AWS4-HMAC-SHA256\n{amz_date}\n{credential_scope}\n{cr_hash}");

    let k_date = hmac_sha256_raw(format!("AWS4{secret_key}").as_bytes(), date_stamp.as_bytes());
    let k_region = hmac_sha256_raw(&k_date, region.as_bytes());
    let k_service = hmac_sha256_raw(&k_region, service.as_bytes());
    let k_signing = hmac_sha256_raw(&k_service, b"aws4_request");
    let signature = hex_lower(&hmac_sha256_raw(&k_signing, string_to_sign.as_bytes()));

    let authorization = format!(
        "AWS4-HMAC-SHA256 Credential={access_key}/{credential_scope}, SignedHeaders={signed_headers}, Signature={signature}"
    );

    let mut headers = HashMap::new();
    headers.insert("X-Amz-Date".into(), amz_date);
    headers.insert("Authorization".into(), authorization);
    headers.insert("Accept".into(), "application/json".into());
    if let Some(st) = session_token {
        headers.insert("X-Amz-Security-Token".into(), st.to_string());
    }
    headers
}

/// Sign an OAuth2 RS256 JWT assertion from a GCP Service Account JSON key.
pub fn build_gcp_service_account_jwt_assertion(
    sa_json: &serde_json::Value,
    scope: &str,
    unix_secs: u64,
) -> Result<(String, String, String, Option<String>), String> {
    let client_email = sa_json
        .get("client_email")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .ok_or_else(|| "service account JSON missing client_email".to_string())?
        .to_string();
    let pem = sa_json
        .get("private_key")
        .and_then(|v| v.as_str())
        .filter(|s| s.contains("PRIVATE KEY"))
        .ok_or_else(|| "service account JSON missing PEM private_key".to_string())?;
    let token_uri = sa_json
        .get("token_uri")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .unwrap_or("https://oauth2.googleapis.com/token")
        .to_string();
    let project_id = sa_json
        .get("project_id")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());

    let eff_scope = if scope.trim().is_empty() {
        "https://www.googleapis.com/auth/cloud-platform"
    } else {
        scope.trim()
    };

    let mut b64 = String::with_capacity(pem.len());
    for line in pem.lines() {
        let t = line.trim();
        if t.starts_with("-----BEGIN") || t.starts_with("-----END") || t.is_empty() {
            continue;
        }
        b64.push_str(t);
    }
    let pkcs8_der = STANDARD
        .decode(b64.as_bytes())
        .map_err(|e| format!("decode service account PEM base64 failed: {e}"))?;
    let key_pair = RsaKeyPair::from_pkcs8(&pkcs8_der)
        .map_err(|e| format!("parse PKCS#8 private key failed: {e}"))?;

    let header_json = serde_json::json!({"alg": "RS256", "typ": "JWT"});
    let claims_json = serde_json::json!({
        "iss": client_email,
        "scope": eff_scope,
        "aud": token_uri,
        "iat": unix_secs,
        "exp": unix_secs + 300,
    });
    let hdr_b64 = URL_SAFE_NO_PAD.encode(header_json.to_string().as_bytes());
    let claims_b64 = URL_SAFE_NO_PAD.encode(claims_json.to_string().as_bytes());
    let signing_input = format!("{hdr_b64}.{claims_b64}");

    let rng = SystemRandom::new();
    let mut sig = vec![0u8; key_pair.public().modulus_len()];
    key_pair
        .sign(&RSA_PKCS1_SHA256, &rng, signing_input.as_bytes(), &mut sig)
        .map_err(|_| "RS256 JWT signing failed".to_string())?;
    let sig_b64 = URL_SAFE_NO_PAD.encode(&sig);

    Ok((
        format!("{signing_input}.{sig_b64}"),
        token_uri,
        client_email,
        project_id,
    ))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn computes_rfc6238_sha1_totp_and_extracts_seed() {
        // RFC 6238 Appendix B test vector seed: ASCII "12345678901234567890" -> Base32 "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
        let res = compute_totp_rfc6238(
            "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
            Some(59),
            30,
            8,
        )
        .unwrap();
        assert_eq!(res.code, "94287082");
        assert_eq!(res.seconds_remaining, 1);
        assert_eq!(res.seed_bits, 160);

        let uri_res = compute_totp_rfc6238(
            "otpauth://totp/Example:alice@google.com?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&digits=8&period=30",
            Some(59),
            30,
            6,
        )
        .unwrap();
        assert_eq!(uri_res.code, "94287082");

        let extracted =
            extract_totp_seed_from_text("backup info totp_seed=JBSWY3DPEHPK3PXPJBSWY3DP").unwrap();
        assert_eq!(extracted, "JBSWY3DPEHPK3PXPJBSWY3DP");
    }

    #[test]
    fn formats_utc_amz_date_and_signs_aws_sigv4_sts_headers() {
        let (amz, stamp) = unix_to_amz_date(1_700_000_000);
        assert_eq!(stamp, "20231114");
        assert_eq!(amz, "20231114T221320Z");

        let hdrs = sign_aws_sigv4_sts_headers(
            "AKIAIOSFODNN7EXAMPLE",
            "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
            Some("AQoDYXdzEJr...SessionTokenExample..."),
            1_700_000_000,
        );
        let auth = hdrs.get("Authorization").unwrap();
        assert!(auth.starts_with(
            "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20231114/us-east-1/sts/aws4_request, SignedHeaders=host;x-amz-date;x-amz-security-token, Signature="
        ));
        assert_eq!(hdrs.get("X-Amz-Date").unwrap(), "20231114T221320Z");
        assert!(hdrs.contains_key("X-Amz-Security-Token"));
    }
}
