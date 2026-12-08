use std::io::Read;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU64, Ordering};

use rusqlite::{Connection, OptionalExtension};

use crate::error::{Result, StorageError};

pub const ACTIVITY_INLINE_MAX: usize = 2048;
pub const TRAFFIC_INLINE_MAX: usize = 4096;
pub const MAX_BLOB_DECOMPRESS_BYTES: usize = 32 * 1024 * 1024;
pub const MAX_ARCHIVE_DECOMPRESS_BYTES: usize = 64 * 1024 * 1024;
const ZSTD_LEVEL: i32 = 3;
static TMP_SEQ: AtomicU64 = AtomicU64::new(1);

#[derive(Debug, Clone)]
pub struct BlobStore {
    root: PathBuf,
}

#[derive(Debug, Clone, Copy)]
pub struct StoredBlobRef {
    pub hash: [u8; 32],
    pub raw_len: u64,
    pub stored_len: u64,
}

impl BlobStore {
    pub fn new(root: impl Into<PathBuf>) -> Result<Self> {
        let root = root.into();
        std::fs::create_dir_all(&root)?;
        Ok(Self { root })
    }

    pub fn root(&self) -> &Path {
        &self.root
    }

    /// Compress with Zstd level 3 and write content-addressed shard if not already present.
    /// Updates `blob_objects` reference count inside the caller's active SQLite transaction.
    pub fn put_tx(&self, tx: &Connection, raw: &[u8], now: i64) -> Result<StoredBlobRef> {
        let hash = *blake3::hash(raw).as_bytes();
        let existing: Option<i64> = tx
            .query_row(
                "SELECT stored_len FROM blob_objects WHERE hash = ?1",
                [&hash[..]],
                |r| r.get(0),
            )
            .optional()?;

        if let Some(stored_len) = existing {
            tx.execute(
                "UPDATE blob_objects SET ref_count = ref_count + 1, last_access = ?2 WHERE hash = ?1",
                rusqlite::params![&hash[..], now],
            )?;
            return Ok(StoredBlobRef {
                hash,
                raw_len: raw.len() as u64,
                stored_len: stored_len as u64,
            });
        }

        let compressed = zstd::bulk::compress(raw, ZSTD_LEVEL)
            .map_err(|e| StorageError::Compression(e.to_string()))?;
        let stored_len = compressed.len() as i64;
        let path = self.shard_path(&hash);
        if let Some(parent) = path.parent() {
            std::fs::create_dir_all(parent)?;
        }
        if !path.exists() {
            let seq = TMP_SEQ.fetch_add(1, Ordering::Relaxed);
            let tmp = path.with_extension(format!("zst.{}.{}.tmp", std::process::id(), seq));
            std::fs::write(&tmp, &compressed)?;
            if let Err(e) = std::fs::rename(&tmp, &path) {
                let _ = std::fs::remove_file(&tmp);
                return Err(e.into());
            }
        }

        tx.execute(
            "INSERT INTO blob_objects(hash, raw_len, stored_len, ref_count, last_access) VALUES (?1, ?2, ?3, 1, ?4)",
            rusqlite::params![&hash[..], raw.len() as i64, stored_len, now],
        )?;

        Ok(StoredBlobRef {
            hash,
            raw_len: raw.len() as u64,
            stored_len: stored_len as u64,
        })
    }

    pub fn get(&self, hash: &[u8]) -> Result<Vec<u8>> {
        self.get_capped(hash, MAX_BLOB_DECOMPRESS_BYTES)
    }

    pub fn get_capped(&self, hash: &[u8], max_bytes: usize) -> Result<Vec<u8>> {
        if hash.len() != 32 {
            return Err(StorageError::Corrupt(format!(
                "invalid blob hash length: {}",
                hash.len()
            )));
        }
        let mut arr = [0u8; 32];
        arr.copy_from_slice(hash);
        let path = self.shard_path(&arr);
        let compressed = std::fs::read(path)?;
        decompress_inline_capped(&compressed, max_bytes)
    }

    /// Decrement ref_count in SQLite and return file paths whose ref_count reached 0.
    pub fn release_tx(&self, tx: &Connection, hash: &[u8]) -> Result<Option<PathBuf>> {
        if hash.len() != 32 {
            return Ok(None);
        }
        tx.execute(
            "UPDATE blob_objects SET ref_count = ref_count - 1 WHERE hash = ?1",
            [hash],
        )?;
        let ref_count: Option<i64> = tx
            .query_row(
                "SELECT ref_count FROM blob_objects WHERE hash = ?1",
                [hash],
                |r| r.get(0),
            )
            .optional()?;
        if let Some(rc) = ref_count
            && rc <= 0
        {
            tx.execute("DELETE FROM blob_objects WHERE hash = ?1", [hash])?;
            let mut arr = [0u8; 32];
            arr.copy_from_slice(hash);
            return Ok(Some(self.shard_path(&arr)));
        }
        Ok(None)
    }

    pub fn total_stored_bytes(&self, conn: &Connection) -> Result<u64> {
        let sum: i64 = conn.query_row(
            "SELECT COALESCE(SUM(stored_len), 0) FROM blob_objects",
            [],
            |r| r.get(0),
        )?;
        Ok(sum.max(0) as u64)
    }

    fn shard_path(&self, hash: &[u8; 32]) -> PathBuf {
        let hex = encode_hex(hash);
        self.root.join(&hex[..2]).join(format!("{hex}.zst"))
    }
}

pub fn compress_inline(raw: &[u8]) -> Result<Vec<u8>> {
    zstd::bulk::compress(raw, ZSTD_LEVEL).map_err(|e| StorageError::Compression(e.to_string()))
}

pub fn decompress_inline(data: &[u8]) -> Result<Vec<u8>> {
    decompress_inline_capped(data, MAX_BLOB_DECOMPRESS_BYTES)
}

pub fn decompress_inline_capped(data: &[u8], max_bytes: usize) -> Result<Vec<u8>> {
    let mut decoder = zstd::stream::Decoder::new(std::io::Cursor::new(data))
        .map_err(|e| StorageError::Compression(e.to_string()))?;
    let mut out = Vec::new();
    let limit = max_bytes as u64;
    decoder
        .by_ref()
        .take(limit.saturating_add(1))
        .read_to_end(&mut out)
        .map_err(|e| StorageError::Compression(e.to_string()))?;
    if out.len() > max_bytes {
        return Err(StorageError::Compression(format!(
            "zstd decompressed payload exceeds {max_bytes} byte safety limit"
        )));
    }
    Ok(out)
}

pub fn encode_hex(bytes: &[u8]) -> String {
    const HEX: &[u8; 16] = b"0123456789abcdef";
    let mut out = String::with_capacity(bytes.len() * 2);
    for &b in bytes {
        out.push(HEX[(b >> 4) as usize] as char);
        out.push(HEX[(b & 0x0f) as usize] as char);
    }
    out
}
