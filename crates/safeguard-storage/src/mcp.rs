use rusqlite::{OptionalExtension, params};
use serde::{Deserialize, Serialize};

use crate::db::Storage;
use crate::error::{Result, StorageError};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct McpServer {
    pub id: i64,
    pub name: String,
    pub transport: String,
    pub url: String,
    pub headers_json: String,
    pub enabled: bool,
    pub updated_at: i64,
}

#[derive(Debug, Clone, Deserialize)]
pub struct SaveMcpServer {
    pub name: String,
    pub transport: String,
    pub url: String,
    #[serde(default = "default_obj_json")]
    pub headers_json: String,
    #[serde(default = "default_true")]
    pub enabled: bool,
}

fn default_obj_json() -> String {
    "{}".into()
}
fn default_true() -> bool {
    true
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct McpToolCache {
    pub server_id: i64,
    pub server_name: String,
    pub name: String,
    pub description: String,
    pub schema_json: String,
}

impl Storage {
    pub fn save_mcp_server(&self, s: &SaveMcpServer) -> Result<McpServer> {
        let tr = s.transport.trim().to_ascii_lowercase();
        if tr != "http" && tr != "sse" {
            return Err(StorageError::Core(
                safeguard_core::CoreError::InvalidInput("transport must be http or sse".into()),
            ));
        }
        let now = Self::now_ts();
        self.with_writer(|conn| {
            conn.execute(
                "INSERT INTO mcp_servers(name, transport, url, headers_json, enabled, updated_at)
                 VALUES (?1, ?2, ?3, ?4, ?5, ?6)
                 ON CONFLICT(name) DO UPDATE SET
                   transport = excluded.transport,
                   url = excluded.url,
                   headers_json = excluded.headers_json,
                   enabled = excluded.enabled,
                   updated_at = excluded.updated_at",
                params![
                    s.name.trim(),
                    tr,
                    s.url.trim(),
                    s.headers_json,
                    if s.enabled { 1 } else { 0 },
                    now
                ],
            )?;
            conn.query_row(
                "SELECT id, name, transport, url, headers_json, enabled, updated_at FROM mcp_servers WHERE name = ?1",
                [s.name.trim()],
                scan_mcp_server,
            )
            .map_err(Into::into)
        })
    }

    pub fn list_mcp_servers(&self) -> Result<Vec<McpServer>> {
        self.with_reader(|conn| {
            let mut stmt = conn.prepare_cached(
                "SELECT id, name, transport, url, headers_json, enabled, updated_at FROM mcp_servers ORDER BY id ASC",
            )?;
            let rows = stmt.query_map([], scan_mcp_server)?;
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }

    pub fn get_mcp_server(&self, id: i64) -> Result<Option<McpServer>> {
        self.with_reader(|conn| {
            conn.query_row(
                "SELECT id, name, transport, url, headers_json, enabled, updated_at FROM mcp_servers WHERE id = ?1",
                [id],
                scan_mcp_server,
            )
            .optional()
            .map_err(Into::into)
        })
    }

    pub fn delete_mcp_server(&self, id: i64) -> Result<bool> {
        self.with_writer(|conn| {
            Ok(conn.execute("DELETE FROM mcp_servers WHERE id = ?1", [id])? > 0)
        })
    }

    pub fn replace_mcp_tools_cache(
        &self,
        server_id: i64,
        tools: &[(String, String, String)],
    ) -> Result<usize> {
        self.with_writer(|conn| {
            let tx = conn.transaction()?;
            tx.execute("DELETE FROM mcp_tools_cache WHERE server_id = ?1", [server_id])?;
            {
                let mut stmt = tx.prepare_cached(
                    "INSERT INTO mcp_tools_cache(server_id, name, description, schema_json) VALUES (?1, ?2, ?3, ?4)",
                )?;
                for (name, desc, schema) in tools {
                    stmt.execute(params![server_id, name, desc, schema])?;
                }
            }
            tx.commit()?;
            Ok(tools.len())
        })
    }

    pub fn list_mcp_tools(&self, server_id: Option<i64>) -> Result<Vec<McpToolCache>> {
        self.with_reader(|conn| {
            let mut stmt = if server_id.is_some() {
                conn.prepare_cached(
                    "SELECT t.server_id, s.name, t.name, t.description, t.schema_json
                     FROM mcp_tools_cache t
                     INNER JOIN mcp_servers s ON s.id = t.server_id
                     WHERE t.server_id = ?1 ORDER BY t.name ASC",
                )?
            } else {
                conn.prepare_cached(
                    "SELECT t.server_id, s.name, t.name, t.description, t.schema_json
                     FROM mcp_tools_cache t
                     INNER JOIN mcp_servers s ON s.id = t.server_id
                     WHERE s.enabled = 1 ORDER BY s.id ASC, t.name ASC",
                )?
            };
            let rows = if let Some(sid) = server_id {
                stmt.query_map([sid], scan_mcp_tool)?
            } else {
                stmt.query_map([], scan_mcp_tool)?
            };
            rows.collect::<std::result::Result<Vec<_>, _>>()
                .map_err(Into::into)
        })
    }
}

fn scan_mcp_server(r: &rusqlite::Row<'_>) -> rusqlite::Result<McpServer> {
    Ok(McpServer {
        id: r.get(0)?,
        name: r.get(1)?,
        transport: r.get(2)?,
        url: r.get(3)?,
        headers_json: r.get(4)?,
        enabled: r.get::<_, i64>(5)? != 0,
        updated_at: r.get(6)?,
    })
}

fn scan_mcp_tool(r: &rusqlite::Row<'_>) -> rusqlite::Result<McpToolCache> {
    Ok(McpToolCache {
        server_id: r.get(0)?,
        server_name: r.get(1)?,
        name: r.get(2)?,
        description: r.get(3)?,
        schema_json: r.get(4)?,
    })
}
