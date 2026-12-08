import { Fragment, memo, ReactNode, useState } from "react";
import { Check, Copy } from "lucide-react";

type MdBlock =
  | { kind: "code"; lang: string; code: string }
  | { kind: "heading"; level: 1 | 2 | 3 | 4; text: string }
  | { kind: "hr" }
  | { kind: "quote"; lines: string[] }
  | { kind: "ul"; items: string[] }
  | { kind: "ol"; items: string[] }
  | { kind: "table"; headers: string[]; rows: string[][] }
  | { kind: "para"; text: string };

const TABLE_SEP_RE = /^\s*\|?(\s*:?-{2,}:?\s*\|)+\s*:?-{2,}:?\s*\|?\s*$/;

function splitTableRow(line: string): string[] {
  const trimmed = line.trim();
  const inner = trimmed.replace(/^\|/, "").replace(/\|$/, "");
  return inner.split("|").map((c) => c.trim());
}

function isBlockStart(lines: string[], idx: number): boolean {
  const line = lines[idx] ?? "";
  if (/^\s*```/.test(line)) return true;
  if (/^\s{0,3}(#{1,4})\s+/.test(line)) return true;
  if (/^\s{0,3}([-*_])\1{2,}\s*$/.test(line)) return true;
  if (/^\s*>\s?/.test(line)) return true;
  if (/^\s*[-*+]\s+/.test(line)) return true;
  if (/^\s*\d+\.\s+/.test(line)) return true;
  if (line.includes("|") && idx + 1 < lines.length && TABLE_SEP_RE.test(lines[idx + 1] ?? "")) {
    return true;
  }
  return false;
}

function parseMarkdownBlocks(raw: string): MdBlock[] {
  const lines = raw.replace(/\r\n/g, "\n").split("\n");
  const blocks: MdBlock[] = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) {
      i += 1;
      continue;
    }

    const fenceMatch = line.match(/^\s*```([^\s`]*)\s*$/);
    if (fenceMatch) {
      const lang = fenceMatch[1] || "";
      const codeLines: string[] = [];
      i += 1;
      while (i < lines.length && !/^\s*```\s*$/.test(lines[i])) {
        codeLines.push(lines[i]);
        i += 1;
      }
      if (i < lines.length) i += 1;
      blocks.push({ kind: "code", lang, code: codeLines.join("\n") });
      continue;
    }

    const hMatch = line.match(/^\s{0,3}(#{1,4})\s+(.*)$/);
    if (hMatch) {
      const level = Math.min(4, Math.max(1, hMatch[1].length)) as 1 | 2 | 3 | 4;
      blocks.push({ kind: "heading", level, text: hMatch[2].trim() });
      i += 1;
      continue;
    }

    if (/^\s{0,3}([-*_])\1{2,}\s*$/.test(line)) {
      blocks.push({ kind: "hr" });
      i += 1;
      continue;
    }

    if (line.includes("|") && i + 1 < lines.length && TABLE_SEP_RE.test(lines[i + 1])) {
      const headers = splitTableRow(line);
      i += 2;
      const rows: string[][] = [];
      while (i < lines.length && lines[i].trim() && lines[i].includes("|")) {
        rows.push(splitTableRow(lines[i]));
        i += 1;
      }
      blocks.push({ kind: "table", headers, rows });
      continue;
    }

    if (/^\s*>\s?/.test(line)) {
      const qLines: string[] = [];
      while (i < lines.length && /^\s*>\s?/.test(lines[i])) {
        qLines.push(lines[i].replace(/^\s*>\s?/, ""));
        i += 1;
      }
      blocks.push({ kind: "quote", lines: qLines });
      continue;
    }

    if (/^\s*[-*+]\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*[-*+]\s+/, "").trim());
        i += 1;
      }
      blocks.push({ kind: "ul", items });
      continue;
    }

    if (/^\s*\d+\.\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*\d+\.\s+/, "").trim());
        i += 1;
      }
      blocks.push({ kind: "ol", items });
      continue;
    }

    const paraLines: string[] = [line];
    i += 1;
    while (i < lines.length && lines[i].trim() && !isBlockStart(lines, i)) {
      paraLines.push(lines[i]);
      i += 1;
    }
    blocks.push({ kind: "para", text: paraLines.join("\n") });
  }

  return blocks;
}

function isSafeHttpUrl(url: string): boolean {
  const lower = url.trim().toLowerCase();
  return lower.startsWith("http://") || lower.startsWith("https://");
}

function renderInline(text: string): ReactNode[] {
  const out: ReactNode[] = [];
  const tokenRe = /(`[^`\n]+`|\[[^\]]+\]\([^)\s]+\)|\*\*[^*\n]+\*\*|\*[^*\n]+\*)/g;
  let lastIdx = 0;
  let match: RegExpExecArray | null;
  let keyIdx = 0;

  while ((match = tokenRe.exec(text)) !== null) {
    if (match.index > lastIdx) {
      out.push(<Fragment key={`t-${keyIdx++}`}>{text.slice(lastIdx, match.index)}</Fragment>);
    }
    const tok = match[0];
    if (tok.startsWith("`") && tok.endsWith("`")) {
      out.push(
        <code
          key={`c-${keyIdx++}`}
          className="px-1.5 py-0.5 mx-0.5 rounded bg-[#EFECE4] dark:bg-[#262420] text-[#1A1917] dark:text-[#F3EFE6] font-mono text-[12.5px] break-all"
        >
          {tok.slice(1, -1)}
        </code>
      );
    } else if (tok.startsWith("[")) {
      const lm = tok.match(/^\[([^\]]+)\]\(([^)\s]+)\)$/);
      if (lm && isSafeHttpUrl(lm[2])) {
        out.push(
          <a
            key={`a-${keyIdx++}`}
            href={lm[2]}
            target="_blank"
            rel="noreferrer"
            className="underline decoration-slate-400 hover:decoration-slate-900 dark:hover:decoration-slate-100 text-slate-900 dark:text-[#F3EFE6] font-medium break-all"
          >
            {lm[1]}
          </a>
        );
      } else {
        out.push(<Fragment key={`t-${keyIdx++}`}>{tok}</Fragment>);
      }
    } else if (tok.startsWith("**") && tok.endsWith("**")) {
      out.push(
        <strong key={`b-${keyIdx++}`} className="font-semibold text-slate-900 dark:text-[#F8F5EE]">
          {tok.slice(2, -2)}
        </strong>
      );
    } else if (tok.startsWith("*") && tok.endsWith("*")) {
      out.push(
        <em key={`i-${keyIdx++}`} className="italic">
          {tok.slice(1, -1)}
        </em>
      );
    } else {
      out.push(<Fragment key={`t-${keyIdx++}`}>{tok}</Fragment>);
    }
    lastIdx = tokenRe.lastIndex;
  }

  if (lastIdx < text.length) {
    out.push(<Fragment key={`t-${keyIdx++}`}>{text.slice(lastIdx)}</Fragment>);
  }
  return out;
}

function FenceBlock({ lang, code }: { lang: string; code: string }) {
  const [copied, setCopied] = useState(false);

  const handleCopy = async () => {
    try {
      await navigator.clipboard.writeText(code);
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    } catch {
      // ignore clipboard errors
    }
  };

  return (
    <div className="my-2 rounded-xl border border-slate-200 dark:border-[#2C2A26] bg-[#161513] text-[#F2EFE9] overflow-hidden min-w-0">
      <div className="flex items-center justify-between px-3 py-1.5 bg-[#1F1D1A] border-b border-[#2C2A26] text-[11px] text-[#A8A196]">
        <span className="font-mono">{lang || "code"}</span>
        <button
          type="button"
          onClick={() => void handleCopy()}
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

export const MarkdownContent = memo(function MarkdownContent({ content }: { content: string }) {
  const blocks = parseMarkdownBlocks(content || "");
  if (blocks.length === 0) {
    return null;
  }

  return (
    <div className="space-y-2.5 text-[14px] leading-[1.7] text-slate-800 dark:text-slate-100 min-w-0 break-words">
      {blocks.map((b, idx) => {
        if (b.kind === "code") {
          return <FenceBlock key={idx} lang={b.lang} code={b.code} />;
        }
        if (b.kind === "heading") {
          const cls =
            b.level === 1
              ? "text-base font-bold text-slate-900 dark:text-[#F8F5EE] pt-1"
              : b.level === 2
              ? "text-[15px] font-bold text-slate-900 dark:text-[#F8F5EE] pt-1"
              : "text-sm font-semibold text-slate-900 dark:text-[#F8F5EE] pt-0.5";
          return (
            <div key={idx} className={cls}>
              {renderInline(b.text)}
            </div>
          );
        }
        if (b.kind === "hr") {
          return <hr key={idx} className="border-slate-200 dark:border-slate-800 my-2" />;
        }
        if (b.kind === "quote") {
          return (
            <blockquote
              key={idx}
              className="border-l-2 border-slate-300 dark:border-slate-600 pl-3 py-0.5 text-slate-600 dark:text-slate-300 space-y-1"
            >
              {b.lines.map((ql, qi) => (
                <div key={qi}>{renderInline(ql)}</div>
              ))}
            </blockquote>
          );
        }
        if (b.kind === "ul") {
          return (
            <ul key={idx} className="list-disc pl-5 space-y-1">
              {b.items.map((it, ii) => (
                <li key={ii}>{renderInline(it)}</li>
              ))}
            </ul>
          );
        }
        if (b.kind === "ol") {
          return (
            <ol key={idx} className="list-decimal pl-5 space-y-1">
              {b.items.map((it, ii) => (
                <li key={ii}>{renderInline(it)}</li>
              ))}
            </ol>
          );
        }
        if (b.kind === "table") {
          return (
            <div
              key={idx}
              className="overflow-x-auto my-2 rounded-lg border border-slate-200 dark:border-slate-800"
            >
              <table className="min-w-full text-xs border-collapse">
                <thead className="bg-[#F1EDE4] dark:bg-[#22201D]">
                  <tr>
                    {b.headers.map((h, hi) => (
                      <th
                        key={hi}
                        className="px-3 py-1.5 text-left font-semibold text-slate-800 dark:text-slate-100 border-b border-slate-200 dark:border-slate-800 whitespace-nowrap"
                      >
                        {renderInline(h)}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-200 dark:divide-slate-800">
                  {b.rows.map((row, ri) => (
                    <tr key={ri} className="bg-[#FCFBF8] dark:bg-[#171614]">
                      {b.headers.map((_, ci) => (
                        <td
                          key={ci}
                          className="px-3 py-1.5 text-slate-700 dark:text-slate-200 align-top"
                        >
                          {renderInline(row[ci] ?? "")}
                        </td>
                      ))}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          );
        }
        return (
          <p key={idx} className="whitespace-pre-wrap break-words">
            {renderInline(b.text)}
          </p>
        );
      })}
    </div>
  );
});
