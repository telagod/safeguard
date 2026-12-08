import { AlertTriangle } from "lucide-react";
import { Modal } from "../Modal";

export function ConfirmDialog({
  open,
  title,
  description,
  confirmLabel = "确认执行",
  cancelLabel = "取消",
  tone = "danger",
  busy = false,
  onConfirm,
  onCancel,
}: {
  open: boolean;
  title: string;
  description: string;
  confirmLabel?: string;
  cancelLabel?: string;
  tone?: "danger" | "primary";
  busy?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  return (
    <Modal open={open} onClose={onCancel} title={title} maxWidth="max-w-md">
      <div className="space-y-4">
        <div className="flex items-start gap-3">
          {tone === "danger" && (
            <div className="w-9 h-9 rounded-lg bg-rose-500/12 border border-rose-500/30 text-rose-600 dark:text-rose-400 flex items-center justify-center shrink-0 mt-0.5">
              <AlertTriangle className="w-4 h-4" />
            </div>
          )}
          <p className="text-[13px] leading-relaxed text-slate-600 dark:text-slate-300">
            {description}
          </p>
        </div>

        <div className="flex items-center justify-end gap-2 pt-2 border-t border-slate-200/80 dark:border-slate-800/80">
          <button
            type="button"
            disabled={busy}
            onClick={onCancel}
            className="sg-btn-secondary text-xs py-1.5 px-3"
          >
            {cancelLabel}
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={onConfirm}
            className={
              tone === "danger"
                ? "sg-btn-danger text-xs py-1.5 px-3.5"
                : "sg-btn-primary text-xs py-1.5 px-3.5"
            }
          >
            {busy ? "处理中..." : confirmLabel}
          </button>
        </div>
      </div>
    </Modal>
  );
}
