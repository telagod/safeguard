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
    ca_key: KeyPair,
    ca_pem_path: std::path::PathBuf,
    host_cache: DashMap<String, Arc<ServerConfig>>,
}

impl CertAuthority {
    pub fn load_or_create(ca_dir: impl AsRef<Path>) -> Result<Self, String> {
        let ca_dir = ca_dir.as_ref();
        std::fs::create_dir_all(ca_dir).map_err(|e| format!("create ca dir: {e}"))?;
        let pem_path = ca_dir.join("ca.pem");
        let key_path = ca_dir.join("ca.key");

        let (ca_cert, ca_key) = if pem_path.exists() && key_path.exists() {
            let key_pem =
                std::fs::read_to_string(&key_path).map_err(|e| format!("read ca.key: {e}"))?;
            let key = KeyPair::from_pem(&key_pem).map_err(|e| format!("parse ca.key: {e}"))?;
            let params = ca_params();
            let cert = params
                .self_signed(&key)
                .map_err(|e| format!("re-sign ca: {e}"))?;
            std::fs::write(&pem_path, cert.pem()).map_err(|e| format!("sync ca.pem: {e}"))?;
            (cert, key)
        } else {
            let key = KeyPair::generate().map_err(|e| format!("generate ca key: {e}"))?;
            let params = ca_params();
            let cert = params
                .self_signed(&key)
                .map_err(|e| format!("self-sign ca: {e}"))?;
            std::fs::write(&pem_path, cert.pem()).map_err(|e| format!("write ca.pem: {e}"))?;
            std::fs::write(&key_path, key.serialize_pem())
                .map_err(|e| format!("write ca.key: {e}"))?;
            (cert, key)
        };

        Ok(Self {
            ca_cert,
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
        if let Some(cfg) = self.host_cache.get(clean) {
            return Ok(cfg.clone());
        }

        if self.host_cache.len() >= MAX_HOST_CERTS {
            self.host_cache.clear();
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
        }

        let leaf_key = KeyPair::generate().map_err(|e| format!("leaf key: {e}"))?;
        let leaf_cert = params
            .signed_by(&leaf_key, &self.ca_cert, &self.ca_key)
            .map_err(|e| format!("sign leaf cert: {e}"))?;

        let cert_chain = vec![
            CertificateDer::from(leaf_cert.der().to_vec()),
            CertificateDer::from(self.ca_cert.der().to_vec()),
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

fn ca_params() -> CertificateParams {
    let mut params = CertificateParams::default();
    params.is_ca = IsCa::Ca(BasicConstraints::Unconstrained);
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
