"use client";

import * as React from "react";

import {
  ArrowLeftIcon,
  CheckIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  FileCodeIcon,
  FilePlusIcon,
  FileTextIcon,
  FolderIcon,
  PlusIcon,
  RefreshCwIcon,
  SaveIcon,
  SearchIcon,
  Trash2Icon,
  UploadIcon,
} from "lucide-react";
import { toast } from "sonner";

import { MasterDetailLayout } from "@/components/layout/master-detail-layout";
import { PageHeader } from "@/components/shell/app-shell";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { SkillSummary } from "@/lib/types";
import { cn } from "@/lib/utils";

interface TreeNode {
  name: string;
  path: string;
  type: "file" | "dir";
  children: TreeNode[];
}

function buildTree(entries: string[]): TreeNode[] {
  const root: TreeNode[] = [];
  const dirs = new Map<string, TreeNode>();
  function ensureDir(p: string): TreeNode[] {
    const found = dirs.get(p);
    if (found) return found.children;
    const parts = p.split("/");
    let nodes = root;
    let cur = "";
    for (const part of parts) {
      cur = cur ? `${cur}/${part}` : part;
      let node = dirs.get(cur);
      if (!node) {
        node = { name: part, path: cur, type: "dir", children: [] };
        dirs.set(cur, node);
        nodes.push(node);
      }
      nodes = node.children;
    }
    return nodes;
  }
  for (const e of [...entries].sort()) {
    if (e.endsWith("/")) {
      ensureDir(e.slice(0, -1));
    } else {
      const idx = e.lastIndexOf("/");
      const parent = idx >= 0 ? ensureDir(e.slice(0, idx)) : root;
      parent.push({ name: e.slice(idx + 1), path: e, type: "file", children: [] });
    }
  }
  return root;
}

function TreeView({
  nodes,
  selected,
  onSelect,
  depth = 0,
}: {
  nodes: TreeNode[];
  selected: string;
  onSelect: (path: string) => void;
  depth?: number;
}) {
  const [openDirs, setOpenDirs] = React.useState<Record<string, boolean>>({});
  return (
    <div className="space-y-0.5">
      {nodes.map((n) => {
        if (n.type === "dir") {
          const open = openDirs[n.path] !== false;
          return (
            <div key={n.path}>
              <button
                type="button"
                onClick={() => setOpenDirs((prev) => ({ ...prev, [n.path]: !open }))}
                className="hover:bg-muted/60 flex w-full items-center gap-1.5 rounded-md px-2 py-1 text-left text-xs"
                style={{ paddingLeft: `${8 + depth * 12}px` }}
              >
                {open ? <ChevronDownIcon className="size-3 shrink-0" /> : <ChevronRightIcon className="size-3 shrink-0" />}
                <FolderIcon className="text-muted-foreground size-3.5 shrink-0" />
                <span className="truncate">{n.name}</span>
              </button>
              {open && <TreeView nodes={n.children} selected={selected} onSelect={onSelect} depth={depth + 1} />}
            </div>
          );
        }
        const active = selected === n.path;
        return (
          <button
            key={n.path}
            type="button"
            onClick={() => onSelect(n.path)}
            className={cn(
              "flex w-full items-center gap-1.5 rounded-md px-2 py-1.5 text-left font-mono text-xs transition-colors lg:py-1",
              active ? "bg-secondary text-secondary-foreground font-medium" : "hover:bg-muted/60 text-muted-foreground",
            )}
            style={{ paddingLeft: `${8 + depth * 12}px` }}
          >
            {n.name.endsWith(".md") ? (
              <FileTextIcon className="size-3.5 shrink-0" />
            ) : (
              <FileCodeIcon className="size-3.5 shrink-0" />
            )}
            <span className="truncate">{n.name}</span>
          </button>
        );
      })}
    </div>
  );
}

type MobilePane = "list" | "files" | "editor";

export default function SkillsPage() {
  const [query, setQuery] = React.useState("");
  const [groupFilter, setGroupFilter] = React.useState("all");
  const [selectedName, setSelectedName] = React.useState<string | null>(null);
  const [selectedFile, setSelectedFile] = React.useState("SKILL.md");
  const [mobilePane, setMobilePane] = React.useState<MobilePane>("list");
  const [fileContent, setFileContent] = React.useState("");
  const [fileDirty, setFileDirty] = React.useState(false);
  const [savingFile, setSavingFile] = React.useState(false);

  const [createOpen, setCreateOpen] = React.useState(false);
  const [newName, setNewName] = React.useState("");
  const [newDesc, setNewDesc] = React.useState("");
  const [newInstructions, setNewInstructions] = React.useState("");

  const [newFileOpen, setNewFileOpen] = React.useState(false);
  const [newFilePath, setNewFilePath] = React.useState("");

  const [uploadOpen, setUploadOpen] = React.useState(false);
  const [zipFile, setZipFile] = React.useState<File | null>(null);
  const [zipOverwrite, setZipOverwrite] = React.useState(false);

  const [deletingSkill, setDeletingSkill] = React.useState(false);
  const [deletingFile, setDeletingFile] = React.useState(false);

  const listSnap = useSnapshot("skills:list", (signal) => api.skills(signal), 15_000);
  const filesSnap = useSnapshot(
    selectedName ? `skills:files:${selectedName}` : null,
    (signal) => api.skillFiles(selectedName as string, signal),
    20_000,
  );

  const all = listSnap.value?.items ?? [];
  const groups = Array.from(new Set(all.map((s) => s.group))).sort();

  const filtered = React.useMemo(() => {
    const q = query.trim().toLowerCase();
    return all.filter((s) => {
      if (groupFilter !== "all" && s.group !== groupFilter) return false;
      if (!q) return true;
      return s.name.toLowerCase().includes(q) || s.description.toLowerCase().includes(q);
    });
  }, [all, query, groupFilter]);

  // Keep selection synced with visible filtered list on desktop.
  React.useEffect(() => {
    if (filtered.length === 0) {
      if (selectedName !== null) {
        setSelectedName(null);
      }
      return;
    }
    if (!selectedName || !filtered.some((s) => s.name === selectedName)) {
      setSelectedName(filtered[0].name);
      setSelectedFile("SKILL.md");
    }
  }, [filtered, selectedName]);

  // Load selected file content whenever skill or file path changes.
  React.useEffect(() => {
    if (!selectedName || !selectedFile) {
      setFileContent("");
      return;
    }
    let cancelled = false;
    void api
      .skillFile(selectedName, selectedFile)
      .then((res) => {
        if (!cancelled) {
          setFileContent(res.content);
          setFileDirty(false);
        }
      })
      .catch(() => {
        if (!cancelled) setFileContent("");
      });
    return () => {
      cancelled = true;
    };
  }, [selectedName, selectedFile]);

  const selectedSummary: SkillSummary | undefined = all.find((s) => s.name === selectedName);
  const tree = React.useMemo(() => buildTree(filesSnap.value?.files ?? []), [filesSnap.value?.files]);

  function openSkill(name: string) {
    setSelectedName(name);
    setSelectedFile("SKILL.md");
    setMobilePane("files");
  }

  function openFile(path: string) {
    setSelectedFile(path);
    setMobilePane("editor");
  }

  async function handleToggleSkill(item: SkillSummary, enabled: boolean) {
    try {
      await api.updateSkillMeta(item.name, { enabled });
      toast.success(enabled ? `已启用 Skill「${item.name}」` : `已停用 Skill「${item.name}」（新任务不再挂载）`);
      void listSnap.refresh(true);
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function handleSaveFile() {
    if (!selectedName) return;
    setSavingFile(true);
    try {
      await api.saveSkillFile(selectedName, selectedFile, fileContent);
      setFileDirty(false);
      toast.success("文件已保存（下次启动的任务立即生效）");
      void listSnap.refresh(true);
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSavingFile(false);
    }
  }

  async function handleCreate() {
    try {
      const res = await api.createSkill({
        name: newName.trim(),
        description: newDesc.trim(),
        instructions: newInstructions,
      });
      toast.success(`已创建 Skill「${res.name}」`);
      setCreateOpen(false);
      setNewName("");
      setNewDesc("");
      setNewInstructions("");
      setSelectedName(res.name);
      setSelectedFile("SKILL.md");
      setMobilePane("editor");
      void listSnap.refresh(true);
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function handleCreateFile() {
    if (!selectedName || !newFilePath.trim()) return;
    const rel = newFilePath.trim();
    try {
      await api.saveSkillFile(selectedName, rel, "");
      setNewFileOpen(false);
      setNewFilePath("");
      setSelectedFile(rel);
      setMobilePane("editor");
      void filesSnap.refresh(true);
      toast.success(`已创建文件 ${rel}`);
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function handleUpload() {
    if (!zipFile) return;
    try {
      const res = await api.uploadSkillZip(zipFile, zipOverwrite);
      toast.success(`已上传并导入 Skill「${res.name}」`);
      setUploadOpen(false);
      setZipFile(null);
      setSelectedName(res.name);
      setSelectedFile("SKILL.md");
      setMobilePane("files");
      void listSnap.refresh(true);
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  const skillListHeader = (
    <div className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        <h2 className="text-sm font-medium">全部 Skill ({all.length})</h2>
        <Badge variant="secondary" className="shrink-0 font-mono text-[10px]">
          {all.filter((s) => s.enabled).length} 启用
        </Badge>
      </div>
      <div className="relative">
        <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2" />
        <Input
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="搜索名称或描述…"
          className="h-8 pl-8 text-xs"
        />
      </div>
      <div className="flex items-center gap-1 overflow-x-auto pb-0.5 [scrollbar-width:none] lg:flex-wrap lg:overflow-visible lg:pb-0 [&::-webkit-scrollbar]:hidden">
        <button
          type="button"
          onClick={() => setGroupFilter("all")}
          className={cn(
            "shrink-0 rounded px-1.5 py-0.5 text-[10px] transition-colors",
            groupFilter === "all" ? "bg-primary text-primary-foreground" : "bg-muted/50 text-muted-foreground",
          )}
        >
          全部
        </button>
        {groups.map((g) => (
          <button
            key={g}
            type="button"
            onClick={() => setGroupFilter(g)}
            className={cn(
              "shrink-0 rounded px-1.5 py-0.5 text-[10px] transition-colors",
              groupFilter === g
                ? "bg-primary text-primary-foreground"
                : "bg-muted/50 text-muted-foreground hover:text-foreground",
            )}
          >
            {g}
          </button>
        ))}
      </div>
    </div>
  );

  const skillListBody = (
    <div className="p-2">
      {!listSnap.value && listSnap.refreshing ? (
        <div className="space-y-2 p-2">
          <Skeleton className="h-16 w-full" />
          <Skeleton className="h-16 w-full" />
          <Skeleton className="h-16 w-full" />
        </div>
      ) : (
        <div className="space-y-1">
          {filtered.map((s) => {
            const active = s.name === selectedName;
            return (
              <div
                key={s.name}
                className={cn(
                  "rounded-lg border p-2.5 transition-colors",
                  active ? "border-primary/40 bg-secondary/60" : "hover:bg-muted/40 border-transparent",
                )}
              >
                <div className="flex items-center justify-between gap-2">
                  <button
                    type="button"
                    onClick={() => openSkill(s.name)}
                    className="min-w-0 flex-1 truncate text-left font-mono text-xs font-semibold"
                  >
                    {s.name}
                  </button>
                  <Switch
                    checked={s.enabled}
                    onCheckedChange={(v) => void handleToggleSkill(s, v)}
                    aria-label={`启用 ${s.name}`}
                    className="shrink-0 scale-75"
                  />
                </div>
                <button
                  type="button"
                  onClick={() => openSkill(s.name)}
                  className="text-muted-foreground mt-1 line-clamp-2 w-full text-left text-[11px] leading-snug"
                >
                  {s.description || "（无描述）"}
                </button>
                <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
                  <Badge variant="outline" className="px-1 py-0 text-[9px] font-normal">
                    {s.group}
                  </Badge>
                  <span className="text-muted-foreground text-[10px]">{s.file_count} 文件</span>
                  {!s.enabled && (
                    <Badge variant="secondary" className="px-1 py-0 text-[9px]">
                      已停用
                    </Badge>
                  )}
                </div>
              </div>
            );
          })}
          {filtered.length === 0 && <p className="text-muted-foreground py-8 text-center text-xs">没有匹配的 Skill</p>}
        </div>
      )}
    </div>
  );

  const detailContent = (
    <div className="grid h-full min-h-0 min-w-0 grid-cols-1 lg:grid-cols-[minmax(200px,240px)_minmax(0,1fr)] lg:divide-x">
      {/* File tree pane */}
      <div
        className={cn(
          "flex min-h-0 min-w-0 flex-col",
          mobilePane === "files" ? "flex" : "hidden lg:flex",
        )}
      >
        <div className="flex shrink-0 items-center justify-between gap-2 border-b px-3 py-2.5">
          <div className="flex min-w-0 items-center gap-1.5">
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="lg:hidden"
              aria-label={t("Back")}
              onClick={() => setMobilePane("list")}
            >
              <ArrowLeftIcon className="size-3.5" />
            </Button>
            <span className="truncate font-mono text-xs font-medium">{selectedName ?? "选择 Skill"}</span>
          </div>
          <div className="flex shrink-0 items-center gap-0.5">
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              title="新建文件"
              disabled={!selectedName}
              onClick={() => setNewFileOpen(true)}
            >
              <FilePlusIcon className="size-3.5" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              title="删除当前文件"
              disabled={!selectedName || selectedFile === "SKILL.md"}
              onClick={() => setDeletingFile(true)}
            >
              <Trash2Icon className="size-3.5" />
            </Button>
          </div>
        </div>
        {selectedSummary && (
          <div className="text-muted-foreground flex shrink-0 items-center justify-between border-b px-3 py-1.5 text-[11px]">
            <span className="truncate">{selectedSummary.group}</span>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              className="text-destructive h-5 px-1 text-[10px]"
              onClick={() => setDeletingSkill(true)}
            >
              删除 Skill
            </Button>
          </div>
        )}
        <div className="min-h-0 flex-1 overflow-y-auto px-2 py-2">
          {tree.length > 0 ? (
            <TreeView nodes={tree} selected={selectedFile} onSelect={openFile} />
          ) : (
            <p className="text-muted-foreground px-2 py-6 text-center text-xs">暂无文件</p>
          )}
        </div>
      </div>

      {/* File editor pane */}
      <div
        className={cn(
          "flex min-h-0 min-w-0 flex-col",
          mobilePane === "editor" ? "flex" : "hidden lg:flex",
        )}
      >
        <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b px-3 py-2.5">
          <div className="flex min-w-0 flex-1 items-center gap-1.5">
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              className="shrink-0 lg:hidden"
              aria-label={t("Back")}
              onClick={() => setMobilePane("files")}
            >
              <ArrowLeftIcon className="size-3.5" />
            </Button>
            <div className="min-w-0">
              <p className="truncate font-mono text-xs font-medium">{selectedFile}</p>
              <p className="text-muted-foreground truncate text-[11px]">
                {selectedFile === "SKILL.md"
                  ? "Markdown 技能说明（frontmatter 中 name/description 决定 Bot 发现与触发）"
                  : "辅助脚本或参考资料（位于 ../skills-ro/<skill>/ 下可直接运行）"}
              </p>
            </div>
          </div>
          <Button
            type="button"
            size="sm"
            className="shrink-0"
            onClick={() => void handleSaveFile()}
            disabled={!fileDirty || savingFile}
          >
            {fileDirty ? <SaveIcon /> : <CheckIcon />}
            {savingFile ? "保存中…" : fileDirty ? "保存修改" : "已保存"}
          </Button>
        </div>
        <div className="flex min-h-0 flex-1 flex-col p-3">
          <Textarea
            value={fileContent}
            onChange={(e) => {
              setFileContent(e.target.value);
              setFileDirty(true);
            }}
            spellCheck={false}
            className="min-h-[52dvh] flex-1 resize-none font-mono text-xs leading-relaxed lg:min-h-0"
          />
        </div>
      </div>
    </div>
  );

  return (
    <div className="flex min-h-0 min-w-0 flex-col gap-4">
      <PageHeader
        title="Skills 库"
        description="移植自 main 的完整技能库 + 在线管理；启用中的 Skill 会自动挂载到任务沙箱的 ../skills-ro/ 供任务 Agent 阅读。"
        actions={
          <>
            <Button type="button" variant="outline" size="sm" onClick={() => void listSnap.refresh(true)}>
              <RefreshCwIcon className={cn(listSnap.refreshing && "animate-spin")} />
              {t("Refresh")}
            </Button>
            <Button type="button" variant="outline" size="sm" onClick={() => setUploadOpen(true)}>
              <UploadIcon />
              上传 ZIP
            </Button>
            <Button type="button" size="sm" onClick={() => setCreateOpen(true)}>
              <PlusIcon />
              新建 Skill
            </Button>
          </>
        }
      />

      <MasterDetailLayout
        active={mobilePane !== "list" && Boolean(selectedName)}
        hasSelection={Boolean(selectedName)}
        sidebarHeader={skillListHeader}
        sidebar={skillListBody}
        detail={detailContent}
        emptyDetail={
          <div className="text-muted-foreground flex h-full items-center justify-center p-8 text-center text-xs">
            从左侧选择一个 Skill 查看文件与内容
          </div>
        }
        className="lg:h-[calc(100dvh-11rem)]"
      />

      {/* Create skill dialog */}
      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent size="lg">
          <DialogHeader>
            <DialogTitle>新建 Skill</DialogTitle>
          </DialogHeader>
          <DialogBody>
            <div className="grid gap-3 text-xs">
              <div className="grid gap-1.5">
                <Label className="text-xs">Skill 名称（小写字母/数字/连字符）</Label>
                <Input
                  value={newName}
                  onChange={(e) => setNewName(e.target.value)}
                  placeholder="my-custom-playbook"
                  className="font-mono text-xs"
                />
              </div>
              <div className="grid gap-1.5">
                <Label className="text-xs">一句话描述（何时触发此 Skill）</Label>
                <Input
                  value={newDesc}
                  onChange={(e) => setNewDesc(e.target.value)}
                  placeholder="例如：针对某特定 WAF 的绕过验证流程"
                  className="text-xs"
                />
              </div>
              <div className="grid gap-1.5">
                <Label className="text-xs">正文指引（Markdown，留空则生成模板）</Label>
                <Textarea
                  rows={6}
                  value={newInstructions}
                  onChange={(e) => setNewInstructions(e.target.value)}
                  className="font-mono text-xs"
                />
              </div>
            </div>
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setCreateOpen(false)}>
              取消
            </Button>
            <Button type="button" onClick={() => void handleCreate()} disabled={!newName.trim() || !newDesc.trim()}>
              创建
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* New file dialog */}
      <Dialog open={newFileOpen} onOpenChange={setNewFileOpen}>
        <DialogContent size="sm">
          <DialogHeader>
            <DialogTitle>新建文件或子目录文件</DialogTitle>
          </DialogHeader>
          <DialogBody>
            <Input
              value={newFilePath}
              onChange={(e) => setNewFilePath(e.target.value)}
              placeholder="references/notes.md 或 scripts/scan.py"
              className="font-mono text-xs"
            />
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setNewFileOpen(false)}>
              取消
            </Button>
            <Button type="button" onClick={() => void handleCreateFile()} disabled={!newFilePath.trim()}>
              创建
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Upload zip dialog */}
      <Dialog open={uploadOpen} onOpenChange={setUploadOpen}>
        <DialogContent size="sm">
          <DialogHeader>
            <DialogTitle>上传 Skill ZIP 包</DialogTitle>
          </DialogHeader>
          <DialogBody>
            <div className="grid gap-3 text-xs">
              <Input
                type="file"
                accept=".zip,application/zip"
                onChange={(e) => setZipFile(e.target.files?.[0] ?? null)}
              />
              <p className="text-muted-foreground">
                ZIP 内须包含 SKILL.md（可放在顶层文件夹内，自动识别 frontmatter 的 name）。
              </p>
              <label className="flex items-center gap-2">
                <Checkbox checked={zipOverwrite} onCheckedChange={(v) => setZipOverwrite(v === true)} />
                <span>同名 Skill 已存在时覆盖</span>
              </label>
            </div>
          </DialogBody>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => setUploadOpen(false)}>
              取消
            </Button>
            <Button type="button" onClick={() => void handleUpload()} disabled={!zipFile}>
              上传
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Delete confirmations */}
      <AlertDialog open={deletingSkill} onOpenChange={setDeletingSkill}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>删除 Skill「{selectedName}」？</AlertDialogTitle>
            <AlertDialogDescription>将永久删除该 Skill 目录下的全部文件。</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={(e) => {
                e.preventDefault();
                if (!selectedName) return;
                void api
                  .deleteSkill(selectedName)
                  .then(() => {
                    toast.success("已删除 Skill");
                    setDeletingSkill(false);
                    setSelectedName(null);
                    setMobilePane("list");
                    void listSnap.refresh(true);
                  })
                  .catch((err) => toast.error((err as Error).message));
              }}
            >
              删除
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog open={deletingFile} onOpenChange={setDeletingFile}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>删除文件 {selectedFile}？</AlertDialogTitle>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={(e) => {
                e.preventDefault();
                if (!selectedName) return;
                void api
                  .deleteSkillPath(selectedName, selectedFile)
                  .then(() => {
                    setDeletingFile(false);
                    setSelectedFile("SKILL.md");
                    setMobilePane("files");
                    void filesSnap.refresh(true);
                  })
                  .catch((err) => toast.error((err as Error).message));
              }}
            >
              删除
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}
