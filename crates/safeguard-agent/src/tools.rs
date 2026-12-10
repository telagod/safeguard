use std::path::PathBuf;
use std::process::Stdio;
use std::sync::atomic::{AtomicU64, AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use futures_util::future::BoxFuture;
use reqwest::Client;
use safeguard_core::asset::{
    AssetCategory, AssetFilter, AssetInput, AssetKind, AssetTriageStatus, ScopeKind,
};
use safeguard_core::exploration::{
    EdgeRel, FindingLiveness, FindingStage, NodeKind, ServerEvent, Severity, ValueTier,
};
use safeguard_core::skills::{
    filter_skills_for_domains, list_skill_files, load_skills, normalize_domain, read_skill_body,
    read_skill_file,
};
use safeguard_core::text::truncate_utf8;
use safeguard_guard::{GuardEngine, GuardOutcome};
use safeguard_llm::{DynProvider, ToolDef};
use safeguard_storage::Storage;
use safeguard_storage::assets::BatchUpsertOptions;
use safeguard_storage::funnel::{
    FindingIntelPatch, FindingVerificationUpdate, NewCandidateFinding, NewEvolutionSignal,
};
use safeguard_storage::orchestration_ext::{SaveCustomTool, normalize_custom_tool_key};
use safeguard_storage::reports_evolution::{NewActionReport, NewEvolutionProposal};
use safeguard_storage::traffic::{CapturedTraffic, TrafficFilter};
use safeguard_verifier::{
    CandidateContext, Gate1Decision, VerificationDispatcher, evaluate_gate1, infer_finding_domain,
    initial_tier_from_severity, parse_and_validate_yaml_verifier,
};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use tokio::io::AsyncReadExt;
use tokio::sync::{Notify, broadcast, mpsc, watch};

use crate::mcp::McpClient;
use crate::probe::tcp_probe_host;
use crate::process::{ExecDropGuard, ExecLimits, ProcessSupervisor, wait_cancelled};
use crate::shell::ShellManager;
use crate::token_opt::{ReadToolCache, TokenEfficiencyStats, TokenOptConfig};
use crate::workspace::{list_dir, read_file as ws_read, task_workspace_root, write_file as ws_write};

const BASH_OUTPUT_CAP: usize = 32 * 1024;
const BASH_HARD_FLOOD_BYTES: usize = 4 * 1024 * 1024;
const WEBFETCH_BODY_CAP: usize = 32 * 1024;
const WEBFETCH_CAPTURE_CAP: usize = 2 * 1024 * 1024;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TodoItem {
    pub id: String,
    pub content: String,
    pub status: String,
}

#[derive(Debug, Clone, Default)]
pub struct RunCounters {
    pub facts_written: usize,
    pub assets_written: usize,
    pub findings_written: usize,
    pub intents_spawned: usize,
    pub probes_executed: usize,
    pub goal_met: bool,
    pub goal_met_reason: String,
}

#[derive(Debug, Clone)]
pub struct DelegateAgentReq {
    pub target_agent_key: String,
    pub caller_worker: String,
    pub task_prompt: String,
    pub extra_context: String,
    pub finding_ids: Vec<i64>,
    pub task_id: i64,
    pub owner_node_id: Option<i64>,
    pub parent_span_id: String,
    pub conversation_id: Option<i64>,
    pub live_steps: Option<Arc<Mutex<Vec<crate::runner::LiveConvStep>>>>,
    pub delegation_depth: u8,
    pub max_turns_override: Option<usize>,
    pub cancel_rx: watch::Receiver<bool>,
}

#[derive(Debug, Clone, Serialize)]
pub struct DelegateAgentOutcome {
    pub agent_key: String,
    pub agent_name: String,
    pub status: String,
    pub duration_ms: u64,
    pub tool_calls_count: usize,
    pub summary: String,
    pub tool_traces: Vec<crate::runner::ToolTraceEntry>,
}

pub trait EngineControl: Send + Sync {
    fn list_running_workers(&self, task_id: i64) -> Vec<(i64, String)>;
    fn steer_worker(&self, intent_id: i64, msg: String) -> bool;
    fn kill_worker(&self, intent_id: i64) -> bool;
    fn revive_task(&self, task_id: i64);
    fn dispatch_task(
        &self,
        title: String,
        goal: String,
        agent_key: String,
        asset_ids: Vec<i64>,
        collection_ids: Vec<i64>,
        max_workers: usize,
    ) -> Result<i64, String>;
    fn control_task_sync(&self, task_id: i64, action: String) -> Result<(), String>;
    fn continue_task_ctrl(
        &self,
        task_id: i64,
        instruction: Option<String>,
        max_workers: Option<usize>,
    ) -> BoxFuture<'_, Result<Value, String>>;
    fn provider_for_task_ctrl(&self, task_id: Option<i64>) -> Option<DynProvider>;
    fn delegate_agent_ctrl(
        &self,
        req: DelegateAgentReq,
    ) -> BoxFuture<'_, Result<DelegateAgentOutcome, String>>;
    fn provider_for_agent_ctrl(&self, agent_key: &str, task_id: Option<i64>) -> Option<DynProvider>;
}

pub struct ToolContext {
    pub storage: Arc<Storage>,
    pub guard: Arc<GuardEngine>,
    pub shells: Arc<ShellManager>,
    pub processes: Arc<ProcessSupervisor>,
    pub http_client: Client,
    pub task_id: i64,
    pub owner_node_id: Option<i64>,
    pub worker_name: String,
    pub data_dir: PathBuf,
    pub proxy_addr: Option<String>,
    pub ca_pem_path: Option<PathBuf>,
    pub skill_dir: PathBuf,
    pub todolist: Arc<Mutex<Vec<TodoItem>>>,
    pub planner_wake: Arc<Notify>,
    pub enrich_tx: Option<mpsc::Sender<Vec<i64>>>,
    pub events: Option<broadcast::Sender<ServerEvent>>,
    pub counters: Mutex<RunCounters>,
    pub retest_id: Option<i64>,
    pub engine_ctrl: Option<Arc<dyn EngineControl>>,
    pub read_cache: Option<Arc<ReadToolCache>>,
    pub token_opt: Option<Arc<TokenOptConfig>>,
    pub token_stats: Option<Arc<TokenEfficiencyStats>>,
    pub verifier: Option<Arc<VerificationDispatcher>>,
    pub conversation_id: Option<i64>,
    pub live_steps: Option<Arc<Mutex<Vec<crate::runner::LiveConvStep>>>>,
    pub delegation_depth: u8,
    pub agent_key: String,
    pub agent_name: String,
    pub parent_span_id: String,
    pub active_call_id: Mutex<String>,
    pub last_child_traces: Mutex<Vec<crate::runner::ToolTraceEntry>>,
    pub cancel_rx: watch::Receiver<bool>,
}

pub fn planner_tool_defs_with_mcp(storage: &Storage) -> Vec<ToolDef> {
    let mut defs = planner_tool_defs();
    append_mcp_tools(storage, &mut defs);
    defs
}

pub fn worker_tool_defs_with_mcp(storage: &Storage) -> Vec<ToolDef> {
    let mut defs = worker_tool_defs();
    append_mcp_tools(storage, &mut defs);
    append_custom_tools(storage, &mut defs);
    defs
}

fn append_custom_tools(storage: &Storage, defs: &mut Vec<ToolDef>) {
    if let Ok(tools) = storage.list_custom_tools() {
        for t in tools {
            if !t.enabled || crate::capabilities::is_placeholder_script_body(&t.script_body, &t.command_template) {
                continue;
            }
            let schema = serde_json::from_str(&t.params_schema_json)
                .unwrap_or_else(|_| json!({"type":"object","properties":{}}));
            let clean_key = normalize_custom_tool_key(&t.key);
            defs.push(ToolDef {
                name: format!("custom__{}", sanitize_mcp_part(&clean_key)),
                description: format!("[CustomTool:{}] {}", t.name, t.description),
                parameters: schema,
            });
        }
    }
}

fn append_mcp_tools(storage: &Storage, defs: &mut Vec<ToolDef>) {
    if let Ok(tools) = storage.list_mcp_tools(None) {
        for t in tools {
            let schema = serde_json::from_str(&t.schema_json)
                .unwrap_or_else(|_| json!({"type":"object","properties":{}}));
            defs.push(ToolDef {
                name: format!(
                    "mcp__{}__{}",
                    sanitize_mcp_part(&t.server_name),
                    sanitize_mcp_part(&t.name)
                ),
                description: format!("[MCP:{}] {}", t.server_name, t.description),
                parameters: schema,
            });
        }
    }
}

fn sanitize_mcp_part(s: &str) -> String {
    s.chars()
        .map(|c| {
            if c.is_ascii_alphanumeric() || c == '_' || c == '-' {
                c
            } else {
                '_'
            }
        })
        .collect()
}

pub fn planner_tool_defs() -> Vec<ToolDef> {
    vec![
        tool_def("graph_overview", "读取当前任务探索图态势、目标、意图、事实、提示与覆盖率。", json!({"type":"object","properties":{}})),
        tool_def("list_goals", "列出本任务全部目标节点及其状态。", json!({"type":"object","properties":{}})),
        tool_def("node_detail", "查看探索图指定节点 ID 的完整详情与 Payload。", json!({"type":"object","required":["id"],"properties":{"id":{"type":"integer"}}})),
        tool_def("expand_digest", "展开冷折叠 Digest 节点所覆盖的成员节点详情。", json!({"type":"object","required":["digest_id"],"properties":{"digest_id":{"type":"integer"}}})),
        tool_def("list_findings", "检索已确认或候选漏洞与战利品列表（支持按 task_id、severity、query 关键字或 proof_traffic_id 反查）。", json!({"type":"object","properties":{"task_id":{"type":"integer"},"severity":{"type":"string"},"query":{"type":"string","description":"关键字过滤（匹配标题/摘要/域名/明文 evidence 等，如组织名或 key 片段）"},"proof_traffic_id":{"type":"integer","description":"按录制流量 ID 反查关联的战果"},"limit":{"type":"integer"}}})),
        tool_def("list_untested_assets", "按攻击面价值优先排序列出本任务范围内尚未测试的资产。", json!({"type":"object","properties":{"limit":{"type":"integer"}}})),
        tool_def("query_assets", "按类型或关键词检索全局或任务资产库。", json!({"type":"object","properties":{"kind":{"type":"string"},"query":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("list_companies", "列出企业及其归属规则。", json!({"type":"object","properties":{}})),
        tool_def("add_company_scope", "为企业新增资产归属范围（自动重算归属）。", json!({"type":"object","required":["company_id","kind","value"],"properties":{"company_id":{"type":"integer"},"kind":{"type":"string"},"value":{"type":"string"}}})),
        tool_def("add_task_scope", "向本任务授权范围添加域名/IP/CIDR（自动关联已有匹配资产）。", json!({"type":"object","required":["kind","value"],"properties":{"kind":{"type":"string"},"value":{"type":"string"}}})),
        tool_def("spawn_intent", "派发一条探索意图到 frontier 队列（自动防重复派发同名开放意图；可选指派擅长该方向的专家 agent_key）。", json!({"type":"object","required":["summary"],"properties":{"summary":{"type":"string"},"priority":{"type":"integer"},"agent_key":{"type":"string","description":"可选：指派最擅长该子任务的执行 Agent key（如 worker / retester / 自定义专家），默认沿用任务绑定 Agent"},"asset_ids":{"type":"array","items":{"type":"integer"}},"parent_ids":{"type":"array","items":{"type":"integer"}}}})),
        tool_def("prove_goal", "标记指定目标（或全部开放目标）已达成并关联证据节点。", json!({"type":"object","required":["reason"],"properties":{"goal_id":{"type":"integer"},"evidence_node_ids":{"type":"array","items":{"type":"integer"}},"reason":{"type":"string"}}})),
        tool_def("list_running_workers", "查看当前正在运行的 Worker 与其意图 ID。", json!({"type":"object","properties":{}})),
        tool_def("steer_worker", "向运行中的指定意图 Worker 注入纠偏指令。", json!({"type":"object","required":["intent_id","message"],"properties":{"intent_id":{"type":"integer"},"message":{"type":"string"}}})),
        tool_def("kill_worker", "终止正在运行的指定意图 Worker。", json!({"type":"object","required":["intent_id"],"properties":{"intent_id":{"type":"integer"}}})),
        tool_def("search_worker_traces", "跨 Worker 检索执行轨迹关键字。", json!({"type":"object","required":["query"],"properties":{"query":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("get_worker_trace", "读取指定意图的 Worker 轨迹步骤。", json!({"type":"object","required":["intent_id"],"properties":{"intent_id":{"type":"integer"}}})),
        tool_def("report_finding", "在态势研判已确证漏洞时直接登记漏洞。", json!({"type":"object","required":["title","severity","summary"],"properties":{"title":{"type":"string"},"severity":{"type":"string","enum":["critical","high","medium","low","info"]},"vuln_type":{"type":"string"},"summary":{"type":"string"},"asset_id":{"type":"integer"},"evidence":{"type":"object"}}})),
        tool_def("todo_read", "读取 Planner 跨唤醒共享待办清单。", json!({"type":"object","properties":{}})),
        tool_def("todo_write", "更新 Planner 跨唤醒共享待办清单。", json!({"type":"object","required":["items"],"properties":{"items":{"type":"array","items":{"type":"object","required":["id","content","status"],"properties":{"id":{"type":"string"},"content":{"type":"string"},"status":{"type":"string"}}}}}})),
        tool_def("read_skill", "读取内置安全测试 Skill 指导手册（SKILL.md）。", json!({"type":"object","required":["name"],"properties":{"name":{"type":"string"}}})),
        tool_def("list_skill_files", "列出指定 Skill 目录下的附属参考文档与脚本文件。", json!({"type":"object","required":["name"],"properties":{"name":{"type":"string"}}})),
        tool_def("read_skill_file", "读取指定 Skill 目录内的附属文档或脚本（如 reference.md、scripts/harvest_static.py）。", json!({"type":"object","required":["name","path"],"properties":{"name":{"type":"string"},"path":{"type":"string"}}})),
        tool_def("shodan_host_lookup", "被动测绘查询指定 IP 的 Shodan 开放端口、服务指纹、组件及历史 CVE（不向目标发包）。", json!({"type":"object","required":["ip"],"properties":{"ip":{"type":"string"}}})),
        tool_def("lookup_secret_provenance", "按明文凭据/Key 片段一键反查关联漏洞以及本地录制流量中的具体 URL、仓库/文件路径与行号上下文（无需重新扫源站）。", json!({"type":"object","required":["secret"],"properties":{"secret":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("wayback_cdx", "只读查询 Wayback Machine (web.archive.org) CDX 历史快照索引，返回快照时间戳与原始归档读取 URL。", json!({"type":"object","required":["url_pattern"],"properties":{"url_pattern":{"type":"string"},"filter_status":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("compute_totp", "纯本地计算 RFC 6238 TOTP 动态验证码（支持 Base32 seed 或 otpauth:// URI），并校验种子位数，零网络请求。", json!({"type":"object","required":["seed"],"properties":{"seed":{"type":"string"},"timestamp_secs":{"type":"integer"},"period":{"type":"integer"},"digits":{"type":"integer"}}})),
    ]
}

pub fn worker_tool_defs() -> Vec<ToolDef> {
    vec![
        tool_def("Bash", "在受 Guard 管控和流量代理环境中执行 shell 命令（输出截断 32KiB；代理单响应上限约 16MB，禁止直接整包 curl 下载百 MB/GB 级镜像层或大归档，大文件需先 HEAD 查体积或 Range 分段探测）。", json!({"type":"object","required":["command"],"properties":{"command":{"type":"string"},"timeout_secs":{"type":"integer"}}})),
        tool_def("shell_open", "开启受控长连接交互式进程会话（如 ssh/nc/python -i，受 Guard 拦截）。", json!({"type":"object","required":["command"],"properties":{"command":{"type":"string"}}})),
        tool_def("shell_send", "向指定交互式 shell 会话发送输入行（受 Guard 拦截）。", json!({"type":"object","required":["session_id","text"],"properties":{"session_id":{"type":"string"},"text":{"type":"string"}}})),
        tool_def("shell_read", "读取交互式 shell 会话缓冲输出并查询存活状态。", json!({"type":"object","required":["session_id"],"properties":{"session_id":{"type":"string"},"wait_ms":{"type":"integer"}}})),
        tool_def("shell_close", "关闭指定交互式 shell 会话。", json!({"type":"object","required":["session_id"],"properties":{"session_id":{"type":"string"}}})),
        tool_def("web_fetch", "发起 HTTP/HTTPS 请求获取目标响应状态、头与正文（自动录流量并支持自定义请求头、offset/max_bytes 切片读取及官方验活域名免审）。", json!({"type":"object","required":["url"],"properties":{"url":{"type":"string"},"method":{"type":"string"},"headers":{"type":"object","description":"可选自定义 HTTP 请求头（如 Authorization、User-Agent、Accept、Range 等）"},"body":{"type":"string"},"offset":{"type":"integer","description":"可选响应正文起始字节偏移，默认 0"},"max_bytes":{"type":"integer","description":"可选单次返回响应正文最大字节数（1024-65536，默认 32768）"}}})),
        tool_def("js_harvest", "纯 Rust 并发静态测绘：抓取目标 HTML 与 JS Bundle，提取 API 路由、候选凭据（过 Gate 1 占位符过滤）与外部后端域名，零 Python 依赖。", json!({"type":"object","required":["url"],"properties":{"url":{"type":"string"},"max_files":{"type":"integer"}}})),
        tool_def("mpa_spider", "纯 Rust 同源有界并发爬虫：递归发现多页应用路径、状态码、标题与内联 API 路由。", json!({"type":"object","required":["url"],"properties":{"url":{"type":"string"},"max_pages":{"type":"integer"},"max_depth":{"type":"integer"}}})),
        tool_def("route_extract", "纯 Rust 路由与权限面解析：从 OpenAPI/Swagger JSON 或文本/URL 中提取端点列表与高/中/低风险分级。", json!({"type":"object","properties":{"url":{"type":"string"},"text":{"type":"string"}}})),
        tool_def("run_verifier", "调用纯 Rust + YAML 确定性验证与估值引擎（零 LLM 消耗）：可对指定 finding_id 或 ad-hoc secret/base_url 立即验活并查额度/权限，自动沉淀 proof_traffic_id。", json!({"type":"object","properties":{"finding_id":{"type":"integer"},"verifier_id":{"type":"string"},"secret":{"type":"string"},"base_url":{"type":"string"},"domain":{"type":"string"},"vuln_type":{"type":"string"}}})),
        tool_def("report_capability_gap", "向「进化方向雷达」结构化上报实战中遇到的能力缺口（缺验证器/缺工具/缺领域 Skill/新协议），帮助平台在环进化。", json!({"type":"object","required":["domain","title"],"properties":{"domain":{"type":"string","enum":["ai-llm","cloud-iam","web-api","data-infra","net-iot","general"]},"gap_kind":{"type":"string"},"title":{"type":"string"},"detail":{"type":"string"},"suggested_direction":{"type":"string"},"est_tokens_savable":{"type":"integer"}}})),
        tool_def("list_skills", "列出指定领域（或全部）可用的安全测试 Skill 列表。", json!({"type":"object","properties":{"domain":{"type":"string"}}})),
        tool_def("tcp_probe", "纯 Rust 异步并发端口探测与协议 Banner 识别，自动将开放端口写入资产库。", json!({"type":"object","required":["host","ports"],"properties":{"host":{"type":"string"},"ports":{"type":"array","items":{"type":"integer"}},"timeout_ms":{"type":"integer"}}})),
        tool_def("workspace_list", "列出当前任务沙箱工作区目录文件。", json!({"type":"object","properties":{"path":{"type":"string"}}})),
        tool_def("workspace_read", "读取当前任务工作区文件切片（最大 32KiB）。", json!({"type":"object","required":["path"],"properties":{"path":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"}}})),
        tool_def("workspace_write", "将 POC 脚本、字典或中间产物写入当前任务沙箱工作区。", json!({"type":"object","required":["path","content"],"properties":{"path":{"type":"string"},"content":{"type":"string"}}})),
        tool_def("traffic_search", "检索已录制代理流量（支持 host/method/status/FTS5 子串全文检索）。", json!({"type":"object","properties":{"host":{"type":"string"},"method":{"type":"string"},"status":{"type":"integer"},"query":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("traffic_get", "读取单条录制流量的请求/响应详情及 Blob Hash。", json!({"type":"object","required":["id"],"properties":{"id":{"type":"integer"}}})),
        tool_def("traffic_blob", "按 hash_hex 分段读取超大流量请求/响应正文（每次最多 8KiB）。", json!({"type":"object","required":["hash_hex"],"properties":{"hash_hex":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"}}})),
        tool_def("bind_finding_traffic", "将关键流量 ID 钉选绑定到漏洞，使其免疫配额清理。", json!({"type":"object","required":["finding_id","traffic_id"],"properties":{"finding_id":{"type":"integer"},"traffic_id":{"type":"integer"}}})),
        tool_def("insert_assets", "批量写入新资产并触发后台异步补全（DNS/HTTP/MMH3）。", json!({"type":"object","required":["assets"],"properties":{"assets":{"type":"array","items":{"type":"object","required":["kind"],"properties":{"kind":{"type":"string","enum":["root_domain","subdomain","ip","service","endpoint","app"],"description":"资产类型枚举：root_domain / subdomain / ip / service / endpoint / app"},"host":{"type":"string"},"ip":{"type":"string"},"port":{"type":"integer"},"proto_or_method":{"type":"string"},"path":{"type":"string"},"status_code":{"type":"integer"},"title":{"type":"string"}}}}}})),
        tool_def("record_fact", "向探索图记录经工具验证的事实或观察。", json!({"type":"object","required":["summary"],"properties":{"summary":{"type":"string"},"detail":{"type":"string"},"asset_ids":{"type":"array","items":{"type":"integer"}}}})),
        tool_def("report_finding", "向探索图与漏洞库上报已确认漏洞（同任务同资产自动去重）。", json!({"type":"object","required":["title","severity","summary"],"properties":{"title":{"type":"string"},"severity":{"type":"string","enum":["critical","high","medium","low","info"]},"vuln_type":{"type":"string"},"summary":{"type":"string"},"asset_id":{"type":"integer"},"evidence":{"type":"object"}}})),
        tool_def("search_worker_traces", "检索同任务其他 Worker 执行轨迹关键字（自动排除当前意图）。", json!({"type":"object","required":["query"],"properties":{"query":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("get_worker_trace", "读取指定意图的完整 Worker 执行轨迹。", json!({"type":"object","required":["intent_id"],"properties":{"intent_id":{"type":"integer"}}})),
        tool_def("read_skill", "读取内置安全测试 Skill 指导手册（SKILL.md）。", json!({"type":"object","required":["name"],"properties":{"name":{"type":"string"}}})),
        tool_def("list_skill_files", "列出指定 Skill 目录下的附属参考文档与脚本文件。", json!({"type":"object","required":["name"],"properties":{"name":{"type":"string"}}})),
        tool_def("read_skill_file", "读取指定 Skill 目录内的附属文档或脚本（如 reference.md、scripts/harvest_static.py）。", json!({"type":"object","required":["name","path"],"properties":{"name":{"type":"string"},"path":{"type":"string"}}})),
        tool_def("shodan_host_lookup", "被动测绘查询指定 IP 的 Shodan 开放端口、服务指纹、组件及历史 CVE（不向目标发包）。", json!({"type":"object","required":["ip"],"properties":{"ip":{"type":"string"}}})),
        tool_def("lookup_secret_provenance", "按明文凭据/Key 片段一键反查关联漏洞以及本地录制流量中的具体 URL、仓库/文件路径与行号上下文（无需重新扫源站）。", json!({"type":"object","required":["secret"],"properties":{"secret":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("wayback_cdx", "只读查询 Wayback Machine (web.archive.org) CDX 历史快照索引，返回快照时间戳与原始归档读取 URL。", json!({"type":"object","required":["url_pattern"],"properties":{"url_pattern":{"type":"string"},"filter_status":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("compute_totp", "纯本地计算 RFC 6238 TOTP 动态验证码（支持 Base32 seed 或 otpauth:// URI），并校验种子位数，零网络请求。", json!({"type":"object","required":["seed"],"properties":{"seed":{"type":"string"},"timestamp_secs":{"type":"integer"},"period":{"type":"integer"},"digits":{"type":"integer"}}})),
    ]
}

pub fn main_agent_tool_defs() -> Vec<ToolDef> {
    vec![
        tool_def("graph_overview", "读取当前任务探索图态势与发现。", json!({"type":"object","properties":{}})),
        tool_def("node_detail", "查看探索图指定节点完整详情。", json!({"type":"object","required":["id"],"properties":{"id":{"type":"integer"}}})),
        tool_def("list_goals", "列出本任务目标节点。", json!({"type":"object","properties":{}})),
        tool_def("list_findings", "检索已确认或候选漏洞与战利品列表（支持按 task_id、severity、query 关键字或 proof_traffic_id 反查）。", json!({"type":"object","properties":{"task_id":{"type":"integer"},"severity":{"type":"string"},"query":{"type":"string","description":"关键字过滤（匹配标题/摘要/域名/明文 evidence 等，如组织名或 key 片段）"},"proof_traffic_id":{"type":"integer","description":"按录制流量 ID 反查关联的战果"},"limit":{"type":"integer"}}})),
        tool_def("query_assets", "查询任务关联或全局资产。", json!({"type":"object","properties":{"kind":{"type":"string"},"query":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("set_goals", "向任务补充新的测试目标并唤醒 Planner/复活终态任务。", json!({"type":"object","required":["goals"],"properties":{"goals":{"type":"array","items":{"type":"string"}}}})),
        tool_def("set_constraints", "向任务新增运行约束（allow/deny）。", json!({"type":"object","required":["kind","text"],"properties":{"kind":{"type":"string","enum":["allow","deny"]},"text":{"type":"string"}}})),
        tool_def("add_hint", "向探索图注入人工战略提示，并立即唤醒 Planner。", json!({"type":"object","required":["text"],"properties":{"text":{"type":"string"}}})),
        tool_def("traffic_search", "检索已录制代理流量。", json!({"type":"object","properties":{"host":{"type":"string"},"query":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("traffic_get", "读取单条录制流量详情。", json!({"type":"object","required":["id"],"properties":{"id":{"type":"integer"}}})),
        tool_def("lookup_secret_provenance", "按明文凭据/Key 片段一键反查关联战果与录制流量出处（含仓路径与行号）。", json!({"type":"object","required":["secret"],"properties":{"secret":{"type":"string"},"limit":{"type":"integer"}}})),
        tool_def("read_skill", "读取内置 Skill。", json!({"type":"object","required":["name"],"properties":{"name":{"type":"string"}}})),
        tool_def("list_skill_files", "列出指定 Skill 目录下的附属文件。", json!({"type":"object","required":["name"],"properties":{"name":{"type":"string"}}})),
        tool_def("read_skill_file", "读取指定 Skill 目录内的附属文档或脚本。", json!({"type":"object","required":["name","path"],"properties":{"name":{"type":"string"},"path":{"type":"string"}}})),
    ]
}

fn tool_def(name: &str, description: &str, parameters: Value) -> ToolDef {
    ToolDef {
        name: name.to_string(),
        description: description.to_string(),
        parameters,
    }
}

fn is_read_cacheable_tool(name: &str, _input: &Value) -> bool {
    // Do NOT cache `web_fetch` so multi-step pentest verification (GET -> exploit -> GET) never reads stale state.
    matches!(
        name,
        "query_assets"
            | "list_findings"
            | "get_finding"
            | "list_untested_assets"
            | "traffic_search"
            | "lookup_secret_provenance"
            | "wayback_cdx"
            | "compute_totp"
            | "list_scripts"
            | "list_goals"
    )
}

fn is_mutating_tool(name: &str) -> bool {
    matches!(
        name,
        "insert_assets"
            | "record_fact"
            | "report_finding"
            | "save_reusable_script"
            | "update_asset_triage"
            | "prove_goal"
            | "spawn_intent"
            | "add_task_scope"
            | "add_company_scope"
            | "set_goals"
            | "retest_finding"
            | "update_finding_intel"
            | "sync_task_briefing"
            | "generate_action_report"
            | "delegate_agent"
            | "delegate_parallel"
    )
}

fn read_sig(name: &str, input: &Value) -> u64 {
    use std::hash::{Hash, Hasher};
    let mut h = std::collections::hash_map::DefaultHasher::new();
    name.hash(&mut h);
    input.to_string().hash(&mut h);
    h.finish()
}

pub async fn execute_tool(ctx: &ToolContext, name: &str, input: &Value) -> (String, bool) {
    let outcome = ctx
        .guard
        .check_tool_call(Some(ctx.task_id), &ctx.worker_name, name, input)
        .await;
    if let GuardOutcome::Deny { model_message, .. } = outcome {
        return (model_message, true);
    }

    let dedup_enabled = ctx
        .token_opt
        .as_ref()
        .is_none_or(|c| c.tool_dedup_enabled());
    let cache_sig = if dedup_enabled && ctx.read_cache.is_some() && is_read_cacheable_tool(name, input)
    {
        let sig = read_sig(name, input);
        if let Some(cache) = &ctx.read_cache
            && let Some((cached_out, cached_err)) =
                cache.get(ctx.task_id, sig, Duration::from_secs(90))
        {
            if let Some(st) = &ctx.token_stats {
                st.inc_tool_dedup();
            }
            ctx.guard.record_post_tool(name, &cached_out, cached_err);
            return (cached_out, cached_err);
        }
        Some(sig)
    } else {
        None
    };

    let (output, is_err) = match name {
        "Bash" => exec_bash(ctx, input).await,
        "shell_open" => exec_shell_open(ctx, input).await,
        "shell_send" => exec_shell_send(ctx, input).await,
        "shell_read" => exec_shell_read(ctx, input).await,
        "shell_close" => exec_shell_close(ctx, input).await,
        "web_fetch" => exec_web_fetch(ctx, input).await,
        "js_harvest" => crate::native_recon::exec_js_harvest(ctx, input).await,
        "mpa_spider" => crate::native_recon::exec_mpa_spider(ctx, input).await,
        "route_extract" => crate::native_recon::exec_route_extract(ctx, input).await,
        "run_verifier" => exec_run_verifier(ctx, input).await,
        "report_capability_gap" => exec_report_capability_gap(ctx, input),
        "list_skills" => exec_list_skills(ctx, input),
        "tcp_probe" => exec_tcp_probe(ctx, input).await,
        "workspace_list" => exec_ws_list(ctx, input).await,
        "workspace_read" => exec_ws_read(ctx, input).await,
        "workspace_write" => exec_ws_write(ctx, input).await,
        "traffic_search" => exec_traffic_search(ctx, input),
        "traffic_get" => exec_traffic_get(ctx, input),
        "traffic_blob" => exec_traffic_blob(ctx, input),
        "bind_finding_traffic" => exec_bind_finding_traffic(ctx, input),
        "graph_overview" => exec_graph_overview(ctx),
        "list_goals" => exec_list_goals(ctx),
        "node_detail" => exec_node_detail(ctx, input),
        "expand_digest" => exec_expand_digest(ctx, input),
        "list_findings" => exec_list_findings(ctx, input),
        "get_finding" => exec_get_finding(ctx, input),
        "list_untested_assets" => exec_list_untested(ctx, input),
        "query_assets" => exec_query_assets(ctx, input),
        "list_companies" => exec_list_companies(ctx),
        "add_company_scope" => exec_add_company_scope(ctx, input),
        "add_task_scope" => exec_add_task_scope(ctx, input),
        "spawn_intent" => exec_spawn_intent(ctx, input),
        "prove_goal" => exec_prove_goal(ctx, input),
        "list_running_workers" => exec_list_running_workers(ctx),
        "steer_worker" => exec_steer_worker(ctx, input),
        "kill_worker" => exec_kill_worker(ctx, input),
        "set_goals" => exec_set_goals(ctx, input),
        "set_constraints" => exec_set_constraints(ctx, input),
        "todo_read" => exec_todo_read(ctx),
        "todo_write" => exec_todo_write(ctx, input),
        "insert_assets" => exec_insert_assets(ctx, input),
        "record_fact" => exec_record_fact(ctx, input),
        "report_finding" => exec_report_finding(ctx, input),
        "search_worker_traces" => exec_search_traces(ctx, input),
        "get_worker_trace" => exec_get_trace(ctx, input),
        "add_hint" => exec_add_hint(ctx, input),
        "read_skill" => exec_read_skill(ctx, input),
        "list_skill_files" => exec_list_skill_files(ctx, input),
        "read_skill_file" => exec_read_skill_file(ctx, input),
        "shodan_host_lookup" => exec_shodan_host_lookup(ctx, input).await,
        "lookup_secret_provenance" => exec_lookup_secret_provenance(ctx, input),
        "wayback_cdx" => exec_wayback_cdx(ctx, input).await,
        "compute_totp" => exec_compute_totp(input),
        "submit_retest_verdict" => exec_submit_retest(ctx, input),
        "list_tasks" => exec_list_tasks(ctx, input),
        "dispatch_task" => exec_dispatch_task(ctx, input),
        "continue_task" => exec_continue_task(ctx, input).await,
        "control_task" => exec_control_task(ctx, input),
        "retest_finding" => exec_retest_finding(ctx, input).await,
        "list_agents" => exec_list_agents(ctx),
        "delegate_agent" => exec_delegate_agent(ctx, input).await,
        "delegate_parallel" => exec_delegate_parallel(ctx, input).await,
        "list_scripts" => exec_list_scripts(ctx, input),
        "save_reusable_script" => exec_save_reusable_script(ctx, input),
        "save_skill" => exec_save_skill(ctx, input),
        "update_asset_triage" => exec_update_asset_triage(ctx, input),
        "list_reports" => exec_list_reports(ctx, input),
        "generate_action_report" => exec_generate_action_report(ctx, input).await,
        "update_finding_intel" => exec_update_finding_intel(ctx, input),
        "sync_task_briefing" => exec_sync_task_briefing(ctx, input).await,
        "analyze_evolution" => exec_analyze_evolution(ctx, input).await,
        "propose_evolution" => exec_propose_evolution(ctx, input),
        other if other.starts_with("mcp__") => exec_mcp_tool(ctx, other, input).await,
        other if other.starts_with("custom__") => exec_custom_tool(ctx, &other["custom__".len()..], input).await,
        other => (format!("unknown tool: {other}"), true),
    };

    if let Some(cache) = &ctx.read_cache {
        if let Some(sig) = cache_sig
            && !is_err
        {
            cache.insert(ctx.task_id, sig, output.clone(), false);
        }
        if is_mutating_tool(name) && !is_err {
            cache.invalidate_task(ctx.task_id);
        }
    }

    ctx.guard.record_post_tool(name, &output, is_err);
    (output, is_err)
}

async fn exec_bash(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(cmd) = input.get("command").and_then(|v| v.as_str()) else {
        return ("missing command parameter".into(), true);
    };
    let timeout_secs = input
        .get("timeout_secs")
        .and_then(|v| v.as_u64())
        .unwrap_or(120)
        .clamp(1, 600);
    if let Ok(mut c) = ctx.counters.lock() {
        c.probes_executed += 1;
    }
    run_shell_cmd(ctx, cmd, timeout_secs, &[]).await
}

#[derive(Default)]
struct StreamCapture {
    buf: Vec<u8>,
    truncated: bool,
}

fn spawn_bounded_pipe_reader<R: tokio::io::AsyncRead + Unpin + Send + 'static>(
    mut reader: R,
    cap: Arc<Mutex<StreamCapture>>,
    total_emitted: Arc<AtomicUsize>,
    flood_notify: Arc<Notify>,
    readers_tx: watch::Sender<usize>,
) -> tokio::task::JoinHandle<()> {
    tokio::spawn(async move {
        let mut chunk = [0u8; 8192];
        loop {
            match reader.read(&mut chunk).await {
                Ok(0) | Err(_) => break,
                Ok(n) => {
                    {
                        let mut g = cap.lock().expect("stream cap lock");
                        if g.buf.len() < BASH_OUTPUT_CAP {
                            let take = (BASH_OUTPUT_CAP - g.buf.len()).min(n);
                            g.buf.extend_from_slice(&chunk[..take]);
                            if take < n {
                                g.truncated = true;
                            }
                        } else {
                            g.truncated = true;
                        }
                    }
                    let prev = total_emitted.fetch_add(n, Ordering::Relaxed);
                    if prev.saturating_add(n) > BASH_HARD_FLOOD_BYTES {
                        flood_notify.notify_one();
                        break;
                    }
                }
            }
        }
        readers_tx.send_modify(|cnt| *cnt = cnt.saturating_sub(1));
    })
}

async fn wait_readers_done(rx: &mut watch::Receiver<usize>, timeout: Duration) {
    let _ = tokio::time::timeout(timeout, rx.wait_for(|&n| n == 0)).await;
}

fn collect_combined_output(
    out_cap: &Mutex<StreamCapture>,
    err_cap: &Mutex<StreamCapture>,
) -> String {
    let (out_bytes, out_trunc) = {
        let g = out_cap.lock().expect("stdout cap lock");
        (g.buf.clone(), g.truncated)
    };
    let (err_bytes, err_trunc) = {
        let g = err_cap.lock().expect("stderr cap lock");
        (g.buf.clone(), g.truncated)
    };
    let mut combined = String::from_utf8_lossy(&out_bytes).into_owned();
    if !err_bytes.is_empty() {
        if !combined.is_empty() {
            combined.push('\n');
        }
        combined.push_str(&String::from_utf8_lossy(&err_bytes));
    }
    let truncated = out_trunc || err_trunc || combined.len() > BASH_OUTPUT_CAP;
    if combined.len() > BASH_OUTPUT_CAP {
        combined = truncate_utf8(&combined, BASH_OUTPUT_CAP).to_string();
    }
    if truncated {
        combined.push_str("\n...[output truncated]");
    }
    combined
}

async fn run_shell_cmd(
    ctx: &ToolContext,
    cmd: &str,
    timeout_secs: u64,
    extra_envs: &[(String, String)],
) -> (String, bool) {
    let ws_root = task_workspace_root(&ctx.data_dir, ctx.task_id);
    if let Err(e) = std::fs::create_dir_all(&ws_root) {
        return (format!("create workspace failed: {e}"), true);
    }

    let scope = if let Some(rid) = ctx.retest_id {
        format!("retest-{rid}")
    } else if let Some(iid) = ctx.owner_node_id {
        format!("intent-{iid}")
    } else {
        format!("worker-{}", ctx.worker_name)
    };
    let mut command = crate::process::build_sandboxed_shell_command_scoped(
        cmd,
        &ws_root,
        Some(&scope),
        Some(&ctx.data_dir),
        ctx.proxy_addr.as_deref(),
        ctx.ca_pem_path.as_deref(),
        extra_envs,
    );
    command
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .kill_on_drop(true);

    let (mut child, exec_handle) = match ctx.processes.spawn_managed(
        &mut command,
        ctx.task_id,
        ctx.owner_node_id,
        false,
        ExecLimits::for_command(),
    ) {
        Ok(pair) => pair,
        Err(e) => return (format!("spawn bash failed: {e}"), true),
    };

    let guard = ExecDropGuard::new(ctx.processes.clone(), exec_handle);
    let stdout = child.stdout.take();
    let stderr = child.stderr.take();

    let out_cap = Arc::new(Mutex::new(StreamCapture::default()));
    let err_cap = Arc::new(Mutex::new(StreamCapture::default()));
    let total_emitted = Arc::new(AtomicUsize::new(0));
    let flood_notify = Arc::new(Notify::new());
    let initial_readers = usize::from(stdout.is_some()) + usize::from(stderr.is_some());
    let (readers_tx, mut readers_rx) = watch::channel(initial_readers);

    let out_task = stdout.map(|s| {
        spawn_bounded_pipe_reader(
            s,
            out_cap.clone(),
            total_emitted.clone(),
            flood_notify.clone(),
            readers_tx.clone(),
        )
    });
    let err_task = stderr.map(|s| {
        spawn_bounded_pipe_reader(
            s,
            err_cap.clone(),
            total_emitted,
            flood_notify.clone(),
            readers_tx,
        )
    });

    let mut cancel_rx = ctx.cancel_rx.clone();
    enum Outcome {
        Exited(std::io::Result<std::process::ExitStatus>),
        TimedOut,
        Cancelled,
        OutputFlood,
    }

    let outcome = tokio::select! {
        res = child.wait() => Outcome::Exited(res),
        _ = tokio::time::sleep(Duration::from_secs(timeout_secs)) => Outcome::TimedOut,
        _ = wait_cancelled(&mut cancel_rx) => Outcome::Cancelled,
        _ = flood_notify.notified() => Outcome::OutputFlood,
    };

    match outcome {
        Outcome::Exited(Ok(status)) => {
            wait_readers_done(&mut readers_rx, Duration::from_millis(80)).await;
            let escaped = guard.reap_now(false, true).await;
            wait_readers_done(&mut readers_rx, Duration::from_millis(200)).await;
            if let Some(t) = out_task {
                t.abort();
            }
            if let Some(t) = err_task {
                t.abort();
            }
            let mut combined = collect_combined_output(&out_cap, &err_cap);
            let ok = status.success();
            if combined.is_empty() {
                combined = format!("exit={}", status.code().unwrap_or(-1));
            }
            if escaped > 0 {
                combined.push_str(&format!(
                    "\n[Safeguard] 已自动回收 {escaped} 个脱离前台的残留子进程"
                ));
            }
            (combined, !ok)
        }
        Outcome::Exited(Err(e)) => {
            let _ = guard.reap_now(false, false).await;
            if let Some(t) = out_task {
                t.abort();
            }
            if let Some(t) = err_task {
                t.abort();
            }
            (format!("wait bash failed: {e}"), true)
        }
        Outcome::TimedOut => {
            let _ = guard.reap_now(true, false).await;
            let _ = tokio::time::timeout(Duration::from_millis(500), child.wait()).await;
            wait_readers_done(&mut readers_rx, Duration::from_millis(150)).await;
            if let Some(t) = out_task {
                t.abort();
            }
            if let Some(t) = err_task {
                t.abort();
            }
            let partial = collect_combined_output(&out_cap, &err_cap);
            let msg = if partial.is_empty() {
                format!("command timed out after {timeout_secs}s (process tree reaped)")
            } else {
                format!("command timed out after {timeout_secs}s (process tree reaped)\n{partial}")
            };
            (msg, true)
        }
        Outcome::Cancelled => {
            let _ = guard.reap_now(true, false).await;
            let _ = tokio::time::timeout(Duration::from_millis(500), child.wait()).await;
            if let Some(t) = out_task {
                t.abort();
            }
            if let Some(t) = err_task {
                t.abort();
            }
            (
                "command cancelled (task paused/stopped; process tree reaped)".into(),
                true,
            )
        }
        Outcome::OutputFlood => {
            ctx.processes.record_output_flood();
            let _ = guard.reap_now(false, false).await;
            let _ = tokio::time::timeout(Duration::from_millis(500), child.wait()).await;
            wait_readers_done(&mut readers_rx, Duration::from_millis(100)).await;
            if let Some(t) = out_task {
                t.abort();
            }
            if let Some(t) = err_task {
                t.abort();
            }
            let mut partial = collect_combined_output(&out_cap, &err_cap);
            partial.push_str("\n...[output flood >4MiB terminated and process tree reaped]");
            (partial, true)
        }
    }
}

async fn exec_shell_open(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(cmd) = input.get("command").and_then(|v| v.as_str()) else {
        return ("missing command".into(), true);
    };
    let ws_root = task_workspace_root(&ctx.data_dir, ctx.task_id);
    match ctx
        .shells
        .open(
            ctx.task_id,
            ctx.owner_node_id,
            cmd,
            &ws_root,
            Some(&ctx.data_dir),
            ctx.proxy_addr.as_deref(),
            ctx.ca_pem_path.as_deref(),
        )
        .await
    {
        Ok(sid) => (json!({"session_id": sid, "alive": true}).to_string(), false),
        Err(e) => (e, true),
    }
}

async fn exec_shell_send(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(sid) = input.get("session_id").and_then(|v| v.as_str()) else {
        return ("missing session_id".into(), true);
    };
    let Some(text) = input.get("text").and_then(|v| v.as_str()) else {
        return ("missing text".into(), true);
    };
    match ctx.shells.send(ctx.task_id, sid, text).await {
        Ok(()) => (json!({"ok": true}).to_string(), false),
        Err(e) => (e, true),
    }
}

async fn exec_shell_read(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(sid) = input.get("session_id").and_then(|v| v.as_str()) else {
        return ("missing session_id".into(), true);
    };
    let wait_ms = input.get("wait_ms").and_then(|v| v.as_u64()).unwrap_or(200);
    match ctx.shells.read(ctx.task_id, sid, wait_ms).await {
        Ok((output, alive)) => (json!({"output": output, "alive": alive}).to_string(), false),
        Err(e) => (e, true),
    }
}

async fn exec_shell_close(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(sid) = input.get("session_id").and_then(|v| v.as_str()) else {
        return ("missing session_id".into(), true);
    };
    match ctx.shells.close(ctx.task_id, sid).await {
        Ok(()) => (json!({"closed": true}).to_string(), false),
        Err(e) => (e, true),
    }
}

pub(crate) fn is_non_public_ip(ip: std::net::IpAddr) -> bool {
    match ip {
        std::net::IpAddr::V4(v4) => {
            let oct = v4.octets();
            v4.is_loopback()
                || v4.is_private()
                || v4.is_link_local()
                || v4.is_unspecified()
                || v4.is_broadcast()
                || v4.is_multicast()
                || v4.is_documentation()
                || oct[0] == 0
                || (oct[0] == 100 && (oct[1] & 0b1100_0000) == 64)
        }
        std::net::IpAddr::V6(v6) => {
            if let Some(v4) = v6.to_ipv4_mapped() {
                return is_non_public_ip(std::net::IpAddr::V4(v4));
            }
            let seg0 = v6.segments()[0];
            v6.is_loopback()
                || v6.is_unspecified()
                || v6.is_multicast()
                || ((seg0 & 0xfe00) == 0xfc00)
                || ((seg0 & 0xffc0) == 0xfe80)
        }
    }
}

pub(crate) fn is_known_credential_verify_host(host: &str) -> bool {
    const KNOWN_VERIFY_DOMAINS: &[&str] = &[
        "amazonaws.com",
        "openai.azure.com",
        "cognitiveservices.azure.com",
        "googleapis.com",
        "azure.com",
        "microsoftonline.com",
        "anthropic.com",
        "openai.com",
        "openrouter.ai",
        "github.com",
        "gitlab.com",
        "huggingface.co",
        "deepseek.com",
        "groq.com",
        "mistral.ai",
        "cohere.ai",
        "cohere.com",
        "stripe.com",
        "slack.com",
        "twilio.com",
        "sendgrid.com",
        "cloudflare.com",
        "firebaseio.com",
        "firebasedatabase.app",
    ];
    let h = host.trim().trim_end_matches('.').to_ascii_lowercase();
    if h.is_empty() {
        return false;
    }
    KNOWN_VERIFY_DOMAINS.iter().any(|d| {
        h == *d
            || (h.len() > d.len()
                && h.ends_with(d)
                && h.as_bytes()[h.len() - d.len() - 1] == b'.')
    })
}

fn retest_host_exempt_from_task_scope(
    ctx: &ToolContext,
    host: &str,
    resolved_ips: &[std::net::IpAddr],
) -> bool {
    let Some(retest_id) = ctx.retest_id else {
        return false;
    };
    if resolved_ips.is_empty() || resolved_ips.iter().any(|ip| is_non_public_ip(*ip)) {
        return false;
    }
    if is_known_credential_verify_host(host) {
        return true;
    }
    let host_lower = host.trim().trim_end_matches('.').to_ascii_lowercase();
    if host_lower.len() < 4 {
        return false;
    }
    let Ok(Some(finding)) = ctx.storage.get_finding_by_retest_id(retest_id) else {
        return false;
    };
    finding.title.to_ascii_lowercase().contains(&host_lower)
        || finding.summary.to_ascii_lowercase().contains(&host_lower)
        || finding
            .evidence
            .to_string()
            .to_ascii_lowercase()
            .contains(&host_lower)
}

fn readonly_verify_or_archive_exempt_from_task_scope(
    method: &reqwest::Method,
    host: &str,
    resolved_ips: &[std::net::IpAddr],
) -> bool {
    if !matches!(*method, reqwest::Method::GET | reqwest::Method::HEAD) {
        return false;
    }
    if resolved_ips.is_empty() || resolved_ips.iter().any(|ip| is_non_public_ip(*ip)) {
        return false;
    }
    let host_lower = host.trim().trim_end_matches('.').to_ascii_lowercase();
    is_known_credential_verify_host(&host_lower)
        || host_lower == "archive.org"
        || host_lower == "web.archive.org"
}

async fn validate_web_target_with_method(
    ctx: &ToolContext,
    raw_url: &str,
    method: &reqwest::Method,
) -> Result<reqwest::Url, String> {
    let parsed = reqwest::Url::parse(raw_url.trim()).map_err(|e| format!("invalid url: {e}"))?;
    if !matches!(parsed.scheme(), "http" | "https") {
        return Err(format!("unsupported url scheme: {}", parsed.scheme()));
    }
    let host = parsed
        .host_str()
        .ok_or_else(|| "url missing host".to_string())?;
    let port = parsed.port_or_known_default().unwrap_or(80);
    let mut resolved_ips = Vec::new();
    if let Some(ip) = safeguard_core::scope::parse_ip_flexible(host) {
        resolved_ips.push(ip);
    } else if let Ok(Ok(addrs)) =
        tokio::time::timeout(Duration::from_secs(3), tokio::net::lookup_host((host, port))).await
    {
        for a in addrs {
            resolved_ips.push(a.ip());
        }
    }
    if let Some(hit) = ctx
        .storage
        .blacklist_index()
        .check_host_and_ips(host, &resolved_ips, Some(parsed.as_str()))
    {
        return Err(format!(
            "Blocked by Safeguard Asset Blacklist ({}): {}",
            hit.name, hit.pattern
        ));
    }
    if ctx.task_id > 0
        && let Ok(scope_idx) = ctx.storage.build_task_scope_index(ctx.task_id)
        && !scope_idx.is_allowed(host, &resolved_ips)
        && !retest_host_exempt_from_task_scope(ctx, host, &resolved_ips)
        && !readonly_verify_or_archive_exempt_from_task_scope(method, host, &resolved_ips)
    {
        return Err(format!(
            "url host '{host}' is outside authorized task scope (task #{})",
            ctx.task_id
        ));
    }
    Ok(parsed)
}

static SOFTBRIDGE_NEXT_MS: AtomicU64 = AtomicU64::new(0);

async fn pace_softbridge_if_needed(host: &str) {
    let low = host.trim().to_ascii_lowercase();
    if low != "r.jina.ai" && low != "lite.duckduckgo.com" {
        return;
    }
    const MIN_INTERVAL_MS: u64 = 3_100;
    const MAX_WAIT_MS: u64 = 12_000;
    let now_ms = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis() as u64;
    let wait_ms = loop {
        let prev = SOFTBRIDGE_NEXT_MS.load(Ordering::SeqCst);
        let base = prev.max(now_ms);
        let wait = base.saturating_sub(now_ms).min(MAX_WAIT_MS);
        let next = base + MIN_INTERVAL_MS;
        if SOFTBRIDGE_NEXT_MS
            .compare_exchange(prev, next, Ordering::SeqCst, Ordering::SeqCst)
            .is_ok()
        {
            break wait;
        }
    };
    if wait_ms > 0 {
        tokio::time::sleep(Duration::from_millis(wait_ms)).await;
    }
}

fn parse_custom_webfetch_headers(
    input: &Value,
) -> Result<Vec<(reqwest::header::HeaderName, reqwest::header::HeaderValue)>, String> {
    let mut out = Vec::new();
    let Some(obj) = input.get("headers").and_then(|v| v.as_object()) else {
        return Ok(out);
    };
    for (k, v) in obj {
        let key_trimmed = k.trim();
        let val_str = v.as_str().unwrap_or("").trim();
        if key_trimmed.contains('\r')
            || key_trimmed.contains('\n')
            || val_str.contains('\r')
            || val_str.contains('\n')
        {
            return Err(format!("invalid header CRLF in '{key_trimmed}'"));
        }
        let low = key_trimmed.to_ascii_lowercase();
        if matches!(
            low.as_str(),
            "host" | "content-length" | "transfer-encoding" | "connection" | "upgrade" | "keep-alive"
        ) || low.starts_with("proxy-")
        {
            return Err(format!("forbidden HTTP header override: '{key_trimmed}'"));
        }
        let hname = reqwest::header::HeaderName::from_bytes(key_trimmed.as_bytes())
            .map_err(|e| format!("invalid header name '{key_trimmed}': {e}"))?;
        let hval = reqwest::header::HeaderValue::from_str(val_str)
            .map_err(|e| format!("invalid header value for '{key_trimmed}': {e}"))?;
        out.push((hname, hval));
    }
    Ok(out)
}

fn is_sensitive_redirect_header(name: &reqwest::header::HeaderName) -> bool {
    let low = name.as_str().to_ascii_lowercase();
    low == "authorization"
        || low == "cookie"
        || low == "proxy-authorization"
        || low.contains("api-key")
        || low.contains("x-api-key")
}

async fn exec_web_fetch(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(url) = input.get("url").and_then(|v| v.as_str()) else {
        return ("missing url".into(), true);
    };
    let method_str = input
        .get("method")
        .and_then(|v| v.as_str())
        .unwrap_or("GET")
        .to_ascii_uppercase();
    let method = reqwest::Method::from_bytes(method_str.as_bytes()).unwrap_or(reqwest::Method::GET);
    let custom_headers = match parse_custom_webfetch_headers(input) {
        Ok(h) => h,
        Err(msg) => return (msg, true),
    };
    let offset = input.get("offset").and_then(|v| v.as_u64()).unwrap_or(0) as usize;
    let max_bytes = input
        .get("max_bytes")
        .and_then(|v| v.as_u64())
        .unwrap_or(WEBFETCH_BODY_CAP as u64)
        .clamp(1024, 65_536) as usize;

    let mut cur_url = match validate_web_target_with_method(ctx, url, &method).await {
        Ok(u) => u,
        Err(msg) => return (msg, true),
    };
    let orig_host = cur_url.host_str().map(str::to_ascii_lowercase);
    if let Ok(mut c) = ctx.counters.lock() {
        c.probes_executed += 1;
    }

    let req_body = input
        .get("body")
        .and_then(|v| v.as_str())
        .map(str::to_string);

    // Manually follow up to 5 redirects, validating every hop against Blacklist & TaskScope.
    let mut cur_method = method;
    let mut cur_body = req_body;
    let mut cross_origin_redirected = false;
    for hop in 0..=5 {
        if let Some(host) = cur_url.host_str() {
            pace_softbridge_if_needed(host).await;
        }
        let build_req = |m: &reqwest::Method, u: &reqwest::Url, b: Option<&String>| {
            let mut rb = ctx.http_client.request(m.clone(), u.clone());
            for (hn, hv) in &custom_headers {
                if cross_origin_redirected && is_sensitive_redirect_header(hn) {
                    continue;
                }
                rb = rb.header(hn, hv);
            }
            if let Some(body_s) = b {
                rb = rb.body(body_s.clone());
            }
            rb
        };

        let mut resp = match build_req(&cur_method, &cur_url, cur_body.as_ref())
            .send()
            .await
        {
            Ok(r) => r,
            Err(e) => return (format!("request error: {}", e.without_url()), true),
        };
        if resp.status().as_u16() == 429 {
            let retry_after = resp
                .headers()
                .get(reqwest::header::RETRY_AFTER)
                .and_then(|v| v.to_str().ok())
                .and_then(|s| s.trim().parse::<u64>().ok())
                .unwrap_or(3)
                .clamp(1, 8);
            tokio::time::sleep(Duration::from_secs(retry_after)).await;
            if let Ok(retry_resp) = build_req(&cur_method, &cur_url, cur_body.as_ref())
                .send()
                .await
            {
                resp = retry_resp;
            }
        }

        let status = resp.status();
        if status.is_redirection()
            && hop < 5
            && let Some(loc) = resp
                .headers()
                .get(reqwest::header::LOCATION)
                .and_then(|v| v.to_str().ok())
            && let Ok(next_url) = cur_url.join(loc)
        {
            let next_method = if matches!(status.as_u16(), 301..=303) {
                reqwest::Method::GET
            } else {
                cur_method.clone()
            };
            match validate_web_target_with_method(ctx, next_url.as_str(), &next_method).await {
                Ok(valid_next) => {
                    let next_host = valid_next.host_str().map(str::to_ascii_lowercase);
                    if next_host != orig_host {
                        cross_origin_redirected = true;
                    }
                    cur_url = valid_next;
                    cur_method = next_method;
                    if matches!(status.as_u16(), 301..=303) {
                        cur_body = None;
                    }
                    continue;
                }
                Err(msg) => return (format!("redirect blocked: {msg}"), true),
            }
        }
        let code = status.as_u16();
        let mut hdrs = String::new();
        for (k, v) in resp.headers() {
            hdrs.push_str(&format!("{k}: {}\n", String::from_utf8_lossy(v.as_bytes())));
        }
        let resp_ct = resp
            .headers()
            .get(reqwest::header::CONTENT_TYPE)
            .and_then(|v| v.to_str().ok())
            .unwrap_or("")
            .to_string();

        let mut buf = Vec::new();
        let mut capture_capped = false;
        while let Ok(Some(chunk)) = resp.chunk().await {
            let remain = WEBFETCH_CAPTURE_CAP.saturating_sub(buf.len());
            if remain == 0 {
                capture_capped = true;
                break;
            }
            let take = chunk.len().min(remain);
            buf.extend_from_slice(&chunk[..take]);
            if take < chunk.len() {
                capture_capped = true;
                break;
            }
        }

        let mut req_head = String::new();
        for (hn, hv) in &custom_headers {
            if cross_origin_redirected && is_sensitive_redirect_header(hn) {
                continue;
            }
            if let Ok(vs) = hv.to_str() {
                req_head.push_str(&format!("{}: {vs}\r\n", hn.as_str()));
            }
        }
        let now_ts = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_secs() as i64)
            .unwrap_or(0);
        let captured = CapturedTraffic {
            ts: now_ts,
            host: cur_url.host_str().unwrap_or("").to_string(),
            method: cur_method.as_str().to_string(),
            url: cur_url.as_str().to_string(),
            status: code,
            content_type: resp_ct,
            req_head,
            req_body: cur_body.as_deref().unwrap_or("").as_bytes().to_vec(),
            resp_head: hdrs.clone(),
            resp_body: buf.clone(),
        };
        let traffic_id = ctx
            .storage
            .insert_traffic_batch(&[captured])
            .ok()
            .and_then(|ids| ids.into_iter().next());
        let resp_blob_hex = traffic_id
            .and_then(|tid| ctx.storage.get_traffic_detail(tid).ok().flatten())
            .and_then(|d| d.resp_blob_hex);

        let full_text = String::from_utf8_lossy(&buf);
        let total_chars_bytes = full_text.len();
        let slice_start = if offset >= total_chars_bytes {
            total_chars_bytes
        } else {
            let mut s = offset;
            while s > 0 && !full_text.is_char_boundary(s) {
                s -= 1;
            }
            s
        };
        let sliced = truncate_utf8(&full_text[slice_start..], max_bytes);
        let returned_bytes = sliced.len();
        let has_more = slice_start + returned_bytes < total_chars_bytes || capture_capped;
        let mut out_body = sliced.to_string();
        if has_more {
            out_body.push_str(&format!(
                "\n...[response body sliced at offset={slice_start}, returned={returned_bytes}, total={}; {}]",
                buf.len(),
                if let Some(ref hex) = resp_blob_hex {
                    format!("use web_fetch(offset={}) or traffic_blob(hash_hex=\"{hex}\")", slice_start + returned_bytes)
                } else {
                    format!("use web_fetch(offset={}) to read remaining", slice_start + returned_bytes)
                }
            ));
        }

        let meta_line = format!(
            "[traffic_id={} total_bytes={} offset={} returned_bytes={} truncated={}{}]",
            traffic_id.map(|id| id.to_string()).unwrap_or_else(|| "none".into()),
            buf.len(),
            slice_start,
            returned_bytes,
            has_more,
            resp_blob_hex
                .as_deref()
                .map(|h| format!(" resp_blob_hex={h}"))
                .unwrap_or_default()
        );
        return (format!("HTTP {code}\n{meta_line}\n{hdrs}\n{out_body}"), code >= 500);
    }
    ("too many redirects".into(), true)
}

fn extract_repo_hint_from_url(url: &str) -> Option<String> {
    for prefix in [
        "https://raw.githubusercontent.com/",
        "https://github.com/",
        "https://gitlab.com/",
    ] {
        if let Some(rest) = url.strip_prefix(prefix) {
            let parts: Vec<&str> = rest.split('/').collect();
            if parts.len() >= 2 {
                return Some(format!("{}/{}", parts[0], parts[1]));
            }
        }
    }
    None
}

fn exec_lookup_secret_provenance(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(secret) = input
        .get("secret")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| s.len() >= 6)
    else {
        return ("missing or too short secret (>= 6 chars required)".into(), true);
    };
    let lim = input
        .get("limit")
        .and_then(|v| v.as_u64())
        .unwrap_or(15)
        .clamp(1, 50) as usize;
    let secret_low = secret.to_ascii_lowercase();

    let findings: Vec<Value> = ctx
        .storage
        .search_findings(None, None, Some(secret), None, lim)
        .unwrap_or_default()
        .into_iter()
        .map(|f| {
            json!({
                "id": f.id,
                "task_id": f.task_id,
                "title": f.title,
                "liveness": f.liveness,
                "value_tier": f.value_tier,
                "proof_traffic_id": f.proof_traffic_id,
                "evidence_preview": truncate_utf8(&f.evidence.to_string(), 500),
            })
        })
        .collect();

    let summaries = ctx
        .storage
        .list_traffic(&TrafficFilter {
            query: Some(secret.to_string()),
            limit: Some(lim),
            ..Default::default()
        })
        .unwrap_or_default();

    let mut traffic_hits = Vec::new();
    for sum in summaries {
        let Ok(Some(det)) = ctx.storage.get_traffic_detail(sum.id) else {
            continue;
        };
        let mut line_hits = Vec::new();
        for (source_part, body) in [("resp_body", &det.resp_body), ("req_body", &det.req_body)] {
            for (idx, line) in body.lines().enumerate() {
                if line.contains(secret) || line.to_ascii_lowercase().contains(&secret_low) {
                    line_hits.push(json!({
                        "part": source_part,
                        "line": idx + 1,
                        "snippet": truncate_utf8(line.trim(), 220),
                    }));
                    if line_hits.len() >= 3 {
                        break;
                    }
                }
            }
            if line_hits.len() >= 3 {
                break;
            }
        }
        let mut repo_hint = extract_repo_hint_from_url(&det.url);
        if repo_hint.is_none()
            && let Ok(j) = serde_json::from_str::<Value>(&det.resp_body)
            && let Some(hits) = j.pointer("/hits/hits").and_then(|v| v.as_array())
        {
            for h in hits {
                let raw_str = h.to_string();
                if raw_str.contains(secret) || raw_str.to_ascii_lowercase().contains(&secret_low) {
                    let repo = h.pointer("/repo/raw").and_then(|v| v.as_str()).unwrap_or("");
                    let path = h.pointer("/path/raw").and_then(|v| v.as_str()).unwrap_or("");
                    if !repo.is_empty() {
                        repo_hint = Some(if path.is_empty() {
                            repo.to_string()
                        } else {
                            format!("{repo}:{path}")
                        });
                        break;
                    }
                }
            }
        }
        traffic_hits.push(json!({
            "traffic_id": det.id,
            "method": det.method,
            "url": det.url,
            "status": det.status,
            "repo_hint": repo_hint,
            "line_hits": line_hits,
            "resp_blob_hex": det.resp_blob_hex,
        }));
    }

    (
        serde_json::to_string(&json!({
            "secret_query": secret,
            "finding_count": findings.len(),
            "traffic_count": traffic_hits.len(),
            "findings": findings,
            "traffic_hits": traffic_hits,
        }))
        .unwrap_or_default(),
        false,
    )
}

fn url_encode_query_val(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for b in s.as_bytes() {
        if b.is_ascii_alphanumeric() || matches!(b, b'-' | b'_' | b'.' | b'~' | b'*' | b'/' | b':') {
            out.push(*b as char);
        } else {
            out.push_str(&format!("%{b:02X}"));
        }
    }
    out
}

async fn exec_wayback_cdx(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(url_pattern) = input
        .get("url_pattern")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
    else {
        return ("missing url_pattern".into(), true);
    };
    let host_check_url = if url_pattern.starts_with("http://") || url_pattern.starts_with("https://") {
        url_pattern.to_string()
    } else {
        format!("https://{url_pattern}")
    };
    if let Ok(parsed) = reqwest::Url::parse(&host_check_url)
        && let Some(host) = parsed.host_str()
        && let Some(hit) = ctx.storage.blacklist_index().check_target(host, Some(&host_check_url))
    {
        return (
            format!("Blocked by Safeguard Asset Blacklist ({}): {}", hit.name, hit.pattern),
            true,
        );
    }
    let lim = input
        .get("limit")
        .and_then(|v| v.as_u64())
        .unwrap_or(30)
        .clamp(1, 100);
    let mut cdx_url = format!(
        "https://web.archive.org/cdx/search/cdx?url={}&output=json&collapse=urlkey&limit={lim}",
        url_encode_query_val(url_pattern)
    );
    if let Some(st) = input
        .get("filter_status")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        cdx_url.push_str(&format!("&filter=statuscode:{}", url_encode_query_val(st)));
    }
    let resp = match ctx
        .http_client
        .get(&cdx_url)
        .timeout(Duration::from_secs(15))
        .send()
        .await
    {
        Ok(r) => r,
        Err(e) => return (format!("wayback cdx request failed: {e}"), true),
    };
    let status = resp.status().as_u16();
    let body = resp.text().await.unwrap_or_default();
    if status >= 400 {
        return (
            format!("wayback cdx returned HTTP {status}: {}", truncate_utf8(&body, 400)),
            true,
        );
    }
    let rows: Vec<Vec<String>> = match serde_json::from_str(&body) {
        Ok(r) => r,
        Err(e) => return (format!("parse wayback cdx JSON failed: {e}"), true),
    };
    let mut snapshots = Vec::new();
    for row in rows.into_iter().skip(1) {
        if row.len() >= 5 {
            let ts = &row[1];
            let orig = &row[2];
            let mime = &row[3];
            let sc = &row[4];
            snapshots.push(json!({
                "timestamp": ts,
                "original_url": orig,
                "mime_type": mime,
                "status_code": sc,
                "raw_snapshot_url": format!("https://web.archive.org/web/{ts}id_/{orig}"),
            }));
        }
    }
    (
        serde_json::to_string(&json!({
            "count": snapshots.len(),
            "snapshots": snapshots,
        }))
        .unwrap_or_default(),
        false,
    )
}

fn exec_compute_totp(input: &Value) -> (String, bool) {
    let Some(seed) = input.get("seed").and_then(|v| v.as_str()) else {
        return ("missing seed".into(), true);
    };
    let ts = input.get("timestamp_secs").and_then(|v| v.as_u64());
    let period = input.get("period").and_then(|v| v.as_u64()).unwrap_or(30);
    let digits = input.get("digits").and_then(|v| v.as_u64()).unwrap_or(6) as u32;
    match safeguard_verifier::crypto_primitives::compute_totp_rfc6238(seed, ts, period, digits) {
        Ok(res) => (
            serde_json::to_string(&json!({
                "valid": true,
                "code": res.code,
                "next_code": res.next_code,
                "seconds_remaining": res.seconds_remaining,
                "seed_bits": res.seed_bits,
            }))
            .unwrap_or_default(),
            false,
        ),
        Err(e) => (
            serde_json::to_string(&json!({ "valid": false, "error": e })).unwrap_or_default(),
            true,
        ),
    }
}

async fn exec_tcp_probe(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(host) = input.get("host").and_then(|v| v.as_str()) else {
        return ("missing host".into(), true);
    };
    let ports: Vec<u16> = input
        .get("ports")
        .and_then(|v| v.as_array())
        .map(|arr| arr.iter().filter_map(|x| x.as_u64().map(|n| n as u16)).collect())
        .unwrap_or_default();
    let timeout_ms = input.get("timeout_ms").and_then(|v| v.as_u64()).unwrap_or(1500);
    match tcp_probe_host(&ctx.storage, ctx.task_id, ctx.owner_node_id, host, &ports, timeout_ms).await {
        Ok(res) => (serde_json::to_string(&res).unwrap_or_default(), false),
        Err(e) => (e, true),
    }
}

async fn exec_ws_list(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let root = task_workspace_root(&ctx.data_dir, ctx.task_id);
    let rel = input
        .get("path")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    match tokio::task::spawn_blocking(move || list_dir(&root, &rel)).await {
        Ok(Ok(list)) => (serde_json::to_string(&list).unwrap_or_default(), false),
        Ok(Err(e)) => (e, true),
        Err(e) => (format!("workspace task failed: {e}"), true),
    }
}

async fn exec_ws_read(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(rel) = input.get("path").and_then(|v| v.as_str()).map(str::to_string) else {
        return ("missing path".into(), true);
    };
    let offset = input.get("offset").and_then(|v| v.as_u64()).unwrap_or(0) as usize;
    let limit = input.get("limit").and_then(|v| v.as_u64()).unwrap_or(8192) as usize;
    let root = task_workspace_root(&ctx.data_dir, ctx.task_id);
    match tokio::task::spawn_blocking(move || ws_read(&root, &rel, offset, limit)).await {
        Ok(Ok((content, total, has_more))) => (
            json!({"content": content, "total_bytes": total, "has_more": has_more}).to_string(),
            false,
        ),
        Ok(Err(e)) => (e, true),
        Err(e) => (format!("workspace task failed: {e}"), true),
    }
}

async fn exec_ws_write(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(rel) = input.get("path").and_then(|v| v.as_str()).map(str::to_string) else {
        return ("missing path".into(), true);
    };
    let Some(content) = input
        .get("content")
        .and_then(|v| v.as_str())
        .map(str::to_string)
    else {
        return ("missing content".into(), true);
    };
    let root = task_workspace_root(&ctx.data_dir, ctx.task_id);
    match tokio::task::spawn_blocking(move || ws_write(&root, &rel, &content)).await {
        Ok(Ok(written)) => (json!({"written_bytes": written}).to_string(), false),
        Ok(Err(e)) => (e, true),
        Err(e) => (format!("workspace task failed: {e}"), true),
    }
}

fn exec_traffic_search(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let filter = TrafficFilter {
        host: input.get("host").and_then(|v| v.as_str()).map(str::to_string),
        method: input.get("method").and_then(|v| v.as_str()).map(str::to_string),
        status: input.get("status").and_then(|v| v.as_u64()).map(|n| n as u16),
        query: input.get("query").and_then(|v| v.as_str()).map(str::to_string),
        limit: input.get("limit").and_then(|v| v.as_u64()).map(|n| (n as usize).min(20)),
        offset: None,
    };
    match ctx.storage.list_traffic(&filter) {
        Ok(items) => (serde_json::to_string(&items).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_traffic_get(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(id) = input.get("id").and_then(|v| v.as_i64()) else {
        return ("missing id".into(), true);
    };
    match ctx.storage.get_traffic_detail(id) {
        Ok(Some(mut d)) => {
            if d.req_body.len() > 8192 {
                d.req_body = format!("{}...[truncated, use traffic_blob]", truncate_utf8(&d.req_body, 8192));
            }
            if d.resp_body.len() > 8192 {
                d.resp_body = format!("{}...[truncated, use traffic_blob]", truncate_utf8(&d.resp_body, 8192));
            }
            let linked = ctx
                .storage
                .list_findings_by_traffic_id(id)
                .unwrap_or_default();
            let mut val = serde_json::to_value(&d).unwrap_or(Value::Null);
            if !linked.is_empty()
                && let Some(obj) = val.as_object_mut()
            {
                let linked_vals: Vec<Value> = linked
                    .into_iter()
                    .map(|f| {
                        json!({
                            "id": f.id,
                            "task_id": f.task_id,
                            "title": f.title,
                            "severity": f.severity.as_str(),
                            "status": f.status,
                            "liveness": f.liveness,
                            "value_tier": f.value_tier,
                            "summary": truncate_utf8(&f.summary, 300),
                            "evidence_preview": truncate_utf8(&f.evidence.to_string(), 600),
                        })
                    })
                    .collect();
                obj.insert("linked_findings".into(), Value::Array(linked_vals));
                obj.insert(
                    "linked_findings_hint".into(),
                    json!("已发现该流量关联的战果记录，可调用 get_finding(finding_id) 读取完整明文 evidence 与复现命令，无需去外部猜测来源。"),
                );
            }
            (val.to_string(), false)
        }
        Ok(None) => ("traffic exchange not found".into(), true),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_traffic_blob(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(hex) = input.get("hash_hex").and_then(|v| v.as_str()) else {
        return ("missing hash_hex".into(), true);
    };
    let offset = input.get("offset").and_then(|v| v.as_u64()).unwrap_or(0) as usize;
    let limit = input.get("limit").and_then(|v| v.as_u64()).unwrap_or(8192) as usize;
    match ctx.storage.read_traffic_blob_slice(hex, offset, limit) {
        Ok((chunk, total, has_more)) => (json!({"chunk": chunk, "total_bytes": total, "has_more": has_more}).to_string(), false),
        Err(e) => {
            let is_hex64 = hex.len() == 64 && hex.bytes().all(|b| b.is_ascii_hexdigit());
            if !hex.is_empty() && hex.chars().all(|c| c.is_ascii_digit()) {
                (
                    format!(
                        "{e}（提示：hash_hex 必须是 traffic_get / web_fetch 返回的 64 位十六进制 req_blob_hex / resp_blob_hex 哈希，而非数字流量 ID；请先调用 traffic_get(id={hex})）"
                    ),
                    true,
                )
            } else if !is_hex64 {
                (
                    format!(
                        "{e}（提示：hash_hex 必须是 64 位十六进制 SHA/BLAKE 摘要，不要传入 HTTP ETag 头。请直接从 web_fetch 元数据行 [resp_blob_hex=...] 或 traffic_get 返回值取 resp_blob_hex，或用 web_fetch(offset=...) 分页读取）"
                    ),
                    true,
                )
            } else {
                (e.to_string(), true)
            }
        }
    }
}

fn exec_bind_finding_traffic(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(fid) = input.get("finding_id").and_then(|v| v.as_i64()) else {
        return ("missing finding_id".into(), true);
    };
    let Some(tid) = input.get("traffic_id").and_then(|v| v.as_i64()) else {
        return ("missing traffic_id".into(), true);
    };
    match ctx.storage.pin_finding_traffic(fid, tid) {
        Ok(()) => (json!({"pinned": true}).to_string(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_graph_overview(ctx: &ToolContext) -> (String, bool) {
    match ctx.storage.graph_overview(ctx.task_id) {
        Ok(ov) => (serde_json::to_string_pretty(&ov).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_list_goals(ctx: &ToolContext) -> (String, bool) {
    match ctx.storage.list_goals(ctx.task_id) {
        Ok(gs) => (serde_json::to_string(&gs).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_node_detail(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(nid) = input.get("id").and_then(|v| v.as_i64()) else {
        return ("missing id".into(), true);
    };
    match ctx.storage.get_node_detail(ctx.task_id, nid) {
        Ok(Some(n)) => (serde_json::to_string_pretty(&n).unwrap_or_default(), false),
        Ok(None) => match ctx.storage.get_finding(nid) {
            Ok(Some(f)) if ctx.task_id <= 0 || f.task_id.is_none() || f.task_id == Some(ctx.task_id) => (
                serde_json::to_string_pretty(&json!({
                    "resolved_as": "finding",
                    "note": format!("ID #{nid} 是 findings 表中的漏洞记录（非 exploration_node），已直接返回完整明文详情"),
                    "finding": f,
                }))
                .unwrap_or_default(),
                false,
            ),
            Ok(_) => ("node not found".into(), true),
            Err(e) => (e.to_string(), true),
        },
        Err(e) => (e.to_string(), true),
    }
}

fn exec_expand_digest(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(did) = input.get("digest_id").and_then(|v| v.as_i64()) else {
        return ("missing digest_id".into(), true);
    };
    match ctx.storage.expand_digest(ctx.task_id, did) {
        Ok(items) => (serde_json::to_string(&items).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_get_finding(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(fid) = input
        .get("finding_id")
        .or_else(|| input.get("id"))
        .and_then(|v| v.as_i64())
        .filter(|&id| id > 0)
    else {
        return ("missing finding_id".into(), true);
    };
    let finding = match ctx.storage.get_finding(fid) {
        Ok(Some(f)) => f,
        Ok(None) => return (format!("finding #{fid} not found"), true),
        Err(e) => return (e.to_string(), true),
    };
    let pinned_traffic = ctx.storage.list_finding_traffic(fid).unwrap_or_default();
    let latest_retest = ctx
        .storage
        .list_finding_retests(fid)
        .ok()
        .and_then(|v| v.into_iter().next());
    (
        json!({
            "id": finding.id,
            "task_id": finding.task_id,
            "asset_id": finding.asset_id,
            "title": finding.title,
            "severity": finding.severity.as_str(),
            "vuln_type": finding.vuln_type,
            "status": finding.status,
            "stage": finding.stage,
            "liveness": finding.liveness,
            "value_tier": finding.value_tier,
            "domain": finding.domain,
            "proof_traffic_id": finding.proof_traffic_id,
            "summary": finding.summary,
            "evidence": finding.evidence,
            "report_md": finding.report_md,
            "valuation": finding.valuation,
            "lineage": finding.lineage,
            "pinned_traffic": pinned_traffic,
            "latest_retest": latest_retest,
            "created_at": finding.created_at,
        })
        .to_string(),
        false,
    )
}

fn exec_list_findings(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let lim = input
        .get("limit")
        .and_then(|v| v.as_u64())
        .unwrap_or(50)
        .clamp(1, 200) as usize;
    let explicit_tid = input
        .get("task_id")
        .and_then(|v| v.as_i64())
        .filter(|&id| id > 0);
    let sev_filter = input
        .get("severity")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_ascii_lowercase())
        .filter(|s| !s.is_empty());
    let query = input
        .get("query")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string);
    let proof_traffic_id = input
        .get("proof_traffic_id")
        .and_then(|v| v.as_i64())
        .filter(|&id| id > 0);

    let list_res = if proof_traffic_id.is_some() || query.is_some() {
        let eff_tid = explicit_tid.or_else(|| {
            if proof_traffic_id.is_none() && ctx.task_id > 0 {
                Some(ctx.task_id)
            } else {
                None
            }
        });
        ctx.storage.search_findings(
            eff_tid,
            sev_filter.as_deref(),
            query.as_deref(),
            proof_traffic_id,
            lim.max(50),
        )
    } else {
        let tid = explicit_tid.or_else(|| (ctx.task_id > 0).then_some(ctx.task_id));
        ctx.storage.list_findings(tid, 500)
    };

    match list_res {
        Ok(mut items) => {
            let score_tid = explicit_tid.or_else(|| (ctx.task_id > 0).then_some(ctx.task_id));
            let retests = ctx.storage.list_latest_retests_map(score_tid).unwrap_or_default();
            if proof_traffic_id.is_none()
                && query.is_none()
                && let Some(ref sf) = sev_filter
            {
                items.retain(|f| f.severity.as_str() == sf);
            }
            items.sort_by(|a, b| {
                let sa = crate::plain_report::score_finding_for_report(a, retests.get(&a.id));
                let sb = crate::plain_report::score_finding_for_report(b, retests.get(&b.id));
                sb.cmp(&sa).then_with(|| b.id.cmp(&a.id))
            });
            items.truncate(lim);
            let enriched: Vec<Value> = items
                .into_iter()
                .map(|f| {
                    let rt = retests.get(&f.id).map(|r| {
                        json!({
                            "verdict": r.verdict,
                            "status": r.status,
                            "summary": r.summary,
                            "evidence": r.evidence,
                            "completed_at": r.completed_at,
                        })
                    });
                    json!({
                        "id": f.id,
                        "task_id": f.task_id,
                        "asset_id": f.asset_id,
                        "title": f.title,
                        "severity": f.severity.as_str(),
                        "vuln_type": f.vuln_type,
                        "status": f.status,
                        "liveness": f.liveness,
                        "value_tier": f.value_tier,
                        "domain": f.domain,
                        "proof_traffic_id": f.proof_traffic_id,
                        "summary": f.summary,
                        "evidence": f.evidence,
                        "latest_retest": rt,
                        "created_at": f.created_at,
                    })
                })
                .collect();
            (serde_json::to_string(&enriched).unwrap_or_default(), false)
        }
        Err(e) => (e.to_string(), true),
    }
}

fn exec_list_untested(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let lim = input.get("limit").and_then(|v| v.as_u64()).unwrap_or(50) as usize;
    match ctx.storage.list_untested_assets_prioritized(ctx.task_id, lim) {
        Ok(list) => (serde_json::to_string(&list).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_query_assets(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let kind = input
        .get("kind")
        .and_then(|v| v.as_str())
        .and_then(|s| AssetKind::parse_str(s).ok());
    let category = input
        .get("category")
        .and_then(|v| v.as_str())
        .and_then(|s| AssetCategory::parse_str(s).ok());
    let triage_status = input
        .get("triage_status")
        .and_then(|v| v.as_str())
        .map(str::to_string);
    let global = input.get("global").and_then(|v| v.as_bool()).unwrap_or(false);
    let query = input.get("query").and_then(|v| v.as_str()).map(str::to_string);
    let limit = input.get("limit").and_then(|v| v.as_u64()).map(|n| n as usize);

    match ctx.storage.list_assets(&AssetFilter {
        task_id: (ctx.task_id > 0 && !global).then_some(ctx.task_id),
        kind,
        category,
        triage_status,
        query,
        limit,
        ..Default::default()
    }) {
        Ok(list) => (serde_json::to_string(&list).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_list_companies(ctx: &ToolContext) -> (String, bool) {
    match ctx.storage.list_companies() {
        Ok(items) => (serde_json::to_string(&items).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_add_company_scope(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(cid) = input.get("company_id").and_then(|v| v.as_i64()) else {
        return ("missing company_id".into(), true);
    };
    let Some(ks) = input.get("kind").and_then(|v| v.as_str()) else {
        return ("missing kind".into(), true);
    };
    let Some(val) = input.get("value").and_then(|v| v.as_str()) else {
        return ("missing value".into(), true);
    };
    let kind = match ScopeKind::parse_str(ks) {
        Ok(k) => k,
        Err(e) => return (e.to_string(), true),
    };
    match ctx.storage.add_company_scope(cid, kind, val) {
        Ok(s) => {
            let _ = ctx.storage.reattribute_assets();
            (serde_json::to_string(&s).unwrap_or_default(), false)
        }
        Err(e) => (e.to_string(), true),
    }
}

fn exec_add_task_scope(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(ks) = input.get("kind").and_then(|v| v.as_str()) else {
        return ("missing kind".into(), true);
    };
    let Some(val) = input.get("value").and_then(|v| v.as_str()) else {
        return ("missing value".into(), true);
    };
    let k_norm = ks.trim().to_ascii_lowercase();
    let v_norm = val.trim().to_ascii_lowercase();
    if v_norm.is_empty() || v_norm == "*" || v_norm == "*.*" {
        return ("refused overly broad wildcard task scope".into(), true);
    }
    if k_norm == "cidr"
        && let Some((ip_part, pfx_str)) = v_norm.split_once('/')
        && let Ok(pfx) = pfx_str.parse::<u8>()
    {
        let is_v6 = ip_part.contains(':');
        if (!is_v6 && pfx < 16) || (is_v6 && pfx < 48) {
            return (
                format!("refused overly broad CIDR scope '{v_norm}' (min /16 IPv4, /48 IPv6)"),
                true,
            );
        }
    }
    if k_norm == "domain" && !v_norm.contains('.') {
        return (format!("refused bare TLD domain scope '{v_norm}'"), true);
    }
    match ctx.storage.add_task_scope(ctx.task_id, ks, val) {
        Ok(()) => (json!({"added": true, "kind": ks, "value": val}).to_string(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_spawn_intent(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(summary) = input.get("summary").and_then(|v| v.as_str()) else {
        return ("missing summary".into(), true);
    };
    let asset_ids: Vec<i64> = input
        .get("asset_ids")
        .and_then(|v| v.as_array())
        .map(|arr| arr.iter().filter_map(|x| x.as_i64()).collect())
        .unwrap_or_default();
    if let Ok(Some(dup_id)) = ctx
        .storage
        .find_similar_open_intent(ctx.task_id, summary, &asset_ids)
    {
        if let Some(st) = &ctx.token_stats {
            st.inc_intent_dedup();
        }
        return (
            json!({"duplicate": true, "existing_intent_id": dup_id, "message": "identical or overlapping open/running intent already exists"}).to_string(),
            false,
        );
    }

    let priority = input.get("priority").and_then(|v| v.as_i64()).unwrap_or(50) as i32;
    let raw_parent_ids: Vec<i64> = input
        .get("parent_ids")
        .and_then(|v| v.as_array())
        .map(|arr| arr.iter().filter_map(|x| x.as_i64()).collect())
        .unwrap_or_default();
    let mut parent_ids = Vec::new();
    let mut ignored_parent_ids = Vec::new();
    for pid in raw_parent_ids {
        if pid > 0
            && ctx
                .storage
                .get_node_detail(ctx.task_id, pid)
                .ok()
                .flatten()
                .is_some()
        {
            if !parent_ids.contains(&pid) {
                parent_ids.push(pid);
            }
        } else {
            ignored_parent_ids.push(pid);
        }
    }
    if parent_ids.is_empty()
        && let Ok(Some(bid)) = ctx.storage.begin_node_id(ctx.task_id)
    {
        parent_ids.push(bid);
    }

    let mut stored_payload = input.clone();
    let mut assigned_agent: Option<String> = None;
    let mut agent_note: Option<String> = None;
    if let Some(raw_ak) = input
        .get("agent_key")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
    {
        match ctx.storage.get_agent(raw_ak) {
            Ok(Some(ag)) if ag.enabled => {
                if let Some(obj) = stored_payload.as_object_mut() {
                    obj.insert("agent_key".into(), json!(ag.key));
                }
                assigned_agent = Some(ag.key);
            }
            _ => {
                if let Some(obj) = stored_payload.as_object_mut() {
                    obj.remove("agent_key");
                }
                agent_note = Some(format!(
                    "指定的 agent_key `{raw_ak}` 不存在或未启用，已回退由任务默认执行 Agent 认领"
                ));
            }
        }
    }

    match ctx.storage.add_exploration_node(
        ctx.task_id,
        NodeKind::Intent,
        "open",
        priority,
        summary,
        &stored_payload,
        &ctx.worker_name,
        &parent_ids,
        EdgeRel::Spawns,
        &asset_ids,
    ) {
        Ok(node) => {
            if let Ok(mut c) = ctx.counters.lock() {
                c.intents_spawned += 1;
            }
            let mut out = json!({"intent_id": node.id, "summary": node.summary, "status": "open"});
            if let Some(obj) = out.as_object_mut() {
                if let Some(ref ak) = assigned_agent {
                    obj.insert("assigned_agent".into(), json!(ak));
                }
                let mut notes: Vec<String> = Vec::new();
                if !ignored_parent_ids.is_empty() {
                    obj.insert(
                        "ignored_invalid_parent_ids".into(),
                        json!(ignored_parent_ids),
                    );
                    notes.push(
                        "部分 parent_ids 不属于当前任务 exploration_nodes（例如误传了 finding_id），已自动跳过"
                            .into(),
                    );
                }
                if let Some(n) = agent_note {
                    notes.push(n);
                }
                if !notes.is_empty() {
                    obj.insert("note".into(), json!(notes.join("；")));
                }
            }
            (out.to_string(), false)
        }
        Err(e) => (e.to_string(), true),
    }
}

fn exec_prove_goal(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let reason = input
        .get("reason")
        .and_then(|v| v.as_str())
        .unwrap_or("goal verified");
    let goal_id = input.get("goal_id").and_then(|v| v.as_i64());
    let evidence_ids: Vec<i64> = input
        .get("evidence_node_ids")
        .and_then(|v| v.as_array())
        .map(|arr| arr.iter().filter_map(|x| x.as_i64()).collect())
        .unwrap_or_default();

    match ctx
        .storage
        .prove_goal_by_id(ctx.task_id, goal_id, &evidence_ids, reason)
    {
        Ok(all_met) => {
            if all_met {
                if let Ok(mut c) = ctx.counters.lock() {
                    c.goal_met = true;
                    c.goal_met_reason = reason.to_string();
                }
                if let Some(bus) = &ctx.events {
                    let _ = bus.send(ServerEvent::TaskStatus {
                        task_id: ctx.task_id,
                        status: "completed".into(),
                        ts: Storage::now_ts(),
                    });
                }
            }
            (
                json!({"all_goals_met": all_met, "goal_id": goal_id, "reason": reason}).to_string(),
                false,
            )
        }
        Err(e) => (e.to_string(), true),
    }
}

fn exec_list_running_workers(ctx: &ToolContext) -> (String, bool) {
    let items: Vec<Value> = ctx
        .engine_ctrl
        .as_ref()
        .map(|ctrl| ctrl.list_running_workers(ctx.task_id))
        .unwrap_or_default()
        .into_iter()
        .map(|(iid, summary)| json!({"intent_id": iid, "summary": summary}))
        .collect();
    (serde_json::to_string(&items).unwrap_or_default(), false)
}

fn exec_steer_worker(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(iid) = input.get("intent_id").and_then(|v| v.as_i64()) else {
        return ("missing intent_id".into(), true);
    };
    let Some(msg) = input.get("message").and_then(|v| v.as_str()) else {
        return ("missing message".into(), true);
    };
    let ok = ctx
        .engine_ctrl
        .as_ref()
        .is_some_and(|c| c.steer_worker(iid, msg.to_string()));
    (json!({"steered": ok}).to_string(), !ok)
}

fn exec_kill_worker(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(iid) = input.get("intent_id").and_then(|v| v.as_i64()) else {
        return ("missing intent_id".into(), true);
    };
    let ok = ctx
        .engine_ctrl
        .as_ref()
        .is_some_and(|c| c.kill_worker(iid));
    (json!({"killed": ok}).to_string(), !ok)
}

fn exec_set_goals(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(arr) = input.get("goals").and_then(|v| v.as_array()) else {
        return ("missing goals".into(), true);
    };
    let mut added = Vec::new();
    for item in arr {
        if let Some(s) = item.as_str()
            && !s.trim().is_empty()
            && let Ok(g) = ctx.storage.add_task_goal(ctx.task_id, s, "", true)
        {
            added.push(g.id);
        }
    }
    if !added.is_empty() {
        if let Some(ctrl) = &ctx.engine_ctrl {
            ctrl.revive_task(ctx.task_id);
        }
        ctx.planner_wake.notify_one();
    }
    (json!({"added_goal_ids": added}).to_string(), false)
}

fn exec_set_constraints(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let kind = input.get("kind").and_then(|v| v.as_str()).unwrap_or("deny");
    let Some(text) = input.get("text").and_then(|v| v.as_str()) else {
        return ("missing text".into(), true);
    };
    match ctx.storage.add_task_constraint(ctx.task_id, kind, text) {
        Ok(c) => (serde_json::to_string(&c).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_todo_read(ctx: &ToolContext) -> (String, bool) {
    let list = ctx.todolist.lock().expect("todo lock").clone();
    (serde_json::to_string(&list).unwrap_or_default(), false)
}

fn exec_todo_write(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(items_val) = input.get("items") else {
        return ("missing items".into(), true);
    };
    match serde_json::from_value::<Vec<TodoItem>>(items_val.clone()) {
        Ok(items) => {
            let len = items.len();
            *ctx.todolist.lock().expect("todo lock") = items;
            (json!({"saved": len}).to_string(), false)
        }
        Err(e) => (format!("invalid todo items: {e}"), true),
    }
}

fn exec_insert_assets(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(raw_arr) = input.get("assets") else {
        return ("missing assets".into(), true);
    };
    let inputs: Vec<AssetInput> = match serde_json::from_value(raw_arr.clone()) {
        Ok(v) => v,
        Err(e) => {
            return (
                format!(
                    "invalid assets payload: {e}（合法 kind 枚举仅限: root_domain, subdomain, ip, service, endpoint, app）"
                ),
                true,
            );
        }
    };
    match ctx.storage.upsert_assets_batch(
        &inputs,
        &BatchUpsertOptions {
            task_id: Some(ctx.task_id),
            source_node_id: ctx.owner_node_id,
            link_parents: true,
            ..Default::default()
        },
    ) {
        Ok(rep) => {
            if let Ok(mut c) = ctx.counters.lock() {
                c.assets_written += rep.inserted;
            }
            if !rep.asset_ids.is_empty()
                && let Some(tx) = &ctx.enrich_tx
            {
                let _ = tx.try_send(rep.asset_ids.clone());
            }
            ctx.planner_wake.notify_one();
            (serde_json::to_string(&rep).unwrap_or_default(), false)
        }
        Err(e) => (e.to_string(), true),
    }
}

fn exec_record_fact(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(summary) = input.get("summary").and_then(|v| v.as_str()) else {
        return ("missing summary".into(), true);
    };
    let asset_ids: Vec<i64> = input
        .get("asset_ids")
        .and_then(|v| v.as_array())
        .map(|arr| arr.iter().filter_map(|x| x.as_i64()).collect())
        .unwrap_or_default();
    let parents: Vec<i64> = ctx.owner_node_id.into_iter().collect();

    match ctx.storage.add_exploration_node(
        ctx.task_id,
        NodeKind::Fact,
        "confirmed",
        0,
        summary,
        input,
        &ctx.worker_name,
        &parents,
        EdgeRel::Yields,
        &asset_ids,
    ) {
        Ok(node) => {
            if let Ok(mut c) = ctx.counters.lock() {
                c.facts_written += 1;
            }
            ctx.planner_wake.notify_one();
            (json!({"fact_id": node.id, "summary": node.summary}).to_string(), false)
        }
        Err(e) => (e.to_string(), true),
    }
}

fn exec_report_finding(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(title) = input.get("title").and_then(|v| v.as_str()) else {
        return ("missing title".into(), true);
    };
    let sev = input
        .get("severity")
        .and_then(|v| v.as_str())
        .map(Severity::parse_str)
        .unwrap_or(Severity::Medium);
    let vuln_type = input
        .get("vuln_type")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    let summary = input
        .get("summary")
        .and_then(|v| v.as_str())
        .unwrap_or(title)
        .to_string();
    let asset_id = input.get("asset_id").and_then(|v| v.as_i64());
    let evidence = input.get("evidence").cloned().unwrap_or(Value::Null);

    // Check for duplicate finding BEFORE creating an exploration graph node to avoid orphan nodes.
    let existing = ctx
        .storage
        .list_findings(Some(ctx.task_id), 500)
        .ok()
        .and_then(|list| {
            let t_low = title.trim().to_ascii_lowercase();
            let v_low = vuln_type.trim().to_ascii_lowercase();
            list.into_iter().find(|f| {
                f.asset_id == asset_id
                    && f.vuln_type.trim().to_ascii_lowercase() == v_low
                    && f.title.trim().to_ascii_lowercase() == t_low
            })
        });
    if let Some(dup) = existing {
        return (
            json!({
                "finding_id": dup.id,
                "finding_node_id": dup.node_id,
                "severity": dup.severity.as_str(),
                "deduplicated": true
            })
            .to_string(),
            false,
        );
    }

    let parents: Vec<i64> = ctx.owner_node_id.into_iter().collect();
    let anchors: Vec<i64> = asset_id.into_iter().collect();
    let domain = input
        .get("domain")
        .and_then(|v| v.as_str())
        .filter(|s| !s.trim().is_empty())
        .map(normalize_domain)
        .unwrap_or_else(|| infer_finding_domain(title, &vuln_type, &summary, None));
    let initial_tier = initial_tier_from_severity(sev);
    let lineage = json!({
        "source_asset_id": asset_id,
        "source_node_id": ctx.owner_node_id,
        "submitted_by": ctx.worker_name,
        "submitted_at": Storage::now_ts(),
    });

    let node_id = ctx
        .storage
        .add_exploration_node(
            ctx.task_id,
            NodeKind::Finding,
            "candidate",
            100,
            title,
            input,
            &ctx.worker_name,
            &parents,
            EdgeRel::Proves,
            &anchors,
        )
        .ok()
        .map(|n| n.id);

    match ctx.storage.create_candidate_finding(&NewCandidateFinding {
        task_id: Some(ctx.task_id),
        node_id: node_id.or(ctx.owner_node_id),
        asset_id,
        title: title.to_string(),
        severity: sev,
        vuln_type,
        summary,
        evidence,
        domain: domain.to_string(),
        stage: FindingStage::Candidate,
        liveness: FindingLiveness::Unverified,
        value_tier: initial_tier,
        lineage,
    }) {
        Ok((f, _created)) => {
            // Fast synchronous Gate 1 check (<1ms) before admitting to async Stage 2 queue
            if let Gate1Decision::Reject { reason, code } = evaluate_gate1(&ctx.storage, &f) {
                let _ = ctx.storage.update_finding_verification(
                    f.id,
                    &FindingVerificationUpdate {
                        stage: FindingStage::ArchivedDead,
                        liveness: FindingLiveness::Revoked,
                        value_tier: ValueTier::P3,
                        domain: Some(domain.to_string()),
                        verifier_id: format!("gate1:{code}"),
                        proof_traffic_id: None,
                        valuation: json!({"gate1_rejected": true, "code": code, "reason": reason}),
                        lineage_patch: Some(json!({"gate1_code": code, "gate1_reason": reason})),
                        summary_note: Some(reason.clone()),
                        status_override: Some("false_positive".into()),
                        emit_verified_notification: false,
                    },
                );
                return (
                    json!({
                        "finding_id": f.id,
                        "stage": "archived_dead",
                        "gate1_rejected": true,
                        "code": code,
                        "reason": reason,
                    })
                    .to_string(),
                    false,
                );
            }

            let queued_stage2 = ctx
                .verifier
                .as_ref()
                .is_some_and(|v| v.enqueue(f.id, None));

            if let Ok(mut c) = ctx.counters.lock() {
                c.findings_written += 1;
            }
            if let Some(bus) = &ctx.events {
                let _ = bus.send(ServerEvent::FindingCreated {
                    finding_id: f.id,
                    task_id: Some(ctx.task_id),
                    severity: f.severity.as_str().to_string(),
                    title: f.title.clone(),
                    ts: Storage::now_ts(),
                });
            }
            ctx.planner_wake.notify_one();
            (
                json!({
                    "finding_id": f.id,
                    "finding_node_id": node_id,
                    "severity": f.severity.as_str(),
                    "domain": f.domain,
                    "stage": f.stage,
                    "queued_stage2_verifier": queued_stage2,
                })
                .to_string(),
                false,
            )
        }
        Err(e) => (e.to_string(), true),
    }
}

fn exec_search_traces(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(query) = input.get("query").and_then(|v| v.as_str()) else {
        return ("missing query".into(), true);
    };
    let lim = input.get("limit").and_then(|v| v.as_u64()).unwrap_or(20) as usize;
    match ctx
        .storage
        .search_worker_traces(ctx.task_id, ctx.owner_node_id, query, lim)
    {
        Ok(rows) => (serde_json::to_string(&rows).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_get_trace(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(iid) = input.get("intent_id").and_then(|v| v.as_i64()) else {
        return ("missing intent_id".into(), true);
    };
    match ctx.storage.get_worker_trace(ctx.task_id, iid) {
        Ok(rows) => (serde_json::to_string(&rows).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_add_hint(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(text) = input.get("text").and_then(|v| v.as_str()) else {
        return ("missing text".into(), true);
    };
    let parents: Vec<i64> = ctx
        .storage
        .begin_node_id(ctx.task_id)
        .ok()
        .flatten()
        .into_iter()
        .collect();
    match ctx.storage.add_exploration_node(
        ctx.task_id,
        NodeKind::Hint,
        "active",
        100,
        text,
        &json!({"text": text}),
        "mainagent",
        &parents,
        EdgeRel::Spawns,
        &[],
    ) {
        Ok(n) => {
            ctx.planner_wake.notify_one();
            (json!({"hint_id": n.id, "text": n.summary}).to_string(), false)
        }
        Err(e) => (e.to_string(), true),
    }
}

fn exec_read_skill(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(name) = input.get("name").and_then(|v| v.as_str()) else {
        return ("missing name".into(), true);
    };
    match read_skill_body(&ctx.skill_dir, name) {
        Ok(body) => (body, false),
        Err(e) => {
            let _ = ctx.storage.record_missing_skill(name);
            (e.to_string(), true)
        }
    }
}

fn exec_list_skill_files(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(name) = input.get("name").and_then(|v| v.as_str()) else {
        return ("missing name".into(), true);
    };
    match list_skill_files(&ctx.skill_dir, name) {
        Ok(files) => (serde_json::to_string(&files).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_read_skill_file(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(name) = input.get("name").and_then(|v| v.as_str()) else {
        return ("missing name".into(), true);
    };
    let Some(path) = input.get("path").and_then(|v| v.as_str()) else {
        return ("missing path".into(), true);
    };
    match read_skill_file(&ctx.skill_dir, name, path) {
        Ok(content) => (truncate_utf8(&content, 32 * 1024).to_string(), false),
        Err(e) => (e.to_string(), true),
    }
}

async fn exec_shodan_host_lookup(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(ip_raw) = input.get("ip").and_then(|v| v.as_str()) else {
        return ("missing ip parameter".into(), true);
    };
    let parsed_ip: std::net::IpAddr = match ip_raw.trim().parse() {
        Ok(ip) => ip,
        Err(_) => return (format!("invalid IP address: '{}'", ip_raw.trim()), true),
    };
    let ip_str = parsed_ip.to_string();
    {
        let bl = ctx.storage.blacklist_index();
        if let Some(hit) = bl.check_target(&ip_str, None) {
            return (
                format!("Blocked by Safeguard Asset Blacklist ({}): {}", hit.name, hit.reason),
                true,
            );
        }
    }
    let key = ctx
        .storage
        .get_setting("shodan.key")
        .ok()
        .flatten()
        .unwrap_or_default();
    if key.trim().is_empty() {
        return ("Shodan API key 未配置，请先在攻击面控制台或 CLI 配置".into(), true);
    }
    let base_raw = ctx
        .storage
        .get_setting("shodan.base_url")
        .ok()
        .flatten()
        .unwrap_or_default();
    let base = if base_raw.trim().is_empty() {
        "https://api.shodan.io"
    } else {
        let trimmed = base_raw.trim().trim_end_matches('/');
        if !(trimmed.starts_with("http://") || trimmed.starts_with("https://")) {
            return ("invalid shodan.base_url setting".into(), true);
        }
        trimmed
    };
    let url = format!("{base}/shodan/host/{ip_str}");
    let resp = match ctx
        .http_client
        .get(&url)
        .query(&[("key", key.trim())])
        .send()
        .await
    {
        Ok(r) => r,
        Err(_) => return (format!("Shodan request failed reaching {url}"), true),
    };
    let status = resp.status();
    let Ok(v) = resp.json::<Value>().await else {
        return (format!("Shodan returned invalid JSON (HTTP {})", status.as_u16()), true);
    };
    if !status.is_success() {
        let msg = v.get("error").and_then(|x| x.as_str()).unwrap_or("request failed");
        return (format!("Shodan HTTP {}: {msg}", status.as_u16()), true);
    }

    let services: Vec<Value> = v
        .get("data")
        .and_then(|d| d.as_array())
        .into_iter()
        .flatten()
        .take(20)
        .map(|item| {
            json!({
                "port": item.get("port"),
                "transport": item.get("transport"),
                "product": item.get("product"),
                "version": item.get("version"),
                "http_title": item.get("http").and_then(|h| h.get("title")),
                "http_status": item.get("http").and_then(|h| h.get("status")),
            })
        })
        .collect();
    let summary = json!({
        "ip": ip_str,
        "org": v.get("org"),
        "isp": v.get("isp"),
        "hostnames": v.get("hostnames"),
        "ports": v.get("ports"),
        "vulns": v.get("vulns"),
        "services": services,
    });
    let out = serde_json::to_string_pretty(&summary).unwrap_or_default();
    (truncate_utf8(&out, 8192).to_string(), false)
}

pub async fn run_custom_tool_dry(ctx: &ToolContext, key: &str, input: &Value) -> (String, bool) {
    let tool_name = format!("custom__{key}");
    let outcome = ctx
        .guard
        .check_tool_call(Some(ctx.task_id), &ctx.worker_name, &tool_name, input)
        .await;
    if let GuardOutcome::Deny { model_message, .. } = outcome {
        return (model_message, true);
    }
    exec_custom_tool(ctx, key, input).await
}

pub async fn run_custom_tool_ephemeral(
    ctx: &ToolContext,
    tool: &safeguard_storage::orchestration_ext::CustomTool,
    input: &Value,
) -> (String, bool) {
    let tool_name = format!("custom__{}", sanitize_mcp_part(&tool.key));
    let outcome = ctx
        .guard
        .check_tool_call(Some(ctx.task_id), &ctx.worker_name, &tool_name, input)
        .await;
    if let GuardOutcome::Deny { model_message, .. } = outcome {
        return (model_message, true);
    }
    exec_custom_tool_record(ctx, tool, input, false).await
}

async fn exec_custom_tool(ctx: &ToolContext, key: &str, input: &Value) -> (String, bool) {
    let norm_key = normalize_custom_tool_key(key);
    let tool = match ctx
        .storage
        .get_custom_tool(&norm_key)
        .ok()
        .flatten()
        .or_else(|| {
            (norm_key != key)
                .then(|| ctx.storage.get_custom_tool(key).ok().flatten())
                .flatten()
        }) {
        Some(t) => t,
        None => {
            let found = ctx.storage.list_custom_tools().ok().and_then(|list| {
                list.into_iter()
                    .find(|t| sanitize_mcp_part(&normalize_custom_tool_key(&t.key)) == norm_key)
            });
            let Some(t) = found else {
                return (format!("custom tool '{norm_key}' not found"), true);
            };
            t
        }
    };
    if !tool.enabled {
        return (format!("custom tool '{}' is disabled", tool.key), true);
    }
    exec_custom_tool_record(ctx, &tool, input, true).await
}

fn push_scalar_positional_args(val: &Value, out: &mut Vec<String>) {
    match val {
        Value::String(s) if !s.is_empty() => out.push(s.clone()),
        Value::Number(n) => out.push(n.to_string()),
        Value::Bool(b) => out.push(b.to_string()),
        Value::Array(arr) => {
            for item in arr {
                match item {
                    Value::String(s) if !s.is_empty() => out.push(s.clone()),
                    Value::Number(n) => out.push(n.to_string()),
                    Value::Bool(b) => out.push(b.to_string()),
                    _ => {}
                }
            }
        }
        _ => {}
    }
}

pub(crate) fn extract_positional_script_args(
    params_schema_json: &str,
    input: &Value,
) -> Vec<String> {
    let Some(obj) = input.as_object() else {
        return Vec::new();
    };
    let schema: Value = serde_json::from_str(params_schema_json).unwrap_or(Value::Null);
    let mut ordered: Vec<String> = Vec::new();
    let mut push_key = |k: &str| {
        if obj.contains_key(k) && !ordered.iter().any(|existing| existing == k) {
            ordered.push(k.to_string());
        }
    };

    if let Some(req) = schema.get("required").and_then(|v| v.as_array()) {
        for item in req {
            if let Some(k) = item.as_str() {
                push_key(k);
            }
        }
    }
    push_key("target");
    push_key("args");
    if let Some(props) = schema.get("properties").and_then(|v| v.as_object()) {
        for k in props.keys() {
            push_key(k);
        }
    }
    let mut extras: Vec<&str> = obj.keys().map(String::as_str).collect();
    extras.sort_unstable();
    for k in extras {
        push_key(k);
    }

    let mut out = Vec::new();
    for k in ordered {
        if let Some(v) = obj.get(&k) {
            push_scalar_positional_args(v, &mut out);
        }
    }
    out
}

async fn exec_custom_tool_record(
    ctx: &ToolContext,
    tool: &safeguard_storage::orchestration_ext::CustomTool,
    input: &Value,
    record_stats: bool,
) -> (String, bool) {
    let mut cmd = if tool.command_template.trim().is_empty() {
        "{{script}}".to_string()
    } else {
        tool.command_template.clone()
    };
    let mut any_placeholder_substituted = false;
    let mut envs = Vec::new();
    let bl = ctx.storage.blacklist_index();
    if let Some(obj) = input.as_object() {
        for (k, v) in obj {
            let raw_val = match v {
                Value::String(s) => s.clone(),
                _ => v.to_string(),
            };
            if let Some(hit) = bl.scan_text(&raw_val) {
                return (
                    format!(
                        "Blocked by Safeguard Asset Blacklist ({}): {}",
                        hit.name, hit.pattern
                    ),
                    true,
                );
            }
            let quoted = shell_quote_single(&raw_val);
            // Safely replace pre-quoted placeholders (`'{{k}}'` / `"{{k}}"`) first so single-quoting never unquotes.
            let p1 = format!("'{{{{{k}}}}}'");
            let p2 = format!("\"{{{{{k}}}}}\"");
            let p3 = format!("{{{{{k}}}}}");
            if cmd.contains(&p1) || cmd.contains(&p2) || cmd.contains(&p3) {
                any_placeholder_substituted = true;
            }
            cmd = cmd.replace(&p1, &quoted);
            cmd = cmd.replace(&p2, &quoted);
            cmd = cmd.replace(&p3, &quoted);
            let env_k: String = k
                .chars()
                .map(|c| {
                    if c.is_ascii_alphanumeric() {
                        c.to_ascii_uppercase()
                    } else {
                        '_'
                    }
                })
                .collect();
            envs.push((format!("SG_ARG_{env_k}"), raw_val));
        }
    }

    if !tool.script_body.trim().is_empty() {
        if let Some(hit) = bl.scan_text(&tool.script_body) {
            return (
                format!(
                    "Blocked by Safeguard Asset Blacklist in script_body ({}): {}",
                    hit.name, hit.pattern
                ),
                true,
            );
        }
        // Inspect script_body through Guard as a shell command before staging/execution.
        let script_guard = ctx
            .guard
            .check_tool_call(
                Some(ctx.task_id),
                &ctx.worker_name,
                "Bash",
                &json!({"command": tool.script_body}),
            )
            .await;
        if let GuardOutcome::Deny { model_message, .. } = script_guard {
            return (model_message, true);
        }

        let ws = task_workspace_root(&ctx.data_dir, ctx.task_id);
        let repaired_body = crate::evolution::repair_corrupted_pipefail_shebang(&tool.script_body);
        let staged_body = repaired_body.as_deref().unwrap_or(&tool.script_body);
        let is_py = crate::evolution::is_python_script(&tool.language, staged_body);
        let ext = if is_py { "py" } else { "sh" };
        let safe_key = sanitize_mcp_part(&normalize_custom_tool_key(&tool.key));
        let rel = format!(".scripts/{safe_key}.{ext}");
        if let Err(e) = ws_write(&ws, &rel, staged_body) {
            return (format!("failed to stage script body: {e}"), true);
        }
        let abs = ws.join(&rel);
        let py_bin = ctx
            .storage
            .get_setting("python_interpreter")
            .ok()
            .flatten()
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty())
            .unwrap_or_else(|| "python3".to_string());
        if py_bin.contains(|c: char| {
            c.is_whitespace() || matches!(c, ';' | '&' | '|' | '$' | '`' | '>' | '<' | '\n' | '\r' | '\'' | '"')
        }) {
            return (
                "invalid python_interpreter setting: contains shell metacharacters".into(),
                true,
            );
        }
        let runner = if is_py {
            py_bin
        } else if tool.language.trim().eq_ignore_ascii_case("sh") {
            "sh".to_string()
        } else {
            "bash".to_string()
        };
        let mut run_expr = format!(
            "{} {}",
            shell_quote_single(&runner),
            shell_quote_single(&abs.display().to_string())
        );
        if !any_placeholder_substituted && !staged_body.contains("SG_ARG_") {
            for arg in extract_positional_script_args(&tool.params_schema_json, input) {
                run_expr.push(' ');
                run_expr.push_str(&shell_quote_single(&arg));
            }
        }
        if cmd.contains("{{script}}") {
            cmd = cmd.replace("{{script}}", &run_expr);
        } else {
            cmd = format!("{run_expr} && {cmd}");
        }
    }

    if let Some(hit) = bl.scan_text(&cmd) {
        return (
            format!(
                "Blocked by Safeguard Asset Blacklist ({}): {}",
                hit.name, hit.pattern
            ),
            true,
        );
    }
    let rendered_guard = ctx
        .guard
        .check_tool_call(
            Some(ctx.task_id),
            &ctx.worker_name,
            "Bash",
            &json!({"command": cmd}),
        )
        .await;
    if let GuardOutcome::Deny { model_message, .. } = rendered_guard {
        return (model_message, true);
    }

    let t0 = std::time::Instant::now();
    let base_timeout = tool.timeout_seconds.clamp(1, 600) as u64;
    let eff_timeout_secs = if base_timeout <= 30
        && (tool.script_body.contains("sleep ")
            || tool.script_body.contains("r.jina.ai")
            || tool.script_body.contains("lite.duckduckgo.com"))
    {
        90
    } else {
        base_timeout
    };
    let (out, is_err) = run_shell_cmd(ctx, &cmd, eff_timeout_secs, &envs).await;
    let elapsed_ms = t0.elapsed().as_millis() as i64;
    if record_stats {
        let _ = ctx.storage.record_script_run(&tool.key, !is_err, elapsed_ms);
    }
    (out, is_err)
}

fn exec_list_tasks(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let lim = input.get("limit").and_then(|v| v.as_u64()).unwrap_or(20) as usize;
    match ctx.storage.list_tasks() {
        Ok(list) => {
            let slice: Vec<_> = list.into_iter().take(lim.clamp(1, 100)).collect();
            (serde_json::to_string(&slice).unwrap_or_default(), false)
        }
        Err(e) => (e.to_string(), true),
    }
}

fn exec_dispatch_task(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(ctrl) = &ctx.engine_ctrl else {
        return ("engine control unavailable".into(), true);
    };
    let Some(goal) = input
        .get("goal")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
    else {
        return ("missing goal".into(), true);
    };
    let title = input
        .get("title")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string)
        .unwrap_or_else(|| truncate_utf8(goal, 48).to_string());
    let agent_key = input
        .get("agent_key")
        .and_then(|v| v.as_str())
        .unwrap_or("worker")
        .to_string();
    let mut asset_ids: Vec<i64> = input
        .get("asset_ids")
        .and_then(|v| v.as_array())
        .map(|arr| arr.iter().filter_map(|x| x.as_i64()).collect())
        .unwrap_or_default();
    if asset_ids.is_empty()
        && let Some(cat_raw) = input.get("category").and_then(|v| v.as_str())
        && let Ok(cat) = AssetCategory::parse_str(cat_raw)
    {
        let only_unproc = input
            .get("only_unprocessed")
            .and_then(|v| v.as_bool())
            .unwrap_or(true);
        asset_ids = ctx
            .storage
            .list_asset_ids_by_category(cat, only_unproc, 200)
            .unwrap_or_default();
    }
    let collection_ids: Vec<i64> = input
        .get("collection_ids")
        .and_then(|v| v.as_array())
        .map(|arr| arr.iter().filter_map(|x| x.as_i64()).collect())
        .unwrap_or_default();
    let max_workers = input
        .get("max_workers")
        .and_then(|v| v.as_u64())
        .unwrap_or(3)
        .clamp(1, 16) as usize;

    match ctrl.dispatch_task(
        title,
        goal.to_string(),
        agent_key.clone(),
        asset_ids.clone(),
        collection_ids,
        max_workers,
    ) {
        Ok(tid) => (
            json!({
                "task_id": tid,
                "agent_key": agent_key,
                "attached_assets": asset_ids.len(),
                "status": "running"
            })
            .to_string(),
            false,
        ),
        Err(e) => (e, true),
    }
}

async fn exec_continue_task(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(ctrl) = &ctx.engine_ctrl else {
        return ("engine control unavailable".into(), true);
    };
    let tid = input
        .get("task_id")
        .and_then(|v| v.as_i64())
        .filter(|&id| id > 0)
        .or_else(|| (ctx.task_id > 0).then_some(ctx.task_id));
    let Some(task_id) = tid else {
        return ("missing task_id".into(), true);
    };
    let instruction = input
        .get("instruction")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let max_workers = input
        .get("max_workers")
        .and_then(|v| v.as_u64())
        .map(|w| (w as usize).clamp(1, 64));

    match ctrl.continue_task_ctrl(task_id, instruction, max_workers).await {
        Ok(v) => (serde_json::to_string(&v).unwrap_or_default(), false),
        Err(e) => (e, true),
    }
}

async fn exec_retest_finding(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(fid) = input.get("finding_id").and_then(|v| v.as_i64()) else {
        return ("missing finding_id".into(), true);
    };
    let note = input
        .get("note")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    let finding = match ctx.storage.get_finding(fid) {
        Ok(Some(f)) => f,
        Ok(None) => return (format!("finding #{fid} not found"), true),
        Err(e) => return (e.to_string(), true),
    };
    let parent_call_id = ctx
        .active_call_id
        .lock()
        .map(|g| g.clone())
        .unwrap_or_default();
    let eff_tid = finding.task_id.or((ctx.task_id > 0).then_some(ctx.task_id));
    let prov = ctx
        .engine_ctrl
        .as_ref()
        .and_then(|c| c.provider_for_agent_ctrl("retester", eff_tid));
    let Some(prov) = prov else {
        return ("未配置可用的 LLM 模型配置，无法执行复测".into(), true);
    };
    let t0 = std::time::Instant::now();
    match crate::retester::run_finding_retest_with_context_traced(
        ctx.storage.clone(),
        ctx.guard.clone(),
        ctx.processes.clone(),
        ctx.http_client.clone(),
        prov,
        finding,
        note.clone(),
        ctx.proxy_addr.clone(),
        ctx.ca_pem_path.clone(),
        ctx.skill_dir.clone(),
        ctx.data_dir.clone(),
        ctx.events.clone(),
        ctx.conversation_id,
        ctx.live_steps.clone(),
        Some(ctx.cancel_rx.clone()),
        parent_call_id.clone(),
    )
    .await
    {
        Ok((rt, child_traces)) => {
            let branch = crate::runner::ToolTraceEntry {
                span_id: crate::runner::next_span_id("retest-branch"),
                parent_span_id: parent_call_id,
                agent_key: "retester".into(),
                agent_name: "漏洞复测专家".into(),
                tool: "handoff".into(),
                input_preview: truncate_utf8(&format!("finding #{fid} {note}"), 240).to_string(),
                output_preview: truncate_utf8(&rt.summary, 400).to_string(),
                is_error: rt.status != "completed",
                duration_ms: t0.elapsed().as_millis() as u64,
                children: child_traces.into_iter().take(24).collect(),
            };
            if let Ok(mut slot) = ctx.last_child_traces.lock() {
                slot.push(branch);
            }
            (serde_json::to_string(&rt).unwrap_or_default(), false)
        }
        Err(e) => (e, true),
    }
}

fn parse_delegate_req(ctx: &ToolContext, input: &Value) -> Result<DelegateAgentReq, String> {
    let target_key = input
        .get("agent_key")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .ok_or_else(|| "missing agent_key".to_string())?;
    let task_prompt = input
        .get("task")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .ok_or_else(|| "missing task".to_string())?;
    let extra_context = input
        .get("context")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .unwrap_or("")
        .to_string();
    let finding_ids: Vec<i64> = input
        .get("finding_ids")
        .and_then(|v| v.as_array())
        .map(|arr| {
            arr.iter()
                .filter_map(|x| x.as_i64())
                .filter(|&id| id > 0)
                .collect()
        })
        .unwrap_or_default();
    let max_turns_override = input
        .get("max_turns")
        .and_then(|v| v.as_u64())
        .map(|n| (n as usize).clamp(2, 20));
    let parent_span_id = ctx
        .active_call_id
        .lock()
        .map(|g| g.clone())
        .unwrap_or_default();

    Ok(DelegateAgentReq {
        target_agent_key: target_key.to_string(),
        caller_worker: ctx.worker_name.clone(),
        task_prompt: task_prompt.to_string(),
        extra_context,
        finding_ids,
        task_id: ctx.task_id,
        owner_node_id: ctx.owner_node_id,
        parent_span_id,
        conversation_id: ctx.conversation_id,
        live_steps: ctx.live_steps.clone(),
        delegation_depth: ctx.delegation_depth,
        max_turns_override,
        cancel_rx: ctx.cancel_rx.clone(),
    })
}

async fn exec_delegate_agent(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(ctrl) = &ctx.engine_ctrl else {
        return ("engine control unavailable".into(), true);
    };
    let req = match parse_delegate_req(ctx, input) {
        Ok(r) => r,
        Err(e) => return (e, true),
    };
    let task_preview = truncate_utf8(req.task_prompt.trim(), 240).to_string();
    let parent_call_id = req.parent_span_id.clone();
    match ctrl.delegate_agent_ctrl(req).await {
        Ok(mut out) => {
            let branch = crate::runner::ToolTraceEntry {
                span_id: crate::runner::next_span_id("branch"),
                parent_span_id: parent_call_id,
                agent_key: out.agent_key.clone(),
                agent_name: out.agent_name.clone(),
                tool: "handoff".into(),
                input_preview: task_preview,
                output_preview: truncate_utf8(&out.summary, 400).to_string(),
                is_error: out.status != "completed",
                duration_ms: out.duration_ms,
                children: out.tool_traces.iter().take(24).cloned().collect(),
            };
            if let Ok(mut slot) = ctx.last_child_traces.lock() {
                slot.push(branch);
            }
            if out.tool_traces.len() > 10 {
                let drain_n = out.tool_traces.len() - 10;
                out.tool_traces.drain(..drain_n);
            }
            (serde_json::to_string(&out).unwrap_or_default(), false)
        }
        Err(e) => (e, true),
    }
}

async fn exec_delegate_parallel(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(ctrl) = ctx.engine_ctrl.clone() else {
        return ("engine control unavailable".into(), true);
    };
    let Some(arr) = input.get("tasks").and_then(|v| v.as_array()) else {
        return ("missing tasks array".into(), true);
    };
    if arr.is_empty() || arr.len() > 6 {
        return ("tasks array must contain 1..=6 items".into(), true);
    }
    let mut reqs = Vec::with_capacity(arr.len());
    for (idx, item) in arr.iter().enumerate() {
        match parse_delegate_req(ctx, item) {
            Ok(r) => reqs.push(r),
            Err(e) => return (format!("tasks[{idx}]: {e}"), true),
        }
    }
    let futs = reqs.into_iter().map(|req| {
        let ctrl = ctrl.clone();
        let ak = req.target_agent_key.clone();
        let parent_call_id = req.parent_span_id.clone();
        let task_preview = truncate_utf8(req.task_prompt.trim(), 240).to_string();
        async move {
            match ctrl.delegate_agent_ctrl(req).await {
                Ok(mut out) => {
                    let branch = crate::runner::ToolTraceEntry {
                        span_id: crate::runner::next_span_id("branch"),
                        parent_span_id: parent_call_id,
                        agent_key: out.agent_key.clone(),
                        agent_name: out.agent_name.clone(),
                        tool: "handoff".into(),
                        input_preview: task_preview,
                        output_preview: truncate_utf8(&out.summary, 400).to_string(),
                        is_error: out.status != "completed",
                        duration_ms: out.duration_ms,
                        children: out.tool_traces.iter().take(24).cloned().collect(),
                    };
                    if out.tool_traces.len() > 10 {
                        let drain_n = out.tool_traces.len() - 10;
                        out.tool_traces.drain(..drain_n);
                    }
                    let val = json!({
                        "ok": true,
                        "agent_key": out.agent_key,
                        "agent_name": out.agent_name,
                        "status": out.status,
                        "duration_ms": out.duration_ms,
                        "tool_calls_count": out.tool_calls_count,
                        "summary": out.summary,
                        "tool_traces": out.tool_traces,
                    });
                    (val, branch)
                }
                Err(e) => {
                    let branch = crate::runner::ToolTraceEntry {
                        span_id: crate::runner::next_span_id("branch"),
                        parent_span_id: parent_call_id,
                        agent_key: ak.clone(),
                        agent_name: ak.clone(),
                        tool: "handoff".into(),
                        input_preview: task_preview,
                        output_preview: truncate_utf8(&e, 400).to_string(),
                        is_error: true,
                        duration_ms: 0,
                        children: Vec::new(),
                    };
                    let val = json!({
                        "ok": false,
                        "agent_key": ak,
                        "error": e,
                    });
                    (val, branch)
                }
            }
        }
    });
    let pairs: Vec<(Value, crate::runner::ToolTraceEntry)> =
        futures_util::future::join_all(futs).await;
    let mut results = Vec::with_capacity(pairs.len());
    let mut branches = Vec::with_capacity(pairs.len());
    for (val, branch) in pairs {
        results.push(val);
        branches.push(branch);
    }
    if let Ok(mut slot) = ctx.last_child_traces.lock() {
        slot.extend(branches);
    }
    let total = results.len();
    let succeeded = results
        .iter()
        .filter(|r| r.get("ok").and_then(|v| v.as_bool()).unwrap_or(false))
        .count();
    (
        json!({
            "total": total,
            "succeeded": succeeded,
            "results": results,
        })
        .to_string(),
        succeeded == 0,
    )
}

fn exec_control_task(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(ctrl) = &ctx.engine_ctrl else {
        return ("engine control unavailable".into(), true);
    };
    let Some(tid) = input.get("task_id").and_then(|v| v.as_i64()) else {
        return ("missing task_id".into(), true);
    };
    let Some(action) = input.get("action").and_then(|v| v.as_str()) else {
        return ("missing action".into(), true);
    };
    match ctrl.control_task_sync(tid, action.to_string()) {
        Ok(()) => (json!({"ok": true, "task_id": tid, "action": action}).to_string(), false),
        Err(e) => (e, true),
    }
}

fn exec_list_agents(ctx: &ToolContext) -> (String, bool) {
    match ctx.storage.list_agents() {
        Ok(list) => {
            let brief: Vec<Value> = list
                .into_iter()
                .map(|a| {
                    json!({
                        "key": a.key,
                        "name": a.name,
                        "role": a.role,
                        "enabled": a.enabled,
                        "description": a.description,
                        "tool_groups": a.tool_groups,
                        "scripts_count": a.scripts.len(),
                        "skills_count": a.skills.len(),
                    })
                })
                .collect();
            (serde_json::to_string(&brief).unwrap_or_default(), false)
        }
        Err(e) => (e.to_string(), true),
    }
}

fn exec_list_scripts(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let cat_filter = input
        .get("category")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_ascii_lowercase())
        .filter(|s| !s.is_empty());
    let q_filter = input
        .get("query")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_ascii_lowercase())
        .filter(|s| !s.is_empty());
    match ctx.storage.list_custom_tools() {
        Ok(list) => {
            let filtered: Vec<_> = list
                .into_iter()
                .filter(|s| {
                    if let Some(ref c) = cat_filter
                        && s.category.to_ascii_lowercase() != *c
                    {
                        return false;
                    }
                    if let Some(ref q) = q_filter {
                        let hay = format!(
                            "{} {} {} {}",
                            s.key,
                            s.name,
                            s.description,
                            s.tags.join(" ")
                        )
                        .to_ascii_lowercase();
                        if !hay.contains(q) {
                            return false;
                        }
                    }
                    true
                })
                .collect();
            (serde_json::to_string(&filtered).unwrap_or_default(), false)
        }
        Err(e) => (e.to_string(), true),
    }
}

fn validate_reusable_script_syntax(
    language: &str,
    script_body: &str,
    command_template: &str,
) -> Result<(), String> {
    let tpl = command_template.trim();
    if !tpl.is_empty() && !tpl.contains("{{script}}") {
        return Ok(());
    }
    if let Some(first_code) = script_body
        .lines()
        .map(str::trim)
        .find(|l| !l.is_empty() && !l.starts_with('#'))
        && let Some(ch) = first_code.chars().next()
        && (('\u{4e00}'..='\u{9fff}').contains(&ch) || ('\u{2460}'..='\u{2473}').contains(&ch))
    {
        return Err(
            "script_body 首行是中文说明而非可执行代码；纯方法论/排查清单请调用 save_skill 保存为 Skill 手册。".into(),
        );
    }

    let is_py = crate::evolution::is_python_script(language, script_body);
    let ext = if is_py { "py" } else { "sh" };
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_nanos();
    let chk_dir = std::env::temp_dir().join(format!("sg_syn_{}_{}", std::process::id(), nanos));
    if std::fs::create_dir_all(&chk_dir).is_err() {
        return Ok(());
    }
    let chk_file = chk_dir.join(format!("check.{ext}"));
    if std::fs::write(&chk_file, script_body).is_err() {
        let _ = std::fs::remove_dir_all(&chk_dir);
        return Ok(());
    }

    let out_res = if is_py {
        std::process::Command::new("python3")
            .args([
                "-c",
                "import py_compile, sys; py_compile.compile(sys.argv[1], cfile=sys.argv[2], doraise=True)",
                &chk_file.display().to_string(),
                &chk_dir.join("out.pyc").display().to_string(),
            ])
            .output()
    } else if language.trim().eq_ignore_ascii_case("sh") {
        std::process::Command::new("sh")
            .arg("-n")
            .arg(&chk_file)
            .output()
    } else {
        std::process::Command::new("bash")
            .arg("-n")
            .arg(&chk_file)
            .output()
    };
    let _ = std::fs::remove_dir_all(&chk_dir);

    if let Ok(output) = out_res
        && !output.status.success()
    {
        let err_msg = String::from_utf8_lossy(&output.stderr).trim().to_string();
        return Err(format!(
            "【脚本语法校验失败】{}；请修复语法后再调用 save_reusable_script，或改用 save_skill 保存方法论文档。",
            if err_msg.is_empty() {
                "syntax check failed".to_string()
            } else {
                truncate_utf8(&err_msg, 300).to_string()
            }
        ));
    }
    Ok(())
}

fn exec_save_reusable_script(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(raw_key) = input.get("key").and_then(|v| v.as_str()) else {
        return ("missing key".into(), true);
    };
    let key = normalize_custom_tool_key(raw_key);
    if key.is_empty() {
        return ("missing key".into(), true);
    }
    let Some(name) = input.get("name").and_then(|v| v.as_str()) else {
        return ("missing name".into(), true);
    };
    let script_body = input
        .get("script_body")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    let command_template = input
        .get("command_template")
        .and_then(|v| v.as_str())
        .unwrap_or("{{script}}")
        .to_string();
    let language = input
        .get("language")
        .and_then(|v| v.as_str())
        .unwrap_or("bash")
        .to_string();
    if crate::capabilities::is_placeholder_script_body(&script_body, &command_template) {
        return (
            "【拒绝保存占位脚本】script_body 必须包含实际可执行命令或代码，不能仅写注释或 echo 占位提示；若沉淀方法论/排查流程请调用 save_skill 保存为 Skill 手册。".into(),
            true,
        );
    }
    if let Err(msg) = validate_reusable_script_syntax(&language, &script_body, &command_template) {
        return (msg, true);
    }
    let tags: Vec<String> = input
        .get("tags")
        .and_then(|v| v.as_array())
        .map(|arr| {
            arr.iter()
                .filter_map(|x| x.as_str().map(str::to_string))
                .collect()
        })
        .unwrap_or_default();

    let req = SaveCustomTool {
        key,
        name: name.to_string(),
        description: input
            .get("description")
            .and_then(|v| v.as_str())
            .unwrap_or("")
            .to_string(),
        command_template,
        params_schema_json: input
            .get("params_schema_json")
            .and_then(|v| v.as_str())
            .unwrap_or(r#"{"type":"object","properties":{"target":{"type":"string"}}}"#)
            .to_string(),
        enabled: true,
        timeout_seconds: input
            .get("timeout_seconds")
            .and_then(|v| v.as_i64())
            .unwrap_or(90)
            .clamp(1, 600) as i32,
        category: input
            .get("category")
            .and_then(|v| v.as_str())
            .unwrap_or("general")
            .to_string(),
        language,
        script_body,
        tags,
        source: "agent".into(),
    };
    match ctx.storage.save_custom_tool(&req) {
        Ok(saved) => (
            json!({ "saved": true, "key": saved.key, "tool_name": format!("custom__{}", saved.key) }).to_string(),
            false,
        ),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_save_skill(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(name_raw) = input.get("name").and_then(|v| v.as_str()) else {
        return ("missing name".into(), true);
    };
    let name = name_raw.trim();
    if name.is_empty()
        || name.len() > 64
        || !name
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || c == '-' || c == '_')
    {
        return (
            "skill name must be 1..=64 chars of [a-zA-Z0-9_-]".into(),
            true,
        );
    }
    let Some(content) = input.get("content").and_then(|v| v.as_str()) else {
        return ("missing content".into(), true);
    };
    if content.len() > 256 * 1024 {
        return ("skill content exceeds 256 KiB cap".into(), true);
    }
    let dir = ctx.skill_dir.join(name);
    let skill_md = dir.join("SKILL.md");
    let allow_overwrite = input
        .get("overwrite")
        .and_then(|v| v.as_bool())
        .unwrap_or(false);
    if skill_md.exists() && !allow_overwrite {
        return (
            format!("skill '{name}' already exists; pass overwrite=true or use evolution proposal"),
            true,
        );
    }
    if let Ok(meta) = std::fs::symlink_metadata(&dir)
        && meta.file_type().is_symlink()
    {
        return ("refusing to write through skill directory symlink".into(), true);
    }
    if let Err(e) = std::fs::create_dir_all(&dir) {
        return (format!("create skill dir: {e}"), true);
    }
    if let Ok(meta) = std::fs::symlink_metadata(&skill_md)
        && meta.file_type().is_symlink()
    {
        return ("refusing to write through SKILL.md symlink".into(), true);
    }
    let body = if content.trim_start().starts_with("---") {
        content.to_string()
    } else {
        format!("---\nname: {name}\ndescription: {name}\n---\n\n{content}")
    };
    match std::fs::write(&skill_md, body) {
        Ok(()) => (json!({ "saved": true, "name": name }).to_string(), false),
        Err(e) => (format!("write SKILL.md: {e}"), true),
    }
}

fn exec_update_asset_triage(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let ids: Vec<i64> = input
        .get("asset_ids")
        .and_then(|v| v.as_array())
        .map(|arr| arr.iter().filter_map(|x| x.as_i64()).collect())
        .unwrap_or_default();
    if ids.is_empty() {
        return ("missing asset_ids".into(), true);
    }
    let cat = match input.get("category").and_then(|v| v.as_str()) {
        Some(raw) if !raw.trim().is_empty() => match AssetCategory::parse_str(raw) {
            Ok(c) => Some(c),
            Err(e) => return (e.to_string(), true),
        },
        _ => None,
    };
    let triage = match input.get("triage_status").and_then(|v| v.as_str()) {
        Some(raw) if !raw.trim().is_empty() => match AssetTriageStatus::parse_str(raw) {
            Ok(ts) => Some(ts.as_str().to_string()),
            Err(e) => return (e.to_string(), true),
        },
        _ => None,
    };
    let tags: Option<Vec<String>> = input
        .get("tags")
        .and_then(|v| v.as_array())
        .map(|arr| {
            arr.iter()
                .filter_map(|x| x.as_str().map(str::to_string))
                .collect()
        });
    match ctx
        .storage
        .batch_update_assets_triage(&ids, cat, triage.as_deref(), tags.as_deref())
    {
        Ok(n) => (json!({ "updated": n }).to_string(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_list_reports(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let status = input.get("status").and_then(|v| v.as_str());
    let limit = input.get("limit").and_then(|v| v.as_u64()).unwrap_or(20) as usize;
    match ctx.storage.list_action_reports(status, None, None, limit) {
        Ok(items) => (serde_json::to_string(&items).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

async fn exec_generate_action_report(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let task_id = input
        .get("task_id")
        .and_then(|v| v.as_i64())
        .or((ctx.task_id > 0).then_some(ctx.task_id));
    let asset_ids: Vec<i64> = input
        .get("asset_ids")
        .and_then(|v| v.as_array())
        .map(|arr| arr.iter().filter_map(|x| x.as_i64()).collect())
        .unwrap_or_default();
    let title_opt = input
        .get("title")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty());
    let risk_level = input
        .get("risk_level")
        .and_then(|v| v.as_str())
        .unwrap_or("info")
        .to_string();
    let what_is_it = input
        .get("what_is_it")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    let what_can_it_do = input
        .get("what_can_it_do")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    let how_to_use = input
        .get("how_to_use")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    let next_steps = input
        .get("next_steps")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .to_string();
    let retest_candidates = input
        .get("retest_candidates")
        .and_then(|v| v.as_bool())
        .unwrap_or(false);

    if what_is_it.trim().is_empty() && how_to_use.trim().is_empty() {
        let prov = ctx
            .engine_ctrl
            .as_ref()
            .and_then(|c| c.provider_for_agent_ctrl("reporter", task_id));
        if retest_candidates
            && let Some(rt_prov) = ctx
                .engine_ctrl
                .as_ref()
                .and_then(|c| c.provider_for_agent_ctrl("retester", task_id))
                .or_else(|| prov.clone())
        {
            let _ = crate::retester::retest_top_candidates_for_report(
                ctx.storage.clone(),
                ctx.guard.clone(),
                ctx.processes.clone(),
                ctx.http_client.clone(),
                rt_prov,
                task_id,
                5,
                ctx.proxy_addr.clone(),
                ctx.ca_pem_path.clone(),
                ctx.skill_dir.clone(),
                ctx.data_dir.clone(),
            )
            .await;
        }
        let aids_slice = (!asset_ids.is_empty()).then_some(asset_ids.as_slice());
        return match crate::plain_report::generate_plain_report(
            &ctx.storage,
            prov.as_ref(),
            task_id,
            aids_slice,
            title_opt,
        )
        .await
        {
            Ok(r) => {
                if let Some(bus) = &ctx.events {
                    let _ = bus.send(ServerEvent::ReportGenerated {
                        report_id: r.id,
                        task_id: r.task_id,
                        title: r.title.clone(),
                        ts: Storage::now_ts(),
                    });
                }
                (serde_json::to_string(&r).unwrap_or_default(), false)
            }
            Err(e) => (e, true),
        };
    }

    let title = title_opt.unwrap_or("行动分析简报").to_string();
    let markdown = crate::plain_report::render_plain_markdown(
        &title,
        &risk_level,
        &[],
        &what_is_it,
        &what_can_it_do,
        &how_to_use,
        &next_steps,
    );
    let finding_count = task_id
        .and_then(|tid| ctx.storage.list_findings(Some(tid), 500).ok())
        .map(|f| f.len() as i64)
        .unwrap_or(0);
    match ctx.storage.create_action_report(&NewActionReport {
        task_id,
        title,
        risk_level,
        asset_count: asset_ids.len() as i64,
        finding_count,
        asset_ids,
        loot_items: Vec::new(),
        what_is_it,
        what_can_it_do,
        how_to_use,
        next_steps,
        markdown,
        generated_by: ctx.worker_name.clone(),
    }) {
        Ok(r) => {
            if let Some(bus) = &ctx.events {
                let _ = bus.send(ServerEvent::ReportGenerated {
                    report_id: r.id,
                    task_id: r.task_id,
                    title: r.title.clone(),
                    ts: Storage::now_ts(),
                });
            }
            (serde_json::to_string(&r).unwrap_or_default(), false)
        }
        Err(e) => (e.to_string(), true),
    }
}

fn conv_context_ids_and_report(ctx: &ToolContext) -> (Vec<i64>, Option<i64>) {
    if let Some(cid) = ctx.conversation_id
        && let Ok(Some(conv)) = ctx.storage.get_conversation(cid)
    {
        return (conv.context_finding_ids, conv.source_report_id);
    }
    (Vec::new(), None)
}

fn parse_str_array(val: Option<&Value>) -> Vec<String> {
    let Some(arr) = val.and_then(|v| v.as_array()) else {
        return Vec::new();
    };
    arr.iter()
        .filter_map(|x| x.as_str().map(|s| s.trim().to_string()))
        .filter(|s| !s.is_empty())
        .collect()
}

fn exec_update_finding_intel(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let (conv_fids, source_report_id) = conv_context_ids_and_report(ctx);
    let fid_opt = input
        .get("finding_id")
        .and_then(|v| v.as_i64())
        .filter(|&n| n > 0)
        .or_else(|| (conv_fids.len() == 1).then_some(conv_fids[0]));
    let Some(finding_id) = fid_opt else {
        return ("missing finding_id for update_finding_intel".into(), true);
    };

    let liveness = input
        .get("liveness")
        .and_then(|v| v.as_str())
        .map(FindingLiveness::parse_str);
    let value_tier = input
        .get("value_tier")
        .and_then(|v| v.as_str())
        .map(ValueTier::parse_str);
    let status_override = input
        .get("status")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let quota_summary = input
        .get("quota_summary")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let capability_note = input
        .get("capability_note")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let verify_proof = input
        .get("verify_proof")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let verify_cmd = input
        .get("verify_cmd")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let related_resources = parse_str_array(input.get("related_resources"));
    let sync_briefing = input
        .get("sync_briefing")
        .and_then(|v| v.as_bool())
        .unwrap_or(true);
    let change_summary = input
        .get("change_summary")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .or_else(|| quota_summary.clone())
        .or_else(|| {
            (!related_resources.is_empty())
                .then(|| format!("核实更新战果 #{finding_id}，筛出 {} 项关联资源", related_resources.len()))
        });

    let patch = FindingIntelPatch {
        liveness,
        value_tier,
        status_override,
        quota_summary: quota_summary.clone(),
        capability_note: capability_note.clone(),
        verify_proof: verify_proof.clone(),
        verify_cmd: verify_cmd.clone(),
        related_resources: related_resources.clone(),
        valuation_patch: input
            .get("valuation")
            .cloned()
            .filter(|v| v.is_object()),
        evidence_patch: input
            .get("evidence")
            .cloned()
            .filter(|v| v.is_object()),
        summary_note: input
            .get("summary_note")
            .and_then(|v| v.as_str())
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty()),
        verifier_id: Some(format!("conv:{}", ctx.worker_name)),
    };

    let updated = match ctx.storage.update_finding_intel(finding_id, &patch) {
        Ok(Some(f)) => f,
        Ok(None) => return (format!("finding #{finding_id} not found"), true),
        Err(e) => return (e.to_string(), true),
    };

    if let Some(bus) = &ctx.events {
        let _ = bus.send(ServerEvent::FindingVerified {
            finding_id: updated.id,
            task_id: updated.task_id.or((ctx.task_id > 0).then_some(ctx.task_id)),
            stage: updated.stage.clone(),
            liveness: updated.liveness.clone(),
            value_tier: updated.value_tier.clone(),
            verifier_id: updated.verifier_id.clone(),
            ts: Storage::now_ts(),
        });
    }

    let mut synced_report = None;
    if sync_briefing
        && let Ok(Some(rpt)) = ctx.storage.sync_finding_into_action_report(
            finding_id,
            source_report_id,
            change_summary.as_deref(),
            capability_note.as_deref(),
            verify_proof.as_deref(),
            verify_cmd.as_deref(),
        )
    {
        let final_rpt = crate::plain_report::refresh_action_report_markdown(&ctx.storage, rpt.id)
            .ok()
            .flatten()
            .unwrap_or(rpt);
        if let Some(bus) = &ctx.events {
            let _ = bus.send(ServerEvent::ReportGenerated {
                report_id: final_rpt.id,
                task_id: final_rpt.task_id,
                title: final_rpt.title.clone(),
                ts: Storage::now_ts(),
            });
        }
        synced_report = Some(final_rpt);
    }

    let related_cnt = updated
        .valuation
        .get("related_resources_count")
        .and_then(|v| v.as_u64())
        .unwrap_or(related_resources.len() as u64);

    (
        serde_json::to_string(&json!({
            "ok": true,
            "tool_receipt": "finding_intel_synced",
            "finding_id": updated.id,
            "title": updated.title,
            "liveness": updated.liveness,
            "value_tier": updated.value_tier,
            "status": updated.status,
            "quota_summary": updated.valuation.get("quota_summary").and_then(|v| v.as_str()).unwrap_or(""),
            "related_resources_count": related_cnt,
            "report_id": synced_report.as_ref().map(|r| r.id),
            "report_revision": synced_report.as_ref().map(|r| r.revision),
            "change_summary": synced_report.as_ref().map(|r| r.change_summary.as_str()).unwrap_or(""),
        }))
        .unwrap_or_default(),
        false,
    )
}

async fn exec_sync_task_briefing(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let (conv_fids, conv_report_id) = conv_context_ids_and_report(ctx);
    let report_id_opt = input
        .get("report_id")
        .and_then(|v| v.as_i64())
        .filter(|&n| n > 0)
        .or(conv_report_id);
    let finding_id_opt = input
        .get("finding_id")
        .and_then(|v| v.as_i64())
        .filter(|&n| n > 0)
        .or_else(|| conv_fids.first().copied());
    let task_id_opt = input
        .get("task_id")
        .and_then(|v| v.as_i64())
        .filter(|&n| n > 0)
        .or((ctx.task_id > 0).then_some(ctx.task_id))
        .or_else(|| {
            finding_id_opt
                .and_then(|fid| ctx.storage.get_finding(fid).ok().flatten())
                .and_then(|f| f.task_id)
        });
    let change_summary = input
        .get("change_summary")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let cap_ov = input
        .get("capability_override")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let proof_ov = input
        .get("verify_proof_override")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());
    let cmd_ov = input
        .get("verify_cmd_override")
        .and_then(|v| v.as_str())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty());

    let mut report_opt = if let Some(fid) = finding_id_opt {
        ctx.storage
            .sync_finding_into_action_report(
                fid,
                report_id_opt,
                change_summary.as_deref(),
                cap_ov.as_deref(),
                proof_ov.as_deref(),
                cmd_ov.as_deref(),
            )
            .ok()
            .flatten()
    } else {
        None
    };

    if report_opt.is_none()
        && let Some(rid) = report_id_opt
    {
        report_opt = ctx
            .storage
            .sync_action_report_now(rid, change_summary.as_deref())
            .ok()
            .flatten();
    }

    if report_opt.is_none()
        && let Some(tid) = task_id_opt
    {
        let prov = ctx
            .engine_ctrl
            .as_ref()
            .and_then(|c| c.provider_for_agent_ctrl("reporter", Some(tid)));
        let title = input
            .get("title")
            .and_then(|v| v.as_str())
            .map(str::trim)
            .filter(|s| !s.is_empty());
        report_opt = crate::plain_report::generate_plain_report(
            &ctx.storage,
            prov.as_ref(),
            Some(tid),
            None,
            title,
        )
        .await
        .ok();
    }

    let Some(rpt) = report_opt else {
        return ("no matching action report or task found to sync".into(), true);
    };
    let final_rpt = crate::plain_report::refresh_action_report_markdown(&ctx.storage, rpt.id)
        .ok()
        .flatten()
        .unwrap_or(rpt);
    if let Some(bus) = &ctx.events {
        let _ = bus.send(ServerEvent::ReportGenerated {
            report_id: final_rpt.id,
            task_id: final_rpt.task_id,
            title: final_rpt.title.clone(),
            ts: Storage::now_ts(),
        });
    }
    (
        serde_json::to_string(&json!({
            "ok": true,
            "tool_receipt": "briefing_synced",
            "report_id": final_rpt.id,
            "revision": final_rpt.revision,
            "title": final_rpt.title,
            "change_summary": final_rpt.change_summary,
        }))
        .unwrap_or_default(),
        false,
    )
}

async fn exec_analyze_evolution(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let tid = input
        .get("task_id")
        .and_then(|v| v.as_i64())
        .or((ctx.task_id > 0).then_some(ctx.task_id));
    match crate::evolution::analyze_and_propose(&ctx.storage, &ctx.skill_dir, None, tid).await {
        Ok(created) => {
            let pending = ctx
                .storage
                .list_evolution_proposals(Some("pending"), 20)
                .unwrap_or_default();
            (
                json!({
                    "newly_proposed": created.len(),
                    "pending_total": pending.len(),
                    "proposals": pending
                })
                .to_string(),
                false,
            )
        }
        Err(e) => (e, true),
    }
}

fn exec_propose_evolution(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(kind) = input.get("kind").and_then(|v| v.as_str()) else {
        return ("missing kind".into(), true);
    };
    let Some(target_key) = input.get("target_key").and_then(|v| v.as_str()) else {
        return ("missing target_key".into(), true);
    };
    let Some(title) = input.get("title").and_then(|v| v.as_str()) else {
        return ("missing title".into(), true);
    };
    match ctx.storage.create_evolution_proposal(&NewEvolutionProposal {
        kind: kind.to_string(),
        target_key: target_key.to_string(),
        title: title.to_string(),
        rationale: input
            .get("rationale")
            .and_then(|v| v.as_str())
            .unwrap_or("")
            .to_string(),
        evidence: json!({ "by": ctx.worker_name }),
        before_text: input
            .get("before_text")
            .and_then(|v| v.as_str())
            .unwrap_or("")
            .to_string(),
        after_text: input
            .get("after_text")
            .and_then(|v| v.as_str())
            .unwrap_or("")
            .to_string(),
        payload: input.get("payload").cloned().unwrap_or_else(|| json!({})),
        source_task_id: (ctx.task_id > 0).then_some(ctx.task_id),
    }) {
        Ok(p) => (serde_json::to_string(&p).unwrap_or_default(), false),
        Err(e) => (e.to_string(), true),
    }
}

fn shell_quote_single(s: &str) -> String {
    format!("'{}'", s.replace('\'', "'\"'\"'"))
}

fn exec_submit_retest(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(rid) = ctx.retest_id else {
        return ("not in a retest session".into(), true);
    };
    let verdict = input
        .get("verdict")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .trim()
        .to_ascii_lowercase();
    if !matches!(verdict.as_str(), "reproducible" | "fixed" | "inconclusive") {
        return (
            format!("invalid verdict '{verdict}': must be reproducible, fixed, or inconclusive"),
            true,
        );
    }
    let probes = ctx
        .counters
        .lock()
        .map(|c| c.probes_executed)
        .unwrap_or(0);
    if matches!(verdict.as_str(), "reproducible" | "fixed") && probes == 0 {
        return (
            "拒绝提交空口复测结论：在提交 reproducible 或 fixed 前，必须先调用 Bash 或 web_fetch 执行至少一次真实复现验证探针。".into(),
            true,
        );
    }
    let summary = input
        .get("summary")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .trim();
    if summary.is_empty() {
        return ("missing non-empty summary for retest verdict".into(), true);
    }
    let evidence = input.get("evidence").cloned().unwrap_or(Value::Null);
    let explicit_liveness = input
        .get("liveness")
        .and_then(|v| v.as_str())
        .map(FindingLiveness::parse_str);
    let explicit_tier = input
        .get("value_tier")
        .and_then(|v| v.as_str())
        .map(ValueTier::parse_str);
    let proof_traffic_id = input
        .get("proof_traffic_id")
        .and_then(|v| v.as_i64())
        .or_else(|| evidence.get("proof_traffic_id").and_then(|v| v.as_i64()));
    let valuation = input
        .get("valuation")
        .cloned()
        .filter(|v| v.is_object())
        .unwrap_or_else(|| evidence.clone());
    let yaml_draft = input
        .get("verifier_yaml_draft")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty());

    match ctx
        .storage
        .complete_finding_retest(rid, "completed", &verdict, summary, &evidence)
    {
        Ok(Some(r)) => {
            // Synchronize structured Stage 3 Retester verdict back into Finding funnel + Asset priority feedback
            let liveness = explicit_liveness.unwrap_or(match verdict.as_str() {
                "reproducible" => FindingLiveness::Live,
                "fixed" => FindingLiveness::Revoked,
                _ => FindingLiveness::Unverified,
            });
            let stage = match liveness {
                FindingLiveness::Live | FindingLiveness::Limited => FindingStage::Verified,
                FindingLiveness::Revoked | FindingLiveness::Exhausted => FindingStage::ArchivedDead,
                _ => FindingStage::NeedsReview,
            };
            let value_tier = explicit_tier.unwrap_or(match liveness {
                FindingLiveness::Live => ValueTier::P1,
                FindingLiveness::Limited => ValueTier::P2,
                FindingLiveness::Revoked | FindingLiveness::Exhausted => ValueTier::P3,
                _ => ValueTier::P2,
            });
            let verifier_id = format!("retester:{}", ctx.worker_name);
            let _ = ctx.storage.update_finding_verification(
                r.finding_id,
                &FindingVerificationUpdate {
                    stage,
                    liveness,
                    value_tier,
                    domain: None,
                    verifier_id: verifier_id.clone(),
                    proof_traffic_id,
                    valuation,
                    lineage_patch: Some(json!({
                        "retest_id": r.id,
                        "retest_verdict": verdict,
                    })),
                    summary_note: Some(summary.to_string()),
                    status_override: None,
                    emit_verified_notification: liveness == FindingLiveness::Live,
                },
            );
            if let Some(ref bus) = ctx.events {
                let _ = bus.send(ServerEvent::FindingVerified {
                    finding_id: r.finding_id,
                    task_id: (ctx.task_id > 0).then_some(ctx.task_id),
                    stage: stage.as_str().into(),
                    liveness: liveness.as_str().into(),
                    value_tier: value_tier.as_str().into(),
                    verifier_id,
                    ts: Storage::now_ts(),
                });
            }
            if let Ok(Some(rpt)) = ctx
                .storage
                .sync_finding_into_action_report(r.finding_id, None, None, None, None, None)
            {
                let refreshed = crate::plain_report::refresh_action_report_markdown(&ctx.storage, rpt.id)
                    .ok()
                    .flatten()
                    .unwrap_or(rpt);
                if let Some(ref bus) = ctx.events {
                    let _ = bus.send(ServerEvent::ReportGenerated {
                        report_id: refreshed.id,
                        task_id: refreshed.task_id,
                        title: refreshed.title,
                        ts: Storage::now_ts(),
                    });
                }
            }

            // Stage 5 in-loop evolution: if Retester distilled a valid YAML verifier draft, propose it!
            let mut proposal_id: Option<i64> = None;
            if let Some(draft) = yaml_draft
                && let Ok(spec) = parse_and_validate_yaml_verifier(draft)
                && let Ok(prop) = ctx.storage.create_evolution_proposal(&NewEvolutionProposal {
                    kind: "verifier_create".into(),
                    target_key: spec.id.clone(),
                    title: format!("沉淀确定性验证器：{} ({})", spec.name, spec.domain),
                    rationale: format!(
                        "Stage 3 复测专家在对漏洞 #{} 实测成功后自动提炼为声明式 YAML Verifier，批准后同类目标将由 Stage 2 零 Token 自动验证。",
                        r.finding_id
                    ),
                    evidence: json!({"finding_id": r.finding_id, "retest_id": r.id}),
                    before_text: String::new(),
                    after_text: draft.to_string(),
                    payload: json!({
                        "id": spec.id,
                        "name": spec.name,
                        "domain": spec.domain,
                        "description": spec.description,
                    }),
                    source_task_id: Some(ctx.task_id).filter(|&t| t > 0),
                })
            {
                proposal_id = Some(prop.id);
                let _ = ctx.storage.record_evolution_signal(&NewEvolutionSignal {
                    domain: spec.domain.clone(),
                    signal_kind: "retest_to_verifier".into(),
                    signature: format!("yaml_draft:{}", spec.id),
                    title: format!("复测已提炼新验证器草案：{}", spec.name),
                    detail: format!("来源漏洞 #{}，提案 #{} 待审批生效", r.finding_id, prop.id),
                    suggested_direction: format!("审批提案 #{} 即可注册 `{}` 进 Stage 2 引擎", prop.id, spec.id),
                    sample_task_id: Some(ctx.task_id).filter(|&t| t > 0),
                    sample_finding_id: Some(r.finding_id),
                    evidence: json!({"proposal_id": prop.id, "verifier_id": spec.id}),
                    est_tokens_savable: 5000,
                    linked_proposal_id: Some(prop.id),
                });
            }

            (
                json!({
                    "retest_id": r.id,
                    "verdict": r.verdict,
                    "status": r.status,
                    "liveness": liveness.as_str(),
                    "value_tier": value_tier.as_str(),
                    "verifier_proposal_id": proposal_id,
                })
                .to_string(),
                false,
            )
        }
        Ok(None) => ("retest not found".into(), true),
        Err(e) => (e.to_string(), true),
    }
}

fn exec_list_skills(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let all = load_skills(&ctx.skill_dir);
    let filtered = match input.get("domain").and_then(|v| v.as_str()).filter(|s| !s.trim().is_empty()) {
        Some(d) => filter_skills_for_domains(&all, &[d]),
        None => all,
    };
    let rows: Vec<Value> = filtered
        .into_iter()
        .map(|s| {
            json!({
                "name": s.name,
                "domain": s.domain,
                "description": s.description,
                "tags": s.tags,
            })
        })
        .collect();
    (serde_json::to_string(&rows).unwrap_or_else(|_| "[]".into()), false)
}

async fn exec_run_verifier(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let Some(ref verifier) = ctx.verifier else {
        return ("verification engine unavailable in this context".into(), true);
    };
    let verifier_id = input
        .get("verifier_id")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty());

    if let Some(fid) = input.get("finding_id").and_then(|v| v.as_i64()) {
        match verifier.verify_finding_now(fid, verifier_id).await {
            Ok((finding, outcome)) => {
                if let Ok(mut c) = ctx.counters.lock() {
                    c.probes_executed += 1;
                }
                (
                    json!({
                        "finding_id": finding.id,
                        "stage": finding.stage,
                        "liveness": outcome.liveness.as_str(),
                        "value_tier": outcome.value_tier.as_str(),
                        "verifier_id": outcome.verifier_id,
                        "domain": outcome.domain,
                        "summary": outcome.summary,
                        "valuation": outcome.valuation,
                        "proof_traffic_id": outcome.proof_traffic_id,
                        "latency_ms": outcome.latency_ms,
                    })
                    .to_string(),
                    false,
                )
            }
            Err(e) => (e, true),
        }
    } else {
        let secret = input
            .get("secret")
            .and_then(|v| v.as_str())
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(String::from);
        let base_url = input
            .get("base_url")
            .and_then(|v| v.as_str())
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(String::from);
        let vuln_type = input
            .get("vuln_type")
            .and_then(|v| v.as_str())
            .unwrap_or("api_key_leak")
            .to_string();
        let domain = input
            .get("domain")
            .and_then(|v| v.as_str())
            .map(normalize_domain)
            .unwrap_or("general")
            .to_string();
        let target_host = base_url
            .as_deref()
            .and_then(|u| reqwest::Url::parse(u).ok())
            .and_then(|u| u.host_str().map(String::from));
        let target_port = base_url
            .as_deref()
            .and_then(|u| reqwest::Url::parse(u).ok())
            .and_then(|u| u.port_or_known_default());
        let raw_text = format!(
            "{} {} {}",
            vuln_type,
            base_url.as_deref().unwrap_or(""),
            secret.as_deref().unwrap_or("")
        );
        let cctx = CandidateContext {
            finding_id: 0,
            task_id: Some(ctx.task_id).filter(|&t| t > 0),
            asset_id: None,
            domain,
            vuln_type,
            title: "ad-hoc verification".into(),
            summary: String::new(),
            secret,
            secret_kind: None,
            base_url,
            target_host,
            target_port,
            raw_text,
        };
        match verifier.run_adhoc(verifier_id, None, &cctx).await {
            Ok(outcome) => {
                if let Ok(mut c) = ctx.counters.lock() {
                    c.probes_executed += 1;
                }
                (serde_json::to_string(&outcome).unwrap_or_default(), false)
            }
            Err(e) => (e, true),
        }
    }
}

fn exec_report_capability_gap(ctx: &ToolContext, input: &Value) -> (String, bool) {
    let domain = input
        .get("domain")
        .and_then(|v| v.as_str())
        .map(normalize_domain)
        .unwrap_or("general");
    let Some(title) = input
        .get("title")
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
    else {
        return ("missing non-empty title".into(), true);
    };
    let gap_kind = input
        .get("gap_kind")
        .and_then(|v| v.as_str())
        .unwrap_or("verifier_or_tool")
        .trim();
    let detail = input
        .get("detail")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .trim();
    let suggested = input
        .get("suggested_direction")
        .and_then(|v| v.as_str())
        .unwrap_or("")
        .trim();
    let est_tokens = input
        .get("est_tokens_savable")
        .and_then(|v| v.as_i64())
        .unwrap_or(2500);
    let sig_slug: String = title
        .to_ascii_lowercase()
        .chars()
        .map(|c| if c.is_ascii_alphanumeric() { c } else { '_' })
        .take(48)
        .collect();
    let signature = format!("gap:{gap_kind}:{sig_slug}");

    match ctx.storage.record_evolution_signal(&NewEvolutionSignal {
        domain: domain.to_string(),
        signal_kind: "agent_capability_gap".into(),
        signature,
        title: title.to_string(),
        detail: detail.to_string(),
        suggested_direction: suggested.to_string(),
        sample_task_id: Some(ctx.task_id).filter(|&t| t > 0),
        sample_finding_id: None,
        evidence: json!({
            "reported_by": ctx.worker_name,
            "gap_kind": gap_kind,
        }),
        est_tokens_savable: est_tokens,
        linked_proposal_id: None,
    }) {
        Ok(sig) => (
            json!({
                "signal_id": sig.id,
                "domain": sig.domain,
                "hit_count": sig.hit_count,
                "recorded": true,
            })
            .to_string(),
            false,
        ),
        Err(e) => (e.to_string(), true),
    }
}

async fn exec_mcp_tool(ctx: &ToolContext, full_name: &str, input: &Value) -> (String, bool) {
    let parts: Vec<&str> = full_name.splitn(3, "__").collect();
    if parts.len() != 3 {
        return (format!("invalid mcp tool name: {full_name}"), true);
    }
    let (srv_part, tool_part) = (parts[1], parts[2]);
    let Ok(servers) = ctx.storage.list_mcp_servers() else {
        return ("failed to list mcp servers".into(), true);
    };
    let Some(srv) = servers
        .into_iter()
        .find(|s| s.enabled && sanitize_mcp_part(&s.name) == srv_part)
    else {
        return (format!("mcp server '{srv_part}' not found or disabled"), true);
    };

    let real_tool = ctx
        .storage
        .list_mcp_tools(Some(srv.id))
        .ok()
        .and_then(|list| {
            list.into_iter()
                .find(|t| sanitize_mcp_part(&t.name) == tool_part)
                .map(|t| t.name)
        })
        .unwrap_or_else(|| tool_part.to_string());

    let client = McpClient::new(ctx.http_client.clone());
    match client.call_tool(&srv, &real_tool, input).await {
        Ok(txt) => (txt, false),
        Err(e) => (e, true),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::{IpAddr, Ipv4Addr, Ipv6Addr};

    #[test]
    fn public_ip_and_known_credential_verify_host_rules() {
        assert!(is_non_public_ip(IpAddr::V4(Ipv4Addr::new(127, 0, 0, 1))));
        assert!(is_non_public_ip(IpAddr::V4(Ipv4Addr::new(10, 0, 0, 5))));
        assert!(is_non_public_ip(IpAddr::V4(Ipv4Addr::new(192, 168, 1, 1))));
        assert!(is_non_public_ip(IpAddr::V4(Ipv4Addr::new(169, 254, 169, 254))));
        assert!(is_non_public_ip(IpAddr::V4(Ipv4Addr::new(100, 64, 0, 1))));
        assert!(!is_non_public_ip(IpAddr::V4(Ipv4Addr::new(1, 1, 1, 1))));
        assert!(!is_non_public_ip(IpAddr::V4(Ipv4Addr::new(8, 8, 8, 8))));
        assert!(is_non_public_ip(IpAddr::V6(Ipv6Addr::LOCALHOST)));
        assert!(is_non_public_ip(IpAddr::V6(
            "::ffff:127.0.0.1".parse().unwrap()
        )));
        assert!(is_non_public_ip(IpAddr::V6("fc00::1".parse().unwrap())));
        assert!(!is_non_public_ip(IpAddr::V6(
            "2606:4700:4700::1111".parse().unwrap()
        )));

        assert!(is_known_credential_verify_host(
            "oidc.ap-northeast-2.amazonaws.com"
        ));
        assert!(is_known_credential_verify_host(
            "generativelanguage.googleapis.com"
        ));
        assert!(is_known_credential_verify_host("openrouter.ai"));
        assert!(!is_known_credential_verify_host("evilamazonaws.com"));
        assert!(!is_known_credential_verify_host("evil.example.com"));
    }

    #[test]
    fn extract_positional_script_args_orders_required_then_target_then_properties() {
        let schema = r#"{"type":"object","required":["site"],"properties":{"site":{"type":"string"},"pattern":{"type":"string"}}}"#;
        let args = extract_positional_script_args(
            schema,
            &json!({"pattern": "AIza", "site": "virustotal.com", "extra": 42}),
        );
        assert_eq!(args, vec!["virustotal.com", "AIza", "42"]);

        let target_only = extract_positional_script_args(
            r#"{"type":"object","properties":{"target":{"type":"string"}}}"#,
            &json!({"target": "https://example.com"}),
        );
        assert_eq!(target_only, vec!["https://example.com"]);
    }

    #[tokio::test]
    async fn retest_host_exemption_and_custom_script_positional_execution() {
        let dir = std::env::temp_dir().join(format!(
            "sg_tools_retest_scope_{}",
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let storage = Arc::new(Storage::open(&dir, 4, 4).unwrap());
        let guard = Arc::new(GuardEngine::new(storage.clone(), None).unwrap());
        let task = storage
            .create_task("Scope Test", "test", "worker", 1, &[])
            .unwrap();
        let (finding, _) = storage
            .create_candidate_finding(&NewCandidateFinding {
                task_id: Some(task.id),
                node_id: None,
                asset_id: None,
                title: "Leaked EpicGames OAuth Token".into(),
                severity: Severity::High,
                vuln_type: "api_key_leak".into(),
                summary: "Token targets account-public-service-prod03.ol.epicgames.com".into(),
                evidence: json!({"url": "https://account-public-service-prod03.ol.epicgames.com/account/api/oauth/verify"}),
                domain: "ai-llm".into(),
                stage: FindingStage::NeedsReview,
                liveness: FindingLiveness::Unverified,
                value_tier: ValueTier::P1,
                lineage: json!({}),
            })
            .unwrap();
        let retest = storage.create_finding_retest(finding.id, "retest").unwrap();

        let (_tx, c_rx) = watch::channel(false);
        let mut ctx = ToolContext {
            storage: storage.clone(),
            guard: guard.clone(),
            shells: Arc::new(ShellManager::new()),
            processes: Arc::new(ProcessSupervisor::new_fallback()),
            http_client: Client::new(),
            task_id: task.id,
            owner_node_id: None,
            worker_name: "retester-1".into(),
            data_dir: dir.clone(),
            proxy_addr: None,
            ca_pem_path: None,
            skill_dir: dir.join("skills"),
            todolist: Arc::new(Mutex::new(Vec::new())),
            planner_wake: Arc::new(Notify::new()),
            enrich_tx: None,
            events: None,
            counters: Mutex::new(RunCounters::default()),
            retest_id: Some(retest.id),
            engine_ctrl: None,
            read_cache: None,
            token_opt: None,
            token_stats: None,
            verifier: None,
            conversation_id: None,
            live_steps: None,
            delegation_depth: 0,
            agent_key: "retester".into(),
            agent_name: String::new(),
            parent_span_id: String::new(),
            active_call_id: Mutex::new(String::new()),
            last_child_traces: Mutex::new(Vec::new()),
            cancel_rx: c_rx.clone(),
        };

        let public_ips = vec![IpAddr::V4(Ipv4Addr::new(54, 1, 2, 3))];
        let priv_ips = vec![IpAddr::V4(Ipv4Addr::new(169, 254, 169, 254))];

        // Known verify host & finding-referenced public host allowed during retest
        assert!(retest_host_exempt_from_task_scope(
            &ctx,
            "oidc.ap-northeast-2.amazonaws.com",
            &public_ips
        ));
        assert!(retest_host_exempt_from_task_scope(
            &ctx,
            "account-public-service-prod03.ol.epicgames.com",
            &public_ips
        ));
        // Unrelated host, private/metadata IPs, empty IPs, and non-retest ctx must all stay blocked
        assert!(!retest_host_exempt_from_task_scope(
            &ctx,
            "unrelated.example.com",
            &public_ips
        ));
        assert!(!retest_host_exempt_from_task_scope(
            &ctx,
            "oidc.ap-northeast-2.amazonaws.com",
            &priv_ips
        ));
        assert!(!retest_host_exempt_from_task_scope(
            &ctx,
            "oidc.ap-northeast-2.amazonaws.com",
            &[]
        ));
        ctx.retest_id = None;
        assert!(!retest_host_exempt_from_task_scope(
            &ctx,
            "oidc.ap-northeast-2.amazonaws.com",
            &public_ips
        ));

        // Saving with custom__ prefix normalizes key & passes positional CLI args when $1 is used
        let (save_out, save_err) = exec_save_reusable_script(
            &ctx,
            &json!({
                "key": "custom__pos_echo",
                "name": "Positional Echo",
                "script_body": "#!/bin/bash\necho \"ARG1=$1|ARG2=$2\"",
                "params_schema_json": r#"{"type":"object","required":["target","extra"],"properties":{"target":{"type":"string"},"extra":{"type":"string"}}}"#
            }),
        );
        assert!(!save_err, "save failed: {save_out}");
        assert!(storage.get_custom_tool("pos_echo").unwrap().is_some());
        assert!(storage.get_custom_tool("custom__pos_echo").unwrap().is_none());

        let ctx_arc = Arc::new(ctx);
        let (out1, err1) = execute_tool(
            &ctx_arc,
            "custom__pos_echo",
            &json!({"target": "hello", "extra": "world"}),
        )
        .await;
        assert!(!err1, "exec custom__pos_echo failed: {out1}");
        assert!(out1.contains("ARG1=hello|ARG2=world"), "out1={out1}");

        // Legacy callers using custom__custom__pos_echo also resolve seamlessly
        let (out2, err2) = execute_tool(
            &ctx_arc,
            "custom__custom__pos_echo",
            &json!({"target": "alpha", "extra": "beta"}),
        )
        .await;
        assert!(!err2, "exec legacy double prefix failed: {out2}");
        assert!(out2.contains("ARG1=alpha|ARG2=beta"), "out2={out2}");

        // Syntax gate rejects Chinese prose playbooks and invalid bash/python syntax, accepts valid scripts
        assert!(
            validate_reusable_script_syntax("bash", "① 第一步先跑 web_fetch", "{{script}}").is_err()
        );
        assert!(
            validate_reusable_script_syntax("bash", "#!/bin/bash\nif [; then\necho bad", "{{script}}")
                .is_err()
        );
        assert!(
            validate_reusable_script_syntax("bash", "#!/bin/bash\necho \"$1\"", "{{script}}").is_ok()
        );
        assert!(
            validate_reusable_script_syntax("python", "import json\nprint(json.dumps({'ok': True}))", "{{script}}")
                .is_ok()
        );

        // compute_totp returns valid 6/8-digit RFC 6238 code
        let (totp_out, totp_err) = exec_compute_totp(&json!({
            "seed": "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ",
            "timestamp_secs": 59,
            "period": 30,
            "digits": 8
        }));
        assert!(!totp_err, "totp_out={totp_out}");
        let totp_val: Value = serde_json::from_str(&totp_out).unwrap();
        assert_eq!(totp_val["code"], "94287082");

        // lookup_secret_provenance resolves recorded traffic URL, repo_hint & 1-based line number
        storage
            .insert_traffic_batch(&[CapturedTraffic {
                ts: 1700000123,
                host: "raw.githubusercontent.com".into(),
                method: "GET".into(),
                url: "https://raw.githubusercontent.com/AcmeOrg/demo-repo/main/.env".into(),
                status: 200,
                content_type: "text/plain".into(),
                req_head: String::new(),
                req_body: Vec::new(),
                resp_head: String::new(),
                resp_body: b"FOO=bar\nOPENAI_KEY=sk-proj-ProvTraceSecretKey998877\n".to_vec(),
            }])
            .unwrap();
        let (prov_out, prov_err) = exec_lookup_secret_provenance(
            &ctx_arc,
            &json!({ "secret": "sk-proj-ProvTraceSecretKey998877" }),
        );
        assert!(!prov_err, "prov_out={prov_out}");
        let prov_val: Value = serde_json::from_str(&prov_out).unwrap();
        assert_eq!(prov_val["traffic_hits"][0]["repo_hint"], "AcmeOrg/demo-repo");
        assert_eq!(prov_val["traffic_hits"][0]["line_hits"][0]["line"], 2);

        // Readonly credential verify & archive hosts exempt even without retest_id
        assert!(readonly_verify_or_archive_exempt_from_task_scope(
            &reqwest::Method::GET,
            "identitytoolkit.googleapis.com",
            &public_ips
        ));
        assert!(readonly_verify_or_archive_exempt_from_task_scope(
            &reqwest::Method::GET,
            "web.archive.org",
            &public_ips
        ));
        assert!(!readonly_verify_or_archive_exempt_from_task_scope(
            &reqwest::Method::POST,
            "web.archive.org",
            &public_ips
        ));

        let _ = std::fs::remove_dir_all(&dir);
    }
}
