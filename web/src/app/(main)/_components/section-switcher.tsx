"use client";

import Link from "next/link";

import { Check, ChevronDown } from "lucide-react";

import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { t } from "@/i18n";
import { auditItems, auditTitle, primaryItems, relatedItems, settingsItems } from "@/navigation/sidebar/sidebar-items";

// Match exact paths. Approval records are an audit view under the interception settings URL.
export function SectionSwitcher({ pathname }: { pathname: string }) {
  const path = pathname.replace(/\/+$/, "");
  const audit = auditItems.find((item) => item.url === path);
  const current = audit ?? settingsItems.find((item) => item.url === path);
  if (!current) {
    const parent = primaryItems.find((item) => item.url === path);
    const child = relatedItems.find((item) => item.url === path);
    const link = child
      ? primaryItems.find((item) => item.id === child.parent)
      : parent && relatedItems.find((item) => item.parent === parent.id);
    if (!link) return null;
    return (
      <Button variant="ghost" size="sm" asChild className="min-w-0 text-muted-foreground">
        <Link href={link.url} prefetch={false} aria-label={link.title} title={link.title}>
          <link.icon aria-hidden="true" />
          <span className="truncate">{link.title}</span>
        </Link>
      </Button>
    );
  }
  const label = audit ? auditTitle : t("System Settings");
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="sm"
          className="min-w-0"
          aria-label={current.title === label ? label : `${label} · ${current.title}`}
        >
          <current.icon aria-hidden="true" />
          <span className="truncate">{current.title}</span>
          <ChevronDown aria-hidden="true" className="text-muted-foreground" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-56">
        <DropdownMenuLabel>{label}</DropdownMenuLabel>
        {(audit ? auditItems : settingsItems).map((item) => (
          <DropdownMenuItem key={item.id} asChild>
            <Link prefetch={false} href={item.url} aria-current={item === current ? "page" : undefined}>
              <item.icon aria-hidden="true" />
              {item.title}
              {item === current && <Check className="ml-auto" aria-hidden="true" />}
            </Link>
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
