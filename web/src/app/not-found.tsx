"use client";

import { useEffect, useState } from "react";

import Link from "next/link";

import { Button } from "@/components/ui/button";
import { t } from "@/i18n";

export default function NotFound() {
  // This page is prerendered in the build-time locale; render the text only on the
  // client so a reader in another locale gets no hydration mismatch.
  const [mounted, setMounted] = useState(false);
  useEffect(() => setMounted(true), []);
  if (!mounted) return <div className="h-dvh" />;
  return (
    <div className="flex min-h-dvh flex-col items-center justify-center gap-4 px-5 py-10 text-center">
      {/* eslint-disable-next-line @next/next/no-img-element */}
      <picture className="contents">
        <source srcSet="/logo.webp" type="image/webp" />
        <img src="/logo.png" alt="SAFEGUARD" width={72} height={72} />
      </picture>
      <div className="space-y-1.5">
        <p className="font-medium font-mono text-muted-foreground text-xs tracking-widest">404</p>
        <h1 className="font-semibold text-2xl tracking-tight">{t("Page not found.")}</h1>
        <p className="max-w-sm text-muted-foreground text-sm">
          {t("The page you are looking for could not be found.")}
        </p>
      </div>
      <Link prefetch={false} replace href="/function/tasks">
        <Button variant="outline">{t("Go back home")}</Button>
      </Link>
    </div>
  );
}
