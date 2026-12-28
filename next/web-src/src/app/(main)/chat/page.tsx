"use client";

import * as React from "react";

import {
  AlertCircleIcon,
  BotIcon,
  Loader2Icon,
  PanelLeftIcon,
  PanelRightIcon,
  PlusIcon,
  RotateCcwIcon,
  SendIcon,
  ShieldCheckIcon,
} from "lucide-react";
import { toast } from "sonner";

import { ApprovalStrip } from "@/components/chat/approval-cards";
import { ChatSidebarPanel } from "@/components/chat/chat-sidebar";
import { ContextPanel } from "@/components/chat/context-panel";
import { MessageFeed } from "@/components/chat/message-feed";
import { useChatStream } from "@/components/chat/use-chat-stream";
import { LocaleSwitcher, ThemeToggleButton } from "@/components/shell/app-shell";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { SidebarTrigger } from "@/components/ui/sidebar";
import { Textarea } from "@/components/ui/textarea";
import { ToggleGroup, ToggleGroupItem } from "@/components/ui/toggle-group";
import { useQueryState } from "@/hooks/use-query-state";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { AgentItem } from "@/lib/types";
import { cn } from "@/lib/utils";

type InputMode = "chat" | "supervisor";

export default function ChatPage() {
  const [queryChatId, setQueryChatId] = useQueryState("id", "");
  const [inputMode, setInputMode] = React.useState<InputMode>("chat");
  const [draftText, setDraftText] = React.useState("");
  const [sending, setSending] = React.useState(false);

  const [itemTab, setItemTab] = React.useState<"open" | "needs_you">("open");
  const [selectedItemId, setSelectedItemId] = React.useState<string | null>(null);
  const [rightOpen, setRightOpen] = React.useState(true);
  const [mobileLeftOpen, setMobileLeftOpen] = React.useState(false);
  const [mobileRightOpen, setMobileRightOpen] = React.useState(false);

  const [newChatOpen, setNewChatOpen] = React.useState(false);
  const [newChatTitle, setNewChatTitle] = React.useState("");
  const [creatingChat, setCreatingChat] = React.useState(false);
  const [resettingChat, setResettingChat] = React.useState(false);

  const chatsSnap = useSnapshot("chat:list", (signal) => api.chats(signal), 15_000);
  const supervisorSnap = useSnapshot("chat:supervisor", (signal) => api.supervisor(signal), 10_000);
  const itemsSnap = useSnapshot("chat:items:open", (signal) => api.items("open", signal), 10_000);

  const chats = chatsSnap.value?.items ?? [];
  const homeChatId = chatsSnap.value?.home_chat_id ?? "";
  const activeChatId = queryChatId || homeChatId || chats[0]?.id || null;
  const activeChat = chats.find((c) => c.id === activeChatId) ?? null;

  const openItems = itemsSnap.value?.items ?? [];
  const needsYouItems = React.useMemo(() => openItems.filter((it) => it.status === "needs_you"), [openItems]);
  const selectedItem = React.useMemo(
    () => openItems.find((it) => it.id === selectedItemId) ?? null,
    [openItems, selectedItemId],
  );

  const handleItemUpdated = React.useCallback(() => {
    void itemsSnap.refresh(true);
    void supervisorSnap.refresh(true);
  }, [itemsSnap.refresh, supervisorSnap.refresh]);

  const stream = useChatStream(activeChatId, handleItemUpdated);

  function selectChat(id: string) {
    setQueryChatId(id);
    setMobileLeftOpen(false);
  }

  function selectItem(item: AgentItem) {
    setSelectedItemId(item.id);
    setRightOpen(true);
    setMobileLeftOpen(false);
    if (typeof window !== "undefined" && window.innerWidth < 1280) {
      setMobileRightOpen(true);
    }
  }

  async function handleCreateChat(e: React.FormEvent) {
    e.preventDefault();
    const title = newChatTitle.trim() || t("New topic");
    setCreatingChat(true);
    try {
      const created = await api.createChat(title);
      toast.success(t("Created topic {title}", { title: created.title }));
      setNewChatTitle("");
      setNewChatOpen(false);
      await chatsSnap.refresh(true);
      setQueryChatId(created.id);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setCreatingChat(false);
    }
  }

  async function handleResetChat() {
    if (!activeChatId) return;
    setResettingChat(true);
    try {
      const next = await api.resetChat(activeChatId);
      toast.success(t("Started a new conversation segment"));
      await chatsSnap.refresh(true);
      setQueryChatId(next.id);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setResettingChat(false);
    }
  }

  async function handleSend() {
    const trimmed = draftText.trim();
    if (!trimmed || sending) return;

    setSending(true);
    if (inputMode === "supervisor") {
      try {
        const res = await api.instructSupervisor(trimmed);
        setDraftText("");
        toast.success(t("Instruction queued for supervisor (wakeup #{id})", { id: res.wakeup_id }));
        void supervisorSnap.refresh(true);
      } catch (err) {
        toast.error((err as Error).message);
      } finally {
        setSending(false);
      }
      return;
    }

    if (!activeChatId) {
      setSending(false);
      return;
    }
    const clientId = stream.addOptimisticUserMessage(trimmed);
    setDraftText("");
    try {
      const res = await api.sendChatMessage(activeChatId, trimmed);
      stream.bindOptimisticTurn(clientId, res.turn_id);
    } catch (err) {
      stream.removeOptimistic(clientId);
      setDraftText(trimmed);
      toast.error((err as Error).message);
    } finally {
      setSending(false);
    }
  }

  let activeChatTitle = t("Chat");
  if (activeChat) {
    activeChatTitle = activeChat.id === homeChatId ? t("Home Chat") : activeChat.title;
  }

  let streamStatusLabel = t("Reconnecting…");
  if (stream.streamState === "live") streamStatusLabel = t("SSE connected");
  else if (stream.streamState === "connecting") streamStatusLabel = t("Connecting…");

  const sup = supervisorSnap.value?.supervisor;
  const supThinking = sup?.state === "thinking";

  return (
    <div
      data-viewport-lock="true"
      className="flex h-[calc(100dvh-3.5rem-env(safe-area-inset-bottom))] min-h-0 min-w-0 flex-col overflow-hidden md:h-dvh"
    >
      {/* Top status bar */}
      <header className="bg-background/90 flex h-12 shrink-0 items-center justify-between gap-2 border-b px-2.5 backdrop-blur-md sm:px-4">
        <div className="flex min-w-0 items-center gap-1.5">
          <SidebarTrigger className="-ml-1" />
          <Separator orientation="vertical" className="mx-0.5 data-[orientation=vertical]:h-4" />
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="lg:hidden"
            aria-label={t("Conversations & items")}
            onClick={() => setMobileLeftOpen(true)}
          >
            <PanelLeftIcon className="size-4" />
          </Button>
          <span className="truncate text-sm font-semibold">{activeChatTitle}</span>
          <Badge
            variant="outline"
            className={cn(
              "hidden shrink-0 items-center gap-1.5 text-[11px] sm:inline-flex",
              supThinking
                ? "border-blue-500/40 bg-blue-500/10 text-blue-700 dark:text-blue-300"
                : "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
            )}
          >
            <span
              className={cn("size-1.5 rounded-full", supThinking ? "animate-pulse bg-blue-500" : "bg-emerald-500")}
            />
            <span>{supThinking ? t("Supervisor thinking") : t("Supervisor idle")}</span>
            {sup && sup.pending_wakeups > 0 && <span className="font-mono">· {sup.pending_wakeups}</span>}
          </Badge>
        </div>

        <div className="flex shrink-0 items-center gap-1 sm:gap-1.5">
          <Button type="button" variant="outline" size="xs" onClick={() => setNewChatOpen(true)}>
            <PlusIcon className="size-3.5" />
            <span className="hidden sm:inline">{t("New topic")}</span>
          </Button>
          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={!activeChatId || resettingChat}
            onClick={() => void handleResetChat()}
          >
            <RotateCcwIcon className={cn("size-3.5", resettingChat && "animate-spin")} />
            <span className="hidden md:inline">{t("New segment")}</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            aria-label={t("Toggle context panel")}
            onClick={() => {
              if (typeof window !== "undefined" && window.innerWidth < 1280) {
                setMobileRightOpen(true);
              } else {
                setRightOpen((v) => !v);
              }
            }}
          >
            <PanelRightIcon className="size-4" />
          </Button>
          <LocaleSwitcher />
          <ThemeToggleButton />
        </div>
      </header>

      {/* Main 3-column body */}
      <div className="flex min-h-0 min-w-0 flex-1 overflow-hidden">
        {/* Left sidebar (desktop) */}
        <aside className="bg-muted/20 hidden w-60 shrink-0 border-r lg:flex lg:flex-col">
          <ChatSidebarPanel
            chats={chats}
            homeChatId={homeChatId}
            activeChatId={activeChatId}
            items={openItems}
            selectedItemId={selectedItemId}
            onSelectChat={selectChat}
            onNewChat={() => setNewChatOpen(true)}
            onSelectItem={selectItem}
            itemTab={itemTab}
            onItemTabChange={setItemTab}
          />
        </aside>

        {/* Center message column */}
        <main className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
          {stream.streamError && (
            <div className="px-3 pt-2.5 sm:px-4">
              <Alert variant="destructive">
                <AlertCircleIcon />
                <AlertDescription className="flex items-center justify-between gap-2">
                  <span>{stream.streamError}</span>
                  <Button type="button" size="xs" variant="outline" onClick={stream.clearError}>
                    {t("Dismiss")}
                  </Button>
                </AlertDescription>
              </Alert>
            </div>
          )}

          {/* Needs-you quick approval strip */}
          <ApprovalStrip
            items={needsYouItems}
            onSelectItem={selectItem}
            onAnswered={(updated) => {
              if (selectedItemId === updated.id) setSelectedItemId(null);
              void itemsSnap.refresh(true);
              void supervisorSnap.refresh(true);
            }}
            onViewAll={() => {
              setItemTab("needs_you");
              if (typeof window !== "undefined" && window.innerWidth < 1024) {
                setMobileLeftOpen(true);
              } else {
                setRightOpen(true);
              }
            }}
          />

          {/* Scrollable feed */}
          <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto">
            <MessageFeed
              messages={stream.messages}
              optimistic={stream.optimistic}
              drafts={stream.activeDrafts}
              loading={stream.loading}
            />
          </div>

          {/* Bottom fixed composer */}
          <div className="bg-background shrink-0 border-t px-3 py-2.5 sm:px-4">
            <div className="mb-2 flex flex-wrap items-center justify-between gap-2">
              <ToggleGroup
                type="single"
                variant="outline"
                size="sm"
                spacing={0}
                value={inputMode}
                onValueChange={(v) => {
                  if (v === "chat" || v === "supervisor") setInputMode(v);
                }}
              >
                <ToggleGroupItem value="chat" className="gap-1.5 text-xs">
                  <BotIcon className="size-3.5" aria-hidden="true" />
                  {t("Chat (Main Agent)")}
                </ToggleGroupItem>
                <ToggleGroupItem value="supervisor" className="gap-1.5 text-xs">
                  <ShieldCheckIcon className="size-3.5" aria-hidden="true" />
                  {t("Direct to Supervisor")}
                </ToggleGroupItem>
              </ToggleGroup>

              <span className="text-muted-foreground hidden font-mono text-[11px] sm:inline">{streamStatusLabel}</span>
            </div>

            <form
              onSubmit={(e) => {
                e.preventDefault();
                void handleSend();
              }}
              className="flex items-end gap-2"
            >
              <Textarea
                rows={2}
                value={draftText}
                disabled={sending || Boolean(activeChat?.closed_at && inputMode === "chat")}
                onChange={(e) => setDraftText(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                    e.preventDefault();
                    void handleSend();
                  }
                }}
                placeholder={
                  inputMode === "supervisor"
                    ? t("Issue a direct scheduling directive to the Supervisor, bypassing the Chat Agent…")
                    : t("Ask about active runs, findings, or describe a target to test… (Enter to send)")
                }
                className="max-h-36 min-h-[44px] min-w-0 flex-1 resize-none text-sm"
              />
              <Button
                type="submit"
                size="icon"
                disabled={sending || !draftText.trim() || Boolean(activeChat?.closed_at && inputMode === "chat")}
                aria-label={t("Send")}
                className="size-10 shrink-0"
              >
                {sending ? <Loader2Icon className="size-4 animate-spin" /> : <SendIcon className="size-4" />}
              </Button>
            </form>
          </div>
        </main>

        {/* Right context/approval drawer (desktop xl+) */}
        {rightOpen && (
          <aside className="bg-muted/10 hidden w-[300px] shrink-0 border-l xl:flex xl:flex-col">
            <ContextPanel
              selectedItem={selectedItem}
              onClearSelection={() => setSelectedItemId(null)}
              onItemChanged={() => {
                void itemsSnap.refresh(true);
                void supervisorSnap.refresh(true);
              }}
              supervisor={sup}
              wakeups={supervisorSnap.value?.recent_wakeups ?? []}
              needsYouItems={needsYouItems}
              onSelectItem={selectItem}
            />
          </aside>
        )}
      </div>

      {/* Mobile Left Sheet (Conversations & Items) */}
      <Sheet open={mobileLeftOpen} onOpenChange={setMobileLeftOpen}>
        <SheetContent side="left" className="w-72 p-0">
          <SheetHeader className="sr-only">
            <SheetTitle>{t("Conversations & items")}</SheetTitle>
          </SheetHeader>
          <ChatSidebarPanel
            chats={chats}
            homeChatId={homeChatId}
            activeChatId={activeChatId}
            items={openItems}
            selectedItemId={selectedItemId}
            onSelectChat={selectChat}
            onNewChat={() => {
              setMobileLeftOpen(false);
              setNewChatOpen(true);
            }}
            onSelectItem={selectItem}
            itemTab={itemTab}
            onItemTabChange={setItemTab}
          />
        </SheetContent>
      </Sheet>

      {/* Mobile / Narrow Right Sheet (Context & Approval) */}
      <Sheet open={mobileRightOpen} onOpenChange={setMobileRightOpen}>
        <SheetContent side="right" className="w-80 p-0">
          <SheetHeader className="sr-only">
            <SheetTitle>{t("Supervisor & context")}</SheetTitle>
          </SheetHeader>
          <ContextPanel
            selectedItem={selectedItem}
            onClearSelection={() => setSelectedItemId(null)}
            onItemChanged={() => {
              void itemsSnap.refresh(true);
              void supervisorSnap.refresh(true);
            }}
            supervisor={sup}
            wakeups={supervisorSnap.value?.recent_wakeups ?? []}
            needsYouItems={needsYouItems}
            onSelectItem={selectItem}
          />
        </SheetContent>
      </Sheet>

      {/* New topic Dialog */}
      <Dialog open={newChatOpen} onOpenChange={setNewChatOpen}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>{t("New topic")}</DialogTitle>
            <DialogDescription>{t("Create a separate conversation thread with the Main Agent.")}</DialogDescription>
          </DialogHeader>
          <form id="new-chat-topic-form" onSubmit={(e) => void handleCreateChat(e)} className="grid gap-2">
            <Label htmlFor="new-chat-title">{t("Topic title")}</Label>
            <Input
              id="new-chat-title"
              value={newChatTitle}
              disabled={creatingChat}
              placeholder={t("e.g. Staging portal assessment")}
              onChange={(e) => setNewChatTitle(e.target.value)}
            />
          </form>
          <DialogFooter>
            <Button type="button" variant="outline" disabled={creatingChat} onClick={() => setNewChatOpen(false)}>
              {t("Cancel")}
            </Button>
            <Button type="submit" form="new-chat-topic-form" disabled={creatingChat}>
              {creatingChat && <Loader2Icon className="animate-spin" />}
              {t("Create")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
