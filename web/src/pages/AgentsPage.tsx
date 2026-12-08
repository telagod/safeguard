import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  Bot,
  Code2,
  FileText,
  Plus,
  RefreshCw,
  ShieldCheck,
  Sparkles,
  Wand2,
} from "lucide-react";
import { useQuery } from "@tanstack/react-query";
import { ConfirmDialog } from "../components/ui/ConfirmDialog";
import { AgentBuilderView } from "../features/agents/AgentBuilderView";
import {
  AgentRosterView,
  PromptVersionRow,
} from "../features/agents/AgentRosterView";
import { EvolutionRadarView } from "../features/agents/EvolutionRadarView";
import { ScriptsLibraryView } from "../features/agents/ScriptsLibraryView";
import {
  EditingSkillState,
  SkillsLibraryView,
} from "../features/agents/SkillsLibraryView";
import { VerifiersManagerView } from "../features/agents/VerifiersManagerView";
import { api } from "../lib/api";
import { qk, queryClient } from "../lib/queryClient";
import {
  AgentRecord,
  CapabilitiesCatalog,
  CustomScript,
  EvolutionProposal,
  MissingSkillRow,
} from "../types";

export type AgentsTab =
  | "roster"
  | "builder"
  | "verifiers"
  | "scripts"
  | "skills"
  | "evolution";

interface AgentsHubData {
  agents: AgentRecord[];
  catalog: CapabilitiesCatalog;
  scripts: CustomScript[];
  missingSkills: MissingSkillRow[];
  proposals: EvolutionProposal[];
  pendingEvoCount: number;
}

const SECTION_META: Record<AgentsTab, { title: string; subtitle: string }> = {
  roster: {
    title: "Agent 能力编排",
    subtitle: "按职责配置模型池、能力模块组、脚本、Skills 与系统提示词",
  },
  builder: {
    title: "对话新建 Agent",
    subtitle: "用自然语言描述目标场景，自动生成可插拔 Agent 蓝图",
  },
  verifiers: {
    title: "领域验证器 (Stage 2)",
    subtitle: "纯 Rust 与声明式 YAML 确定性验证，零 Python、零 Token 消耗",
  },
  scripts: {
    title: "可复用脚本库",
    subtitle: "沉淀高频探测工具为 custom__* 参数化脚本并支持在线沙箱试跑",
  },
  skills: {
    title: "Skills 技能指南",
    subtitle: "管理 Agent 标准操作说明书与缺失技能自动补齐",
  },
  evolution: {
    title: "持续进化雷达",
    subtitle: "归并运行信号、一键防膨胀体检并审批落地 YAML 验证器与 Skill 提案",
  },
};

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

  const [evoFilter, setEvoFilter] = useState<string>("pending");

  // Agent Drawer Editor
  const [editingAgent, setEditingAgent] =
    useState<Partial<AgentRecord> | null>(null);
  const [editingIsNew, setEditingIsNew] = useState(false);
  const [versions, setVersions] = useState<PromptVersionRow[]>([]);
  const [savingAgent, setSavingAgent] = useState(false);

  // Conversational Builder State
  const [builderMsgs, setBuilderMsgs] = useState<
    Array<{ role: "user" | "assistant"; content: string }>
  >([
    {
      role: "assistant",
      content:
        "你好！告诉我你想新建一个什么样的专业安全 Agent（例如：负责 K8s/Docker 容器逃逸和未授权访问检查、或 API 越权排查），我会帮你自动规划它需要的能力组、脚本、Skills 和系统提示词。",
    },
  ]);
  const [builderInput, setBuilderInput] = useState("");
  const [builderDraft, setBuilderDraft] =
    useState<Partial<AgentRecord> | null>(null);
  const [builderBusy, setBuilderBusy] = useState(false);

  // Script Editor & Dry Run
  const [editingScript, setEditingScript] =
    useState<Partial<CustomScript> | null>(null);
  const [testScript, setTestScript] = useState<CustomScript | null>(null);
  const [testArgsJson, setTestArgsJson] = useState(
    '{"url": "https://example.com"}'
  );
  const [testOutput, setTestOutput] = useState<string | null>(null);
  const [testingScript, setTestingScript] = useState(false);

  // Skill Editor
  const [editingSkill, setEditingSkill] = useState<EditingSkillState | null>(
    null
  );
  const [analyzingEvo, setAnalyzingEvo] = useState(false);
  const [confirmAction, setConfirmAction] = useState<{
    title: string;
    description: string;
    run: () => Promise<void>;
  } | null>(null);

  const hubQuery = useQuery<AgentsHubData>({
    queryKey: [...qk.agentsHub, evoFilter],
    staleTime: 20_000,
    placeholderData: (prev) => prev,
    queryFn: async ({ signal }) => {
      const [agRes, capRes, scRes, msRes, evoRes, pendingRes] =
        await Promise.all([
          api.get<{ items: AgentRecord[] }>("/agents", signal),
          api.get<CapabilitiesCatalog>("/agents/capabilities", signal),
          api.get<{ items: CustomScript[] }>("/tools/custom", signal),
          api.get<{ items: MissingSkillRow[] }>("/skills/missing", signal),
          api.get<{ items: EvolutionProposal[] }>(
            `/evolution/proposals${
              evoFilter && evoFilter !== "all" ? `?status=${evoFilter}` : ""
            }`,
            signal
          ),
          evoFilter === "pending"
            ? Promise.resolve(null)
            : api.get<{ items: EvolutionProposal[] }>(
                "/evolution/proposals?status=pending",
                signal
              ),
        ]);
      const list = evoRes.items || [];
      return {
        agents: agRes.items || [],
        catalog: capRes,
        scripts: scRes.items || [],
        missingSkills: msRes.items || [],
        proposals: list,
        pendingEvoCount:
          evoFilter === "pending"
            ? list.length
            : (pendingRes?.items || []).length,
      };
    },
  });

  const refreshHub = useCallback(() => {
    void queryClient.invalidateQueries({ queryKey: qk.agentsHub });
    void queryClient.invalidateQueries({ queryKey: qk.summaryRoot });
    onRefreshGlobal();
  }, [onRefreshGlobal]);

  const agents = hubQuery.data?.agents ?? [];
  const catalog = hubQuery.data?.catalog ?? null;
  const scripts = hubQuery.data?.scripts ?? [];
  const missingSkills = hubQuery.data?.missingSkills ?? [];
  const proposals = hubQuery.data?.proposals ?? [];
  const pendingEvoCount = hubQuery.data?.pendingEvoCount ?? 0;

  const openAgentEditor = async (ag: AgentRecord) => {
    setEditingIsNew(false);
    setEditingAgent({ ...ag });
    try {
      const v = await api.get<{ items: PromptVersionRow[] }>(
        `/agents/${encodeURIComponent(ag.key)}/versions`
      );
      setVersions(v.items || []);
    } catch {
      setVersions([]);
    }
  };

  const openNewAgent = () => {
    setEditingIsNew(true);
    setVersions([]);
    setEditingAgent({
      key: "",
      name: "",
      role: "specialist",
      description: "",
      avatar: "bot",
      color: "cyan",
      enabled: true,
      system_prompt: "",
      wrapup_prompt: "",
      tool_groups: [],
      tools: [],
      scripts: ["*"],
      skills: ["*"],
      mcp_servers: ["*"],
      max_turns: 20,
      timeout_seconds: 300,
    });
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
      refreshHub();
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
          refreshHub();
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
      notify(
        "success",
        `新 Agent「${builderDraft.name || builderDraft.key}」已创建并启用`
      );
      setBuilderDraft(null);
      switchTab("roster");
      refreshHub();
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
      refreshHub();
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
      const res = await api.post<{
        ok: boolean;
        is_error: boolean;
        output: string;
      }>("/tools/custom/test", { key: testScript.key, args: parsedArgs });
      setTestOutput(res.output || "(无输出)");
      void queryClient.invalidateQueries({ queryKey: qk.agentsHub });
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
      refreshHub();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "保存 Skill 失败");
    }
  };

  const handleAnalyzeEvolution = async () => {
    setAnalyzingEvo(true);
    try {
      const res = await api.post<{ created: EvolutionProposal[] }>(
        "/evolution/analyze",
        {}
      );
      notify("success", `复盘完成，新生成 ${res.created.length} 条进化提案`);
      refreshHub();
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
      refreshHub();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "操作失败");
    }
  };

  const navGroups: Array<{
    group: string;
    items: Array<{
      id: AgentsTab;
      label: string;
      icon: React.ComponentType<{ className?: string }>;
      badge?: number;
      amber?: boolean;
    }>;
  }> = [
    {
      group: "智能体编排",
      items: [
        { id: "roster", label: "Agent 管理", icon: Bot, badge: agents.length },
        { id: "builder", label: "对话新建 Agent", icon: Sparkles },
      ],
    },
    {
      group: "能力资产库",
      items: [
        { id: "verifiers", label: "领域验证器", icon: ShieldCheck },
        {
          id: "scripts",
          label: "复用脚本库",
          icon: Code2,
          badge: scripts.length,
        },
        {
          id: "skills",
          label: "Skills 技能",
          icon: FileText,
          badge: catalog?.skills.length ?? 0,
        },
      ],
    },
    {
      group: "持续演进",
      items: [
        {
          id: "evolution",
          label: "自我进化雷达",
          icon: Wand2,
          badge: pendingEvoCount > 0 ? pendingEvoCount : undefined,
          amber: true,
        },
      ],
    },
  ];

  const allNavItems = navGroups.flatMap((g) => g.items);
  const activeMeta = SECTION_META[tab];

  return (
    <div className="flex-1 min-h-0 flex flex-col lg:flex-row overflow-hidden bg-canvas">
      {/* Desktop Left Grouped Rail */}
      <aside className="hidden lg:flex w-[228px] shrink-0 flex-col border-r border-hairline bg-surface p-3 overflow-y-auto gap-5">
        {navGroups.map((grp) => (
          <div key={grp.group} className="space-y-1">
            <div className="sg-kicker px-2.5 pb-1">{grp.group}</div>
            {grp.items.map((item) => {
              const Icon = item.icon;
              const active = tab === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => switchTab(item.id)}
                  className={`w-full px-2.5 py-2 rounded-lg text-xs flex items-center justify-between gap-2 transition-colors ${
                    active
                      ? "bg-subtle text-ink-primary font-semibold"
                      : "text-ink-secondary hover:bg-subtle/60 hover:text-ink-primary"
                  }`}
                >
                  <span className="inline-flex items-center gap-2 min-w-0 truncate">
                    <Icon className="w-3.5 h-3.5 shrink-0" />
                    <span className="truncate">{item.label}</span>
                  </span>
                  {item.badge !== undefined && (
                    <span
                      className={`px-1.5 py-0.5 rounded-full text-[10px] font-mono tabular-nums ${
                        item.amber
                          ? "bg-amber-500/15 text-amber-600 dark:text-amber-300 font-semibold"
                          : "bg-hover text-ink-muted"
                      }`}
                    >
                      {item.badge}
                    </span>
                  )}
                </button>
              );
            })}
          </div>
        ))}
      </aside>

      {/* Mobile Compact Sub-Nav */}
      <div className="lg:hidden shrink-0 border-b border-hairline bg-surface px-3 py-2 flex items-center gap-1.5 overflow-x-auto">
        {allNavItems.map((item) => {
          const active = tab === item.id;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => switchTab(item.id)}
              className={`shrink-0 px-2.5 py-1.5 rounded-lg text-xs inline-flex items-center gap-1.5 ${
                active
                  ? "bg-inverse text-ink-inverse font-medium"
                  : "bg-subtle text-ink-secondary"
              }`}
            >
              <span>{item.label}</span>
              {item.badge !== undefined && (
                <span className="text-[10px] font-mono opacity-80">
                  {item.badge}
                </span>
              )}
            </button>
          );
        })}
      </div>

      {/* Right Workspace */}
      <div className="flex-1 min-w-0 min-h-0 flex flex-col overflow-hidden">
        <header className="h-12 shrink-0 border-b border-hairline bg-surface px-4 lg:px-6 flex items-center justify-between gap-3">
          <div className="flex items-center gap-2.5 min-w-0">
            <h1 className="text-[13px] font-semibold text-ink-primary shrink-0">
              {activeMeta.title}
            </h1>
            <span className="hidden md:inline text-xs text-ink-muted truncate">
              {activeMeta.subtitle}
            </span>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            <button
              type="button"
              onClick={refreshHub}
              className="sg-btn-ghost h-8 px-2 text-xs"
              title="刷新能力库与提案"
            >
              <RefreshCw
                className={`w-3.5 h-3.5 ${
                  hubQuery.isFetching ? "animate-spin" : ""
                }`}
              />
            </button>

            {tab === "roster" && (
              <button
                type="button"
                onClick={openNewAgent}
                className="sg-btn-primary h-8 px-3 text-xs"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>新建 Agent</span>
              </button>
            )}
            {tab === "scripts" && (
              <button
                type="button"
                onClick={() =>
                  setEditingScript({
                    key: "",
                    name: "",
                    language: "bash",
                    category: "general",
                    timeout_seconds: 30,
                    enabled: true,
                    script_body:
                      "#!/usr/bin/env bash\nset -e\necho \"target=$SG_ARG_URL\"\n",
                  })
                }
                className="sg-btn-primary h-8 px-3 text-xs"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>新建脚本</span>
              </button>
            )}
            {tab === "skills" && (
              <button
                type="button"
                onClick={() =>
                  setEditingSkill({
                    name: "",
                    content: "---\nname: \ndescription: \n---\n\n# 操作手册\n",
                    isNew: true,
                  })
                }
                className="sg-btn-primary h-8 px-3 text-xs"
              >
                <Plus className="w-3.5 h-3.5" />
                <span>新建 Skill</span>
              </button>
            )}
          </div>
        </header>

        <div className="flex-1 min-h-0 overflow-y-auto px-4 lg:px-6 py-5">
          <div className="max-w-6xl mx-auto">
            {tab === "roster" && (
              <AgentRosterView
                agents={agents}
                catalog={catalog}
                editingAgent={editingAgent}
                editingIsNew={editingIsNew}
                versions={versions}
                savingAgent={savingAgent}
                onOpenEditor={(ag) => void openAgentEditor(ag)}
                onCloseEditor={() => setEditingAgent(null)}
                onChangeEditingAgent={setEditingAgent}
                onSaveAgent={(e) => void handleSaveAgent(e)}
                onDeleteAgent={handleDeleteAgent}
              />
            )}

            {tab === "builder" && (
              <AgentBuilderView
                builderMsgs={builderMsgs}
                builderInput={builderInput}
                builderDraft={builderDraft}
                builderBusy={builderBusy}
                catalog={catalog}
                onInputChange={setBuilderInput}
                onSendChat={(o) => void sendBuilderChat(o)}
                onDraftChange={setBuilderDraft}
                onCommitDraft={() => void commitBuilderDraft()}
              />
            )}

            {tab === "scripts" && (
              <ScriptsLibraryView
                scripts={scripts}
                editingScript={editingScript}
                testScript={testScript}
                testArgsJson={testArgsJson}
                testOutput={testOutput}
                testingScript={testingScript}
                onEditScript={setEditingScript}
                onChangeEditingScript={setEditingScript}
                onSaveScript={(e) => void handleSaveScript(e)}
                onOpenTest={(sc) => {
                  setTestScript(sc);
                  setTestOutput(null);
                }}
                onCloseTest={() => setTestScript(null)}
                onChangeTestArgs={setTestArgsJson}
                onRunTest={() => void handleRunTestScript()}
                onDeleteScript={(sc) =>
                  setConfirmAction({
                    title: "删除复用脚本",
                    description: `确认永久删除复用脚本「${sc.name}」(${sc.key})？`,
                    run: async () => {
                      try {
                        await api.del(
                          `/tools/custom/${encodeURIComponent(sc.key)}`
                        );
                        notify("success", `已删除脚本 ${sc.key}`);
                        refreshHub();
                      } catch (err) {
                        notify(
                          "error",
                          err instanceof Error ? err.message : "删除脚本失败"
                        );
                      }
                    },
                  })
                }
              />
            )}

            {tab === "skills" && (
              <SkillsLibraryView
                catalog={catalog}
                missingSkills={missingSkills}
                editingSkill={editingSkill}
                onOpenSkillEditor={(name) => void openSkillEditor(name)}
                onSetEditingSkill={setEditingSkill}
                onSaveSkill={(e) => void handleSaveSkill(e)}
                onDeleteSkill={(name) =>
                  setConfirmAction({
                    title: "删除 Skill 技能",
                    description: `确认永久删除 Skill「${name}」及其所有脚本文件？`,
                    run: async () => {
                      try {
                        await api.del(`/skills/${encodeURIComponent(name)}`);
                        notify("success", `已删除 Skill ${name}`);
                        refreshHub();
                      } catch (err) {
                        notify(
                          "error",
                          err instanceof Error ? err.message : "删除 Skill 失败"
                        );
                      }
                    },
                  })
                }
              />
            )}

            {tab === "verifiers" && <VerifiersManagerView />}

            {tab === "evolution" && (
              <EvolutionRadarView
                proposals={proposals}
                pendingCount={pendingEvoCount}
                evoFilter={evoFilter}
                onEvoFilterChange={setEvoFilter}
                analyzing={analyzingEvo}
                onRunBatchAnalyze={handleAnalyzeEvolution}
                onEvoDecision={handleEvoDecision}
                onProposalsMutated={refreshHub}
                notify={notify}
              />
            )}
          </div>
        </div>
      </div>

      <ConfirmDialog
        open={!!confirmAction}
        title={confirmAction?.title || "确认操作"}
        description={confirmAction?.description || ""}
        confirmLabel="确认删除"
        tone="danger"
        onConfirm={() => {
          const act = confirmAction;
          setConfirmAction(null);
          if (act) void act.run();
        }}
        onCancel={() => setConfirmAction(null)}
      />
    </div>
  );
}
