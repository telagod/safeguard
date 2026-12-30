"use client";

import * as React from "react";

import { FileTextIcon, Loader2Icon } from "lucide-react";

import { t } from "@/i18n";
import { getToken } from "@/lib/api-fetch";
import type { AttachmentRef } from "@/lib/types";
import { cn } from "@/lib/utils";

function useAuthedBlobUrl(url: string): string | null {
  const [src, setSrc] = React.useState<string | null>(null);
  React.useEffect(() => {
    let revoke: string | null = null;
    let cancelled = false;
    void (async () => {
      try {
        const r = await fetch(url, { headers: { Authorization: `Bearer ${getToken()}` } });
        if (!r.ok) return;
        const blob = await r.blob();
        const obj = URL.createObjectURL(blob);
        if (cancelled) {
          URL.revokeObjectURL(obj);
          return;
        }
        revoke = obj;
        setSrc(obj);
      } catch {
        // ignore
      }
    })();
    return () => {
      cancelled = true;
      if (revoke) URL.revokeObjectURL(revoke);
    };
  }, [url]);
  return src;
}

export function AttachmentBubble({ att }: { att: AttachmentRef }) {
  const [expanded, setExpanded] = React.useState(false);
  const src = useAuthedBlobUrl(att.url);
  if (att.is_image) {
    return (
      <div className="my-1.5">
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          className="bg-muted/60 block max-w-xs overflow-hidden rounded-xl border p-0.5 text-left transition-opacity hover:opacity-95"
          title={att.name}
        >
          {src ? (
            // biome-ignore lint/performance/noImgElement: authenticated blob URL rendered directly
            <img
              src={src}
              alt={att.name}
              className={cn("max-h-52 rounded-lg object-contain", expanded && "max-h-[70vh]")}
            />
          ) : (
            <div className="flex h-32 w-44 items-center justify-center">
              <Loader2Icon className="text-muted-foreground size-4 animate-spin" />
            </div>
          )}
        </button>
        <span className="text-muted-foreground mt-1 block text-[11px]">{att.name}</span>
      </div>
    );
  }
  return (
    <a
      href={att.url}
      target="_blank"
      rel="noreferrer"
      onClick={(e) => {
        e.preventDefault();
        void (async () => {
          const r = await fetch(att.url, { headers: { Authorization: `Bearer ${getToken()}` } });
          const blob = await r.blob();
          const obj = URL.createObjectURL(blob);
          const a = document.createElement("a");
          a.href = obj;
          a.download = att.name;
          a.click();
          setTimeout(() => URL.revokeObjectURL(obj), 5000);
        })();
      }}
      className="bg-muted/70 hover:bg-muted my-1.5 flex max-w-xs items-center gap-2.5 rounded-xl px-3 py-2 text-xs transition-colors"
    >
      <FileTextIcon className="text-muted-foreground size-4 shrink-0" />
      <span className="min-w-0 flex-1">
        <span className="block truncate font-medium">{att.name}</span>
        <span className="text-muted-foreground block text-[10px]">{Math.max(1, Math.round(att.size / 1024))} KB</span>
      </span>
      <span className="text-muted-foreground text-[10px]">{t("下载")}</span>
    </a>
  );
}
