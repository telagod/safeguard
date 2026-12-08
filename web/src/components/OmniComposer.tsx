import { KeyboardEvent, memo, RefObject, useEffect, useMemo, useState } from "react";
import {
  ArrowUp,
  AtSign,
  Bot,
  ChevronDown,
  Compass,
  Crosshair,
  MessageSquare,
  Paperclip,
  Slash,
  Sparkles,
  X,
} from "lucide-react";
import { AgentAvatar } from "./AgentAvatar";
import { isTaskTerminalOrPaused, workerOrderWeight } from "../lib/format";
import { AgentRecord, ExplorationNodeItem, Task } from "../types";
import { ComposerContextRef } from "./MissionTimeline";
import { SteerTargetInfo } from "./SwarmPulseStrip";

export interface MentionItem {
  kind: string;
  id: number;
  label: string;
  detail: string;
  workerTarget?: SteerTargetInfo;
}

export interface SlashCommandItem {
  cmd: string;
  label: string;
  desc: string;
  needsArg?: boolean;
}

const TASK_SLASH_COMMANDS: SlashCommandItem[] = [
  { cmd: "/steer", label: "/steer", desc: "选择运行中 Worker 定向纠偏" },
  { cmd: "/goal ", label: "/goal <描述>", desc: "追加子目标并自动唤醒续跑", needsArg: true },
  { cmd: "/workers ", label: "/workers <数量>", desc: "调整并发 Worker 数 (1-64)", needsArg: true },
  { cmd: "/pause", label: "/pause", desc: "暂停当前任务" },
  { cmd: "/resume", label: "/resume", desc: "唤醒并继续当前任务" },
  { cmd: "/stop", label: "/stop", desc: "停止当前任务" },
  { cmd: "/rerun", label: "/rerun", desc: "重跑所有阻塞意图" },
  { cmd: "/report", label: "/report", desc: "实测复测候选并生成明文战利品简报" },
  { cmd: "/archive", label: "/archive", desc: "归档或恢复当前任务会话" },
];

const GLOBAL_SLASH_COMMANDS: SlashCommandItem[] = [
  { cmd: "/archive", label: "/archive", desc: "归档或恢复当前全局对话" },
];

export const OmniComposer = memo(function OmniComposer({
  textareaRef,
  selectedTask,
  runningIntents,
  taskSendMode,
  onTaskSendModeChange,
  steerTarget,
  onClearSteerTarget,
  onSelectSteerTarget,
  contextRef,
  onClearContextRef,
  chatInput,
  onChatInputChange,
  showMentions,
  onCloseMentions,
  mentions,
  mentionIndex,
  onMentionIndexChange,
  onInsertMention,
  onTriggerMentionQuery,
  currentChatAgent,
  currentChatAgentKey,
  enabledAgents,
  onSelectAgent,
  quickPrompts,
  onSubmit,
  onSendQuickPrompt,
  onExecuteSlashAction,
  canArchiveGlobalConv = false,
  sending,
  continuingTask,
  onOpenLootReport,
}: {
  textareaRef: RefObject<HTMLTextAreaElement>;
  selectedTask: Task | null;
  runningIntents: ExplorationNodeItem[];
  taskSendMode: "chat" | "continue";
  onTaskSendModeChange: (mode: "chat" | "continue") => void;
  steerTarget: SteerTargetInfo | null;
  onClearSteerTarget: () => void;
  onSelectSteerTarget: (target: SteerTargetInfo) => void;
  contextRef: ComposerContextRef | null;
  onClearContextRef: () => void;
  chatInput: string;
  onChatInputChange: (val: string) => void;
  showMentions: boolean;
  onCloseMentions: () => void;
  mentions: MentionItem[];
  mentionIndex: number;
  onMentionIndexChange: (idx: number) => void;
  onInsertMention: (item: MentionItem) => void;
  onTriggerMentionQuery: (query: string) => void;
  currentChatAgent?: AgentRecord;
  currentChatAgentKey: string;
  enabledAgents: AgentRecord[];
  onSelectAgent: (agentKey: string) => void;
  quickPrompts: string[];
  onSubmit: () => void;
  onSendQuickPrompt: (prompt: string) => void;
  onExecuteSlashAction: (rawCommand: string) => Promise<boolean>;
  canArchiveGlobalConv?: boolean;
  sending: boolean;
  continuingTask: boolean;
  onOpenLootReport: () => void;
}) {
  const [agentPickerOpen, setAgentPickerOpen] = useState(false);
  const [quickMenuOpen, setQuickMenuOpen] = useState(false);
  const [slashIndex, setSlashIndex] = useState(0);
  const [slashPickWorkerOpen, setSlashPickWorkerOpen] = useState(false);

  const sortedRunningWorkers = useMemo(() => {
    return [...runningIntents].sort((a, b) => {
      const wa = workerOrderWeight(a.owner || "worker");
      const wb = workerOrderWeight(b.owner || "worker");
      if (wa !== wb) return wa - wb;
      return b.id - a.id;
    });
  }, [runningIntents]);

  // Combined @ mentions: active workers first inside task view
  const combinedMentions = useMemo<MentionItem[]>(() => {
    if (!selectedTask) return mentions;
    const match = chatInput.match(/@([^\s@]*)$/);
    const q = (match?.[1] || "").trim().toLowerCase();
    const workerItems: MentionItem[] = sortedRunningWorkers
      .filter((it) => {
        if (!q) return true;
        const owner = (it.owner || "worker").toLowerCase();
        return (
          owner.includes(q) ||
          String(it.id).includes(q) ||
          it.summary.toLowerCase().includes(q)
        );
      })
      .map((it) => {
        const owner = it.owner || "worker";
        return {
          kind: "worker",
          id: it.id,
          label: `@${owner} (#${it.id})`,
          detail: it.summary.slice(0, 32),
          workerTarget: {
            intentId: it.id,
            worker: owner,
            summary: it.summary,
          },
        };
      });
    return [...workerItems, ...mentions];
  }, [selectedTask, chatInput, sortedRunningWorkers, mentions]);

  // Slash command filter (supported in tasks and active global conversations)
  const canUseSlash = selectedTask !== null || canArchiveGlobalConv;
  const slashPool = selectedTask ? TASK_SLASH_COMMANDS : GLOBAL_SLASH_COMMANDS;
  const slashQuery = chatInput.startsWith("/") ? chatInput.trim().toLowerCase() : null;
  const filteredSlashCommands = useMemo(() => {
    if (!canUseSlash || slashQuery === null) return [];
    if (slashQuery.includes(" ")) return [];
    return slashPool.filter((c) =>
      c.cmd.toLowerCase().startsWith(slashQuery)
    );
  }, [canUseSlash, slashPool, slashQuery]);

  const showSlashPalette =
    canUseSlash &&
    ((selectedTask !== null && slashPickWorkerOpen) ||
      (slashQuery !== null &&
        !slashQuery.includes(" ") &&
        filteredSlashCommands.length > 0));

  useEffect(() => {
    setSlashIndex(0);
    if (!chatInput.startsWith("/steer")) {
      setSlashPickWorkerOpen(false);
    }
  }, [chatInput]);

  useEffect(() => {
    const onEsc = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") {
        setAgentPickerOpen(false);
        setQuickMenuOpen(false);
        setSlashPickWorkerOpen(false);
        onCloseMentions();
      }
    };
    window.addEventListener("keydown", onEsc);
    return () => window.removeEventListener("keydown", onEsc);
  }, [onCloseMentions]);

  const handlePickSlashCommand = async (item: SlashCommandItem) => {
    if (item.cmd === "/steer") {
      setSlashPickWorkerOpen(true);
      onChatInputChange("");
      return;
    }
    if (item.needsArg) {
      onChatInputChange(item.cmd);
      setSlashPickWorkerOpen(false);
      textareaRef.current?.focus();
      return;
    }
    onChatInputChange("");
    setSlashPickWorkerOpen(false);
    await onExecuteSlashAction(item.cmd);
  };

  const handleKeyDown = async (e: KeyboardEvent<HTMLTextAreaElement>) => {
    // 1. Worker sub-picker from /steer
    if (slashPickWorkerOpen) {
      if (e.key === "Escape") {
        e.preventDefault();
        setSlashPickWorkerOpen(false);
        return;
      }
      if (sortedRunningWorkers.length > 0) {
        if (e.key === "ArrowDown") {
          e.preventDefault();
          setSlashIndex((i) => (i + 1) % sortedRunningWorkers.length);
          return;
        }
        if (e.key === "ArrowUp") {
          e.preventDefault();
          setSlashIndex(
            (i) =>
              (i - 1 + sortedRunningWorkers.length) %
              sortedRunningWorkers.length
          );
          return;
        }
        if (e.key === "Enter" && !e.shiftKey) {
          e.preventDefault();
          const picked =
            sortedRunningWorkers[slashIndex] ?? sortedRunningWorkers[0];
          if (picked) {
            onSelectSteerTarget({
              intentId: picked.id,
              worker: picked.owner || "worker",
              summary: picked.summary,
            });
            setSlashPickWorkerOpen(false);
          }
          return;
        }
      }
    }

    // 2. Slash command list
    if (showSlashPalette && filteredSlashCommands.length > 0 && !slashPickWorkerOpen) {
      if (e.key === "ArrowDown") {
        e.preventDefault();
        setSlashIndex((i) => (i + 1) % filteredSlashCommands.length);
        return;
      }
      if (e.key === "ArrowUp") {
        e.preventDefault();
        setSlashIndex(
          (i) =>
            (i - 1 + filteredSlashCommands.length) %
            filteredSlashCommands.length
        );
        return;
      }
      if ((e.key === "Enter" || e.key === "Tab") && !e.shiftKey) {
        e.preventDefault();
        const picked =
          filteredSlashCommands[slashIndex] ?? filteredSlashCommands[0];
        if (picked) await handlePickSlashCommand(picked);
        return;
      }
    }

    // 3. @ mentions
    if ((showMentions || combinedMentions.length > 0) && /@([^\s@]*)$/.test(chatInput)) {
      if (combinedMentions.length > 0) {
        if (e.key === "ArrowDown") {
          e.preventDefault();
          onMentionIndexChange((mentionIndex + 1) % combinedMentions.length);
          return;
        }
        if (e.key === "ArrowUp") {
          e.preventDefault();
          onMentionIndexChange(
            (mentionIndex - 1 + combinedMentions.length) %
              combinedMentions.length
          );
          return;
        }
        if (e.key === "Enter" && !e.shiftKey) {
          e.preventDefault();
          const picked = combinedMentions[mentionIndex] ?? combinedMentions[0];
          if (picked) onInsertMention(picked);
          return;
        }
      }
    }

    // 4. Backspace on empty clears active chips cleanly
    if (e.key === "Backspace" && chatInput.length === 0) {
      if (steerTarget) {
        e.preventDefault();
        onClearSteerTarget();
        return;
      }
      if (contextRef) {
        e.preventDefault();
        onClearContextRef();
        return;
      }
    }

    // 5. Tab switches task mode cleanly
    if (e.key === "Tab" && selectedTask && !steerTarget && !showSlashPalette) {
      e.preventDefault();
      onTaskSendModeChange(taskSendMode === "continue" ? "chat" : "continue");
      return;
    }

    // 6. Enter sends
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      onSubmit();
    }
  };

  const primaryActionLabel = steerTarget
    ? `注入 ${steerTarget.worker}`
    : selectedTask && taskSendMode === "continue"
    ? isTaskTerminalOrPaused(selectedTask.status)
      ? "发送并续跑"
      : "战略注入"
    : "发送";

  const showTopChipBar = Boolean(selectedTask || steerTarget || contextRef);

  return (
    <div className="max-w-[900px] mx-auto w-full px-3 sm:px-5 pb-3 sm:pb-4 pt-1 shrink-0">
      <div
        className={`relative bg-[#FAF8F4] dark:bg-[#1E1D1A] border rounded-2xl shadow-[0_2px_10px_rgba(24,22,19,0.05)] transition-colors ${
          steerTarget
            ? "border-emerald-500/60 focus-within:border-emerald-500"
            : "border-slate-300/80 dark:border-slate-700/80 focus-within:border-slate-500 dark:focus-within:border-slate-500"
        }`}
      >
        {/* Slash Command Palette */}
        {showSlashPalette && (
          <div className="absolute bottom-full left-0 right-0 mb-2 sg-card shadow-xl max-h-64 overflow-y-auto z-30 p-1.5">
            {slashPickWorkerOpen ? (
              <div className="space-y-0.5">
                <div className="px-2 py-1 flex items-center justify-between text-[10.5px] font-semibold text-slate-400">
                  <span>选择正在运行的 Worker 进行定向纠偏</span>
                  <button
                    type="button"
                    onClick={() => setSlashPickWorkerOpen(false)}
                    className="hover:text-slate-700 dark:hover:text-slate-200"
                  >
                    取消
                  </button>
                </div>
                {sortedRunningWorkers.length === 0 ? (
                  <div className="px-3 py-3 text-xs text-slate-400 text-center">
                    当前无活跃 Worker；可直接使用「战略纠偏」提示 Planner
                  </div>
                ) : (
                  sortedRunningWorkers.map((it, idx) => {
                    const owner = it.owner || "worker";
                    return (
                      <button
                        key={it.id}
                        type="button"
                        onClick={() => {
                          onSelectSteerTarget({
                            intentId: it.id,
                            worker: owner,
                            summary: it.summary,
                          });
                          setSlashPickWorkerOpen(false);
                          textareaRef.current?.focus();
                        }}
                        className={`w-full px-3 py-1.5 text-left text-xs rounded-lg flex items-center justify-between gap-2 ${
                          idx === slashIndex
                            ? "bg-[#EEEAE0] dark:bg-[#2A2824]"
                            : "hover:bg-slate-100 dark:hover:bg-slate-800"
                        }`}
                      >
                        <span className="font-mono font-semibold text-emerald-700 dark:text-emerald-300 shrink-0">
                          {owner} · #{it.id}
                        </span>
                        <span className="text-slate-600 dark:text-slate-300 truncate">
                          {it.summary}
                        </span>
                      </button>
                    );
                  })
                )}
              </div>
            ) : (
              <div className="space-y-0.5">
                <div className="px-2 py-1 text-[10.5px] font-semibold text-slate-400">
                  斜杠控制指令（↑↓ 选择 · Enter 执行）
                </div>
                {filteredSlashCommands.map((c, idx) => (
                  <button
                    key={c.cmd}
                    type="button"
                    onClick={() => void handlePickSlashCommand(c)}
                    className={`w-full px-3 py-1.5 text-left text-xs rounded-lg flex items-center justify-between gap-2 ${
                      idx === slashIndex
                        ? "bg-[#EEEAE0] dark:bg-[#2A2824]"
                        : "hover:bg-slate-100 dark:hover:bg-slate-800"
                    }`}
                  >
                    <span className="font-mono font-semibold text-slate-900 dark:text-slate-100 shrink-0">
                      {c.label}
                    </span>
                    <span className="text-slate-500 dark:text-slate-400 truncate">
                      {c.desc}
                    </span>
                  </button>
                ))}
              </div>
            )}
          </div>
        )}

        {/* @ Mention Popover */}
        {!showSlashPalette &&
          /@([^\s@]*)$/.test(chatInput) &&
          combinedMentions.length > 0 && (
            <div className="absolute bottom-full left-0 right-0 mb-2 sg-card shadow-xl max-h-56 overflow-y-auto z-30 p-1">
              {combinedMentions.map((mt, idx) => (
                <button
                  key={`${mt.kind}-${mt.id}-${idx}`}
                  type="button"
                  onClick={() => onInsertMention(mt)}
                  className={`w-full px-3 py-1.5 text-left text-xs rounded-lg flex items-center justify-between gap-2 transition-colors ${
                    idx === mentionIndex
                      ? "bg-[#EEEAE0] dark:bg-[#2A2824]"
                      : "hover:bg-slate-100 dark:hover:bg-slate-800"
                  }`}
                >
                  <span
                    className={`font-mono font-semibold truncate ${
                      mt.kind === "worker"
                        ? "text-emerald-700 dark:text-emerald-300"
                        : "text-slate-900 dark:text-slate-100"
                    }`}
                  >
                    {mt.kind === "worker" ? "🎯 " : ""}
                    {mt.label}
                  </span>
                  <span className="text-slate-400 truncate max-w-[55%]">
                    {mt.detail}
                  </span>
                </button>
              ))}
            </div>
          )}

        {/* Top Target & Mode Bar */}
        {showTopChipBar && (
          <div className="px-3 pt-2 pb-0.5 flex items-center justify-between gap-2 text-[11px] flex-wrap">
            <div className="flex items-center gap-1.5 flex-wrap min-w-0">
              {steerTarget ? (
                <span className="inline-flex items-center gap-1.5 px-2.5 py-0.5 rounded-lg border border-emerald-500/40 bg-emerald-500/12 text-emerald-800 dark:text-emerald-200 font-medium max-w-full">
                  <Crosshair className="w-3 h-3 shrink-0 text-emerald-600 dark:text-emerald-400" />
                  <span className="font-mono font-semibold shrink-0">
                    定向纠偏 · {steerTarget.worker} (#{steerTarget.intentId})
                  </span>
                  <span className="truncate opacity-80 max-w-[200px] hidden sm:inline">
                    {steerTarget.summary}
                  </span>
                  <button
                    type="button"
                    onClick={onClearSteerTarget}
                    className="p-0.5 rounded hover:bg-emerald-500/20 shrink-0"
                    aria-label="清除定向 Worker"
                    title="清除（或按 Backspace）"
                  >
                    <X className="w-3 h-3" />
                  </button>
                </span>
              ) : (
                selectedTask && (
                  <div className="inline-flex items-center gap-1 p-0.5 rounded-lg bg-[#EEEAE0] dark:bg-[#151412]">
                    <button
                      type="button"
                      onClick={() => onTaskSendModeChange("continue")}
                      className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-md font-medium transition-colors ${
                        taskSendMode === "continue"
                          ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                          : "text-slate-600 dark:text-slate-400"
                      }`}
                    >
                      <Compass className="w-3 h-3" />
                      <span>
                        {isTaskTerminalOrPaused(selectedTask.status)
                          ? "战略续跑"
                          : "战略纠偏"}
                      </span>
                    </button>
                    <button
                      type="button"
                      onClick={() => onTaskSendModeChange("chat")}
                      className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-md font-medium transition-colors ${
                        taskSendMode === "chat"
                          ? "bg-[#1A1917] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:text-[#141311]"
                          : "text-slate-600 dark:text-slate-400"
                      }`}
                    >
                      <MessageSquare className="w-3 h-3" />
                      <span>询问总控</span>
                    </button>
                  </div>
                )
              )}

              {contextRef && (
                <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-lg border border-slate-300 dark:border-slate-700 bg-[#EEEAE0] dark:bg-[#262420] text-slate-700 dark:text-slate-200 max-w-[260px]">
                  <Paperclip className="w-3 h-3 shrink-0" />
                  <span className="truncate">{contextRef.label}</span>
                  <button
                    type="button"
                    onClick={onClearContextRef}
                    className="p-0.5 rounded hover:bg-slate-300/60 dark:hover:bg-slate-700 shrink-0"
                    aria-label="移除引用上下文"
                  >
                    <X className="w-3 h-3" />
                  </button>
                </span>
              )}
            </div>

            {selectedTask && !steerTarget && (
              <span className="text-[10.5px] text-slate-400 hidden sm:inline">
                Tab 切换模式 · / 指令 · @ 点名 Worker
              </span>
            )}
          </div>
        )}

        {/* Auto-Growing Textarea */}
        <textarea
          ref={textareaRef}
          rows={1}
          className="w-full bg-transparent px-3.5 pt-2.5 pb-1 text-sm text-slate-900 dark:text-slate-100 placeholder:text-slate-400 dark:placeholder:text-slate-500 resize-none focus:outline-none min-h-[44px] max-h-[180px]"
          placeholder={
            steerTarget
              ? `向 ${steerTarget.worker} (#${steerTarget.intentId}) 实时注入纠偏指令，将在本轮工具返回后立即注入...`
              : selectedTask
              ? taskSendMode === "continue"
                ? `输入战略纠偏或新排查方向（将提示 Planner 并${
                    isTaskTerminalOrPaused(selectedTask.status)
                      ? "自动唤醒续跑"
                      : "同步广播活跃 Worker"
                  }），或输入 / 查看斜杠指令`
                : `向任务 #${selectedTask.id} 总控提问、盘点结果或复测（@ 可点名资产/Worker）`
              : `给 ${currentChatAgent?.name || currentChatAgentKey} 下达指令（@ 引用资产/任务）`
          }
          value={chatInput}
          onChange={(e) => onChatInputChange(e.target.value)}
          onKeyDown={(e) => void handleKeyDown(e)}
        />

        {/* Bottom Toolbar */}
        <div className="px-3 pb-2.5 pt-1 flex items-center justify-between gap-2">
          <div className="flex items-center gap-1 relative min-w-0">
            {/* Agent Picker Pill */}
            <div className="relative">
              <button
                type="button"
                aria-label="切换协同 Agent"
                onClick={() => {
                  setAgentPickerOpen((o) => !o);
                  setQuickMenuOpen(false);
                }}
                className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full bg-[#EEEAE0] dark:bg-[#272522] hover:bg-[#E4DFD2] dark:hover:bg-[#312E2A] text-xs font-medium text-slate-800 dark:text-slate-100 transition-colors max-w-[165px]"
              >
                <Bot className="w-3.5 h-3.5 shrink-0" />
                <span className="truncate">
                  {currentChatAgent?.name || currentChatAgentKey}
                </span>
                <ChevronDown className="w-3 h-3 shrink-0 text-slate-400" />
              </button>

              {agentPickerOpen && (
                <div className="absolute bottom-full left-0 mb-2 w-64 max-w-[85vw] sg-card shadow-xl p-1.5 z-30 max-h-64 overflow-y-auto space-y-0.5">
                  <div className="px-2 py-1 text-[10.5px] font-semibold text-slate-400">
                    选择协同 Agent
                  </div>
                  {enabledAgents.map((ag) => (
                    <button
                      key={ag.key}
                      type="button"
                      onClick={() => {
                        setAgentPickerOpen(false);
                        onSelectAgent(ag.key);
                      }}
                      className={`w-full flex items-center gap-2 px-2 py-1.5 rounded-lg text-left text-xs transition-colors ${
                        ag.key === currentChatAgentKey
                          ? "bg-[#EEEAE0] dark:bg-[#2A2824] font-semibold"
                          : "hover:bg-slate-100 dark:hover:bg-slate-800"
                      }`}
                    >
                      <AgentAvatar avatar={ag.avatar} color={ag.color} size="sm" />
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-slate-900 dark:text-slate-100">
                          {ag.name}
                        </div>
                        <div className="text-[10.5px] text-slate-400 truncate">
                          {ag.role}
                        </div>
                      </div>
                    </button>
                  ))}
                </div>
              )}
            </div>

            {/* @ Mention Button */}
            <button
              type="button"
              onClick={() => {
                onChatInputChange(
                  chatInput.endsWith("@") ? chatInput : `${chatInput}@`
                );
                textareaRef.current?.focus();
                onTriggerMentionQuery("");
              }}
              className="p-1.5 rounded-lg text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100 hover:bg-[#EEEAE0] dark:hover:bg-[#272522] transition-colors"
              title="引用资产或点名运行中 Worker (@)"
              aria-label="插入 @ 引用"
            >
              <AtSign className="w-3.5 h-3.5" />
            </button>

            {/* / Slash Command Trigger */}
            {canUseSlash && (
              <button
                type="button"
                onClick={() => {
                  onChatInputChange("/");
                  textareaRef.current?.focus();
                }}
                className="p-1.5 rounded-lg text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100 hover:bg-[#EEEAE0] dark:hover:bg-[#272522] transition-colors"
                title="斜杠控制指令 (/)"
                aria-label="打开斜杠指令"
              >
                <Slash className="w-3.5 h-3.5" />
              </button>
            )}

            {/* Quick Prompts Menu */}
            <div className="relative">
              <button
                type="button"
                onClick={() => {
                  setQuickMenuOpen((o) => !o);
                  setAgentPickerOpen(false);
                }}
                className="p-1.5 rounded-lg text-slate-500 hover:text-slate-900 dark:text-slate-400 dark:hover:text-slate-100 hover:bg-[#EEEAE0] dark:hover:bg-[#272522] transition-colors"
                title="快捷指令"
                aria-label="快捷指令菜单"
              >
                <Sparkles className="w-3.5 h-3.5" />
              </button>
              {quickMenuOpen && (
                <div className="absolute bottom-full left-0 mb-2 w-72 max-w-[85vw] sg-card shadow-xl p-1.5 z-30 space-y-0.5">
                  <div className="px-2 py-1 text-[10.5px] font-semibold text-slate-400">
                    快捷动作
                  </div>
                  {quickPrompts.map((q) => (
                    <button
                      key={q}
                      type="button"
                      onClick={() => {
                        setQuickMenuOpen(false);
                        onSendQuickPrompt(q);
                      }}
                      className="w-full px-2.5 py-1.5 rounded-lg text-left text-xs text-slate-700 dark:text-slate-200 hover:bg-[#EEEAE0] dark:hover:bg-[#2A2824]"
                    >
                      {q}
                    </button>
                  ))}
                  {selectedTask && (
                    <button
                      type="button"
                      onClick={() => {
                        setQuickMenuOpen(false);
                        onOpenLootReport();
                      }}
                      className="w-full px-2.5 py-1.5 rounded-lg text-left text-xs font-medium text-emerald-700 dark:text-emerald-300 hover:bg-emerald-500/10 border-t border-slate-200 dark:border-slate-800 mt-1 pt-2"
                    >
                      复测候选并生成明文战利品简报
                    </button>
                  )}
                </div>
              )}
            </div>
          </div>

          <div className="flex items-center gap-2 shrink-0">
            <span className="hidden sm:inline text-[11px] text-slate-400">
              Enter {primaryActionLabel}
            </span>
            <button
              type="button"
              disabled={sending || continuingTask || !chatInput.trim()}
              onClick={onSubmit}
              className={`w-8 h-8 rounded-xl inline-flex items-center justify-center disabled:opacity-40 disabled:pointer-events-none transition-colors ${
                steerTarget
                  ? "bg-emerald-600 hover:bg-emerald-700 text-white"
                  : "bg-[#1A1917] hover:bg-[#2F2D29] text-[#FAF8F4] dark:bg-[#F3EFE6] dark:hover:bg-[#E5DFD3] dark:text-[#141311]"
              }`}
              title={primaryActionLabel}
              aria-label={primaryActionLabel}
            >
              <ArrowUp className="w-4 h-4" />
            </button>
          </div>
        </div>
      </div>
    </div>
  );
});
