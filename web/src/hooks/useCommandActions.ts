import { Dispatch, FormEvent, MutableRefObject, SetStateAction, useCallback, useState } from "react";
import { UseMutationResult } from "@tanstack/react-query";
import { ComposerContextRef, MissionFeedTab } from "../components/MissionTimeline";
import { SteerTargetInfo } from "../components/SwarmPulseStrip";
import { api, ApiError } from "../lib/api";
import { generateReportAsync, retestFindingAsync } from "../lib/asyncJobs";
import { qk, queryClient } from "../lib/queryClient";
import { ComposerSendMode, useCommandStore } from "../stores/commandStore";
import {
  ActiveConversationRun,
  Conversation,
  ConversationMessage,
  Task,
  TaskActivityItem,
  ToolTraceEntry,
} from "../types";
import { mergeActivityLists, refreshTaskActivityIncremental } from "./useCommandData";

interface CommandActionsArgs {
  allTasks: Task[];
  selectedTask: Task | null;
  selectedTaskId: number | null;
  activeConvId: number | null;
  selectedAgentKey: string;
  activeConvAgent: string;
  taskSendMode: ComposerSendMode;
  steerTarget: SteerTargetInfo | null;
  contextRef: ComposerContextRef | null;
  feedTab: MissionFeedTab;
  chatInput: string;
  newGoalText: string;
  workerEdits: Record<number, string>;
  setChatInput: (v: string) => void;
  setNewGoalText: (v: string) => void;
  setShowMentions: (v: boolean) => void;
  setMessages: Dispatch<SetStateAction<ConversationMessage[]>>;
  setActiveConvId: (id: number | null) => void;
  setSelectedAgentKey: (k: string) => void;
  setActiveConvAgent: (k: string) => void;
  setTaskSendMode: (m: ComposerSendMode) => void;
  setSteerTarget: (t: SteerTargetInfo | null) => void;
  setContextRef: (c: ComposerContextRef | null) => void;
  setFeedTab: (t: MissionFeedTab) => void;
  bumpScroll: () => void;
  selectedTaskIdRef: MutableRefObject<number | null>;
  activeConvIdRef: MutableRefObject<number | null>;
  selectedTaskRef: MutableRefObject<Task | null>;
  activeGlobalConvRef: MutableRefObject<Conversation | null>;
  skipNextConvMsgFetchRef: MutableRefObject<number | null>;
  inFlightSendConvRef: MutableRefObject<number | null>;
  msgFetchSeqRef: MutableRefObject<number>;
  loadTaskConversation: (tid: number) => Promise<void>;
  handleSetTaskArchived: (tid: number, nextArchived: boolean) => void;
  handleSetConvArchived: (convId: number, nextArchived: boolean) => void;
  updateWorkersMut: UseMutationResult<
    Task,
    Error,
    { tid: number; maxWorkers: number },
    unknown
  >;
  onRefresh: () => void;
  notify: (kind: "success" | "error" | "info", msg: string) => void;
}

/** Encapsulates Command Center imperative actions, chat submission, steering & slash commands. */
export function useCommandActions(args: CommandActionsArgs) {
  const {
    allTasks,
    selectedTask,
    selectedTaskId,
    activeConvId,
    selectedAgentKey,
    activeConvAgent,
    taskSendMode,
    steerTarget,
    contextRef,
    feedTab,
    chatInput,
    newGoalText,
    workerEdits,
    setChatInput,
    setNewGoalText,
    setShowMentions,
    setMessages,
    setActiveConvId,
    setSelectedAgentKey,
    setActiveConvAgent,
    setTaskSendMode,
    setSteerTarget,
    setContextRef,
    setFeedTab,
    bumpScroll,
    selectedTaskIdRef,
    activeConvIdRef,
    selectedTaskRef,
    activeGlobalConvRef,
    skipNextConvMsgFetchRef,
    inFlightSendConvRef,
    msgFetchSeqRef,
    loadTaskConversation,
    handleSetTaskArchived,
    handleSetConvArchived,
    updateWorkersMut,
    onRefresh,
    notify,
  } = args;

  const [sending, setSending] = useState(false);
  const [continuingTask, setContinuingTask] = useState(false);
  const [batchBusy, setBatchBusy] = useState(false);
  const [addingGoal, setAddingGoal] = useState(false);
  const [retestingFid, setRetestingFid] = useState<number | null>(null);
  const [genReportBusy, setGenReportBusy] = useState(false);

  const handleTaskAction = useCallback(
    async (tid: number, action: "pause" | "resume" | "stop") => {
      try {
        if (action === "resume") {
          await api.post(`/tasks/${tid}/continue`, { message: "" });
        } else {
          await api.post(`/tasks/${tid}/control`, { action });
        }
        notify(
          "info",
          action === "pause"
            ? `任务 #${tid} 已暂停`
            : action === "stop"
            ? `任务 #${tid} 已停止`
            : `任务 #${tid} 已唤醒并继续运行`
        );
        await queryClient.invalidateQueries({ queryKey: qk.tasks });
        if (selectedTaskIdRef.current === tid) {
          void queryClient.invalidateQueries({ queryKey: qk.taskOverview(tid) });
          void refreshTaskActivityIncremental(tid);
          void loadTaskConversation(tid);
        }
        onRefresh();
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "操作失败");
      }
    },
    [selectedTaskIdRef, loadTaskConversation, onRefresh, notify]
  );

  const handleContinueTask = useCallback(
    async (tid: number, messageText?: string, clearComposer = false) => {
      if (continuingTask || sending) return;
      setContinuingTask(true);
      setShowMentions(false);
      try {
        const msg = (messageText ?? "").trim();
        const res = await api.post<{
          task: Task;
          previous_status: string;
          conversation: Conversation;
        }>(`/tasks/${tid}/continue`, {
          message: msg,
          agent_key: activeConvAgent,
          conversation_id: activeConvId,
        });
        if (clearComposer || (messageText !== undefined && messageText.trim() === chatInput.trim())) {
          setChatInput("");
        }
        setContextRef(null);
        notify(
          "success",
          `任务 #${tid} 已由「${res.previous_status}」切回运行中并唤醒执行`
        );
        if (feedTab === "loot") setFeedTab("swarm");
        bumpScroll();
        await queryClient.invalidateQueries({ queryKey: qk.tasks });
        await queryClient.invalidateQueries({ queryKey: qk.taskOverview(tid) });
        await refreshTaskActivityIncremental(tid);
        await loadTaskConversation(tid);
        onRefresh();
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "续跑任务失败");
      } finally {
        setContinuingTask(false);
      }
    },
    [
      continuingTask,
      sending,
      activeConvAgent,
      activeConvId,
      chatInput,
      feedTab,
      setShowMentions,
      setChatInput,
      setContextRef,
      setFeedTab,
      bumpScroll,
      loadTaskConversation,
      onRefresh,
      notify,
    ]
  );

  const handleSteerTargetSubmit = async (
    tid: number,
    target: SteerTargetInfo,
    rawMessage: string
  ) => {
    const trimmed = rawMessage.trim();
    if (!trimmed || sending || continuingTask) return;
    setSending(true);
    try {
      const res = await api.post<{
        delivered: boolean;
        steer_id?: string;
        activity_id?: number;
        worker?: string;
      }>(`/tasks/${tid}/intents/${target.intentId}/steer`, {
        message: trimmed,
      });
      if (res.delivered) {
        setChatInput("");
        setSteerTarget(null);
        setContextRef(null);
        if (feedTab === "loot" || feedTab === "stream") {
          setFeedTab("swarm");
        }
        const optAct: TaskActivityItem = {
          id: res.activity_id,
          task_id: tid,
          node_id: target.intentId,
          worker: res.worker || target.worker,
          kind: "steer_queued",
          tool: "steer",
          is_error: false,
          summary: trimmed,
          detail: trimmed,
          span_id: res.steer_id,
          meta: res.steer_id ? { steer_id: res.steer_id } : null,
          created_at: Math.floor(Date.now() / 1000),
        };
        queryClient.setQueryData<TaskActivityItem[]>(
          qk.taskActivity(tid),
          (prev = []) => mergeActivityLists([optAct], prev, 400)
        );
        bumpScroll();
        notify("success", `已向 ${target.worker} (#${target.intentId}) 排入定向纠偏`);
      } else {
        setSteerTarget(null);
        setTaskSendMode("continue");
        notify(
          "info",
          `${target.worker} (#${target.intentId}) 已不在运行态，已切换为战略纠偏，按回车可同步广播活跃 Worker`
        );
      }
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "定向纠偏失败");
    } finally {
      setSending(false);
    }
  };

  const handleSelectComposerAgent = async (nextAgentKey: string) => {
    if (!selectedTaskId) {
      setSelectedAgentKey(nextAgentKey);
      if (activeConvId) {
        try {
          await api.patch(`/conversations/${activeConvId}`, {
            agent_key: nextAgentKey,
          });
          void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
        } catch {
          // ignore
        }
      }
      return;
    }
    setActiveConvAgent(nextAgentKey);
    if (!activeConvId) return;
    try {
      await api.patch(`/conversations/${activeConvId}`, {
        agent_key: nextAgentKey,
      });
      notify("info", `当前任务对话已切换协同专家：@${nextAgentKey}`);
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "切换专家失败");
    }
  };

  const handleSaveTaskWorkers = useCallback(
    async (taskId: number, explicitValue?: number): Promise<boolean> => {
      const parsed =
        explicitValue ?? Number.parseInt((workerEdits[taskId] ?? "").trim(), 10);
      if (!Number.isInteger(parsed) || parsed < 1 || parsed > 64) {
        notify("error", "并发 Worker 数需为 1–64 的整数");
        return false;
      }
      try {
        await updateWorkersMut.mutateAsync({ tid: taskId, maxWorkers: parsed });
        return true;
      } catch {
        return false;
      }
    },
    [workerEdits, updateWorkersMut, notify]
  );

  const handleBatchPauseRunning = async () => {
    const ids = allTasks.filter((t) => t.status === "running").map((t) => t.id);
    if (ids.length === 0) {
      notify("info", "当前没有运行中任务");
      return;
    }
    setBatchBusy(true);
    try {
      const res = await api.post<{ ok_ids: number[]; errors: unknown[] }>(
        "/tasks/control/batch",
        { ids, action: "pause" }
      );
      notify("success", `已暂停 ${res.ok_ids?.length ?? 0} 个运行中任务`);
      await queryClient.invalidateQueries({ queryKey: qk.tasks });
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "批量暂停失败");
    } finally {
      setBatchBusy(false);
    }
  };

  const submitGoalText = useCallback(
    async (tid: number, summaryText: string) => {
      if (!summaryText.trim()) return;
      setAddingGoal(true);
      try {
        await api.post(`/tasks/${tid}/goals`, { summary: summaryText.trim() });
        setNewGoalText("");
        notify("success", `已为任务 #${tid} 追加目标并唤醒运行`);
        await queryClient.invalidateQueries({ queryKey: qk.tasks });
        await queryClient.invalidateQueries({ queryKey: qk.taskOverview(tid) });
        await refreshTaskActivityIncremental(tid);
        onRefresh();
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "追加目标失败");
      } finally {
        setAddingGoal(false);
      }
    },
    [setNewGoalText, onRefresh, notify]
  );

  const handleAddGoalAndRevive = useCallback(
    async (e: FormEvent) => {
      e.preventDefault();
      const tid = selectedTaskIdRef.current;
      if (!tid || !newGoalText.trim()) return;
      await submitGoalText(tid, newGoalText.trim());
    },
    [selectedTaskIdRef, newGoalText, submitGoalText]
  );

  const handleRerunBlockedIntents = useCallback(async () => {
    const tid = selectedTaskIdRef.current;
    if (!tid) return;
    try {
      const res = await api.post<{ rerun_count: number }>(
        `/tasks/${tid}/intents/rerun-blocked`,
        {}
      );
      notify("success", `已重排队 ${res.rerun_count} 条阻塞意图`);
      await queryClient.invalidateQueries({ queryKey: qk.taskOverview(tid) });
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "操作失败");
    }
  }, [selectedTaskIdRef, notify]);

  const handleRerunSingleIntent = useCallback(
    async (intentId: number) => {
      const tid = selectedTaskIdRef.current;
      if (!tid) return;
      try {
        await api.post(`/tasks/${tid}/intents/${intentId}/rerun`, {});
        notify("success", `意图 #${intentId} 已重新入队`);
        await queryClient.invalidateQueries({ queryKey: qk.taskOverview(tid) });
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "重排队失败");
      }
    },
    [selectedTaskIdRef, notify]
  );

  const handleStopSingleIntent = useCallback(
    async (intentId: number) => {
      const tid = selectedTaskIdRef.current;
      if (!tid) return;
      try {
        const res = await api.post<{ stopped: boolean }>(
          `/tasks/${tid}/intents/${intentId}/stop`,
          {}
        );
        notify(
          "info",
          res.stopped
            ? `已发送终止信号给意图 #${intentId}`
            : `意图 #${intentId} 当前已不在运行态`
        );
        await queryClient.invalidateQueries({ queryKey: qk.taskOverview(tid) });
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "终止失败");
      }
    },
    [selectedTaskIdRef, notify]
  );

  const handleRetestInline = useCallback(
    async (findingId: number) => {
      setRetestingFid(findingId);
      try {
        const res = await retestFindingAsync(
          findingId,
          "控制台发起实时复测，完整明文验证可用性"
        );
        notify(
          "success",
          `漏洞 #${findingId} 复测结论：${res.verdict || "completed"}`
        );
        const tid = selectedTaskIdRef.current;
        if (tid) {
          await queryClient.invalidateQueries({ queryKey: qk.taskLoot(tid) });
        }
        onRefresh();
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "复测失败");
      } finally {
        setRetestingFid(null);
      }
    },
    [selectedTaskIdRef, onRefresh, notify]
  );

  const handleGenerateTaskLootReport = useCallback(async () => {
    const tid = selectedTaskIdRef.current;
    if (!tid) return;
    setGenReportBusy(true);
    notify("info", "已启动后台复验并生成明文战利品简报，请稍候...");
    try {
      const rpt = await generateReportAsync({
        task_id: tid,
        retest_candidates: true,
        max_retests: 5,
      });
      notify("success", `已生成明文战利品简报「${rpt.title}」`);
      await queryClient.invalidateQueries({ queryKey: qk.taskLoot(tid) });
      onRefresh();
    } catch (err) {
      notify("error", err instanceof Error ? err.message : "生成战利品简报失败");
    } finally {
      setGenReportBusy(false);
    }
  }, [selectedTaskIdRef, onRefresh, notify]);

  const handleExecuteSlashAction = useCallback(
    async (rawCommand: string): Promise<boolean> => {
      const trimmed = rawCommand.trim();
      const [cmd, ...rest] = trimmed.split(/\s+/);
      const arg = rest.join(" ").trim();
      const tid = selectedTaskIdRef.current;

      if (cmd === "/archive") {
        setChatInput("");
        const curTask = selectedTaskRef.current;
        if (curTask) {
          handleSetTaskArchived(curTask.id, !curTask.archived);
          return true;
        }
        const curConv = activeGlobalConvRef.current;
        if (curConv) {
          handleSetConvArchived(curConv.id, !curConv.archived);
          return true;
        }
        return false;
      }

      if (!tid) return false;
      if (cmd === "/pause") {
        await handleTaskAction(tid, "pause");
        return true;
      }
      if (cmd === "/resume") {
        await handleTaskAction(tid, "resume");
        return true;
      }
      if (cmd === "/stop") {
        await handleTaskAction(tid, "stop");
        return true;
      }
      if (cmd === "/rerun") {
        await handleRerunBlockedIntents();
        return true;
      }
      if (cmd === "/report") {
        setFeedTab("loot");
        await handleGenerateTaskLootReport();
        return true;
      }
      if (cmd === "/goal" && arg) {
        setChatInput("");
        await submitGoalText(tid, arg);
        return true;
      }
      if (cmd === "/workers" && arg) {
        const n = Number.parseInt(arg, 10);
        setChatInput("");
        await handleSaveTaskWorkers(tid, n);
        return true;
      }
      return false;
    },
    [
      selectedTaskIdRef,
      selectedTaskRef,
      activeGlobalConvRef,
      setChatInput,
      setFeedTab,
      handleSetTaskArchived,
      handleSetConvArchived,
      handleTaskAction,
      handleRerunBlockedIntents,
      handleGenerateTaskLootReport,
      submitGoalText,
      handleSaveTaskWorkers,
    ]
  );

  const sendMessage = async (textOverride?: string, clearComposer = false): Promise<boolean> => {
    const content = (textOverride ?? chatInput).trim();
    if (!content || continuingTask) return false;
    const currentConv = activeConvId;
    if (currentConv && useCommandStore.getState().sendingByConv[currentConv]) {
      return false;
    }
    setSending(true);
    setShowMentions(false);

    const prevInput = chatInput;
    let convId = activeConvId;
    let optimisticUserId: number | null = null;
    let handedOffToAsync = false;
    try {
      if (!convId) {
        if (selectedTaskId) {
          const ens = await api.post<{ conversation: Conversation }>(
            `/tasks/${selectedTaskId}/conversation`,
            { agent_key: activeConvAgent }
          );
          convId = ens.conversation.id;
          activeConvIdRef.current = convId;
          setActiveConvId(convId);
        } else {
          const conv = await api.post<Conversation>("/conversations", {
            title: content.slice(0, 28),
            agent_key: selectedAgentKey,
          });
          convId = conv.id;
          skipNextConvMsgFetchRef.current = convId;
          activeConvIdRef.current = convId;
          setActiveConvId(convId);
          queryClient.setQueryData<Conversation[]>(qk.globalConversations, (old = []) => [
            conv,
            ...old.filter((c) => c.id !== conv.id),
          ]);
        }
      }

      inFlightSendConvRef.current = convId;
      msgFetchSeqRef.current += 1;
      useCommandStore.getState().setConvSending(convId, {
        startedAt: Date.now(),
        userContent: content,
        agentKey: selectedTaskId ? activeConvAgent : selectedAgentKey,
        phase: "thinking",
        turn: 1,
        steps: [],
        pendingPost: true,
      });

      const optNow = Math.floor(Date.now() / 1000);
      const optimisticUser: ConversationMessage = {
        id: -Date.now(),
        conversation_id: convId,
        role: "user",
        content,
        created_at: optNow,
      };
      optimisticUserId = optimisticUser.id;
      queryClient.setQueryData<ConversationMessage[]>(
        qk.convMessages(convId),
        (prev = []) => [...prev, optimisticUser]
      );
      if (activeConvIdRef.current === convId) {
        setMessages((prev) => [...prev, optimisticUser]);
      }
      if (!textOverride || clearComposer) setChatInput("");
      setContextRef(null);
      if (selectedTaskId && feedTab !== "chat") {
        setFeedTab("chat");
      }
      bumpScroll();

      if (selectedTaskId) {
        queryClient.setQueryData<Task[]>(qk.tasks, (old = []) =>
          old.map((t) =>
            t.id === selectedTaskId
              ? {
                  ...t,
                  archived: false,
                  archived_at: null,
                  updated_at: Math.max(t.updated_at || 0, optNow),
                  last_active_at: Math.max(t.last_active_at || 0, optNow),
                }
              : t
          )
        );
      } else {
        queryClient.setQueryData<Conversation[]>(
          qk.globalConversations,
          (old = []) =>
            old.map((c) =>
              c.id === convId
                ? {
                    ...c,
                    archived: false,
                    archived_at: null,
                    updated_at: Math.max(c.updated_at || 0, optNow),
                  }
                : c
            )
        );
      }

      const res = await api.post<{
        accepted?: boolean;
        active_run?: ActiveConversationRun | null;
        user_message: ConversationMessage;
        assistant_message?: ConversationMessage;
        tool_calls?: ToolTraceEntry[];
      }>(`/conversations/${convId}/messages`, { content, async: true });

      if (res.accepted) {
        handedOffToAsync = true;
        queryClient.setQueryData<ConversationMessage[]>(
          qk.convMessages(convId),
          (prev = []) => [
            ...prev.filter(
              (m) => m.id !== optimisticUser.id && m.id !== res.user_message.id
            ),
            res.user_message,
          ]
        );
        if (activeConvIdRef.current === convId) {
          setMessages((prev) => [
            ...prev.filter(
              (m) => m.id !== optimisticUser.id && m.id !== res.user_message.id
            ),
            res.user_message,
          ]);
          bumpScroll();
        }
        useCommandStore.getState().hydrateConvRun(
          convId,
          res.active_run ?? {
            conversation_id: convId,
            agent_key: selectedTaskId ? activeConvAgent : selectedAgentKey,
            started_at: Date.now(),
            user_content: content,
            steps: [],
          }
        );
        if (selectedTaskId) {
          void queryClient.invalidateQueries({ queryKey: qk.tasks });
        } else {
          void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
        }
        return true;
      }

      const finalAssistant: ConversationMessage = {
        ...res.assistant_message!,
        tool_calls: res.tool_calls || res.assistant_message?.tool_calls || [],
      };
      queryClient.setQueryData<ConversationMessage[]>(
        qk.convMessages(convId),
        (prev = []) => [
          ...prev.filter(
            (m) =>
              m.id !== optimisticUser.id &&
              m.id !== res.user_message.id &&
              m.id !== finalAssistant.id
          ),
          res.user_message,
          finalAssistant,
        ]
      );

      // Only mutate visible messages if the user is still viewing this conversation
      if (activeConvIdRef.current === convId) {
        setMessages((prev) => [
          ...prev.filter(
            (m) =>
              m.id !== optimisticUser.id &&
              m.id !== res.user_message.id &&
              m.id !== finalAssistant.id
          ),
          res.user_message,
          finalAssistant,
        ]);
        bumpScroll();
      }
      if (selectedTaskId) {
        void queryClient.invalidateQueries({ queryKey: qk.tasks });
        void refreshTaskActivityIncremental(selectedTaskId);
      } else {
        void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
      }
      onRefresh();
      return true;
    } catch (err) {
      if (convId && optimisticUserId !== null) {
        queryClient.setQueryData<ConversationMessage[]>(
          qk.convMessages(convId),
          (prev = []) => prev.filter((m) => m.id !== optimisticUserId)
        );
      }
      if (optimisticUserId !== null && activeConvIdRef.current === convId) {
        setMessages((prev) => prev.filter((m) => m.id !== optimisticUserId));
      }
      if (convId && err instanceof ApiError && err.status === 409) {
        void queryClient.invalidateQueries({ queryKey: qk.convMessages(convId) });
      }
      if (!textOverride || clearComposer) {
        setChatInput(prevInput);
      }
      notify("error", err instanceof Error ? err.message : "发送失败");
      return false;
    } finally {
      if (convId && !handedOffToAsync) {
        useCommandStore.getState().setConvSending(convId, null);
      }
      if (inFlightSendConvRef.current === convId) {
        inFlightSendConvRef.current = null;
      }
      setSending(false);
    }
  };

  const handleStopConversation = useCallback(
    async (convId: number) => {
      if (!convId) return;
      useCommandStore.getState().setConvStopping(convId, true);
      try {
        await api.post(`/conversations/${convId}/stop`, {});
        notify("info", "已发送停止信号，正在收口当前步骤...");
      } catch (err) {
        useCommandStore.getState().setConvStopping(convId, false);
        notify("error", err instanceof Error ? err.message : "停止执行失败");
      }
    },
    [notify]
  );

  const handleRetryConversation = useCallback(
    async (convId: number): Promise<boolean> => {
      if (!convId || continuingTask || useCommandStore.getState().sendingByConv[convId]) {
        return false;
      }
      setSending(true);
      inFlightSendConvRef.current = convId;
      msgFetchSeqRef.current += 1;
      let handedOffToAsync = false;
      const agentKey = selectedTaskId ? activeConvAgent : selectedAgentKey;
      useCommandStore.getState().setConvSending(convId, {
        startedAt: Date.now(),
        userContent: "重试未完成轮次...",
        agentKey,
        phase: "thinking",
        turn: 1,
        steps: [],
        pendingPost: true,
      });
      bumpScroll();
      try {
        const res = await api.post<{
          accepted?: boolean;
          active_run?: ActiveConversationRun | null;
          user_message: ConversationMessage;
          appended_user_message?: ConversationMessage | null;
          assistant_message?: ConversationMessage;
          tool_calls?: ToolTraceEntry[];
        }>(`/conversations/${convId}/retry`, { async: true });

        if (res.accepted) {
          handedOffToAsync = true;
          const appended = res.appended_user_message;
          if (appended) {
            queryClient.setQueryData<ConversationMessage[]>(
              qk.convMessages(convId),
              (prev = []) => [...prev.filter((m) => m.id !== appended.id), appended]
            );
            if (activeConvIdRef.current === convId) {
              setMessages((prev) => [...prev.filter((m) => m.id !== appended.id), appended]);
            }
          }
          useCommandStore.getState().hydrateConvRun(
            convId,
            res.active_run ?? {
              conversation_id: convId,
              agent_key: agentKey,
              started_at: Date.now(),
              user_content: res.user_message?.content || "重试未完成轮次...",
              steps: [],
            }
          );
          if (selectedTaskId) {
            void queryClient.invalidateQueries({ queryKey: qk.tasks });
          } else {
            void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
          }
          bumpScroll();
          return true;
        }
        return false;
      } catch (err) {
        useCommandStore.getState().setConvSending(convId, null);
        if (err instanceof ApiError && err.status === 409) {
          void queryClient.invalidateQueries({ queryKey: qk.convMessages(convId) });
        }
        notify("error", err instanceof Error ? err.message : "重试失败");
        return false;
      } finally {
        if (!handedOffToAsync) {
          useCommandStore.getState().setConvSending(convId, null);
        }
        if (inFlightSendConvRef.current === convId) {
          inFlightSendConvRef.current = null;
        }
        setSending(false);
      }
    },
    [
      continuingTask,
      selectedTaskId,
      activeConvAgent,
      selectedAgentKey,
      setMessages,
      bumpScroll,
      activeConvIdRef,
      inFlightSendConvRef,
      msgFetchSeqRef,
      notify,
    ]
  );

  const handleRollbackConversation = useCallback(
    async (
      convId: number,
      opts: { messageId: number; inclusive: boolean; restoreToComposer?: boolean }
    ): Promise<boolean> => {
      if (!convId || opts.messageId <= 0) return false;
      try {
        const res = await api.post<{
          ok: boolean;
          deleted_count: number;
          cancelled_active_run: boolean;
          withdrawn_message?: ConversationMessage | null;
          messages: ConversationMessage[];
        }>(`/conversations/${convId}/rollback`, {
          message_id: opts.messageId,
          inclusive: opts.inclusive,
        });
        if (inFlightSendConvRef.current === convId) {
          inFlightSendConvRef.current = null;
        }
        msgFetchSeqRef.current += 1;
        useCommandStore.getState().setConvSending(convId, null);
        const nextMsgs = res.messages || [];
        queryClient.setQueryData<ConversationMessage[]>(
          qk.convMessages(convId),
          nextMsgs
        );
        if (activeConvIdRef.current === convId) {
          setMessages(nextMsgs);
        }
        if (opts.restoreToComposer && res.withdrawn_message?.content) {
          setChatInput(res.withdrawn_message.content);
        }
        if (selectedTaskId) {
          void queryClient.invalidateQueries({ queryKey: qk.tasks });
        } else {
          void queryClient.invalidateQueries({ queryKey: qk.globalConversations });
        }
        onRefresh();
        if (opts.restoreToComposer && res.withdrawn_message?.content) {
          notify(
            "success",
            res.deleted_count > 1
              ? `已撤回消息并清除 ${res.deleted_count - 1} 条后续记录，内容已还原到输入框`
              : "已撤回消息并还原到输入框"
          );
        } else if (opts.inclusive) {
          notify("success", `已撤回并清除 ${res.deleted_count} 条对话记录`);
        } else {
          notify(
            "success",
            res.deleted_count > 0
              ? `已回溯至该节点，清除了 ${res.deleted_count} 条后续记录`
              : "已回溯至该节点"
          );
        }
        return true;
      } catch (err) {
        notify("error", err instanceof Error ? err.message : "回溯/撤回失败");
        return false;
      }
    },
    [
      selectedTaskId,
      setMessages,
      setChatInput,
      activeConvIdRef,
      inFlightSendConvRef,
      msgFetchSeqRef,
      onRefresh,
      notify,
    ]
  );

  const handleComposerSubmit = async () => {
    const raw = chatInput.trim();
    if (!raw || sending || continuingTask) return;

    if (raw.startsWith("/")) {
      const handled = await handleExecuteSlashAction(raw);
      if (handled) return;
    }

    const fullPayload = contextRef ? `${contextRef.prefixText}\n${raw}` : raw;

    if (selectedTask && steerTarget) {
      await handleSteerTargetSubmit(selectedTask.id, steerTarget, fullPayload);
      return;
    }

    if (selectedTask && taskSendMode === "continue") {
      await handleContinueTask(selectedTask.id, fullPayload, true);
      return;
    }

    await sendMessage(fullPayload, true);
  };

  return {
    sending,
    continuingTask,
    batchBusy,
    addingGoal,
    retestingFid,
    genReportBusy,
    handleTaskAction,
    handleContinueTask,
    handleSelectComposerAgent,
    handleSaveTaskWorkers,
    handleBatchPauseRunning,
    handleAddGoalAndRevive,
    handleRerunBlockedIntents,
    handleRerunSingleIntent,
    handleStopSingleIntent,
    handleRetestInline,
    handleGenerateTaskLootReport,
    handleExecuteSlashAction,
    sendMessage,
    handleStopConversation,
    handleRetryConversation,
    handleRollbackConversation,
    handleComposerSubmit,
  };
}
