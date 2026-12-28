"use client";

import {
  CheckCircle2Icon,
  KeyRoundIcon,
  Loader2Icon,
  PencilIcon,
  PlayIcon,
  ShieldAlertIcon,
  SparklesIcon,
  Trash2Icon,
} from "lucide-react";

import { hasCustomRetry } from "@/components/models/retry-editor";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardFooter, CardHeader, CardTitle } from "@/components/ui/card";
import { t } from "@/i18n";
import { toneClasses } from "@/lib/status";
import { formatCooldown } from "@/lib/time";
import type { LLMPoolMember, LLMProfile } from "@/lib/types";
import { cn } from "@/lib/utils";

const COMPAT_FORMATS = new Set(["openai-responses", "bedrock-gateway"]);

function hasPricing(p: LLMProfile): boolean {
  return (
    p.price_input_per_m > 0 || p.price_output_per_m > 0 || p.price_cache_read_per_m > 0 || p.price_cache_write_per_m > 0
  );
}

export function ProfileCard({
  profile,
  poolMember,
  activating,
  testing,
  onActivate,
  onTest,
  onEdit,
  onDelete,
}: {
  profile: LLMProfile;
  poolMember?: LLMPoolMember;
  activating: boolean;
  testing: boolean;
  onActivate: (profile: LLMProfile) => void;
  onTest: (profile: LLMProfile) => void;
  onEdit: (profile: LLMProfile) => void;
  onDelete: (profile: LLMProfile) => void;
}) {
  const isCompat = COMPAT_FORMATS.has(profile.format);
  const contextK = profile.context_window_k > 0 ? profile.context_window_k : 200;

  return (
    <Card
      className={cn(
        "flex flex-col justify-between transition-colors",
        profile.is_default && "ring-primary/50",
        !profile.enabled && "opacity-75",
      )}
    >
      <CardHeader className="gap-2">
        <div className="flex flex-wrap items-start justify-between gap-2">
          <div className="min-w-0">
            <CardTitle className="truncate">{profile.name}</CardTitle>
            <p className="text-muted-foreground mt-0.5 truncate font-mono text-xs" title={profile.model}>
              {profile.model}
            </p>
          </div>
          <div className="flex shrink-0 flex-wrap items-center gap-1">
            {profile.is_default && (
              <Badge variant="default" className="gap-1">
                <SparklesIcon className="size-3" aria-hidden="true" />
                {t("Active")}
              </Badge>
            )}
            <Badge variant="secondary" className="font-mono text-[11px]">
              {profile.format}
            </Badge>
            {isCompat && (
              <Badge variant="outline" className="text-[11px]">
                {t("compat")}
              </Badge>
            )}
            {!profile.enabled && (
              <Badge variant="outline" className={cn("text-[11px]", toneClasses.slate)}>
                {t("Disabled")}
              </Badge>
            )}
          </div>
        </div>
        <p
          className="text-muted-foreground truncate font-mono text-[11px]"
          title={profile.base_url || t("Default endpoint")}
        >
          {profile.base_url || t("Default endpoint")}
        </p>
      </CardHeader>

      <CardContent className="grid gap-3">
        {/* Key & pool health badges */}
        <div className="flex flex-wrap items-center gap-1.5">
          {profile.has_key && (
            <span
              className={cn(
                "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium",
                toneClasses.green,
              )}
            >
              <KeyRoundIcon className="size-3" aria-hidden="true" />
              {profile.key_hint ? t("Key set · {hint}", { hint: profile.key_hint }) : t("Key set")}
            </span>
          )}
          {!profile.has_key && profile.format === "ollama" && (
            <span
              className={cn(
                "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium",
                toneClasses.slate,
              )}
            >
              <KeyRoundIcon className="size-3" aria-hidden="true" />
              {t("Local (no key)")}
            </span>
          )}
          {!profile.has_key && profile.format !== "ollama" && (
            <span
              className={cn(
                "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium",
                toneClasses.amber,
              )}
            >
              <ShieldAlertIcon className="size-3" aria-hidden="true" />
              {t("No key")}
            </span>
          )}

          {poolMember && profile.enabled && !profile.pool_exclude && (
            <>
              {poolMember.state === "ok" && (
                <span
                  className={cn(
                    "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium",
                    toneClasses.green,
                  )}
                >
                  <CheckCircle2Icon className="size-3" aria-hidden="true" />
                  {t("Pool healthy")}
                </span>
              )}
              {poolMember.state === "degraded" && (
                <span
                  className={cn(
                    "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium",
                    toneClasses.amber,
                  )}
                  title={poolMember.last_error ? poolMember.last_error : undefined}
                >
                  {t("Degraded · failed {count} times", { count: poolMember.fails })}
                </span>
              )}
              {poolMember.state === "tripped" && (
                <span
                  className={cn(
                    "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-[11px] font-medium",
                    toneClasses.red,
                  )}
                  title={poolMember.last_error ? poolMember.last_error : undefined}
                >
                  {t("Tripped · {cooldown}", { cooldown: formatCooldown(poolMember.cooldown_secs) })}
                </span>
              )}
            </>
          )}

          {profile.pool_exclude && (
            <Badge variant="outline" className="text-[11px]">
              {t("Excluded from pool")}
            </Badge>
          )}
          {!profile.enabled && (
            <Badge variant="outline" className="text-[11px]">
              {t("Not scheduled in pool")}
            </Badge>
          )}
          <Badge variant="outline" className="font-mono text-[11px]">
            {t("Priority {value}", { value: profile.priority })}
          </Badge>
        </div>

        {/* Key parameter summary */}
        <div className="text-muted-foreground flex flex-wrap gap-1.5 text-[11px]">
          <span className="bg-muted rounded px-1.5 py-0.5 font-mono">
            {profile.context_window_k > 0 ? `${contextK}K ctx` : t("200K ctx (default)")}
          </span>
          {profile.max_tokens > 0 && (
            <span className="bg-muted rounded px-1.5 py-0.5 font-mono">
              {t("max {value}", { value: profile.max_tokens })}
            </span>
          )}
          <span className="bg-muted rounded px-1.5 py-0.5">
            {profile.streaming ? t("Streaming") : t("Non-streaming")}
          </span>
          {profile.thinking_type && (
            <span className="bg-muted rounded px-1.5 py-0.5 font-mono">
              {t("thinking: {value}", { value: profile.thinking_type })}
            </span>
          )}
          {profile.reasoning_effort && (
            <span className="bg-muted rounded px-1.5 py-0.5 font-mono">
              {t("effort: {value}", { value: profile.reasoning_effort })}
            </span>
          )}
          {profile.temperature !== null && profile.temperature !== undefined && (
            <span className="bg-muted rounded px-1.5 py-0.5 font-mono">
              {t("temp: {value}", { value: profile.temperature })}
            </span>
          )}
          {(profile.rate_per_second > 0 || profile.rate_per_minute > 0) && (
            <span className="bg-muted rounded px-1.5 py-0.5 font-mono">
              {[
                profile.rate_per_second > 0 ? `${profile.rate_per_second}/s` : "",
                profile.rate_per_minute > 0 ? `${profile.rate_per_minute}/m` : "",
              ]
                .filter(Boolean)
                .join(" · ")}
            </span>
          )}
          {hasPricing(profile) && (
            <span className="bg-muted rounded px-1.5 py-0.5 font-mono">
              {`€${profile.price_input_per_m}/${profile.price_output_per_m} /1M`}
            </span>
          )}
          {hasCustomRetry(profile.retry) && (
            <span className={cn("rounded border px-1.5 py-0.5 font-medium", toneClasses.violet)}>
              {t("Custom retry")}
            </span>
          )}
        </div>
      </CardContent>

      <CardFooter className="flex-wrap justify-between gap-2">
        <div className="flex flex-wrap items-center gap-1.5">
          {!profile.is_default && (
            <Button type="button" size="sm" variant="default" disabled={activating} onClick={() => onActivate(profile)}>
              {activating && <Loader2Icon className="animate-spin" />}
              {t("Activate")}
            </Button>
          )}
          <Button type="button" size="sm" variant="outline" disabled={testing} onClick={() => onTest(profile)}>
            {testing ? <Loader2Icon className="animate-spin" /> : <PlayIcon />}
            {t("Test")}
          </Button>
        </div>
        <div className="flex items-center gap-1">
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={() => onEdit(profile)}
            aria-label={t("Edit {name}", { name: profile.name })}
          >
            <PencilIcon />
            {t("Edit")}
          </Button>
          <Button
            type="button"
            size="icon-sm"
            variant="ghost"
            onClick={() => onDelete(profile)}
            aria-label={t("Delete {name}", { name: profile.name })}
            className="text-muted-foreground hover:text-destructive"
          >
            <Trash2Icon />
          </Button>
        </div>
      </CardFooter>
    </Card>
  );
}
