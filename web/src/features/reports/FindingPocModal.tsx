import { FormEvent } from "react";
import { Sparkles } from "lucide-react";
import { CodeBlock } from "../../components/CodeBlock";
import { Modal } from "../../components/Modal";
import { SegmentedControl } from "../../components/ui/SegmentedControl";
import { Task } from "../../types";

export function GenerateReportModal({
  open,
  onClose,
  tasks,
  genTaskId,
  onGenTaskIdChange,
  genTitle,
  onGenTitleChange,
  retestCandidates,
  onRetestCandidatesChange,
  genBusy,
  onSubmit,
}: {
  open: boolean;
  onClose: () => void;
  tasks: Task[];
  genTaskId: string;
  onGenTaskIdChange: (v: string) => void;
  genTitle: string;
  onGenTitleChange: (v: string) => void;
  retestCandidates: boolean;
  onRetestCandidatesChange: (v: boolean) => void;
  genBusy: boolean;
  onSubmit: (e: FormEvent) => void;
}) {
  return (
    <Modal
      open={open}
      onClose={onClose}
      title="生成人话行动简报"
      subtitle="总结资产或任务成果为“是什么 / 能做什么 / 怎么用 / 下一步”"
      maxWidth="max-w-lg"
    >
      <form onSubmit={onSubmit} className="space-y-4">
        <div>
          <label className="block text-xs font-medium text-ink-secondary mb-1.5">
            关联任务（可选，不选则汇总全局高价值资产/发现）
          </label>
          <select
            className="sg-input"
            value={genTaskId}
            onChange={(e) => onGenTaskIdChange(e.target.value)}
          >
            <option value="">全局资产与发现汇总</option>
            {tasks.map((t) => (
              <option key={t.id} value={t.id}>
                #{t.id} {t.title} ({t.status})
              </option>
            ))}
          </select>
        </div>
        <div>
          <label className="block text-xs font-medium text-ink-secondary mb-1.5">
            自定义标题（可选）
          </label>
          <input
            className="sg-input"
            placeholder="留空则自动生成清晰标题"
            value={genTitle}
            onChange={(e) => onGenTitleChange(e.target.value)}
          />
        </div>
        <label className="flex items-start gap-2.5 p-3 rounded-xl border border-hairline bg-elevated cursor-pointer">
          <input
            type="checkbox"
            className="mt-0.5 rounded border-edge accent-emerald-600"
            checked={retestCandidates}
            onChange={(e) => onRetestCandidatesChange(e.target.checked)}
          />
          <span className="text-xs text-ink-primary leading-relaxed">
            生成前先实测复验 Top 候选战利品（明文直出可用结果）
          </span>
        </label>
        <div className="flex justify-end gap-2 pt-2">
          <button type="button" onClick={onClose} className="sg-btn-secondary">
            取消
          </button>
          <button type="submit" disabled={genBusy} className="sg-btn-primary">
            <Sparkles className="w-4 h-4" />
            <span>{genBusy ? "生成中..." : "立即生成"}</span>
          </button>
        </div>
      </form>
    </Modal>
  );
}

export function FindingPocModal({
  open,
  onClose,
  findingId,
  pocLang,
  onLangChange,
  pocScript,
  pocBusy,
}: {
  open: boolean;
  onClose: () => void;
  findingId: number | null;
  pocLang: "curl" | "python";
  onLangChange: (lang: "curl" | "python") => void;
  pocScript: string;
  pocBusy: boolean;
}) {
  return (
    <Modal
      open={open}
      onClose={onClose}
      title={`复现 PoC · #${findingId ?? ""}`}
      subtitle="支持一键切换 cURL 与 Python 复现脚本"
    >
      <div className="space-y-3">
        <SegmentedControl
          size="sm"
          tone="inverse"
          value={pocLang}
          onChange={onLangChange}
          ariaLabel="选择 PoC 脚本语言"
          options={[
            { value: "curl", label: "cURL 命令" },
            { value: "python", label: "Python 脚本" },
          ]}
        />
        {pocBusy ? (
          <div className="py-8 text-center text-xs text-ink-muted">
            正在生成脚本...
          </div>
        ) : (
          <CodeBlock
            label={pocLang === "curl" ? "poc.sh" : "poc.py"}
            code={pocScript}
          />
        )}
      </div>
    </Modal>
  );
}
