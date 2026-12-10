mod bench;
mod migrate;

use std::path::PathBuf;
use std::sync::Arc;
use std::time::Duration;

use anyhow::{Context, Result};
use clap::{Parser, Subcommand};
use safeguard_core::asset::{AssetFilter, AssetInput, AssetKind, AssetProps};
use safeguard_core::config::AppConfig;
use safeguard_guard::GuardOutcome;
use safeguard_server::build_router;
use safeguard_server::state::AppState;
use safeguard_storage::assets::BatchUpsertOptions;
use tracing::{info, warn};

#[derive(Parser)]
#[command(name = "safeguard", version, about = "Safeguard high-performance autonomous security platform")]
struct Cli {
    #[arg(long, global = true, help = "Path to safeguard.json config file")]
    config: Option<PathBuf>,

    #[arg(long, global = true, help = "Override data directory")]
    data_dir: Option<PathBuf>,

    #[command(subcommand)]
    command: Commands,
}

#[derive(Subcommand)]
enum Commands {
    /// Start HTTP API server and optional MITM recording proxy
    Serve {
        #[arg(long, help = "Override HTTP listen address")]
        addr: Option<String>,
        #[arg(long, help = "Override MITM proxy listen address")]
        proxy: Option<String>,
        #[arg(long, help = "Disable traffic recording proxy")]
        no_proxy: bool,
    },
    /// Manage global asset graph
    Asset {
        #[command(subcommand)]
        action: AssetCmd,
    },
    /// Sync assets from FOFA into a named collection
    Fofa {
        #[command(subcommand)]
        action: FofaCmd,
    },
    /// Query and sync reconnaissance assets from Shodan
    Shodan {
        #[command(subcommand)]
        action: ShodanCmd,
    },
    /// Manage exploration tasks
    Task {
        #[command(subcommand)]
        action: TaskCmd,
    },
    /// Export findings security reports (SARIF 2.1.0, HTML, Markdown, JSON)
    Report {
        #[command(subcommand)]
        action: ReportCmd,
    },
    /// Evaluate a tool call against compiled Guard rules
    Guard {
        #[command(subcommand)]
        action: GuardCmd,
    },
    /// Offline administrator authentication recovery
    Auth {
        #[command(subcommand)]
        action: AuthCmd,
    },
    /// Inspect in-loop Agent evolution radar and capability gap directions
    Evolve {
        #[command(subcommand)]
        action: EvolveCmd,
    },
    /// Inspect and run the V2 verification funnel (stats & automatic legacy sweep)
    Funnel {
        #[command(subcommand)]
        action: FunnelCmd,
    },
    /// Inspect and manage pure-Rust / YAML domain verifiers
    Verifier {
        #[command(subcommand)]
        action: VerifierCmd,
    },
    /// Check for and apply in-place GitHub Release updates
    Update {
        #[command(subcommand)]
        action: UpdateCmd,
    },
    /// Run built-in storage, dedup, Zstd blob, and RegexSet benchmarks
    Bench {
        #[arg(long, default_value_t = 100_000)]
        assets: usize,
        #[arg(long)]
        dir: Option<PathBuf>,
    },
    /// Migrate core assets, tasks, findings and config from a PG JSON export bundle
    MigratePgJson {
        #[arg(long, help = "Path to exported PG JSON bundle")]
        file: PathBuf,
    },
}

#[derive(Subcommand)]
enum AssetCmd {
    Import {
        #[arg(long, help = "Path to newline-delimited targets or JSONL")]
        file: PathBuf,
        #[arg(long, default_value = "service")]
        kind: String,
        #[arg(long)]
        collection: Option<String>,
        #[arg(long)]
        company_id: Option<i64>,
    },
    List {
        #[arg(long)]
        kind: Option<String>,
        #[arg(long)]
        query: Option<String>,
        #[arg(long, default_value_t = 50)]
        limit: usize,
    },
    Enrich {
        #[arg(long, default_value_t = 200)]
        limit: usize,
        #[arg(long, default_value_t = 64)]
        concurrency: usize,
    },
    Stats,
}

#[derive(Subcommand)]
enum FofaCmd {
    Config {
        #[arg(long, env = "FOFA_EMAIL")]
        email: String,
        #[arg(long, env = "FOFA_KEY", hide_env_values = true)]
        key: String,
    },
    Sync {
        #[arg(long)]
        query: String,
        #[arg(long)]
        collection: String,
        #[arg(long, default_value_t = 500)]
        limit: usize,
        #[arg(long)]
        company_id: Option<i64>,
    },
}

#[derive(Subcommand)]
enum ShodanCmd {
    Config {
        #[arg(long, env = "SHODAN_API_KEY", hide_env_values = true)]
        key: String,
        #[arg(long)]
        base_url: Option<String>,
    },
    Info,
    Count {
        #[arg(long)]
        query: String,
    },
    Sync {
        #[arg(long)]
        query: String,
        #[arg(long)]
        collection: String,
        #[arg(long, default_value_t = 500)]
        limit: usize,
        #[arg(long)]
        company_id: Option<i64>,
    },
    Host {
        #[arg(long)]
        ip: String,
        #[arg(long)]
        collection: Option<String>,
        #[arg(long)]
        company_id: Option<i64>,
    },
}

#[derive(Subcommand)]
enum TaskCmd {
    Create {
        #[arg(long)]
        title: String,
        #[arg(long)]
        goal: String,
        #[arg(long)]
        collection_id: Option<i64>,
        #[arg(long, default_value_t = 3)]
        max_workers: usize,
        #[arg(long, default_value = "worker")]
        agent_key: String,
        #[arg(long, default_value_t = 0)]
        timeout_seconds: i64,
    },
    List,
    Control {
        #[arg(long)]
        id: i64,
        #[arg(long)]
        action: String,
        #[arg(long, env = "SAFEGUARD_API_URL")]
        api_url: Option<String>,
        #[arg(long, env = "SAFEGUARD_API_TOKEN", hide_env_values = true)]
        token: Option<String>,
    },
    Archive {
        #[arg(long)]
        id: i64,
        #[arg(long)]
        output: PathBuf,
    },
    Restore {
        #[arg(long)]
        file: PathBuf,
    },
}

#[derive(Subcommand)]
enum AuthCmd {
    /// Reset administrator password offline and revoke all existing JWT sessions
    ResetPassword {
        #[arg(long)]
        username: Option<String>,
        #[arg(long, env = "SAFEGUARD_NEW_PASSWORD", hide_env_values = true)]
        password: String,
    },
}

#[derive(Subcommand)]
enum ReportCmd {
    Export {
        #[arg(long, default_value = "sarif")]
        format: String,
        #[arg(long)]
        task_id: Option<i64>,
        #[arg(long)]
        output: Option<PathBuf>,
    },
}

#[derive(Subcommand)]
enum EvolveCmd {
    /// Display ranked Agent-reported capability gaps, unmatched verifiers, and pending YAML drafts
    Radar {
        #[arg(long)]
        domain: Option<String>,
        #[arg(long, default_value_t = 30)]
        limit: usize,
        #[arg(long)]
        json: bool,
    },
    /// Clean noisy radar signals and audit/propose pruning for hollow skills & zombie scripts
    Hygiene {
        #[arg(long)]
        auto_apply: bool,
    },
    /// Apply specific or all pending evolution proposals directly
    Apply {
        #[arg(long, value_delimiter = ',')]
        ids: Vec<i64>,
    },
    /// Run hygiene + LLM Portfolio Architect analysis (optionally on live server & auto-applying)
    Analyze {
        #[arg(long)]
        live: bool,
        #[arg(long)]
        auto_apply: bool,
    },
}

#[derive(Subcommand)]
enum FunnelCmd {
    /// Print current V2 verification funnel breakdown
    Stats {
        #[arg(long)]
        task_id: Option<i64>,
        #[arg(long)]
        json: bool,
    },
    /// Run full automatic legacy asset reclassification, lineage backfill, Stage 2 & Stage 3 re-verification
    Sweep {
        #[arg(long, default_value_t = 12)]
        deep_limit: usize,
        #[arg(long)]
        no_deep: bool,
        #[arg(long, default_value_t = 12)]
        concurrency: usize,
        #[arg(long, default_value = "medium")]
        min_severity: String,
        #[arg(long)]
        skip_retested_hours: Option<u64>,
        #[arg(long)]
        no_refresh_reports: bool,
        #[arg(long)]
        live: bool,
        #[arg(long)]
        stale_hours: Option<u64>,
        #[arg(long, default_value_t = 2000)]
        max_findings: usize,
    },
}

#[derive(Subcommand)]
enum VerifierCmd {
    /// List registered builtin Rust and declarative YAML domain verifiers
    List {
        #[arg(long)]
        domain: Option<String>,
        #[arg(long)]
        json: bool,
    },
}

#[derive(Subcommand)]
enum UpdateCmd {
    /// Check GitHub Releases for a newer Safeguard version
    Check {
        #[arg(long, help = "Override GitHub owner/repo")]
        repo: Option<String>,
        #[arg(long)]
        json: bool,
    },
    /// Download, SHA-256 verify, smoke-test and atomically replace the current binary
    Apply {
        #[arg(long, help = "Override GitHub owner/repo")]
        repo: Option<String>,
        #[arg(long, help = "Reinstall even if already on the latest version")]
        force: bool,
    },
}

#[derive(Subcommand)]
enum GuardCmd {
    Test {
        #[arg(long, default_value = "Bash")]
        tool: String,
        #[arg(long)]
        command: String,
    },
}

#[tokio::main]
async fn main() -> Result<()> {
    #[allow(deprecated)]
    let _ = rustls::crypto::ring::default_provider().install_default();

    tracing_subscriber::fmt()
        .with_env_filter(
            tracing_subscriber::EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info")),
        )
        .init();

    let cli = Cli::parse();
    if let Commands::Bench { assets, dir } = cli.command {
        return bench::run_benchmarks(assets, dir);
    }

    let mut cfg = AppConfig::load(cli.config.as_deref())?;
    if let Some(d) = cli.data_dir {
        cfg.data_dir = d;
    }

    match cli.command {
        Commands::Serve {
            addr,
            proxy,
            no_proxy,
        } => {
            if let Some(a) = addr {
                cfg.addr = a;
            }
            if no_proxy {
                cfg.proxy_addr = None;
            } else if let Some(p) = proxy {
                cfg.proxy_addr = Some(p);
            }
            serve(cfg).await
        }
        Commands::Asset { action } => handle_asset(cfg, action).await,
        Commands::Fofa { action } => handle_fofa(cfg, action).await,
        Commands::Shodan { action } => handle_shodan(cfg, action).await,
        Commands::Task { action } => handle_task(cfg, action).await,
        Commands::Report { action } => handle_report(cfg, action),
        Commands::Guard { action } => handle_guard(cfg, action),
        Commands::Auth { action } => handle_auth(cfg, action),
        Commands::Evolve { action } => handle_evolve(cfg, action).await,
        Commands::Funnel { action } => handle_funnel(cfg, action).await,
        Commands::Verifier { action } => handle_verifier(cfg, action),
        Commands::Update { action } => handle_update(cfg, action).await,
        Commands::MigratePgJson { file } => {
            let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
            let rep = migrate::run_pg_json_migration(&state.storage, &file)?;
            println!("{}", serde_json::to_string_pretty(&rep)?);
            Ok(())
        }
        Commands::Bench { .. } => unreachable!(),
    }
}

async fn serve(cfg: AppConfig) -> Result<()> {
    let listen_addr = cfg.addr.clone();
    let proxy_addr = cfg.proxy_addr.clone();
    let ca_dir = cfg.ca_dir();

    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    let sb = state.engine.sandbox_stats();
    info!(
        cgroup_v2_active = sb.cgroup_v2_active,
        bwrap_active = sb.bwrap_active,
        cgroup_root = ?sb.cgroup_root,
        "sandbox runtime initialized"
    );
    if let Some(ref boot_tok) = state.init_bootstrap_token {
        warn!(
            "Non-loopback uninitialized boot detected: pass init_token or X-Safeguard-Init-Token header to POST /api/v1/auth/init (bootstrap token: {boot_tok})"
        );
    }

    let proxy_handle = if let Some(p_addr) = proxy_addr {
        match safeguard_traffic::start_proxy(&p_addr, ca_dir, state.storage.clone()).await {
            Ok(h) => {
                info!(addr = %h.listen_addr, "traffic recording proxy listening");
                state
                    .engine
                    .set_proxy(Some(h.listen_addr.to_string()), Some(h.ca_pem_path.clone()));
                let h_arc = Arc::new(h);
                state.attach_proxy_handle(h_arc.clone());
                Some(h_arc)
            }
            Err(e) => {
                warn!(error = %e, "failed to start traffic recording proxy, continuing without proxy");
                None
            }
        }
    } else {
        None
    };

    // Clean orphaned finding_retests left in 'running' state by any previous shutdown/crash
    let _ = state
        .storage
        .fail_stale_running_retests(None, 0, "服务重启前未完成复测（已自动清理）");

    // Start background notification dispatcher & recurring task scheduler
    let notify_stop = state.notify.clone().spawn();
    let (sched_stop, sched_handle) = safeguard_server::scheduler::spawn_scheduler(state.clone());

    // Resume actively running/settling tasks on boot and re-enqueue persisted queued tasks
    if let Ok(tasks) = state.storage.list_tasks() {
        let mut has_queued = false;
        for t in tasks {
            match t.status {
                safeguard_core::exploration::TaskStatus::Running
                | safeguard_core::exploration::TaskStatus::Settling => {
                    let _ = state.engine.start_task(t.id).await;
                }
                safeguard_core::exploration::TaskStatus::Queued => {
                    state.engine.enqueue_persisted_task(t.id);
                    has_queued = true;
                }
                _ => {}
            }
        }
        if has_queued {
            state.engine.promote_queued().await;
        }
    }

    let app = build_router(state.clone());
    let listener = tokio::net::TcpListener::bind(&listen_addr)
        .await
        .with_context(|| format!("bind HTTP server on {listen_addr}"))?;
    info!(addr = %listener.local_addr()?, "safeguard HTTP API & Console listening");

    let (drain_tx, drain_rx) = tokio::sync::oneshot::channel::<()>();
    let mut restart_rx = state.updater.subscribe_restart();
    let mut hot_restart = false;
    let srv = std::future::IntoFuture::into_future(
        axum::serve(listener, app).with_graceful_shutdown(async move {
            let _ = drain_rx.await;
        }),
    );
    tokio::pin!(srv);
    tokio::select! {
        res = &mut srv => {
            res?;
        }
        _ = shutdown_signal() => {
            let _ = drain_tx.send(());
            let _ = tokio::time::timeout(Duration::from_secs(3), &mut srv).await;
        }
        _ = async {
            while !*restart_rx.borrow() {
                if restart_rx.changed().await.is_err() {
                    std::future::pending::<()>().await;
                }
            }
        } => {
            hot_restart = true;
            info!("hot-update restart requested, draining HTTP and tasks cleanly...");
            let _ = drain_tx.send(());
            let _ = tokio::time::timeout(Duration::from_secs(3), &mut srv).await;
        }
    }

    let _ = sched_stop.send(true);
    let _ = notify_stop.send(true);
    let _ = tokio::time::timeout(Duration::from_secs(2), sched_handle).await;
    state.shutdown_active_conversations().await;
    state.engine.shutdown_all().await;
    if let Some(h) = proxy_handle {
        h.shutdown_and_flush().await;
    }
    let storage_ckpt = state.storage.clone();
    let _ = tokio::time::timeout(Duration::from_secs(3), async move {
        let _ = tokio::task::spawn_blocking(move || storage_ckpt.checkpoint_wal()).await;
    })
    .await;

    if hot_restart {
        #[cfg(unix)]
        {
            use std::os::unix::process::CommandExt;
            let exe = std::env::current_exe().context("resolve current exe for hot re-exec")?;
            let orig_args: Vec<std::ffi::OsString> = std::env::args_os().skip(1).collect();
            info!(exe = %exe.display(), "execv in-place hot restart into updated safeguard binary");
            let err = std::process::Command::new(&exe).args(&orig_args).exec();
            return Err(anyhow::anyhow!("hot re-exec failed: {err}"));
        }
        #[cfg(not(unix))]
        {
            info!("hot update installed; exiting so service supervisor restarts new binary");
        }
    }

    info!("safeguard shutdown complete");
    Ok(())
}

async fn handle_asset(cfg: AppConfig, action: AssetCmd) -> Result<()> {
    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    match action {
        AssetCmd::Import {
            file,
            kind,
            collection,
            company_id,
        } => {
            let parsed_kind = AssetKind::parse_str(&kind)?;
            let content = std::fs::read_to_string(&file)?;
            let mut inputs = Vec::new();
            for line in content.lines() {
                let t = line.trim();
                if t.is_empty() || t.starts_with('#') {
                    continue;
                }
                if t.starts_with('{') {
                    if let Ok(item) = serde_json::from_str::<AssetInput>(t) {
                        inputs.push(item);
                    }
                } else {
                    inputs.push(AssetInput {
                        kind: parsed_kind,
                        host: t.to_string(),
                        ip: String::new(),
                        port: 0,
                        proto_or_method: String::new(),
                        path: String::new(),
                        status_code: 0,
                        title: String::new(),
                        company_id,
                        props: AssetProps::default(),
                        ..Default::default()
                    });
                }
            }
            let col_id = if let Some(name) = collection.as_deref() {
                Some(state.storage.ensure_collection(name, "cli", "")?.id)
            } else {
                None
            };
            let rep = state.storage.upsert_assets_batch(
                &inputs,
                &BatchUpsertOptions {
                    collection_id: col_id,
                    link_parents: true,
                    ..Default::default()
                },
            )?;
            println!("{}", serde_json::to_string_pretty(&rep)?);
        }
        AssetCmd::List { kind, query, limit } => {
            let k = kind.as_deref().and_then(|s| AssetKind::parse_str(s).ok());
            let items = state.storage.list_assets(&AssetFilter {
                kind: k,
                query,
                limit: Some(limit),
                ..Default::default()
            })?;
            println!("{}", serde_json::to_string_pretty(&items)?);
        }
        AssetCmd::Enrich { limit, concurrency } => {
            let rep = safeguard_agent::enrich::enrich_assets(
                state.storage.clone(),
                state.http_client.clone(),
                None,
                limit,
                concurrency,
            )
            .await
            .map_err(|e| anyhow::anyhow!(e))?;
            println!("{}", serde_json::to_string_pretty(&rep)?);
        }
        AssetCmd::Stats => {
            let counts = state.storage.asset_counts(None)?;
            let storage = state.storage.stats()?;
            println!(
                "{}",
                serde_json::to_string_pretty(&serde_json::json!({
                    "counts": counts,
                    "storage": storage
                }))?
            );
        }
    }
    Ok(())
}

async fn handle_fofa(cfg: AppConfig, action: FofaCmd) -> Result<()> {
    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    match action {
        FofaCmd::Config { email, key } => {
            state.storage.set_setting("fofa.email", email.trim())?;
            state.storage.set_setting("fofa.key", key.trim())?;
            println!("FOFA credentials saved.");
        }
        FofaCmd::Sync {
            query,
            collection,
            limit,
            company_id,
        } => {
            let (col, rep) = state
                .sync_fofa_to_collection(&query, &collection, limit, company_id)
                .await
                .map_err(|e| anyhow::anyhow!(e))?;
            println!(
                "{}",
                serde_json::to_string_pretty(&serde_json::json!({
                    "collection": col,
                    "report": rep
                }))?
            );
        }
    }
    Ok(())
}

async fn handle_shodan(cfg: AppConfig, action: ShodanCmd) -> Result<()> {
    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    match action {
        ShodanCmd::Config { key, base_url } => {
            if let Some(b) = base_url {
                let norm =
                    safeguard_server::shodan::normalize_base_url(&b).map_err(|e| anyhow::anyhow!(e))?;
                state.storage.set_setting("shodan.base_url", &norm)?;
            }
            state.storage.set_setting("shodan.key", key.trim())?;
            println!("Shodan credentials saved.");
        }
        ShodanCmd::Info => {
            let (base_url, key) = state.read_shodan_creds();
            let info = safeguard_server::shodan::probe_shodan(&state.http_client, &base_url, &key)
                .await
                .map_err(|e| anyhow::anyhow!(e))?;
            println!("{}", serde_json::to_string_pretty(&info)?);
        }
        ShodanCmd::Count { query } => {
            let (base_url, key) = state.read_shodan_creds();
            let res = safeguard_server::shodan::count_shodan(
                &state.http_client,
                &base_url,
                &key,
                &query,
            )
            .await
            .map_err(|e| anyhow::anyhow!(e))?;
            println!("{}", serde_json::to_string_pretty(&res)?);
        }
        ShodanCmd::Sync {
            query,
            collection,
            limit,
            company_id,
        } => {
            let (col, rep, total) = state
                .sync_shodan_to_collection(&query, &collection, limit, company_id)
                .await
                .map_err(|e| anyhow::anyhow!(e))?;
            println!(
                "{}",
                serde_json::to_string_pretty(&serde_json::json!({
                    "collection": col,
                    "report": rep,
                    "total": total,
                }))?
            );
        }
        ShodanCmd::Host {
            ip,
            collection,
            company_id,
        } => {
            if let Some(col_name) = collection {
                let (col, rep, items) = state
                    .sync_shodan_host_to_collection(&ip, &col_name, company_id)
                    .await
                    .map_err(|e| anyhow::anyhow!(e))?;
                println!(
                    "{}",
                    serde_json::to_string_pretty(&serde_json::json!({
                        "collection": col,
                        "report": rep,
                        "items": items,
                    }))?
                );
            } else {
                let (base_url, key) = state.read_shodan_creds();
                let items = safeguard_server::shodan::fetch_shodan_host(
                    &state.http_client,
                    &base_url,
                    &key,
                    &ip,
                )
                .await
                .map_err(|e| anyhow::anyhow!(e))?;
                println!("{}", serde_json::to_string_pretty(&items)?);
            }
        }
    }
    Ok(())
}

async fn handle_task(cfg: AppConfig, action: TaskCmd) -> Result<()> {
    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    match action {
        TaskCmd::Create {
            title,
            goal,
            collection_id,
            max_workers,
            agent_key,
            timeout_seconds,
        } => {
            let cols: Vec<i64> = collection_id.into_iter().collect();
            let t = state.storage.create_task_full(
                &title,
                &goal,
                "",
                max_workers.clamp(1, 64),
                &cols,
                &[],
                timeout_seconds,
                agent_key.trim(),
            )?;
            println!("{}", serde_json::to_string_pretty(&t)?);
        }
        TaskCmd::List => {
            let list = state.storage.list_tasks()?;
            println!("{}", serde_json::to_string_pretty(&list)?);
        }
        TaskCmd::Control {
            id,
            action,
            api_url,
            token,
        } => {
            if let Some(base) = api_url.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
                let url = format!("{}/api/v1/tasks/{id}/control", base.trim_end_matches('/'));
                let mut req = state
                    .http_client
                    .post(&url)
                    .json(&serde_json::json!({ "action": action }));
                if let Some(tok) = token.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
                    req = req.bearer_auth(tok);
                }
                let resp = req.send().await?;
                if !resp.status().is_success() {
                    let st = resp.status();
                    let body = resp.text().await.unwrap_or_default();
                    anyhow::bail!("API control failed ({st}): {body}");
                }
                println!("ok");
            } else {
                warn!(
                    "Running task control in offline DB-only mode; pass --api-url (or SAFEGUARD_API_URL) + --token to signal a live `safeguard serve` process"
                );
                match action.as_str() {
                    "pause" => state.engine.pause_task(id).await?,
                    "resume" => state.engine.resume_task(id).await?,
                    "stop" => state.engine.stop_task(id).await?,
                    other => anyhow::bail!("unknown action: {other}"),
                }
                println!("ok (offline DB state updated)");
            }
        }
        TaskCmd::Archive { id, output } => {
            let bytes = state.storage.export_task_archive_zst(id)?;
            std::fs::write(&output, &bytes)?;
            println!("exported {} bytes to {}", bytes.len(), output.display());
        }
        TaskCmd::Restore { file } => {
            let bytes = std::fs::read(&file)?;
            let task = state.storage.restore_task_archive_zst(&bytes)?;
            println!("{}", serde_json::to_string_pretty(&task)?);
        }
    }
    Ok(())
}

fn handle_report(cfg: AppConfig, action: ReportCmd) -> Result<()> {
    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    match action {
        ReportCmd::Export {
            format,
            task_id,
            output,
        } => {
            let (_ct, body) = safeguard_agent::report::export_findings_report(
                &state.storage,
                task_id,
                &format,
            )
            .map_err(|e| anyhow::anyhow!(e))?;
            if let Some(p) = output {
                std::fs::write(&p, &body)?;
                println!("wrote {} bytes to {}", body.len(), p.display());
            } else {
                println!("{body}");
            }
        }
    }
    Ok(())
}

fn handle_guard(cfg: AppConfig, action: GuardCmd) -> Result<()> {
    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    match action {
        GuardCmd::Test { tool, command } => {
            let outcome = state
                .guard
                .evaluate_dry_run(&tool, &serde_json::json!({ "command": command }));
            match outcome {
                GuardOutcome::Allow => println!("{{\"decision\":\"allow\"}}"),
                GuardOutcome::Deny { reason, .. } => {
                    println!(
                        "{}",
                        serde_json::to_string(&serde_json::json!({
                            "decision": "deny",
                            "reason": reason
                        }))?
                    );
                }
            }
        }
    }
    Ok(())
}

fn handle_auth(cfg: AppConfig, action: AuthCmd) -> Result<()> {
    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    match action {
        AuthCmd::ResetPassword { username, password } => {
            if password.chars().count() < 8 {
                anyhow::bail!("new password must be at least 8 characters");
            }
            let hash = safeguard_server::auth::hash_password(&password)
                .map_err(|e| anyhow::anyhow!(e))?;
            state
                .storage
                .set_setting(safeguard_server::auth::AUTH_PASS_KEY, &hash)?;
            if let Some(u) = username.as_deref().map(str::trim).filter(|s| !s.is_empty()) {
                state
                    .storage
                    .set_setting(safeguard_server::auth::AUTH_USER_KEY, u)?;
            }
            let epoch = state.bump_token_epoch().map_err(|e| anyhow::anyhow!(e))?;
            println!("Administrator password reset successfully (token_epoch={epoch}; all prior tokens revoked).");
        }
    }
    Ok(())
}

fn live_api_client(cfg: &AppConfig) -> Result<(reqwest::Client, String, String)> {
    let base_url = std::env::var("SAFEGUARD_API_URL")
        .ok()
        .map(|s| s.trim().trim_end_matches('/').to_string())
        .filter(|s| !s.is_empty())
        .unwrap_or_else(|| {
            let port = cfg
                .addr
                .rsplit_once(':')
                .map(|(_, p)| p.trim())
                .filter(|p| !p.is_empty() && p.chars().all(|c| c.is_ascii_digit()))
                .unwrap_or("27897");
            format!("http://127.0.0.1:{port}")
        });
    let storage = safeguard_storage::Storage::open(&cfg.data_dir, 8, 8)
        .map_err(|e| anyhow::anyhow!("open storage: {e}"))?;
    let epoch = storage
        .get_setting(safeguard_server::auth::AUTH_EPOCH_KEY)
        .ok()
        .flatten()
        .and_then(|s| s.trim().parse::<u64>().ok())
        .unwrap_or(0);
    let jwt_key = safeguard_server::auth::load_or_create_jwt_key(&cfg.data_dir)
        .map_err(|e| anyhow::anyhow!("load jwt key: {e}"))?;
    let token = safeguard_server::auth::sign_jwt(&jwt_key, "admin", epoch)
        .map_err(|e| anyhow::anyhow!("sign jwt: {e}"))?;
    let client = reqwest::Client::builder()
        .no_proxy()
        .timeout(Duration::from_secs(60))
        .build()?;
    Ok((client, base_url, token))
}

async fn api_json_request(
    client: &reqwest::Client,
    method: reqwest::Method,
    url: &str,
    token: &str,
    body: Option<&serde_json::Value>,
) -> Result<serde_json::Value> {
    let mut req = client.request(method, url).bearer_auth(token);
    if let Some(b) = body {
        req = req.json(b);
    }
    let resp = req.send().await?;
    let status = resp.status();
    let text = resp.text().await.unwrap_or_default();
    if !status.is_success() {
        anyhow::bail!("HTTP {status} from {url}: {text}");
    }
    serde_json::from_str(&text).map_err(|e| anyhow::anyhow!("invalid JSON from {url}: {e} ({text})"))
}

async fn handle_evolve(cfg: AppConfig, action: EvolveCmd) -> Result<()> {
    if let EvolveCmd::Analyze { live: true, auto_apply } = action {
        let (client, base, token) = live_api_client(&cfg)?;
        let hygiene = api_json_request(
            &client,
            reqwest::Method::POST,
            &format!("{base}/api/v1/evolution/hygiene"),
            &token,
            None,
        )
        .await?;
        eprintln!(
            "[evolve] hygiene done: noisy_pruned={} hollow={} zombie={}",
            hygiene["noisy_signals_pruned"],
            hygiene["hollow_skills_detected"],
            hygiene["zombie_scripts_detected"]
        );

        let start = api_json_request(
            &client,
            reqwest::Method::POST,
            &format!("{base}/api/v1/evolution/analyze/start"),
            &token,
            Some(&serde_json::json!({})),
        )
        .await?;
        let mut status = start["status"].clone();
        loop {
            if !status["running"].as_bool().unwrap_or(false) {
                break;
            }
            eprintln!(
                "[evolve] phase={} progress={}% {}",
                status["phase"].as_str().unwrap_or(""),
                status["progress_pct"].as_u64().unwrap_or(0),
                status["message"].as_str().unwrap_or("")
            );
            tokio::time::sleep(Duration::from_secs(3)).await;
            status = api_json_request(
                &client,
                reqwest::Method::GET,
                &format!("{base}/api/v1/evolution/analyze/status"),
                &token,
                None,
            )
            .await?;
        }
        let mut apply_res = serde_json::Value::Null;
        if auto_apply {
            apply_res = api_json_request(
                &client,
                reqwest::Method::POST,
                &format!("{base}/api/v1/evolution/proposals/apply-batch"),
                &token,
                Some(&serde_json::json!({ "all_pending": true })),
            )
            .await?;
        }
        println!(
            "{}",
            serde_json::to_string_pretty(&serde_json::json!({
                "hygiene": hygiene,
                "analyze": status,
                "auto_apply": apply_res,
            }))?
        );
        return Ok(());
    }

    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    match action {
        EvolveCmd::Radar {
            domain,
            limit,
            json: as_json,
        } => {
            let summary = state.storage.evolution_radar_summary()?;
            let signals = state
                .storage
                .list_evolution_signals(domain.as_deref(), None, limit)?;
            if as_json {
                println!(
                    "{}",
                    serde_json::to_string_pretty(&serde_json::json!({
                        "summary": summary,
                        "signals": signals,
                    }))?
                );
                return Ok(());
            }
            println!(
                "=== Safeguard Evolution Radar (open={}, total_hits={}, est_savable_tokens={}, pending_verifiers={}) ===",
                summary.open_signals,
                summary.total_hits,
                summary.total_savable_tokens,
                summary.pending_verifier_proposals
            );
            for d in &summary.by_domain {
                println!(
                    "  [domain={:<10}] open={:<3} hits={:<4} est_tokens={}",
                    d.domain, d.open_signals, d.total_hits, d.est_tokens_savable
                );
            }
            if signals.is_empty() {
                println!("\n(No evolution signals recorded yet.)");
            } else {
                println!("\nTop Directions:");
                for s in signals {
                    println!(
                        "  #{} [{} | {} | hits={} | ~{} tok] {} -> {}",
                        s.id,
                        s.domain,
                        s.signal_kind,
                        s.hit_count,
                        s.est_tokens_savable,
                        s.title,
                        s.suggested_direction
                    );
                }
            }
        }
        EvolveCmd::Hygiene { auto_apply } => {
            let report = safeguard_agent::evolution::run_evolution_hygiene(
                &state.storage,
                &state.cfg.skill_dir,
            )
            .map_err(|e| anyhow::anyhow!(e))?;
            println!("{}", serde_json::to_string_pretty(&report)?);
            if auto_apply {
                let res = safeguard_agent::evolution::apply_evolution_proposals_batch(
                    &state.storage,
                    &state.cfg.skill_dir,
                    &[],
                    true,
                );
                println!(
                    "Auto-applied {} proposals ({} failed).",
                    res.applied.len(),
                    res.failed.len()
                );
            }
        }
        EvolveCmd::Apply { ids } => {
            let res = safeguard_agent::evolution::apply_evolution_proposals_batch(
                &state.storage,
                &state.cfg.skill_dir,
                &ids,
                ids.is_empty(),
            );
            let applied_ids: Vec<i64> = res.applied.iter().map(|p| p.id).collect();
            println!(
                "{}",
                serde_json::to_string_pretty(&serde_json::json!({
                    "applied_count": applied_ids.len(),
                    "applied_ids": applied_ids,
                    "failed": res.failed,
                }))?
            );
        }
        EvolveCmd::Analyze { live: false, auto_apply } => {
            let hygiene = safeguard_agent::evolution::run_evolution_hygiene(
                &state.storage,
                &state.cfg.skill_dir,
            )
            .map_err(|e| anyhow::anyhow!(e))?;
            let prov = state.engine.provider_for_task(0);
            let report = safeguard_agent::evolution::analyze_and_propose_report(
                &state.storage,
                &state.cfg.skill_dir,
                prov.as_ref(),
                None,
            )
            .await
            .map_err(|e| anyhow::anyhow!(e))?;
            let created_ids: Vec<i64> = report.created.iter().map(|p| p.id).collect();
            let applied = if auto_apply {
                let res = safeguard_agent::evolution::apply_evolution_proposals_batch(
                    &state.storage,
                    &state.cfg.skill_dir,
                    &[],
                    true,
                );
                res.applied.iter().map(|p| p.id).collect::<Vec<i64>>()
            } else {
                Vec::new()
            };
            println!(
                "{}",
                serde_json::to_string_pretty(&serde_json::json!({
                    "hygiene": hygiene,
                    "created_ids": created_ids,
                    "auto_applied_ids": applied,
                }))?
            );
        }
        EvolveCmd::Analyze { live: true, .. } => unreachable!(),
    }
    Ok(())
}

async fn handle_funnel(cfg: AppConfig, action: FunnelCmd) -> Result<()> {
    if let FunnelCmd::Sweep {
        deep_limit,
        no_deep,
        concurrency,
        min_severity,
        skip_retested_hours,
        no_refresh_reports,
        live: true,
        stale_hours,
        max_findings,
    } = action
    {
        let (client, base, token) = live_api_client(&cfg)?;
        let cur = api_json_request(
            &client,
            reqwest::Method::GET,
            &format!("{base}/api/v1/funnel/sweep/status"),
            &token,
            None,
        )
        .await?;
        if cur["running"].as_bool().unwrap_or(false) {
            eprintln!("[sweep] stopping existing in-flight sweep before starting full sweep...");
            let _ = api_json_request(
                &client,
                reqwest::Method::POST,
                &format!("{base}/api/v1/funnel/sweep/stop"),
                &token,
                Some(&serde_json::json!({})),
            )
            .await;
            for _ in 0..20 {
                tokio::time::sleep(Duration::from_secs(1)).await;
                let s = api_json_request(
                    &client,
                    reqwest::Method::GET,
                    &format!("{base}/api/v1/funnel/sweep/status"),
                    &token,
                    None,
                )
                .await?;
                if !s["running"].as_bool().unwrap_or(false) {
                    break;
                }
            }
        }
        let body = serde_json::json!({
            "run_hygiene": true,
            "reclassify_assets": true,
            "backfill_links": true,
            "verify_legacy_findings": true,
            "include_deep_retest": !no_deep,
            "deep_limit": deep_limit,
            "deep_concurrency": concurrency,
            "min_deep_severity": min_severity,
            "skip_recently_retested_hours": skip_retested_hours,
            "refresh_reports": !no_refresh_reports,
            "stale_hours": stale_hours,
            "max_findings": max_findings,
        });
        let started = api_json_request(
            &client,
            reqwest::Method::POST,
            &format!("{base}/api/v1/funnel/sweep"),
            &token,
            Some(&body),
        )
        .await?;
        if !started["started"].as_bool().unwrap_or(false) {
            anyhow::bail!("failed to start live sweep: {}", started);
        }
        let mut last_phase = String::new();
        let mut ticks = 0usize;
        loop {
            tokio::time::sleep(Duration::from_secs(5)).await;
            let snap = api_json_request(
                &client,
                reqwest::Method::GET,
                &format!("{base}/api/v1/funnel/sweep/status"),
                &token,
                None,
            )
            .await?;
            let phase = snap["phase"].as_str().unwrap_or("").to_string();
            let running = snap["running"].as_bool().unwrap_or(false);
            ticks += 1;
            if phase != last_phase || ticks.is_multiple_of(3) || !running {
                eprintln!(
                    "[sweep] phase={} proc={}/{} live={} lim={} dead={} unreach={} deep={}/{} reports={}",
                    phase,
                    snap["processed_findings"],
                    snap["total_findings_queued"],
                    snap["verified_live"],
                    snap["verified_limited"],
                    snap["verified_dead"],
                    snap["marked_unreachable"],
                    snap["deep_retested"],
                    snap["deep_total_queued"],
                    snap["reports_refreshed"],
                );
                last_phase = phase;
            }
            if !running {
                println!("{}", serde_json::to_string_pretty(&snap)?);
                return Ok(());
            }
        }
    }

    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    match action {
        FunnelCmd::Stats {
            task_id,
            json: as_json,
        } => {
            let stats = state.storage.funnel_stats(task_id)?;
            if as_json {
                println!("{}", serde_json::to_string_pretty(&stats)?);
                return Ok(());
            }
            println!(
                "=== Safeguard Verification Funnel (total={}) ===",
                stats.total
            );
            println!(
                "  Stages   : candidate={} verifying={} verified={} reported={} needs_review={} archived_dead={}",
                stats.candidate,
                stats.verifying,
                stats.verified,
                stats.reported,
                stats.needs_review,
                stats.archived_dead
            );
            println!(
                "  Liveness : live={} exhausted={} revoked={} unreachable={} unverified={}",
                stats.live, stats.exhausted, stats.revoked, stats.unreachable, stats.unverified
            );
            println!(
                "  Tiers    : P0={} P1={} P2={} P3={}",
                stats.p0, stats.p1, stats.p2, stats.p3
            );
            for d in &stats.by_domain {
                println!(
                    "  [domain={:<10}] total={:<4} live={:<3} dead={:<3} pending={}",
                    d.domain, d.total, d.live, d.dead, d.pending
                );
            }
        }
        FunnelCmd::Sweep {
            deep_limit,
            no_deep,
            concurrency,
            min_severity,
            skip_retested_hours,
            no_refresh_reports,
            live: false,
            stale_hours,
            max_findings,
        } => {
            let opts = safeguard_server::sweeper::SweepOptions {
                run_hygiene: true,
                reclassify_assets: true,
                backfill_links: true,
                verify_legacy_findings: true,
                include_deep_retest: !no_deep,
                deep_limit,
                deep_concurrency: concurrency,
                min_deep_severity: min_severity,
                skip_recently_retested_hours: skip_retested_hours,
                skip_paused_tasks: false,
                refresh_reports: !no_refresh_reports,
                stale_hours,
                max_findings,
            };
            let status = state.sweeper.run_sweep_blocking(state.clone(), opts).await;
            println!("{}", serde_json::to_string_pretty(&status)?);
        }
        FunnelCmd::Sweep { live: true, .. } => unreachable!(),
    }
    Ok(())
}

fn handle_verifier(cfg: AppConfig, action: VerifierCmd) -> Result<()> {
    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    match action {
        VerifierCmd::List {
            domain,
            json: as_json,
        } => {
            let list = state.storage.list_verifiers(domain.as_deref(), false)?;
            if as_json {
                println!("{}", serde_json::to_string_pretty(&list)?);
                return Ok(());
            }
            println!("=== Safeguard Domain Verifiers ({} registered) ===", list.len());
            for v in list {
                let state_s = if v.enabled { "ON " } else { "OFF" };
                println!(
                    "  [{}] {:<26} domain={:<10} kind={:<7} runs={:<4} live={:<3} dead={:<3} avg={}ms",
                    state_s,
                    v.id,
                    v.domain,
                    v.kind,
                    v.run_count,
                    v.live_count,
                    v.dead_count,
                    v.avg_latency_ms
                );
            }
        }
    }
    Ok(())
}

async fn handle_update(cfg: AppConfig, action: UpdateCmd) -> Result<()> {
    let state = AppState::init(cfg).map_err(|e| anyhow::anyhow!(e))?;
    let gp = state.effective_global_proxy();
    let proxy = (!gp.trim().is_empty()).then_some(gp);

    match action {
        UpdateCmd::Check { repo, json: as_json } => {
            let snap = state
                .updater
                .check_update(repo.as_deref(), proxy.as_deref())
                .await
                .map_err(|e| anyhow::anyhow!(e))?;
            if as_json {
                println!("{}", serde_json::to_string_pretty(&snap)?);
                return Ok(());
            }
            println!("Current version : v{}", snap.current_version);
            println!("Platform asset  : {}", snap.asset_name);
            println!("Release repo    : {}", snap.repo);
            println!("Status          : {}", snap.message);
            if let Some(ref url) = snap.release_url {
                println!("Release URL     : {url}");
            }
            if !snap.can_self_update {
                println!("Note            : {}", snap.cannot_update_reason);
            }
        }
        UpdateCmd::Apply { repo, force } => {
            let snap = state
                .updater
                .check_update(repo.as_deref(), proxy.as_deref())
                .await
                .map_err(|e| anyhow::anyhow!(e))?;
            if !snap.has_update && !force {
                println!("{}", snap.message);
                return Ok(());
            }
            let _ = state
                .updater
                .start_apply_update(proxy, force)
                .map_err(|e| anyhow::anyhow!(e))?;
            loop {
                tokio::time::sleep(Duration::from_millis(350)).await;
                let cur = state.updater.snapshot();
                match cur.phase.as_str() {
                    "restarting" => {
                        println!("✓ {}", cur.message);
                        println!("  Restart your service (e.g. systemctl restart safeguard) if running in background.");
                        break;
                    }
                    "error" => {
                        return Err(anyhow::anyhow!(
                            "{}",
                            cur.error.unwrap_or_else(|| cur.message.clone())
                        ));
                    }
                    _ => {}
                }
            }
        }
    }
    Ok(())
}

async fn shutdown_signal() {
    let ctrl_c = async {
        let _ = tokio::signal::ctrl_c().await;
    };
    #[cfg(unix)]
    let terminate = async {
        if let Ok(mut sig) =
            tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())
        {
            sig.recv().await;
        }
    };
    #[cfg(not(unix))]
    let terminate = std::future::pending::<()>();

    tokio::select! {
        _ = ctrl_c => {}
        _ = terminate => {}
    }
}
