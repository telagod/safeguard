"use client";

import * as React from "react";

import { CheckIcon, UsersIcon } from "lucide-react";
import { toast } from "sonner";

import { botAvatarClass, botAvatarEmoji } from "@/components/chat/bot-meta";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { BotInfo, GroupChatView } from "@/lib/types";
import { cn } from "@/lib/utils";

const DEFAULT_EXPERT_ROLES: { role: string; label: string; emoji: string }[] = [
  { role: "recon", label: "侦察 Bot", emoji: "🦊" },
  { role: "vuln", label: "漏洞验证 Bot", emoji: "🐝" },
  { role: "intel", label: "情报 Bot", emoji: "🐙" },
  { role: "report", label: "报告 Bot", emoji: "🐨" },
];

export function GroupChatDialog({
  open,
  onOpenChange,
  bots,
  existingGroups,
  initialAddToGroupId,
  onDone,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  bots: BotInfo[];
  existingGroups: GroupChatView[];
  initialAddToGroupId?: string | null;
  onDone: (groupId: string) => void;
}) {
  const [title, setTitle] = React.useState("");
  const [selectedBots, setSelectedBots] = React.useState<string[]>([]);
  const [selectedRoles, setSelectedRoles] = React.useState<string[]>([]);
  const [mode, setMode] = React.useState<"create" | "add">("create");
  const [targetGroupId, setTargetGroupId] = React.useState("");
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    if (open) {
      const chief = bots.find((b) => b.is_chief);
      setSelectedBots(chief ? [chief.id] : bots.slice(0, 1).map((b) => b.id));
      const missingRoles = DEFAULT_EXPERT_ROLES.filter(
        (r) => !bots.some((b) => b.role_template === r.role && b.enabled),
      ).map((r) => r.role);
      setSelectedRoles(missingRoles);
      setTitle("");
      setMode(initialAddToGroupId ? "add" : "create");
      setTargetGroupId(initialAddToGroupId ?? existingGroups[0]?.id ?? "");
    }
  }, [open, bots, existingGroups, initialAddToGroupId]);

  function toggleBot(id: string) {
    setSelectedBots((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  }

  function toggleRole(role: string) {
    setSelectedRoles((prev) => (prev.includes(role) ? prev.filter((x) => x !== role) : [...prev, role]));
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (saving) return;
    if (mode === "add") {
      if (!targetGroupId) {
        toast.error(t("请先选择要拉入的群聊"));
        return;
      }
      setSaving(true);
      try {
        for (const bid of selectedBots) {
          await api.addGroupMember(targetGroupId, bid);
        }
        // If default expert roles were checked and not yet created, create group members via create_group ensure_roles not possible on add; create them individually.
        for (const role of selectedRoles) {
          const meta = DEFAULT_EXPERT_ROLES.find((r) => r.role === role);
          const created = await api.createBot({
            title: meta?.label ?? role,
            role_template: role,
            name: `${role}_${Math.random().toString(36).slice(2, 6)}`,
          });
          await api.addGroupMember(targetGroupId, created.id);
        }
        toast.success(t("已拉入群聊"));
        onDone(targetGroupId);
        onOpenChange(false);
      } catch (err) {
        toast.error((err as Error).message);
      } finally {
        setSaving(false);
      }
      return;
    }

    setSaving(true);
    try {
      const created = await api.createGroup({
        title: title.trim() || t("Bot 协同群"),
        bot_ids: selectedBots,
        ensure_roles: selectedRoles,
      });
      toast.success(t("群聊已创建，可以直接发目标了"));
      onDone(created.id);
      onOpenChange(false);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="md">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <UsersIcon className="size-4" />
            {initialAddToGroupId ? t("拉 Bot 进群") : t("拉群聊")}
          </DialogTitle>
          <DialogDescription>{t("把几个 Bot 拉进同一个群，在群里说一句话，相关专家一起协同处理。")}</DialogDescription>
        </DialogHeader>

        <form onSubmit={(e) => void handleSubmit(e)} className="flex min-h-0 flex-1 flex-col">
          <DialogBody className="space-y-4">
          {!initialAddToGroupId && existingGroups.length > 0 && (
            <div className="bg-muted/50 flex rounded-lg p-0.5 text-xs">
              <button
                type="button"
                onClick={() => setMode("create")}
                className={cn(
                  "flex-1 rounded-md py-1.5 font-medium transition-colors",
                  mode === "create" && "bg-background shadow-xs",
                )}
              >
                {t("新建群聊")}
              </button>
              <button
                type="button"
                onClick={() => setMode("add")}
                className={cn(
                  "flex-1 rounded-md py-1.5 font-medium transition-colors",
                  mode === "add" && "bg-background shadow-xs",
                )}
              >
                {t("拉入已有群")}
              </button>
            </div>
          )}

          {mode === "create" && (
            <div className="grid gap-1.5">
              <Label htmlFor="group-title">{t("群聊名称")}</Label>
              <Input
                id="group-title"
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                placeholder={t("例如：某某目标专项攻坚群")}
              />
            </div>
          )}

          {mode === "add" && (
            <div className="grid gap-1.5">
              <Label htmlFor="group-select">{t("选择群聊")}</Label>
              <select
                id="group-select"
                value={targetGroupId}
                onChange={(e) => setTargetGroupId(e.target.value)}
                className="bg-background h-9 rounded-md border px-3 text-sm"
              >
                {existingGroups.map((g) => (
                  <option key={g.id} value={g.id}>
                    {g.title}
                  </option>
                ))}
              </select>
            </div>
          )}

          <div className="grid gap-2">
            <Label>{t("选择 Bot 成员")}</Label>
            <div className="max-h-48 space-y-1 overflow-y-auto rounded-lg border p-1.5">
              {bots.map((b) => {
                const checked = selectedBots.includes(b.id);
                return (
                  <button
                    key={b.id}
                    type="button"
                    onClick={() => toggleBot(b.id)}
                    className={cn(
                      "flex w-full items-center gap-2.5 rounded-md px-2 py-1.5 text-left text-xs transition-colors",
                      checked ? "bg-accent/70" : "hover:bg-muted/50",
                    )}
                  >
                    <span
                      className={cn(
                        "flex size-7 items-center justify-center rounded-full text-sm",
                        botAvatarClass(b.role_template),
                      )}
                    >
                      {botAvatarEmoji(b.role_template)}
                    </span>
                    <span className="min-w-0 flex-1">
                      <span className="block truncate font-medium">{b.title}</span>
                      <span className="text-muted-foreground block font-mono text-[10px]">@{b.name}</span>
                    </span>
                    <Checkbox checked={checked} tabIndex={-1} className="pointer-events-none" aria-label={b.title} />
                  </button>
                );
              })}

              {DEFAULT_EXPERT_ROLES.filter((r) => !bots.some((b) => b.role_template === r.role && b.enabled)).map(
                (r) => {
                  const checked = selectedRoles.includes(r.role);
                  return (
                    <button
                      key={r.role}
                      type="button"
                      onClick={() => toggleRole(r.role)}
                      className={cn(
                        "flex w-full items-center gap-2.5 rounded-md px-2 py-1.5 text-left text-xs transition-colors",
                        checked ? "bg-accent/70" : "hover:bg-muted/50",
                      )}
                    >
                      <span className="bg-muted flex size-7 items-center justify-center rounded-full text-sm">
                        {r.emoji}
                      </span>
                      <span className="min-w-0 flex-1">
                        <span className="block truncate font-medium">
                          {r.label}
                          <span className="text-primary ml-1.5 text-[10px]">新建并拉入</span>
                        </span>
                        <span className="text-muted-foreground block text-[10px]">
                          {t("平台还没有这个角色的 Bot，将自动为你创建")}
                        </span>
                      </span>
                      <span
                        className={cn(
                          "flex size-4 items-center justify-center rounded border",
                          checked ? "bg-primary text-primary-foreground border-primary" : "border-input",
                        )}
                      >
                        {checked && <CheckIcon className="size-3" />}
                      </span>
                    </button>
                  );
                },
              )}
            </div>
          </div>
          </DialogBody>

          <DialogFooter>
            <Button type="button" variant="outline" disabled={saving} onClick={() => onOpenChange(false)}>
              {t("取消")}
            </Button>
            <Button type="submit" disabled={saving || (selectedBots.length === 0 && selectedRoles.length === 0)}>
              {submitButtonLabel(saving, mode)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function submitButtonLabel(saving: boolean, mode: "create" | "add"): string {
  if (saving) return t("创建中…");
  return mode === "add" ? t("拉入群聊") : t("创建群聊");
}
