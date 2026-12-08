use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};

use serde::{Deserialize, Serialize};

use crate::error::{CoreError, Result};

/// Compact 1-byte asset type discriminator stored as an integer in SQLite.
#[repr(u8)]
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum AssetKind {
    RootDomain = 1,
    Subdomain = 2,
    Ip = 3,
    #[default]
    Service = 4,
    Endpoint = 5,
    App = 6,
}

impl AssetKind {
    pub fn as_u8(self) -> u8 {
        self as u8
    }

    pub fn as_str(self) -> &'static str {
        match self {
            Self::RootDomain => "root_domain",
            Self::Subdomain => "subdomain",
            Self::Ip => "ip",
            Self::Service => "service",
            Self::Endpoint => "endpoint",
            Self::App => "app",
        }
    }

    pub fn parse_str(s: &str) -> Result<Self> {
        match s.trim().to_ascii_lowercase().as_str() {
            "root_domain" | "domain" => Ok(Self::RootDomain),
            "subdomain" => Ok(Self::Subdomain),
            "ip" => Ok(Self::Ip),
            "service" | "site" => Ok(Self::Service),
            "endpoint" => Ok(Self::Endpoint),
            "app" => Ok(Self::App),
            other => Err(CoreError::InvalidInput(format!(
                "unknown asset kind: {other}"
            ))),
        }
    }
}

impl TryFrom<i64> for AssetKind {
    type Error = CoreError;

    fn try_from(value: i64) -> Result<Self> {
        match value {
            1 => Ok(Self::RootDomain),
            2 => Ok(Self::Subdomain),
            3 => Ok(Self::Ip),
            4 => Ok(Self::Service),
            5 => Ok(Self::Endpoint),
            6 => Ok(Self::App),
            _ => Err(CoreError::InvalidInput(format!(
                "invalid asset kind id: {value}"
            ))),
        }
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ScopeKind {
    Domain,
    Ip,
    Cidr,
    Icp,
    Keyword,
}

impl ScopeKind {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Domain => "domain",
            Self::Ip => "ip",
            Self::Cidr => "cidr",
            Self::Icp => "icp",
            Self::Keyword => "keyword",
        }
    }

    pub fn parse_str(s: &str) -> Result<Self> {
        match s.trim().to_ascii_lowercase().as_str() {
            "domain" => Ok(Self::Domain),
            "ip" => Ok(Self::Ip),
            "cidr" => Ok(Self::Cidr),
            "icp" => Ok(Self::Icp),
            "keyword" => Ok(Self::Keyword),
            other => Err(CoreError::InvalidInput(format!(
                "unknown scope kind: {other}"
            ))),
        }
    }
}

/// Professional security domain classification for assets.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, PartialOrd, Ord, Serialize, Deserialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum AssetCategory {
    WebApp,
    ApiService,
    #[default]
    NetworkInfra,
    DatabaseCache,
    RemoteAdmin,
    IdentityAuth,
    IotMobileClient,
    CloudSupply,
}

#[derive(Debug, Clone, Serialize)]
pub struct AssetCategoryMeta {
    pub key: &'static str,
    pub label: &'static str,
    pub description: &'static str,
}

impl AssetCategory {
    pub const ALL: [Self; 8] = [
        Self::WebApp,
        Self::ApiService,
        Self::NetworkInfra,
        Self::DatabaseCache,
        Self::RemoteAdmin,
        Self::IdentityAuth,
        Self::IotMobileClient,
        Self::CloudSupply,
    ];

    pub fn as_str(self) -> &'static str {
        match self {
            Self::WebApp => "web_app",
            Self::ApiService => "api_service",
            Self::NetworkInfra => "network_infra",
            Self::DatabaseCache => "database_cache",
            Self::RemoteAdmin => "remote_admin",
            Self::IdentityAuth => "identity_auth",
            Self::IotMobileClient => "iot_mobile_client",
            Self::CloudSupply => "cloud_supply",
        }
    }

    pub fn label_zh(self) -> &'static str {
        match self {
            Self::WebApp => "Web 应用与门户",
            Self::ApiService => "API 与微服务",
            Self::NetworkInfra => "网络与边界设施",
            Self::DatabaseCache => "数据与存储服务",
            Self::RemoteAdmin => "远程管理与运维面",
            Self::IdentityAuth => "认证与身份系统",
            Self::IotMobileClient => "终端、移动与 IoT",
            Self::CloudSupply => "云资源与供应链",
        }
    }

    pub fn description_zh(self) -> &'static str {
        match self {
            Self::WebApp => "Web 站点、CMS、后台门户与业务前台界面",
            Self::ApiService => "REST/GraphQL/Swagger/gRPC 接口与微服务网关",
            Self::NetworkInfra => "主域名、子域名、公网 IP、DNS、CDN/WAF/VPN 网关",
            Self::DatabaseCache => "MySQL/PG/Redis/Mongo/ES/Kafka/MinIO/FTP/SMB 等数据存储",
            Self::RemoteAdmin => "SSH/RDP/VNC/K8s/Docker/Jenkins/Grafana/堡垒机等运维面",
            Self::IdentityAuth => "SSO/OAuth/OIDC/LDAP/Keycloak/IAM 与邮件身份系统",
            Self::IotMobileClient => "移动 App、小程序、MQTT/RTSP/Modbus/工控与物联网设备",
            Self::CloudSupply => "对象存储桶、Harbor/Nexus 制品库、CI/CD 与云原生供应链",
        }
    }

    pub fn parse_str(s: &str) -> Result<Self> {
        match s.trim().to_ascii_lowercase().as_str() {
            "web_app" | "webapp" | "web" => Ok(Self::WebApp),
            "api_service" | "api" => Ok(Self::ApiService),
            "network_infra" | "network" | "infra" => Ok(Self::NetworkInfra),
            "database_cache" | "database" | "db" | "storage" => Ok(Self::DatabaseCache),
            "remote_admin" | "admin" | "ops" => Ok(Self::RemoteAdmin),
            "identity_auth" | "identity" | "auth" => Ok(Self::IdentityAuth),
            "iot_mobile_client" | "iot" | "mobile" | "client" => Ok(Self::IotMobileClient),
            "cloud_supply" | "cloud" | "supply" => Ok(Self::CloudSupply),
            other => Err(CoreError::InvalidInput(format!(
                "unknown asset category: {other}"
            ))),
        }
    }

    pub fn parse_lossy(s: &str) -> Option<Self> {
        Self::parse_str(s).ok()
    }

    pub fn all_meta() -> Vec<AssetCategoryMeta> {
        Self::ALL
            .iter()
            .map(|c| AssetCategoryMeta {
                key: c.as_str(),
                label: c.label_zh(),
                description: c.description_zh(),
            })
            .collect()
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, Serialize, Deserialize, Default)]
#[serde(rename_all = "snake_case")]
pub enum AssetTriageStatus {
    #[default]
    Unprocessed,
    Processing,
    Done,
    Ignored,
}

impl AssetTriageStatus {
    pub fn as_str(self) -> &'static str {
        match self {
            Self::Unprocessed => "unprocessed",
            Self::Processing => "processing",
            Self::Done => "done",
            Self::Ignored => "ignored",
        }
    }

    pub fn parse_str(s: &str) -> Result<Self> {
        match s.trim().to_ascii_lowercase().as_str() {
            "unprocessed" | "pending" | "new" => Ok(Self::Unprocessed),
            "processing" | "running" | "in_progress" => Ok(Self::Processing),
            "done" | "completed" | "processed" => Ok(Self::Done),
            "ignored" | "skipped" => Ok(Self::Ignored),
            other => Err(CoreError::InvalidInput(format!(
                "unknown triage status: {other}"
            ))),
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct AssetProps {
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub root_domain: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub icp: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub record_type: String,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub record_value: Vec<String>,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub technologies: Vec<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub content_length: Option<i64>,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub favicon_mmh3: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub bundle_id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub app_name: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub service_name: String,
    #[serde(default, skip_serializing_if = "serde_json::Map::is_empty")]
    pub extra: serde_json::Map<String, serde_json::Value>,
}

impl AssetProps {
    pub fn is_empty(&self) -> bool {
        self.root_domain.is_empty()
            && self.icp.is_empty()
            && self.record_type.is_empty()
            && self.record_value.is_empty()
            && self.technologies.is_empty()
            && self.content_length.is_none()
            && self.favicon_mmh3.is_empty()
            && self.bundle_id.is_empty()
            && self.app_name.is_empty()
            && self.service_name.is_empty()
            && self.extra.is_empty()
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct AssetInput {
    pub kind: AssetKind,
    #[serde(default)]
    pub host: String,
    #[serde(default)]
    pub ip: String,
    #[serde(default)]
    pub port: u16,
    #[serde(default)]
    pub proto_or_method: String,
    #[serde(default)]
    pub path: String,
    #[serde(default)]
    pub status_code: u16,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub company_id: Option<i64>,
    #[serde(default)]
    pub props: AssetProps,
    #[serde(default)]
    pub category: Option<AssetCategory>,
    #[serde(default)]
    pub triage_status: Option<String>,
    #[serde(default)]
    pub tags: Vec<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Asset {
    pub id: i64,
    pub kind: AssetKind,
    pub company_id: Option<i64>,
    pub company_source: String,
    pub parent_id: Option<i64>,
    pub host: String,
    pub ip: Option<String>,
    pub port: u16,
    pub proto_or_method: String,
    pub path: String,
    pub status_code: u16,
    pub title: String,
    pub props: AssetProps,
    #[serde(default)]
    pub category: AssetCategory,
    #[serde(default)]
    pub category_locked: bool,
    #[serde(default = "default_triage_str")]
    pub triage_status: String,
    #[serde(default)]
    pub tags: Vec<String>,
    #[serde(default)]
    pub verified_tier: String,
    #[serde(default)]
    pub live_findings_count: i64,
    #[serde(default)]
    pub dead_findings_count: i64,
    #[serde(default)]
    pub last_verified_at: Option<i64>,
    pub first_seen: i64,
    pub last_seen: i64,
}

fn default_triage_str() -> String {
    "unprocessed".to_string()
}

#[derive(Debug, Clone, Default, Deserialize)]
pub struct AssetFilter {
    pub kind: Option<AssetKind>,
    pub category: Option<AssetCategory>,
    pub triage_status: Option<String>,
    pub tag: Option<String>,
    pub company_id: Option<i64>,
    pub task_id: Option<i64>,
    pub collection_id: Option<i64>,
    pub query: Option<String>,
    pub cursor_id: Option<i64>,
    pub limit: Option<usize>,
    pub offset: Option<usize>,
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct AssetCounts {
    pub total: u64,
    pub root_domain: u64,
    pub subdomain: u64,
    pub ip: u64,
    pub service: u64,
    pub endpoint: u64,
    pub app: u64,
    #[serde(default)]
    pub by_category: std::collections::BTreeMap<String, u64>,
    #[serde(default)]
    pub by_triage: std::collections::BTreeMap<String, u64>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Company {
    pub id: i64,
    pub name: String,
    pub nkey: String,
    pub created_at: i64,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CompanyScope {
    pub id: i64,
    pub company_id: i64,
    pub kind: ScopeKind,
    pub value: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Collection {
    pub id: i64,
    pub name: String,
    pub source: String,
    pub query: String,
    pub asset_count: u64,
    pub created_at: i64,
}

const MULTI_PART_TLDS: &[&str] = &[
    "com.cn", "net.cn", "org.cn", "gov.cn", "edu.cn", "ac.cn", "co.uk", "org.uk", "ac.uk",
    "co.jp", "ne.jp", "or.jp", "com.hk", "org.hk", "com.tw", "org.tw", "com.sg", "com.au",
    "com.br", "co.kr",
];

/// Lowercase, strip trailing dots and surrounding whitespace/brackets.
pub fn normalize_host(raw: &str) -> String {
    let trimmed = raw
        .trim()
        .trim_start_matches('[')
        .trim_end_matches(']')
        .trim_end_matches('.');
    trimmed.to_ascii_lowercase()
}

/// Extract registrable root domain for standard hostnames.
pub fn extract_root_domain(host: &str) -> String {
    let h = normalize_host(host);
    if h.is_empty() || h.parse::<IpAddr>().is_ok() {
        return String::new();
    }
    let labels: Vec<&str> = h.split('.').filter(|s| !s.is_empty()).collect();
    if labels.len() <= 2 {
        return labels.join(".");
    }
    let last2 = format!("{}.{}", labels[labels.len() - 2], labels[labels.len() - 1]);
    if MULTI_PART_TLDS.contains(&last2.as_str()) && labels.len() >= 3 {
        format!("{}.{last2}", labels[labels.len() - 3])
    } else {
        last2
    }
}

pub fn parse_ip_bytes(raw: &str) -> Option<Vec<u8>> {
    let h = normalize_host(raw);
    match h.parse::<IpAddr>().ok()? {
        IpAddr::V4(v4) => Some(v4.octets().to_vec()),
        IpAddr::V6(v6) => Some(v6.octets().to_vec()),
    }
}

pub fn format_ip_bytes(bytes: &[u8]) -> Option<String> {
    match bytes.len() {
        4 => {
            let arr: [u8; 4] = bytes.try_into().ok()?;
            Some(IpAddr::V4(Ipv4Addr::from(arr)).to_string())
        }
        16 => {
            let arr: [u8; 16] = bytes.try_into().ok()?;
            Some(IpAddr::V6(Ipv6Addr::from(arr)).to_string())
        }
        _ => None,
    }
}

/// Compute `/24` (IPv4) or `/48` (IPv6) canonical CIDR string.
pub fn c_segment_of_ip(bytes: &[u8]) -> Option<String> {
    match bytes.len() {
        4 => Some(format!("{}.{}.{}.0/24", bytes[0], bytes[1], bytes[2])),
        16 => {
            let arr: [u8; 16] = bytes.try_into().ok()?;
            let seg = u128::from_be_bytes(arr) & (!0u128 << 80);
            Some(format!("{}/48", Ipv6Addr::from(seg)))
        }
        _ => None,
    }
}

/// Normalize service or endpoint fields `(proto_or_method, host, port, path)`.
pub fn normalize_service_parts(
    proto_or_method: &str,
    host: &str,
    port: u16,
    path: &str,
) -> (String, String, u16, String) {
    let mut proto = proto_or_method.trim().to_ascii_lowercase();
    let raw_host = host.trim();
    let mut h = normalize_host(raw_host);
    let mut p = port;
    let mut clean_path = path.trim().to_string();

    if let Some((scheme_raw, rest)) = raw_host.split_once("://") {
        let scheme = scheme_raw.trim().to_ascii_lowercase();
        if scheme == "http" || scheme == "https" {
            if proto.is_empty() || (proto == "http" && scheme == "https") {
                proto = scheme;
            }
            let (auth_raw, tail) = match rest.find(['/', '?', '#']) {
                Some(idx) => (&rest[..idx], &rest[idx..]),
                None => (rest, ""),
            };
            let auth_no_user = auth_raw.rsplit_once('@').map(|(_, a)| a).unwrap_or(auth_raw);
            if clean_path.is_empty() && !tail.is_empty() {
                let path_only = tail.split('#').next().unwrap_or(tail);
                if path_only.starts_with('/') {
                    clean_path = path_only.to_string();
                } else {
                    clean_path = format!("/{path_only}");
                }
            }
            if let Some((hp_host, hp_port)) = split_host_port(auth_no_user) {
                h = hp_host;
                if p == 0 {
                    p = hp_port;
                }
            } else {
                h = normalize_host(auth_no_user);
            }
        }
    }

    if p == 0 {
        p = match proto.as_str() {
            "https" => 443,
            "http" => 80,
            _ => 0,
        };
    }

    if clean_path.is_empty() {
        clean_path = "/".to_string();
    } else if !clean_path.starts_with('/') {
        clean_path = format!("/{clean_path}");
    }

    (proto, h, p, clean_path)
}

fn split_host_port(authority: &str) -> Option<(String, u16)> {
    if let Some(rest) = authority.strip_prefix('[') {
        let (ip, after) = rest.split_once(']')?;
        let port = after.strip_prefix(':')?.parse::<u16>().ok()?;
        return Some((normalize_host(ip), port));
    }
    let (h, p) = authority.rsplit_once(':')?;
    let port = p.parse::<u16>().ok()?;
    Some((normalize_host(h), port))
}

/// Compute a compact 16-byte BLAKE3 deduplication hash for any normalized asset.
pub fn canonical_asset_key(input: &AssetInput) -> Result<(Vec<u8>, String, u16, String, String)> {
    let mut hasher = blake3::Hasher::new();
    hasher.update(&[input.kind.as_u8()]);

    match input.kind {
        AssetKind::RootDomain => {
            let raw = if !input.host.is_empty() {
                &input.host
            } else {
                &input.props.root_domain
            };
            let dom = normalize_host(raw);
            if dom.is_empty() {
                return Err(CoreError::InvalidInput(
                    "root_domain requires host".to_string(),
                ));
            }
            hasher.update(dom.as_bytes());
            Ok((
                hasher.finalize().as_bytes()[..16].to_vec(),
                dom,
                0,
                String::new(),
                String::new(),
            ))
        }
        AssetKind::Subdomain => {
            let dom = normalize_host(&input.host);
            if dom.is_empty() {
                return Err(CoreError::InvalidInput(
                    "subdomain requires host".to_string(),
                ));
            }
            let rtype = input.props.record_type.trim().to_ascii_uppercase();
            hasher.update(dom.as_bytes());
            hasher.update(&[0]);
            hasher.update(rtype.as_bytes());
            Ok((
                hasher.finalize().as_bytes()[..16].to_vec(),
                dom,
                0,
                rtype,
                String::new(),
            ))
        }
        AssetKind::Ip => {
            let ip_raw = if !input.ip.is_empty() {
                &input.ip
            } else {
                &input.host
            };
            let ip_bytes = parse_ip_bytes(ip_raw)
                .ok_or_else(|| CoreError::InvalidInput(format!("invalid ip address: {ip_raw}")))?;
            let ip_str = format_ip_bytes(&ip_bytes).unwrap_or_default();
            hasher.update(&ip_bytes);
            Ok((
                hasher.finalize().as_bytes()[..16].to_vec(),
                ip_str,
                0,
                String::new(),
                String::new(),
            ))
        }
        AssetKind::Service => {
            let host_or_ip = if !input.host.is_empty() {
                &input.host
            } else {
                &input.ip
            };
            let (proto, host, port, path) = normalize_service_parts(
                &input.proto_or_method,
                host_or_ip,
                input.port,
                &input.path,
            );
            if host.is_empty() {
                return Err(CoreError::InvalidInput(
                    "service requires host or ip".to_string(),
                ));
            }
            let proto = if proto.is_empty() {
                if port == 443 {
                    "https".to_string()
                } else {
                    "tcp".to_string()
                }
            } else {
                proto
            };
            hasher.update(proto.as_bytes());
            hasher.update(&[0]);
            hasher.update(host.as_bytes());
            hasher.update(&port.to_be_bytes());
            if proto == "http" || proto == "https" {
                hasher.update(&[0]);
                hasher.update(path.as_bytes());
            } else {
                hasher.update(&[0]);
                hasher.update(input.props.service_name.trim().as_bytes());
            }
            Ok((
                hasher.finalize().as_bytes()[..16].to_vec(),
                host,
                port,
                proto,
                path,
            ))
        }
        AssetKind::Endpoint => {
            let method = if input.proto_or_method.trim().is_empty() {
                "GET".to_string()
            } else {
                input.proto_or_method.trim().to_ascii_uppercase()
            };
            let (_, host, port, path) =
                normalize_service_parts("http", &input.host, input.port, &input.path);
            if host.is_empty() {
                return Err(CoreError::InvalidInput(
                    "endpoint requires host".to_string(),
                ));
            }
            hasher.update(method.as_bytes());
            hasher.update(&[0]);
            hasher.update(host.as_bytes());
            hasher.update(&port.to_be_bytes());
            hasher.update(path.as_bytes());
            Ok((
                hasher.finalize().as_bytes()[..16].to_vec(),
                host,
                port,
                method,
                path,
            ))
        }
        AssetKind::App => {
            let key = if !input.props.bundle_id.trim().is_empty() {
                input.props.bundle_id.trim().to_ascii_lowercase()
            } else if !input.props.app_name.trim().is_empty() {
                input.props.app_name.trim().to_ascii_lowercase()
            } else if !input.title.trim().is_empty() {
                input.title.trim().to_ascii_lowercase()
            } else {
                normalize_host(&input.host)
            };
            if key.is_empty() {
                return Err(CoreError::InvalidInput(
                    "app requires bundle_id, app_name, or title".to_string(),
                ));
            }
            hasher.update(key.as_bytes());
            Ok((
                hasher.finalize().as_bytes()[..16].to_vec(),
                key,
                0,
                String::new(),
                String::new(),
            ))
        }
    }
}

/// Normalize a company key (`nkey`) by trimming and stripping common punctuation/spaces.
pub fn normalize_company_nkey(name: &str) -> String {
    name.chars()
        .filter(|c| !c.is_whitespace() && !matches!(c, '（' | '）' | '(' | ')' | '-' | '_'))
        .collect::<String>()
        .to_ascii_lowercase()
}

#[derive(Debug, Clone, Serialize)]
pub struct AttackSurfaceScore {
    pub score: u32,
    pub reasons: Vec<String>,
}

/// Rank untested assets by exploitability / high-value surface signals.
pub fn score_asset_priority(asset: &Asset) -> AttackSurfaceScore {
    let mut score: u32 = 0;
    let mut reasons = Vec::new();

    match asset.kind {
        AssetKind::Endpoint => {
            score += 25;
            reasons.push("endpoint".into());
        }
        AssetKind::Service => {
            score += 15;
            reasons.push("service".into());
        }
        _ => {}
    }

    let hay = format!("{} {} {}", asset.host, asset.path, asset.title).to_ascii_lowercase();
    let high_value_kw = [
        "admin", "login", "api", "swagger", "graphql", "actuator", "console", "upload", "debug",
        "manage", "oauth",
    ];
    for kw in high_value_kw {
        if hay.contains(kw) {
            score += 40;
            reasons.push(format!("keyword:{kw}"));
            break;
        }
    }

    let interesting_ports = [
        8080, 8443, 8787, 9200, 6379, 3306, 5432, 27017, 1883, 502, 22, 23, 445, 3389,
    ];
    if interesting_ports.contains(&asset.port) {
        score += 30;
        reasons.push(format!("port:{}", asset.port));
    }

    if matches!(asset.status_code, 200 | 401 | 403 | 500) {
        score += 20;
        reasons.push(format!("status:{}", asset.status_code));
    }

    if !asset.props.technologies.is_empty() {
        score += 20;
        reasons.push("tech_fingerprinted".into());
    }

    if asset.live_findings_count > 0 {
        match asset.verified_tier.as_str() {
            "P0" => {
                score += 120;
                reasons.push("verified_live:P0".into());
            }
            "P1" => {
                score += 80;
                reasons.push("verified_live:P1".into());
            }
            _ => {
                score += 40;
                reasons.push("verified_live".into());
            }
        }
    } else if asset.dead_findings_count > 0 && asset.verified_tier == "P3" {
        score = score.saturating_sub(45);
        reasons.push("verified_dead_only".into());
    }

    AttackSurfaceScore { score, reasons }
}

/// Deterministic, fast classifier mapping any asset into one of 8 professional security categories.
pub fn classify_asset(
    kind: AssetKind,
    host: &str,
    port: u16,
    proto_or_method: &str,
    path: &str,
    title: &str,
    props: &AssetProps,
) -> AssetCategory {
    let host_l = host.trim().to_ascii_lowercase();
    let path_l = path.trim().to_ascii_lowercase();
    let title_l = title.trim().to_ascii_lowercase();
    let proto_l = proto_or_method.trim().to_ascii_lowercase();
    let svc_l = props.service_name.trim().to_ascii_lowercase();
    let tech_l = props.technologies.join(" ").to_ascii_lowercase();
    let extra_l = {
        let mut parts = Vec::new();
        for key in ["product", "tags", "vulns", "banner"] {
            if let Some(v) = props.extra.get(key) {
                parts.push(v.to_string().to_ascii_lowercase());
            }
        }
        parts.join(" ")
    };
    let hay = format!("{host_l} {path_l} {title_l} {proto_l} {svc_l} {tech_l} {extra_l}");

    let has_any = |kws: &[&str]| kws.iter().any(|k| hay.contains(k));
    let has_word = |words: &[&str]| {
        hay.split(|c: char| !c.is_ascii_alphanumeric())
            .any(|tok| !tok.is_empty() && words.contains(&tok))
    };

    // 1. IoT, mobile, client apps & industrial protocols
    if kind == AssetKind::App
        || !props.bundle_id.trim().is_empty()
        || !props.app_name.trim().is_empty()
        || matches!(port, 1883 | 8883 | 554 | 502 | 102 | 47808 | 20000 | 37777)
        || matches!(
            proto_l.as_str(),
            "mqtt" | "mqtts" | "rtsp" | "modbus" | "coap" | "bacnet" | "s7" | "dnp3"
        )
        || has_word(&["iot", "ios", "coap", "dnp3"])
        || has_any(&[
            "mqtt",
            "rtsp",
            "modbus",
            "hikvision",
            "dahua",
            "onvif",
            "scada",
            "bacnet",
            "miniapp",
            "satcom",
            "android",
            "firmware",
            "webcam",
            "ipcam",
        ])
    {
        return AssetCategory::IotMobileClient;
    }

    // 2. Databases, caches, queues & file storage services
    if matches!(
        port,
        21 | 139
            | 445
            | 873
            | 1433
            | 1521
            | 2049
            | 2181
            | 2379
            | 3306
            | 5432
            | 5672
            | 6379
            | 7000
            | 7474
            | 7687
            | 8500
            | 9042
            | 9092
            | 9200
            | 9300
            | 11211
            | 15672
            | 27017
            | 27018
    ) || matches!(
        proto_l.as_str(),
        "mysql"
            | "postgres"
            | "postgresql"
            | "redis"
            | "mongodb"
            | "elasticsearch"
            | "kafka"
            | "amqp"
            | "ftp"
            | "smb"
            | "cifs"
            | "nfs"
            | "rsync"
            | "mssql"
            | "oracle"
            | "memcached"
            | "clickhouse"
    ) || has_any(&[
        "mysql",
        "postgres",
        "redis",
        "mongodb",
        "elasticsearch",
        "rabbitmq",
        "kafka",
        "memcached",
        "clickhouse",
        "tidb",
        "sqlserver",
        "mssql",
        "influxdb",
        "cassandra",
        "neo4j",
        "etcd",
        "zookeeper",
        "consul",
        "minio",
        "phpmyadmin",
        "adminer",
    ]) {
        return AssetCategory::DatabaseCache;
    }

    // 3. Identity, SSO, directory & corporate mail services
    if matches!(port, 25 | 88 | 110 | 143 | 389 | 465 | 587 | 636 | 993 | 995)
        || matches!(
            proto_l.as_str(),
            "ldap" | "ldaps" | "kerberos" | "smtp" | "smtps" | "imap" | "imaps" | "pop3" | "pop3s"
        )
        || has_any(&[
            "sso",
            "oauth",
            "oidc",
            "saml",
            "keycloak",
            "authing",
            "ldap",
            "active directory",
            "adfs",
            "okta",
            "auth0",
            "webmail",
            "zimbra",
            "roundcube",
            "coremail",
            "openid-configuration",
        ])
        || host_l.starts_with("sso.")
        || host_l.starts_with("auth.")
        || host_l.starts_with("oauth.")
        || host_l.starts_with("iam.")
        || host_l.starts_with("passport.")
        || host_l.starts_with("mail.")
    {
        return AssetCategory::IdentityAuth;
    }

    // 4. Remote management, DevOps consoles & control planes
    if matches!(
        port,
        22 | 23 | 2375 | 2376 | 3389 | 5900 | 5901 | 6443 | 10250
    ) || matches!(proto_l.as_str(), "ssh" | "telnet" | "rdp" | "vnc" | "winrm")
        || has_any(&[
            "jenkins",
            "gitlab",
            "grafana",
            "prometheus",
            "kibana",
            "portainer",
            "rancher",
            "kubernetes",
            "k8s",
            "argocd",
            "nacos",
            "xxl-job",
            "jumpserver",
            "bastion",
            "baota",
            "宝塔",
            "webmin",
            "cockpit",
            "vcenter",
            "esxi",
            "idrac",
            "ipmi",
            "openssh",
            "remote desktop",
        ])
        || host_l.starts_with("ops.")
        || host_l.starts_with("bastion.")
        || host_l.starts_with("jenkins.")
        || host_l.starts_with("grafana.")
    {
        return AssetCategory::RemoteAdmin;
    }

    // 5. Cloud storage buckets, artifact registries & CI/CD supply chain
    if has_any(&[
        ".s3.",
        "s3.amazonaws.com",
        "aliyuncs.com",
        "myqcloud.com",
        "obs.cn-",
        "blob.core.windows.net",
        "storage.googleapis.com",
        "harbor",
        "nexus",
        "artifactory",
        "jfrog",
        "docker-registry",
        "quay.io",
        "gcr.io",
        "sonarqube",
        "terraform",
        "vault",
        "teamcity",
    ]) || host_l.starts_with("s3.")
        || host_l.starts_with("oss-")
        || host_l.starts_with("cos.")
        || host_l.starts_with("registry.")
        || host_l.starts_with("harbor.")
        || host_l.starts_with("nexus.")
    {
        return AssetCategory::CloudSupply;
    }

    // 6. APIs & microservices
    if matches!(
        proto_l.as_str(),
        "grpc" | "graphql" | "post" | "put" | "delete" | "patch"
    ) || host_l.starts_with("api.")
        || host_l.starts_with("apis.")
        || host_l.starts_with("gw.")
        || host_l.starts_with("gateway.")
        || host_l.starts_with("grpc.")
        || path_l.starts_with("/api")
        || path_l.starts_with("/v1/")
        || path_l.starts_with("/v2/")
        || path_l.starts_with("/v3/")
        || path_l.contains("/graphql")
        || path_l.contains("swagger")
        || path_l.contains("openapi")
        || path_l.contains("api-docs")
        || path_l.contains("webhook")
        || has_any(&["swagger", "openapi", "graphql", "springdoc", "grpc"])
        || (kind == AssetKind::Endpoint
            && !path_l.ends_with(".html")
            && !path_l.ends_with(".htm")
            && !path_l.ends_with(".php")
            && !path_l.ends_with(".jsp")
            && !path_l.ends_with(".asp"))
    {
        return AssetCategory::ApiService;
    }

    // 7. Web applications & portals
    let is_http_proto = matches!(proto_l.as_str(), "http" | "https" | "get" | "head");
    let is_web_port = matches!(
        port,
        80 | 443 | 8000 | 8008 | 8080 | 8081 | 8088 | 8443 | 8880 | 8888 | 3000 | 5000 | 7001 | 9000
    );
    if kind == AssetKind::Endpoint
        || (kind == AssetKind::Service && (is_http_proto || is_web_port || !title_l.is_empty()))
        || (kind == AssetKind::Subdomain
            && (!title_l.is_empty() || !props.technologies.is_empty()))
    {
        return AssetCategory::WebApp;
    }

    // 8. Network & perimeter infrastructure (domains, subdomains, raw IPs, VPN, DNS, routers)
    AssetCategory::NetworkInfra
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn canonical_keys_dedup_equivalent_inputs() {
        let a = AssetInput {
            kind: AssetKind::Service,
            host: "HTTPS://API.EXAMPLE.COM:443/v1".into(),
            ip: String::new(),
            port: 0,
            proto_or_method: String::new(),
            path: String::new(),
            status_code: 200,
            title: String::new(),
            company_id: None,
            props: AssetProps::default(),
            ..Default::default()
        };
        let b = AssetInput {
            kind: AssetKind::Service,
            host: "api.example.com.".into(),
            ip: String::new(),
            port: 443,
            proto_or_method: "https".into(),
            path: "/v1".into(),
            status_code: 200,
            title: String::new(),
            company_id: None,
            props: AssetProps::default(),
            ..Default::default()
        };
        let (ka, ha, pa, pra, paa) = canonical_asset_key(&a).unwrap();
        let (kb, hb, pb, prb, pab) = canonical_asset_key(&b).unwrap();
        assert_eq!(ka, kb);
        assert_eq!(ka.len(), 16);
        assert_eq!((ha, pa, pra, paa), (hb, pb, prb, pab));
    }

    #[test]
    fn root_domain_handles_multi_part_suffixes() {
        assert_eq!(extract_root_domain("portal.dev.corp.com.cn."), "corp.com.cn");
        assert_eq!(extract_root_domain("api.sub.example.com"), "example.com");
        assert_eq!(extract_root_domain("192.168.1.1"), "");
    }

    #[test]
    fn c_segment_computation() {
        let v4 = parse_ip_bytes("10.20.30.45").unwrap();
        assert_eq!(c_segment_of_ip(&v4).as_deref(), Some("10.20.30.0/24"));

        let v6 = parse_ip_bytes("2001:db8:abcd:1234::1").unwrap();
        assert_eq!(c_segment_of_ip(&v6).as_deref(), Some("2001:db8:abcd::/48"));
    }

    #[test]
    fn classifies_all_eight_asset_categories() {
        let p = AssetProps::default();
        assert_eq!(
            classify_asset(AssetKind::Service, "portal.example.com", 443, "https", "/", "企业门户登录", &p),
            AssetCategory::WebApp
        );
        assert_eq!(
            classify_asset(AssetKind::Endpoint, "app.example.com", 443, "POST", "/api/v1/users", "", &p),
            AssetCategory::ApiService
        );
        assert_eq!(
            classify_asset(AssetKind::RootDomain, "example.com", 0, "", "", "", &p),
            AssetCategory::NetworkInfra
        );
        assert_eq!(
            classify_asset(AssetKind::Service, "10.0.0.5", 6379, "redis", "", "", &p),
            AssetCategory::DatabaseCache
        );
        assert_eq!(
            classify_asset(AssetKind::Service, "10.0.0.8", 22, "ssh", "", "OpenSSH 9.6", &p),
            AssetCategory::RemoteAdmin
        );
        assert_eq!(
            classify_asset(AssetKind::Service, "sso.example.com", 443, "https", "/", "Keycloak", &p),
            AssetCategory::IdentityAuth
        );
        assert_eq!(
            classify_asset(AssetKind::Service, "iot.example.com", 1883, "mqtt", "", "", &p),
            AssetCategory::IotMobileClient
        );
        assert_eq!(
            classify_asset(AssetKind::Service, "harbor.example.com", 443, "https", "/", "Harbor Registry", &p),
            AssetCategory::CloudSupply
        );
    }
}
