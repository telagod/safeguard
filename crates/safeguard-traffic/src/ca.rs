use std::path::Path;
use std::sync::Arc;

use dashmap::DashMap;
use rcgen::{
    BasicConstraints, Certificate, CertificateParams, DistinguishedName, DnType, IsCa, KeyPair,
    KeyUsagePurpose, SanType,
};
use rustls::ServerConfig;
use rustls::pki_types::{CertificateDer, PrivateKeyDer, PrivatePkcs8KeyDer};

const MAX_HOST_CERTS: usize = 512;

pub struct CertAuthority {
    ca_cert: Certificate,
    ca_cert_der: Vec<u8>,
    ca_key: KeyPair,
    ca_pem_path: std::path::PathBuf,
    host_cache: DashMap<String, Arc<ServerConfig>>,
}

impl CertAuthority {
    pub fn load_or_create(ca_dir: impl AsRef<Path>) -> Result<Self, String> {
        let ca_dir = ca_dir.as_ref();
        std::fs::create_dir_all(ca_dir).map_err(|e| format!("create ca dir: {e}"))?;
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let _ = std::fs::set_permissions(ca_dir, std::fs::Permissions::from_mode(0o700));
        }
        let pem_path = ca_dir.join("ca.pem");
        let key_path = ca_dir.join("ca.key");

        let (ca_cert, ca_cert_der, ca_key) = if pem_path.exists() && key_path.exists() {
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                let _ = std::fs::set_permissions(&key_path, std::fs::Permissions::from_mode(0o600));
            }
            let key_pem =
                std::fs::read_to_string(&key_path).map_err(|e| format!("read ca.key: {e}"))?;
            let cert_pem =
                std::fs::read_to_string(&pem_path).map_err(|e| format!("read ca.pem: {e}"))?;
            let key = KeyPair::from_pem(&key_pem).map_err(|e| format!("parse ca.key: {e}"))?;
            // Preserve existing ca.pem on disk without overwriting it on restart;
            // reconstruct rcgen issuer params with identical DN + persisted key.
            let params = ca_params();
            let cert = params
                .self_signed(&key)
                .map_err(|e| format!("load ca: {e}"))?;
            let der = pem_to_first_der(&cert_pem).unwrap_or_else(|| cert.der().to_vec());
            (cert, der, key)
        } else {
            let key = KeyPair::generate().map_err(|e| format!("generate ca key: {e}"))?;
            let params = ca_params();
            let cert = params
                .self_signed(&key)
                .map_err(|e| format!("self-sign ca: {e}"))?;
            std::fs::write(&pem_path, cert.pem()).map_err(|e| format!("write ca.pem: {e}"))?;
            write_private_key(&key_path, &key.serialize_pem())
                .map_err(|e| format!("write ca.key: {e}"))?;
            let der = cert.der().to_vec();
            (cert, der, key)
        };

        Ok(Self {
            ca_cert,
            ca_cert_der,
            ca_key,
            ca_pem_path: pem_path,
            host_cache: DashMap::new(),
        })
    }

    pub fn ca_pem_path(&self) -> &Path {
        &self.ca_pem_path
    }

    pub fn server_config_for(&self, host: &str) -> Result<Arc<ServerConfig>, String> {
        let clean = host.trim().trim_start_matches('[').trim_end_matches(']');
        if clean.is_empty()
            || clean.len() > 253
            || clean.contains(|c: char| c.is_whitespace() || c.is_control() || c == '/')
        {
            return Err(format!("invalid TLS host: '{clean}'"));
        }
        if let Some(cfg) = self.host_cache.get(clean) {
            return Ok(cfg.clone());
        }

        if self.host_cache.len() >= MAX_HOST_CERTS {
            let to_drop: Vec<String> = self
                .host_cache
                .iter()
                .take(MAX_HOST_CERTS / 2)
                .map(|e| e.key().clone())
                .collect();
            for k in to_drop {
                self.host_cache.remove(&k);
            }
        }

        let mut params = CertificateParams::default();
        params.distinguished_name = DistinguishedName::new();
        params
            .distinguished_name
            .push(DnType::CommonName, clean.to_string());
        if let Ok(ip) = clean.parse() {
            params.subject_alt_names = vec![SanType::IpAddress(ip)];
        } else if let Ok(dns) = clean.to_string().try_into() {
            params.subject_alt_names = vec![SanType::DnsName(dns)];
        } else {
            return Err(format!("host cannot be encoded as SAN: '{clean}'"));
        }

        let leaf_key = KeyPair::generate().map_err(|e| format!("leaf key: {e}"))?;
        let leaf_cert = params
            .signed_by(&leaf_key, &self.ca_cert, &self.ca_key)
            .map_err(|e| format!("sign leaf cert: {e}"))?;

        let cert_chain = vec![
            CertificateDer::from(leaf_cert.der().to_vec()),
            CertificateDer::from(self.ca_cert_der.clone()),
        ];
        let pk = PrivateKeyDer::Pkcs8(PrivatePkcs8KeyDer::from(leaf_key.serialize_der()));

        let mut tls_cfg = ServerConfig::builder()
            .with_no_client_auth()
            .with_single_cert(cert_chain, pk)
            .map_err(|e| format!("server config: {e}"))?;
        tls_cfg.alpn_protocols = vec![b"http/1.1".to_vec()];

        let arc = Arc::new(tls_cfg);
        self.host_cache.insert(clean.to_string(), arc.clone());
        Ok(arc)
    }
}

fn write_private_key(path: &Path, pem: &str) -> std::io::Result<()> {
    #[cfg(unix)]
    {
        use std::io::Write;
        use std::os::unix::fs::OpenOptionsExt;
        let mut f = std::fs::OpenOptions::new()
            .create(true)
            .write(true)
            .truncate(true)
            .mode(0o600)
            .open(path)?;
        f.write_all(pem.as_bytes())?;
        Ok(())
    }
    #[cfg(not(unix))]
    {
        std::fs::write(path, pem)
    }
}

fn pem_to_first_der(pem: &str) -> Option<Vec<u8>> {
    use base64::Engine;
    let mut in_block = false;
    let mut b64 = String::new();
    for line in pem.lines() {
        let t = line.trim();
        if t.starts_with("-----BEGIN CERTIFICATE-----") {
            in_block = true;
            continue;
        }
        if t.starts_with("-----END CERTIFICATE-----") {
            break;
        }
        if in_block {
            b64.push_str(t);
        }
    }
    if b64.is_empty() {
        return None;
    }
    base64::engine::general_purpose::STANDARD.decode(b64).ok()
}

fn ca_params() -> CertificateParams {
    let mut params = CertificateParams::default();
    params.is_ca = IsCa::Ca(BasicConstraints::Constrained(0));
    params.key_usages = vec![
        KeyUsagePurpose::KeyCertSign,
        KeyUsagePurpose::CrlSign,
        KeyUsagePurpose::DigitalSignature,
    ];
    let mut dn = DistinguishedName::new();
    dn.push(DnType::CommonName, "Safeguard Local Recording CA");
    dn.push(DnType::OrganizationName, "Safeguard");
    params.distinguished_name = dn;
    params
}
