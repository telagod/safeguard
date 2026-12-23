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
import { navGroups } from "@/navigation/sidebar/sidebar-items";

// Match the current route to its feature-tier group so operators can jump across sibling tools in one click.
export function SectionSwitcher({ pathname }: { pathname: string }) {
  const path = pathname.replace(/\/+$/, "");
  const group = navGroups.find((g) => g.items.some((item) => item.url === path));
  const current = group?.items.find((item) => item.url === path);
  if (!group || !current || group.id === "overview") return null;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          variant="ghost"
          size="sm"
          className="min-w-0 gap-1.5 text-muted-foreground hover:text-foreground"
          aria-label={current.title === group.label ? group.label : `${group.label} · ${current.title}`}
        >
          <span className="hidden text-muted-foreground/75 sm:inline">{group.label}</span>
          <span className="hidden text-muted-foreground/45 sm:inline" aria-hidden="true">
            /
          </span>
          <current.icon aria-hidden="true" className="text-foreground" />
          <span className="truncate font-medium text-foreground">{current.title}</span>
          <ChevronDown aria-hidden="true" className="size-3.5 text-muted-foreground" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-56">
        <DropdownMenuLabel>{group.label}</DropdownMenuLabel>
        {group.items.map((item) => (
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
