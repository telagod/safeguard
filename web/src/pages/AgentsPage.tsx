import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  AlertTriangle,
  Bot,
  Check,
  Code2,
  History,
  MessageSquarePlus,
  Play,
  Plus,
  Send,
  Sparkles,
  Trash2,
  Wand2,
  Wrench,
  X,
} from "lucide-react";
import { AgentAvatar } from "../components/AgentAvatar";
import { CodeBlock } from "../components/CodeBlock";
import { EvolutionRadarPanel, VerifiersManagerPanel } from "../components/EvolutionRadarPanel";
import { Drawer, Modal } from "../components/Modal";
import { ConfirmDialog } from "../components/ui/ConfirmDialog";
import { api } from "../lib/api";
import { CATEGORY_LABELS, formatTimeAgo } from "../lib/format";
import {
  AgentRecord,
  CapabilitiesCatalog,
  CustomScript,
  EvolutionProposal,
  MissingSkillRow,
} from "../types";

export type AgentsTab = "roster" | "builder" | "verifiers" | "scripts" | "skills" | "radar" | "evolution";

interface PromptVersion {
  id: number;
  system_prompt: string;
  wrapup_prompt: string;
  note: string;
  created_at: number;
}

const AVATARS = ["bot", "compass", "terminal", "shield", "radar", "database", "cpu", "file-text"];
const COLORS = ["cyan", "emerald", "indigo", "amber", "rose", "violet"];

export function AgentsPage({
  initialTab,
  onTabChange,
  onRefreshGlobal,
  notify,
}: {
  initialTab?: AgentsTab;
  onTabChange?: (tab: AgentsTab) => void;
  onRefreshGlobal: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}) {
  const [tab, setTab] = useState<AgentsTab>(initialTab || "roster");
  useEffect(() => {
    if (initialTab) setTab(initialTab);
  }, [initialTab]);

  const switchTab = (t: AgentsTab) => {
    setTab(t);
    onTabChange?.(t);
  };

  const [agents, setAgents] = useState<AgentRecord[]>([]);
  const [catalog, setCatalog] = useState<CapabilitiesCatalog | null>(null);
  const [scripts, setScripts] = useState<CustomScript[]>([]);
  const [missingSkills, setMissingSkills] = useState<MissingSkillRow[]>([]);
  const [proposals, setProposals] = useState<EvolutionProposal[]>([]);
  const [pendingEvoCount, setPendingEvoCount] = useState<number>(0);
  const [evoFilter, setEvoFilter] = useState<string>("pending");

  // Agent Drawer Editor
  const [editingAgent, setEditingAgent] = useState<Partial<AgentRecord> | null>(null);
  const [versions, setVersions] = useState<PromptVersion[]>([]);
  const [savingAgent, setSavingAgent] = useState(false);

  // Conversational Builder State
  const [builderMsgs, setBuilderMsgs] = useState<Array<{ role: "user" | "assistant"; content: string }>>([
    {
      role: "assistant",
      content:
        "我是 Agent 架构师。直接用大白话告诉我你需要什么样的专属 Agent（比如：「帮我建一个专门测试 API Swagger 接口越权、优先复用 api_spec_probe 脚本的 Agent」），我会自动为你组装可插拔的能力、脚本和提示词。",
    },
  ]);
  const [builderInput, setBuilderInput] = useState("");
  const [builderDraft, setBuilderDraft] = useState<Partial<AgentRecord> | null>(null);
  const [builderBusy, setBuilderBusy] = useState(false);

  // Script Editor & Dry Run
  const [editingScript, setEditingScript] = useState<Partial<CustomScript> | null>(null);
  const [testScript, setTestScript] = useState<CustomScript | null>(null);
  const [testArgsJson, setTestArgsJson] = useState('{"url": "https://example.com"}');
  const [testOutput, setTestOutput] = useState<string | null>(null);
  const [testingScript, setTestingScript] = useState(false);

  // Skill Editor
  const [editingSkill, setEditingSkill] = useState<{ name: string; content: string; isNew: boolean } | null>(null);

  const [analyzingEvo, setAnalyzingEvo] = useState(false);
  const [confirmAction, setConfirmAction] = useState<{
    title: string;
    description: string;
    run: () => Promise<void>;
  } | null>(null);

  const loadAll = useCallback(async () => {
    try {
      const [agRes, capRes, scRes, msRes, evoRes, pendingRes] = await Promise.all([
        api.get<{ items: AgentRecord[] }>("/agents"),
        api.get<CapabilitiesCatalog>("/agents/capabilities"),
        api.get<{ items: CustomScript[] }>("/tools/custom"),
        api.get<{ items: MissingSkillRow[] }>("/skills/missing"),
        api.get<{ items: EvolutionProposal[] }>(
          `/evolution/proposals${evoFilter && evoFilter !== "all" ? `?status=${evoFilter}` : ""}`
        ),
        evoFilter === "pending"
          ? Promise.resolve(null)
          : api.get<{ items: EvolutionProposal[] }>("/evolution/proposals?status=pending"),
      ]);
      setAgents(agRes.items || []);
      setCatalog(capRes);
      setScripts(scRes.items || []);
      setMissingSkills(msRes.items || []);
      const list = evoRes.items || [];
      setProposals(list);
      setPendingEvoCount(
        evoFilter === "pending"
          ? list.length
          : (pendingRes?.items || []).length
      );
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "加载 Agent 数据失败");
    }
  }, [evoFilter, notify]);

  useEffect(() => {
    loadAll();
  }, [loadAll]);

  const openAgentEditor = async (ag: AgentRecord) => {
    setEditingAgent({ ...ag });
    try {
      const v = await api.get<{ items: PromptVersion[] }>(
        `/agents/${encodeURIComponent(ag.key)}/versions`
      );
      setVersions(v.items || []);
    } catch {
      setVersions([]);
    }
  };

  const toggleArr = (arr: string[] | undefined, val: string): string[] => {
    const cur = arr ? [...arr] : [];
    const idx = cur.indexOf(val);
    if (idx >= 0) cur.splice(idx, 1);
    else cur.push(val);
    return cur;
  };

  const toggleWildcardArr = (
    arr: string[] | undefined,
    val: string,
    allKeys: string[]
  ): string[] => {
    const cur = arr ?? [];
    if (cur.includes("*")) {
      return allKeys.filter((k) => k !== val);
    }
    return toggleArr(cur, val);
  };

  const handleSaveAgent = async (e: FormEvent) => {
    e.preventDefault();
    if (!editingAgent || !editingAgent.key?.trim()) {
      notify("error", "Agent Key 不能为空");
      return;
    }
    setSavingAgent(true);
    try {
      const payload = {
        key: editingAgent.key.trim(),
        name: editingAgent.name || editingAgent.key.trim(),
        role: editingAgent.role || "specialist",
        description: editingAgent.description || "",
        avatar: editingAgent.avatar || "bot",
        color: editingAgent.color || "cyan",
        enabled: editingAgent.enabled ?? true,
        system_prompt: editingAgent.system_prompt || "",
        wrapup_prompt: editingAgent.wrapup_prompt || "",
        tool_groups: editingAgent.tool_groups || [],
        tools: editingAgent.tools || [],
        scripts: editingAgent.scripts || [],
        skills: editingAgent.skills || [],
        mcp_servers: editingAgent.mcp_servers || ["*"],
        llm_profile_id: editingAgent.llm_profile_id ?? null,
        max_turns: editingAgent.max_turns || 20,
        timeout_seconds: editingAgent.timeout_seconds || 300,
        note: "console save",
      };
      await api.put(`/agents/${encodeURIComponent(payload.key)}`, payload);
      notify("success", `已保存 Agent「${payload.name}」`);
      setEditingAgent(null);
      loadAll();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存失败");
    } finally {
      setSavingAgent(false);
    }
  };

  const handleDeleteAgent = (key: string) => {
    setConfirmAction({
      title: "删除自定义 Agent",
      description: `确认永久删除自定义 Agent「${key}」？`,
      run: async () => {
        try {
          await api.del(`/agents/${encodeURIComponent(key)}`);
          notify("success", `已删除 Agent ${key}`);
          loadAll();
          onRefreshGlobal();
        } catch (err) {
          notify("error", err instanceof Error ? err.message : "删除失败");
        }
      },
    });
  };

  const sendBuilderChat = async (promptOverride?: string) => {
    const txt = (promptOverride ?? builderInput).trim();
    if (!txt || builderBusy) return;
    const nextMsgs = [...builderMsgs, { role: "user" as const, content: txt }];
    setBuilderMsgs(nextMsgs);
    if (!promptOverride) setBuilderInput("");
    setBuilderBusy(true);
    try {
      const res = await api.post<{
        reply: string;
        ready: boolean;
        draft: Partial<AgentRecord>;
      }>("/agents/builder/chat", {
        messages: nextMsgs,
        draft: builderDraft,
      });
      setBuilderMsgs([...nextMsgs, { role: "assistant", content: res.reply }]);
      if (res.draft) setBuilderDraft(res.draft);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "构建器对话失败");
    } finally {
      setBuilderBusy(false);
    }
  };

  const commitBuilderDraft = async () => {
    if (!builderDraft?.key) return;
    try {
      await api.post("/agents", builderDraft);
      notify("success", `新 Agent「${builderDraft.name || builderDraft.key}」已创建并启用`);
      setBuilderDraft(null);
      switchTab("roster");
      loadAll();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "创建失败");
    }
  };

  const handleSaveScript = async (e: FormEvent) => {
    e.preventDefault();
    if (!editingScript?.key?.trim()) {
      notify("error", "脚本 Key 不能为空");
      return;
    }
    try {
      await api.post("/tools/custom", {
        key: editingScript.key.trim(),
        name: editingScript.name || editingScript.key.trim(),
        description: editingScript.description || "",
        command_template: editingScript.command_template || "{{script}}",
        params_schema_json: editingScript.params_schema_json || "{}",
        enabled: editingScript.enabled ?? true,
        timeout_seconds: editingScript.timeout_seconds || 30,
        category: editingScript.category || "general",
        language: editingScript.language || "bash",
        script_body: editingScript.script_body || "",
        tags: editingScript.tags || [],
      });
      notify("success", `脚本 ${editingScript.key} 已保存`);
      setEditingScript(null);
      loadAll();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存脚本失败");
    }
  };

  const handleRunTestScript = async () => {
    if (!testScript) return;
    setTestingScript(true);
    setTestOutput(null);
    try {
      const parsedArgs = testArgsJson.trim() ? JSON.parse(testArgsJson) : {};
      const res = await api.post<{ ok: boolean; is_error: boolean; output: string }>(
        "/tools/custom/test",
        { key: testScript.key, args: parsedArgs }
      );
      setTestOutput(res.output || "(无输出)");
      loadAll();
    } catch (err) {
      setTestOutput(err instanceof Error ? err.message : "执行错误");
    } finally {
      setTestingScript(false);
    }
  };

  const openSkillEditor = async (name: string) => {
    try {
      const res = await api.get<{ content: string }>(
        `/skills/${encodeURIComponent(name)}/files/SKILL.md`
      );
      setEditingSkill({ name, content: res.content, isNew: false });
    } catch {
      setEditingSkill({
        name,
        content: `---\nname: ${name}\ndescription: \n---\n\n# ${name}\n`,
        isNew: true,
      });
    }
  };

  const handleSaveSkill = async (e: FormEvent) => {
    e.preventDefault();
    if (!editingSkill?.name.trim()) return;
    try {
      if (editingSkill.isNew) {
        await api.post("/skills", {
          name: editingSkill.name.trim(),
          content: editingSkill.content,
        });
      } else {
        await api.put(
          `/skills/${encodeURIComponent(editingSkill.name)}/files/SKILL.md`,
          { content: editingSkill.content }
        );
      }
      notify("success", `Skill ${editingSkill.name} 已保存`);
      setEditingSkill(null);
      loadAll();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存 Skill 失败");
    }
  };

  const handleAnalyzeEvolution = async () => {
    setAnalyzingEvo(true);
    try {
      const res = await api.post<{ created: EvolutionProposal[] }>("/evolution/analyze", {});
      notify("success", `复盘完成，新生成 ${res.created.length} 条进化提案`);
      loadAll();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "分析失败");
    } finally {
      setAnalyzingEvo(false);
    }
  };

  const handleEvoDecision = async (id: number, action: "apply" | "reject") => {
    try {
      await api.post(`/evolution/proposals/${id}/${action}`, {});
      notify("success", action === "apply" ? "进化提案已采纳生效" : "已驳回提案");
      loadAll();
      onRefreshGlobal();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "操作失败");
    }
  };

  const tabs: Array<{ id: AgentsTab; label: string }> = [
    { id: "roster", label: `Agent 管理 (${agents.length})` },
    { id: "builder", label: "对话新建 Agent" },
    { id: "verifiers", label: "领域验证器" },
    { id: "scripts", label: `复用脚本库 (${scripts.length})` },
    { id: "skills", label: `Skills 技能 (${catalog?.skills.length ?? 0})` },
    { id: "radar", label: "进化方向雷达" },
    {
      id: "evolution",
      label: `进化提案 (${pendingEvoCount})`,
    },
  ];

  return (
    <div className="space-y-5">
      {/* Compact Header & Sub-navigation */}
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <div className="sg-kicker">AGENT ORCHESTRATION</div>
          <h1 className="text-[20px] sm:text-[22px] font-semibold tracking-[-0.02em] text-slate-900 dark:text-[#F3F1EC] mt-0.5">
            Agent 与能力编排
          </h1>
        </div>
        <div className="flex items-center gap-2 flex-wrap">
          <div className="inline-flex flex-wrap gap-0.5 p-0.5 rounded-lg bg-[var(--bg-subtle)] border border-[var(--border-hairline)]">
            {tabs.map((t) => (
              <button
                key={t.id}
                type="button"
                onClick={() => switchTab(t.id)}
                className={`px-3 py-1 rounded-md text-xs font-medium transition-colors ${
                  tab === t.id
                    ? "bg-[var(--bg-surface)] text-slate-900 dark:text-[#F3F1EC] shadow-sm"
                    : "text-slate-500 dark:text-slate-400 hover:text-slate-900 dark:hover:text-slate-200"
                }`}
              >
                {t.label}
              </button>
            ))}
          </div>
          {tab === "roster" && (
            <button
              type="button"
              onClick={() => switchTab("builder")}
              className="sg-btn-primary text-xs"
            >
              <MessageSquarePlus className="w-3.5 h-3.5" />
              <span>对话新建 Agent</span>
            </button>
          )}
          {tab === "scripts" && (
            <button
              type="button"
              onClick={() =>
                setEditingScript({
                  key: "",
                  name: "",
                  description: "",
                  category: "general",
                  language: "bash",
                  command_template: "{{script}}",
                  script_body: "#!/usr/bin/env bash\necho \"target=$SG_ARG_TARGET\"\n",
                  params_schema_json:
                    '{"type":"object","properties":{"target":{"type":"string"}}}',
                  timeout_seconds: 30,
                  enabled: true,
                })
              }
              className="sg-btn-primary text-xs"
            >
              <Plus className="w-3.5 h-3.5" />
              <span>新建复用脚本</span>
            </button>
          )}
          {tab === "skills" && (
            <button
              onClick={() =>
                setEditingSkill({
                  name: "",
                  content: "---\nname: \ndescription: \n---\n\n# 操作步骤\n",
                  isNew: true,
                })
              }
              className="sg-btn-primary text-xs"
            >
              <Plus className="w-3.5 h-3.5" />
              <span>新建 Skill</span>
            </button>
          )}
          {tab === "evolution" && (
            <button
              onClick={handleAnalyzeEvolution}
              disabled={analyzingEvo}
              className="sg-btn-primary text-xs"
            >
              <Sparkles className="w-3.5 h-3.5" />
              <span>{analyzingEvo ? "分析中..." : "立即复盘并生成进化建议"}</span>
            </button>
          )}
        </div>
      </div>

      {/* 1. Agent 管理 */}
      {tab === "roster" && (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          {agents.map((ag) => (
            <div key={ag.key} className="sg-card p-4 flex flex-col justify-between gap-4">
              <div className="space-y-3">
                <div className="flex items-start justify-between gap-2">
                  <div className="flex items-center gap-3 min-w-0">
                    <AgentAvatar avatar={ag.avatar} color={ag.color} size="lg" />
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5">
                        <h4 className="font-semibold text-sm truncate">{ag.name}</h4>
                        {ag.is_builtin && (
                          <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-slate-500">
                            内置
                          </span>
                        )}
                      </div>
                      <div className="text-xs text-slate-400 font-mono">
                        @{ag.key} · {ag.role}
                      </div>
                    </div>
                  </div>
                  <span
                    className={`text-[11px] px-2 py-0.5 rounded-full border ${
                      ag.enabled
                        ? "bg-emerald-500/10 text-emerald-600 dark:text-emerald-300 border-emerald-500/30"
                        : "bg-slate-100 dark:bg-slate-800 text-slate-400 border-slate-700"
                    }`}
                  >
                    {ag.enabled ? "已启用" : "已停用"}
                  </span>
                </div>

                <p className="text-xs text-slate-600 dark:text-slate-300 line-clamp-2">
                  {ag.description || "暂无描述"}
                </p>

                <div className="flex flex-wrap gap-1.5">
                  {ag.tool_groups.map((gk) => {
                    const meta = catalog?.groups.find((g) => g.key === gk);
                    return (
                      <span
                        key={gk}
                        className="text-[11px] px-2 py-0.5 rounded-md bg-slate-100 dark:bg-slate-800 text-slate-700 dark:text-slate-200 border border-slate-200 dark:border-slate-700"
                      >
                        {meta?.label || gk}
                      </span>
                    );
                  })}
                </div>
              </div>

              <div className="pt-3 border-t border-slate-100 dark:border-slate-800 flex items-center justify-between gap-2 text-xs">
                <span className="text-slate-400 tabular-nums">
                  脚本 {ag.scripts.includes("*") ? "全部" : ag.scripts.length} · 技能{" "}
                  {ag.skills.includes("*") ? "全部" : ag.skills.length}
                </span>
                <div className="flex items-center gap-1.5">
                  <button
                    onClick={() => openAgentEditor(ag)}
                    className="sg-btn-secondary text-xs py-1 px-2.5"
                  >
                    <Wrench className="w-3.5 h-3.5" />
                    <span>编排能力</span>
                  </button>
                  {!ag.is_builtin && (
                    <button
                      onClick={() => handleDeleteAgent(ag.key)}
                      className="sg-btn-danger text-xs py-1 px-2"
                      title="删除自定义 Agent"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  )}
                </div>
              </div>
            </div>
          ))}
        </div>
      )}

      {/* 2. 对话新建 Agent */}
      {tab === "builder" && (
        <div className="grid grid-cols-1 lg:grid-cols-12 gap-4 items-stretch">
          <div className="lg:col-span-6 sg-card flex flex-col h-[560px]">
            <div className="px-4 py-3 border-b border-slate-200 dark:border-slate-800 flex items-center gap-2">
              <Wand2 className="w-4 h-4 text-slate-700 dark:text-slate-200" />
              <span className="text-sm font-semibold">Agent 架构师对话</span>
            </div>
            <div className="flex-1 overflow-y-auto p-4 space-y-3">
              {builderMsgs.map((m, i) => (
                <div
                  key={i}
                  className={`flex ${m.role === "user" ? "justify-end" : "justify-start"}`}
                >
                  <div
                    className={`max-w-[85%] rounded-2xl px-3.5 py-2.5 text-sm whitespace-pre-wrap ${
                      m.role === "user"
                        ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                        : "bg-slate-100 dark:bg-[#22201D] border border-slate-200 dark:border-slate-800"
                    }`}
                  >
                    {m.content}
                  </div>
                </div>
              ))}
              {builderMsgs.length <= 1 && (
                <div className="flex flex-wrap gap-2 pt-2">
                  {[
                    "建一个专门挖 API 接口越权与未授权泄露的 Agent",
                    "建一个只做 Redis / MySQL / 端口漏洞验证的审计手",
                    "建一个专盯 IoT 与 MQTT 设备的分析 Agent",
                    "建一个把所有技术发现写成大白话的简报官",
                  ].map((preset) => (
                    <button
                      key={preset}
                      onClick={() => sendBuilderChat(preset)}
                      className="text-xs px-3 py-1.5 rounded-full border border-slate-200 dark:border-slate-700 hover:border-slate-400 dark:hover:border-slate-500"
                    >
                      {preset}
                    </button>
                  ))}
                </div>
              )}
            </div>
            <div className="p-3 border-t border-slate-200 dark:border-slate-800 flex gap-2">
              <input
                className="sg-input flex-1"
                placeholder="描述你希望这个 Agent 擅长什么、用哪些能力..."
                value={builderInput}
                onChange={(e) => setBuilderInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    sendBuilderChat();
                  }
                }}
              />
              <button
                onClick={() => sendBuilderChat()}
                disabled={builderBusy || !builderInput.trim()}
                className="sg-btn-primary"
              >
                <Send className="w-4 h-4" />
              </button>
            </div>
          </div>

          <div className="lg:col-span-6 sg-card p-4 flex flex-col justify-between h-[560px] overflow-y-auto">
            {!builderDraft ? (
              <div className="h-full flex flex-col items-center justify-center text-center text-slate-400 px-6">
                <Bot className="w-10 h-10 mb-2 opacity-50" />
                <div className="text-sm font-medium text-slate-500 dark:text-slate-300">
                  在左侧用自然语言描述需求后，这里会实时生成可插拔 Agent 蓝图
                </div>
              </div>
            ) : (
              <div className="space-y-4">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2.5">
                    <AgentAvatar
                      avatar={builderDraft.avatar}
                      color={builderDraft.color}
                      size="md"
                    />
                    <div>
                      <div className="text-sm font-semibold">实时 Agent 蓝图预览</div>
                      <div className="text-xs text-slate-400 font-mono">
                        可继续对话微调或直接手动修改后创建
                      </div>
                    </div>
                  </div>
                  <button onClick={commitBuilderDraft} className="sg-btn-primary text-xs">
                    <Check className="w-3.5 h-3.5" />
                    <span>创建并启用</span>
                  </button>
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <label className="block text-xs text-slate-500 mb-1">唯一 Key</label>
                    <input
                      className="sg-input font-mono text-xs"
                      value={builderDraft.key || ""}
                      onChange={(e) =>
                        setBuilderDraft({ ...builderDraft, key: e.target.value })
                      }
                    />
                  </div>
                  <div>
                    <label className="block text-xs text-slate-500 mb-1">显示名称</label>
                    <input
                      className="sg-input text-xs"
                      value={builderDraft.name || ""}
                      onChange={(e) =>
                        setBuilderDraft({ ...builderDraft, name: e.target.value })
                      }
                    />
                  </div>
                </div>

                <div>
                  <label className="block text-xs text-slate-500 mb-1">一句话职责</label>
                  <input
                    className="sg-input text-xs"
                    value={builderDraft.description || ""}
                    onChange={(e) =>
                      setBuilderDraft({ ...builderDraft, description: e.target.value })
                    }
                  />
                </div>

                <div>
                  <label className="block text-xs text-slate-500 mb-1.5">
                    已插拔能力组（点击切换）
                  </label>
                  <div className="flex flex-wrap gap-1.5">
                    {(catalog?.groups ?? []).map((g) => {
                      const active = (builderDraft.tool_groups || []).includes(g.key);
                      return (
                        <button
                          key={g.key}
                          type="button"
                          onClick={() =>
                            setBuilderDraft({
                              ...builderDraft,
                              tool_groups: toggleArr(builderDraft.tool_groups, g.key),
                            })
                          }
                          className={`text-xs px-2.5 py-1 rounded-lg border transition-colors ${
                            active
                              ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                              : "border-slate-200 dark:border-slate-700 text-slate-500"
                          }`}
                        >
                          {g.label}
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div>
                  <label className="block text-xs text-slate-500 mb-1">系统提示词</label>
                  <textarea
                    rows={5}
                    className="sg-input text-xs font-mono"
                    value={builderDraft.system_prompt || ""}
                    onChange={(e) =>
                      setBuilderDraft({ ...builderDraft, system_prompt: e.target.value })
                    }
                  />
                </div>
              </div>
            )}
          </div>
        </div>
      )}

      {/* 3. 复用脚本库 */}
      {tab === "scripts" && (
        <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
          {scripts.map((sc) => {
            const rate =
              sc.use_count > 0
                ? Math.round((sc.success_count / sc.use_count) * 100)
                : 100;
            return (
              <div key={sc.key} className="sg-card p-4 space-y-3">
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <Code2 className="w-4 h-4 text-slate-700 dark:text-slate-200 shrink-0" />
                      <h4 className="text-sm font-semibold truncate">{sc.name}</h4>
                      <span className="text-[10px] px-1.5 py-0.5 rounded bg-slate-100 dark:bg-slate-800 font-mono">
                        {sc.language}
                      </span>
                    </div>
                    <div className="text-[11px] font-mono text-slate-400 mt-0.5">
                      custom__{sc.key} · {CATEGORY_LABELS[sc.category] || sc.category} · 来源:{" "}
                      {sc.source}
                    </div>
                  </div>
                  <span className="text-xs font-mono text-emerald-500 tabular-nums">
                    复用 {sc.use_count} 次 ({rate}%)
                  </span>
                </div>

                <p className="text-xs text-slate-600 dark:text-slate-300">
                  {sc.description || "无说明"}
                </p>

                <div className="flex items-center justify-between pt-2 border-t border-slate-100 dark:border-slate-800">
                  <span className="text-[11px] text-slate-400 tabular-nums">
                    平均耗时 {sc.avg_duration_ms}ms · 超时 {sc.timeout_seconds}s
                  </span>
                  <div className="flex items-center gap-1.5">
                    <button
                      onClick={() => {
                        setTestScript(sc);
                        setTestOutput(null);
                      }}
                      className="sg-btn-secondary text-xs py-1 px-2.5"
                    >
                      <Play className="w-3 h-3" />
                      <span>试跑</span>
                    </button>
                    <button
                      onClick={() => setEditingScript({ ...sc })}
                      className="sg-btn-secondary text-xs py-1 px-2.5"
                    >
                      编辑
                    </button>
                    <button
                      type="button"
                      onClick={() =>
                        setConfirmAction({
                          title: "删除复用脚本",
                          description: `确认永久删除复用脚本「${sc.name}」(${sc.key})？`,
                          run: async () => {
                            try {
                              await api.del(`/tools/custom/${encodeURIComponent(sc.key)}`);
                              notify("success", `已删除脚本 ${sc.key}`);
                              loadAll();
                            } catch (err) {
                              notify("error", err instanceof Error ? err.message : "删除脚本失败");
                            }
                          },
                        })
                      }
                      className="sg-btn-danger text-xs py-1 px-2"
                    >
                      <Trash2 className="w-3 h-3" />
                    </button>
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      )}

      {/* 4. Skills 技能库 */}
      {tab === "skills" && (
        <div className="space-y-4">
          {missingSkills.length > 0 && (
            <div className="sg-card p-4 border-amber-300 dark:border-amber-500/40 bg-amber-50/50 dark:bg-amber-500/5">
              <div className="flex items-center gap-2 text-xs font-semibold text-amber-700 dark:text-amber-300 mb-2">
                <AlertTriangle className="w-4 h-4" />
                <span>检测到 Agent 尝试读取但缺失的 Skill（点击一键创建）</span>
              </div>
              <div className="flex flex-wrap gap-2">
                {missingSkills.map((ms) => (
                  <button
                    key={ms.name}
                    onClick={() =>
                      setEditingSkill({
                        name: ms.name,
                        content: `---\nname: ${ms.name}\ndescription: 针对 ${ms.name} 的标准操作指南\n---\n\n# ${ms.name}\n\n1. 优先复用脚本库。\n`,
                        isNew: true,
                      })
                    }
                    className="text-xs px-2.5 py-1 rounded-lg border border-amber-400/50 bg-[#FCFBF8] dark:bg-slate-900 hover:border-slate-400 dark:hover:border-slate-500 transition-colors"
                  >
                    + {ms.name} (命中 {ms.hit_count} 次)
                  </button>
                ))}
              </div>
            </div>
          )}

          <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
            {(catalog?.skills ?? []).map((sk) => (
              <div key={sk.name} className="sg-card p-4 flex flex-col justify-between gap-3">
                <div>
                  <div className="text-sm font-semibold font-mono">{sk.name}</div>
                  <p className="text-xs text-slate-500 dark:text-slate-400 mt-1 line-clamp-3">
                    {sk.description || "暂无描述"}
                  </p>
                </div>
                <div className="flex items-center justify-end gap-2 pt-2 border-t border-slate-100 dark:border-slate-800">
                  <button
                    onClick={() => openSkillEditor(sk.name)}
                    className="sg-btn-secondary text-xs py-1 px-2.5"
                  >
                    编辑 SKILL.md
                  </button>
                  <button
                    type="button"
                    onClick={() =>
                      setConfirmAction({
                        title: "删除 Skill 技能",
                        description: `确认永久删除 Skill「${sk.name}」及其所有脚本文件？`,
                        run: async () => {
                          try {
                            await api.del(`/skills/${encodeURIComponent(sk.name)}`);
                            notify("success", `已删除 Skill ${sk.name}`);
                            loadAll();
                          } catch (err) {
                            notify("error", err instanceof Error ? err.message : "删除 Skill 失败");
                          }
                        },
                      })
                    }
                    className="sg-btn-danger text-xs py-1 px-2"
                  >
                    <Trash2 className="w-3 h-3" />
                  </button>
                </div>
              </div>
            ))}
          </div>
        </div>
      )}

      {/* 领域验证器 (Pure-Rust & YAML Verifiers) */}
      {tab === "verifiers" && <VerifiersManagerPanel />}

      {/* 进化方向雷达 (In-Loop Agent Signals) */}
      {tab === "radar" && (
        <EvolutionRadarPanel onJumpProposals={() => switchTab("evolution")} />
      )}

      {/* 5. 自我进化中心 */}
      {tab === "evolution" && (
        <div className="space-y-3">
          <div className="flex items-center gap-2">
            {["pending", "applied", "rejected", "all"].map((st) => (
              <button
                key={st}
                onClick={() => setEvoFilter(st)}
                className={`text-xs px-3 py-1 rounded-lg border ${
                  evoFilter === st
                    ? "bg-[#1A1917] text-[#FAF8F4] border-[#1A1917] dark:bg-[#F3EFE6] dark:text-[#141311] dark:border-[#F3EFE6]"
                    : "border-slate-200 dark:border-slate-800 text-slate-500"
                }`}
              >
                {st === "pending"
                  ? "待采纳"
                  : st === "applied"
                  ? "已生效"
                  : st === "rejected"
                  ? "已驳回"
                  : "全部"}
              </button>
            ))}
          </div>

          {proposals.length === 0 ? (
            <div className="sg-card p-8 text-center text-sm text-slate-400">
              当前筛选条件下暂无进化提案，可点击右上角「立即复盘并生成进化建议」。
            </div>
          ) : (
            proposals.map((p) => (
              <div key={p.id} className="sg-card p-4 space-y-3">
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div>
                    <div className="flex items-center gap-2">
                      <span className="text-[11px] px-2 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-slate-800 dark:text-slate-200 font-mono">
                        {p.kind}
                      </span>
                      <h4 className="text-sm font-semibold">{p.title}</h4>
                    </div>
                    <div className="text-xs text-slate-400 mt-0.5">
                      目标: <span className="font-mono">{p.target_key}</span> ·{" "}
                      {formatTimeAgo(p.created_at)}
                    </div>
                  </div>
                  {p.status === "pending" ? (
                    <div className="flex items-center gap-2">
                      <button
                        onClick={() => handleEvoDecision(p.id, "apply")}
                        className="sg-btn-primary text-xs py-1"
                      >
                        <Check className="w-3.5 h-3.5" />
                        <span>采纳生效</span>
                      </button>
                      <button
                        onClick={() => handleEvoDecision(p.id, "reject")}
                        className="sg-btn-secondary text-xs py-1"
                      >
                        <X className="w-3.5 h-3.5" />
                        <span>驳回</span>
                      </button>
                    </div>
                  ) : (
                    <span className="text-xs px-2 py-0.5 rounded bg-slate-100 dark:bg-slate-800 text-slate-500">
                      {p.status}
                    </span>
                  )}
                </div>

                <p className="text-xs text-slate-600 dark:text-slate-300">{p.rationale}</p>

                {p.after_text && (
                  <CodeBlock code={p.after_text} label={`变更内容 (${p.target_key})`} />
                )}
              </div>
            ))
          )}
        </div>
      )}

      {/* Agent Pluggable Capability Drawer */}
      <Drawer
        open={!!editingAgent}
        onClose={() => setEditingAgent(null)}
        title={editingAgent ? `能力编排 · ${editingAgent.name || editingAgent.key}` : ""}
        subtitle="勾选插拔该 Agent 可使用的能力组、复用脚本、Skills、MCP 与系统提示词"
        width="max-w-3xl"
      >
        {editingAgent && (
          <form onSubmit={handleSaveAgent} className="space-y-5">
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
              <div>
                <label className="block text-xs text-slate-500 mb-1">显示名称</label>
                <input
                  className="sg-input text-xs"
                  value={editingAgent.name || ""}
                  onChange={(e) =>
                    setEditingAgent({ ...editingAgent, name: e.target.value })
                  }
                />
              </div>
              <div>
                <label className="block text-xs text-slate-500 mb-1">角色定位</label>
                <select
                  className="sg-input text-xs"
                  value={editingAgent.role || "specialist"}
                  onChange={(e) =>
                    setEditingAgent({ ...editingAgent, role: e.target.value })
                  }
                >
                  <option value="dispatcher">dispatcher (总调度)</option>
                  <option value="planner">planner (规划)</option>
                  <option value="worker">worker (执行)</option>
                  <option value="specialist">specialist (专项)</option>
                  <option value="retester">retester (复测)</option>
                  <option value="reporter">reporter (简报)</option>
                </select>
              </div>
              <div>
                <label className="block text-xs text-slate-500 mb-1">专属 LLM</label>
                <select
                  className="sg-input text-xs"
                  value={editingAgent.llm_profile_id ?? ""}
                  onChange={(e) =>
                    setEditingAgent({
                      ...editingAgent,
                      llm_profile_id: e.target.value ? Number(e.target.value) : null,
                    })
                  }
                >
                  <option value="">跟随系统默认池</option>
                  {(catalog?.llm_profiles ?? []).map((lp) => (
                    <option key={lp.id} value={lp.id}>
                      {lp.name} ({lp.model})
                    </option>
                  ))}
                </select>
              </div>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs text-slate-500 mb-1">图标与色系</label>
                <div className="flex flex-wrap gap-1.5">
                  {AVATARS.map((av) => (
                    <button
                      key={av}
                      type="button"
                      onClick={() => setEditingAgent({ ...editingAgent, avatar: av })}
                      className={`p-1 rounded-lg border ${
                        editingAgent.avatar === av
                          ? "border-[#1A1917] ring-1 ring-[#1A1917] dark:border-[#F3EFE6] dark:ring-[#F3EFE6]"
                          : "border-transparent"
                      }`}
                    >
                      <AgentAvatar avatar={av} color={editingAgent.color} size="sm" />
                    </button>
                  ))}
                  {COLORS.map((co) => (
                    <button
                      key={co}
                      type="button"
                      onClick={() => setEditingAgent({ ...editingAgent, color: co })}
                      className={`text-[11px] px-2 py-1 rounded border ${
                        editingAgent.color === co
                          ? "border-[#1A1917] dark:border-[#F3EFE6] font-semibold"
                          : "border-slate-200 dark:border-slate-700"
                      }`}
                    >
                      {co}
                    </button>
                  ))}
                </div>
              </div>
              <div className="grid grid-cols-2 gap-2">
                <div>
                  <label className="block text-xs text-slate-500 mb-1">最大轮次</label>
                  <input
                    type="number"
                    className="sg-input text-xs"
                    min={1}
                    max={64}
                    value={editingAgent.max_turns || 20}
                    onChange={(e) =>
                      setEditingAgent({
                        ...editingAgent,
                        max_turns: Number(e.target.value) || 20,
                      })
                    }
                  />
                </div>
                <div>
                  <label className="block text-xs text-slate-500 mb-1">启用状态</label>
                  <label className="flex items-center gap-2 mt-2 text-xs cursor-pointer">
                    <input
                      type="checkbox"
                      checked={editingAgent.enabled ?? true}
                      onChange={(e) =>
                        setEditingAgent({ ...editingAgent, enabled: e.target.checked })
                      }
                    />
                    <span>启用该 Agent</span>
                  </label>
                </div>
              </div>
            </div>

            {/* Pluggable Capability Groups */}
            <div>
              <label className="block text-xs font-semibold text-slate-600 dark:text-slate-300 mb-2">
                1. 可插拔能力模块组 (tool_groups)
              </label>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                {(catalog?.groups ?? []).map((g) => {
                  const checked = (editingAgent.tool_groups || []).includes(g.key);
                  return (
                    <label
                      key={g.key}
                      className={`p-2.5 rounded-xl border cursor-pointer flex items-start gap-2.5 transition-colors ${
                        checked
                          ? "border-[#1A1917]/70 bg-[#EEEAE0] dark:border-[#E8E2D6]/60 dark:bg-[#24221F]"
                          : "border-slate-200 dark:border-slate-800"
                      }`}
                    >
                      <input
                        type="checkbox"
                        className="mt-0.5"
                        checked={checked}
                        onChange={() =>
                          setEditingAgent({
                            ...editingAgent,
                            tool_groups: toggleArr(editingAgent.tool_groups, g.key),
                          })
                        }
                      />
                      <div className="min-w-0">
                        <div className="text-xs font-medium">{g.label}</div>
                        <div className="text-[11px] text-slate-400 line-clamp-1">
                          {g.description}
                        </div>
                      </div>
                    </label>
                  );
                })}
              </div>
            </div>

            {/* Pluggable Scripts & Skills */}
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <div>
                <div className="flex items-center justify-between mb-1.5">
                  <label className="text-xs font-semibold text-slate-600 dark:text-slate-300">
                    2. 绑定复用脚本
                  </label>
                  <button
                    type="button"
                    onClick={() =>
                      setEditingAgent({
                        ...editingAgent,
                        scripts: (editingAgent.scripts || []).includes("*") ? [] : ["*"],
                      })
                    }
                    className="text-[11px] text-slate-700 dark:text-slate-300 underline-offset-2 hover:underline"
                  >
                    {(editingAgent.scripts || []).includes("*") ? "取消全选" : "全选 (*)"}
                  </button>
                </div>
                <div className="max-h-36 overflow-y-auto space-y-1 border border-slate-200 dark:border-slate-800 rounded-xl p-2">
                  {(catalog?.scripts ?? []).map((s) => (
                    <label key={s.key} className="flex items-center gap-2 text-xs cursor-pointer">
                      <input
                        type="checkbox"
                        checked={
                          (editingAgent.scripts || []).includes("*") ||
                          (editingAgent.scripts || []).includes(s.key)
                        }
                        onChange={() =>
                          setEditingAgent({
                            ...editingAgent,
                            scripts: toggleWildcardArr(
                              editingAgent.scripts,
                              s.key,
                              (catalog?.scripts ?? []).map((x) => x.key)
                            ),
                          })
                        }
                      />
                      <span className="truncate">{s.name}</span>
                    </label>
                  ))}
                </div>
              </div>

              <div>
                <div className="flex items-center justify-between mb-1.5">
                  <label className="text-xs font-semibold text-slate-600 dark:text-slate-300">
                    3. 绑定 Skills 指南
                  </label>
                  <button
                    type="button"
                    onClick={() =>
                      setEditingAgent({
                        ...editingAgent,
                        skills: (editingAgent.skills || []).includes("*") ? [] : ["*"],
                      })
                    }
                    className="text-[11px] text-slate-700 dark:text-slate-300 underline-offset-2 hover:underline"
                  >
                    {(editingAgent.skills || []).includes("*") ? "取消全选" : "全选 (*)"}
                  </button>
                </div>
                <div className="max-h-36 overflow-y-auto space-y-1 border border-slate-200 dark:border-slate-800 rounded-xl p-2">
                  {(catalog?.skills ?? []).map((s) => (
                    <label key={s.name} className="flex items-center gap-2 text-xs cursor-pointer">
                      <input
                        type="checkbox"
                        checked={
                          (editingAgent.skills || []).includes("*") ||
                          (editingAgent.skills || []).includes(s.name)
                        }
                        onChange={() =>
                          setEditingAgent({
                            ...editingAgent,
                            skills: toggleWildcardArr(
                              editingAgent.skills,
                              s.name,
                              (catalog?.skills ?? []).map((x) => x.name)
                            ),
                          })
                        }
                      />
                      <span className="truncate font-mono">{s.name}</span>
                    </label>
                  ))}
                </div>
              </div>
            </div>

            <div>
              <label className="block text-xs font-semibold text-slate-600 dark:text-slate-300 mb-1">
                专属系统提示词（留空则仅使用动态角色基底）
              </label>
              <textarea
                rows={4}
                className="sg-input text-xs font-mono"
                value={editingAgent.system_prompt || ""}
                onChange={(e) =>
                  setEditingAgent({ ...editingAgent, system_prompt: e.target.value })
                }
              />
            </div>

            {versions.length > 0 && (
              <div>
                <div className="flex items-center gap-1.5 text-xs text-slate-500 mb-1.5">
                  <History className="w-3.5 h-3.5" />
                  <span>提示词修改历史</span>
                </div>
                <div className="max-h-28 overflow-y-auto space-y-1">
                  {versions.slice(0, 6).map((v) => (
                    <div
                      key={v.id}
                      className="flex items-center justify-between text-[11px] px-2.5 py-1 rounded bg-slate-50 dark:bg-slate-900"
                    >
                      <span className="truncate">
                        {v.note || "更新"} ({formatTimeAgo(v.created_at)})
                      </span>
                      <button
                        type="button"
                        onClick={() =>
                          setEditingAgent({
                            ...editingAgent,
                            system_prompt: v.system_prompt,
                            wrapup_prompt: v.wrapup_prompt,
                          })
                        }
                        className="text-slate-700 dark:text-slate-200 hover:underline shrink-0 ml-2"
                      >
                        恢复此版
                      </button>
                    </div>
                  ))}
                </div>
              </div>
            )}

            <div className="flex justify-end gap-2 pt-3 border-t border-slate-200 dark:border-slate-800">
              <button
                type="button"
                onClick={() => setEditingAgent(null)}
                className="sg-btn-secondary"
              >
                取消
              </button>
              <button type="submit" disabled={savingAgent} className="sg-btn-primary">
                {savingAgent ? "保存中..." : "保存能力配置"}
              </button>
            </div>
          </form>
        )}
      </Drawer>

      {/* Script Editor Modal */}
      <Modal
        open={!!editingScript}
        onClose={() => setEditingScript(null)}
        title={editingScript?.key ? `编辑脚本 · ${editingScript.key}` : "新建可复用脚本"}
      >
        {editingScript && (
          <form onSubmit={handleSaveScript} className="space-y-3">
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className="block text-xs text-slate-500 mb-1">脚本 Key</label>
                <input
                  className="sg-input font-mono text-xs"
                  value={editingScript.key || ""}
                  onChange={(e) =>
                    setEditingScript({ ...editingScript, key: e.target.value })
                  }
                  required
                />
              </div>
              <div>
                <label className="block text-xs text-slate-500 mb-1">名称</label>
                <input
                  className="sg-input text-xs"
                  value={editingScript.name || ""}
                  onChange={(e) =>
                    setEditingScript({ ...editingScript, name: e.target.value })
                  }
                  required
                />
              </div>
              <div>
                <label className="block text-xs text-slate-500 mb-1">执行语言</label>
                <select
                  className="sg-input text-xs"
                  value={editingScript.language || "bash"}
                  onChange={(e) =>
                    setEditingScript({ ...editingScript, language: e.target.value })
                  }
                >
                  <option value="bash">bash</option>
                  <option value="python">python</option>
                  <option value="sh">sh</option>
                </select>
              </div>
              <div>
                <label className="block text-xs text-slate-500 mb-1">适用资产类别</label>
                <select
                  className="sg-input text-xs"
                  value={editingScript.category || "general"}
                  onChange={(e) =>
                    setEditingScript({ ...editingScript, category: e.target.value })
                  }
                >
                  <option value="general">通用 (general)</option>
                  {Object.entries(CATEGORY_LABELS).map(([k, lbl]) => (
                    <option key={k} value={k}>
                      {lbl}
                    </option>
                  ))}
                </select>
              </div>
            </div>
            <div>
              <label className="block text-xs text-slate-500 mb-1">说明</label>
              <input
                className="sg-input text-xs"
                value={editingScript.description || ""}
                onChange={(e) =>
                  setEditingScript({ ...editingScript, description: e.target.value })
                }
              />
            </div>
            <div>
              <label className="block text-xs text-slate-500 mb-1">
                脚本内容 (通过环境变量 $SG_ARG_* 接收参数)
              </label>
              <textarea
                rows={7}
                className="sg-input font-mono text-xs"
                value={editingScript.script_body || ""}
                onChange={(e) =>
                  setEditingScript({ ...editingScript, script_body: e.target.value })
                }
              />
            </div>
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setEditingScript(null)}
                className="sg-btn-secondary"
              >
                取消
              </button>
              <button type="submit" className="sg-btn-primary">
                保存脚本
              </button>
            </div>
          </form>
        )}
      </Modal>

      {/* Script Dry-Run Modal */}
      <Modal
        open={!!testScript}
        onClose={() => setTestScript(null)}
        title={testScript ? `在线试跑 · ${testScript.name}` : ""}
      >
        {testScript && (
          <div className="space-y-3">
            <div>
              <label className="block text-xs text-slate-500 mb-1">入参 JSON</label>
              <textarea
                rows={3}
                className="sg-input font-mono text-xs"
                value={testArgsJson}
                onChange={(e) => setTestArgsJson(e.target.value)}
              />
            </div>
            <button
              onClick={handleRunTestScript}
              disabled={testingScript}
              className="sg-btn-primary text-xs"
            >
              <Play className="w-3.5 h-3.5" />
              <span>{testingScript ? "沙箱运行中..." : "立即在沙箱运行"}</span>
            </button>
            {testOutput !== null && <CodeBlock code={testOutput} label="执行输出" />}
          </div>
        )}
      </Modal>

      {/* Skill Editor Modal */}
      <Modal
        open={!!editingSkill}
        onClose={() => setEditingSkill(null)}
        title={editingSkill?.isNew ? "新建 Skill" : `编辑 Skill · ${editingSkill?.name}`}
      >
        {editingSkill && (
          <form onSubmit={handleSaveSkill} className="space-y-3">
            <div>
              <label className="block text-xs text-slate-500 mb-1">Skill 名称</label>
              <input
                className="sg-input font-mono text-xs"
                disabled={!editingSkill.isNew}
                value={editingSkill.name}
                onChange={(e) =>
                  setEditingSkill({ ...editingSkill, name: e.target.value })
                }
                required
              />
            </div>
            <div>
              <label className="block text-xs text-slate-500 mb-1">SKILL.md 内容</label>
              <textarea
                rows={12}
                className="sg-input font-mono text-xs"
                value={editingSkill.content}
                onChange={(e) =>
                  setEditingSkill({ ...editingSkill, content: e.target.value })
                }
                required
              />
            </div>
            <div className="flex justify-end gap-2">
              <button
                type="button"
                onClick={() => setEditingSkill(null)}
                className="sg-btn-secondary"
              >
                取消
              </button>
              <button type="submit" className="sg-btn-primary">
                保存 Skill
              </button>
            </div>
          </form>
        )}
      </Modal>

      <ConfirmDialog
        open={!!confirmAction}
        title={confirmAction?.title || "确认操作"}
        description={confirmAction?.description || ""}
        confirmLabel="确认删除"
        onConfirm={async () => {
          const act = confirmAction;
          setConfirmAction(null);
          if (act) await act.run();
        }}
        onCancel={() => setConfirmAction(null)}
      />
    </div>
  );
}
