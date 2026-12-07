import { AlertCircle, CheckCircle2, Info, X } from "lucide-react";

export interface ToastItem {
  id: number;
  kind: "success" | "error" | "info";
  message: string;
}

export function ToastList({
  items,
  onDismiss,
}: {
  items: ToastItem[];
  onDismiss: (id: number) => void;
}) {
  if (items.length === 0) return null;
  return (
    <div className="fixed bottom-4 right-4 z-[60] flex flex-col gap-2 max-w-sm w-full pointer-events-none px-4 sm:px-0">
      {items.map((t) => (
        <div
          key={t.id}
          className={`pointer-events-auto flex items-start gap-2.5 px-3.5 py-2.5 rounded-xl border shadow-lg text-sm backdrop-blur-md ${
            t.kind === "error"
              ? "bg-rose-950/95 border-rose-700/70 text-rose-100"
              : t.kind === "success"
              ? "bg-emerald-950/95 border-emerald-700/70 text-emerald-100"
              : "bg-[#1C1B19]/95 border-[#34312C] text-[#FAF8F4]"
          }`}
        >
          {t.kind === "error" ? (
            <AlertCircle className="w-4 h-4 text-rose-400 shrink-0 mt-0.5" />
          ) : t.kind === "success" ? (
            <CheckCircle2 className="w-4 h-4 text-emerald-400 shrink-0 mt-0.5" />
          ) : (
            <Info className="w-4 h-4 text-[#EFEAE0] shrink-0 mt-0.5" />
          )}
          <span className="flex-1 break-words">{t.message}</span>
          <button
            onClick={() => onDismiss(t.id)}
            className="text-slate-400 hover:text-white shrink-0"
          >
            <X className="w-3.5 h-3.5" />
          </button>
        </div>
      ))}
    </div>
  );
}
