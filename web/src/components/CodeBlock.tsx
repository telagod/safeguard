import { useState } from "react";
import { Check, Copy } from "lucide-react";

export function CodeBlock({
  code,
  label,
}: {
  code: string;
  label?: string;
}) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(code);
      setCopied(true);
      setTimeout(() => setCopied(false), 1800);
    } catch {
      // ignore clipboard errors
    }
  };

  return (
    <div className="rounded-xl border border-slate-200 dark:border-[#2C2A26] bg-[#161513] text-[#F2EFE9] overflow-hidden">
      <div className="flex items-center justify-between px-3 py-1.5 bg-[#1F1D1A] border-b border-[#2C2A26] text-xs text-[#A8A196]">
        <span className="font-mono">{label || "可执行命令 / 实操步骤"}</span>
        <button
          type="button"
          onClick={handleCopy}
          className="inline-flex items-center gap-1 px-2 py-0.5 rounded bg-[#2B2925] hover:bg-[#3A3732] text-[#F2EFE9] transition-colors"
        >
          {copied ? (
            <>
              <Check className="w-3 h-3 text-emerald-400" />
              <span>已复制</span>
            </>
          ) : (
            <>
              <Copy className="w-3 h-3" />
              <span>复制</span>
            </>
          )}
        </button>
      </div>
      <pre className="p-3 text-xs font-mono leading-relaxed overflow-x-auto whitespace-pre-wrap break-all">
        {code}
      </pre>
    </div>
  );
}
