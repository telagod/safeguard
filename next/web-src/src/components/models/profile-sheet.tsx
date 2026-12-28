"use client";

import * as React from "react";

import {
  AlertCircleIcon,
  CheckCircle2Icon,
  ChevronsUpDownIcon,
  Loader2Icon,
  PlayIcon,
  RefreshCwIcon,
  SaveIcon,
} from "lucide-react";
import { toast } from "sonner";

import { ProfileRetryOverrideEditor, validateErrorRules, ZERO_RULE } from "@/components/models/retry-editor";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Command, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from "@/components/ui/command";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import type { LLMProfile, LLMProfileInput, LLMTestResult, LlmFormat, RetryOverride } from "@/lib/types";

const OLLAMA_DEFAULT_URL = "http://127.0.0.1:11434/v1";
const NONE_SENTINEL = "__none__";

interface ProfileFormState {
  name: string;
  format: LlmFormat;
  base_url: string;
  model: string;
  api_key: string;
  is_default: boolean;
  max_tokens: string;
  max_tokens_field: string;
  streaming: boolean;
  temperature: string;
  context_window_k: string;
  thinking_type: string;
  reasoning_effort: string;
  proxy: string;
  user_agent: string;
  custom_headers: string;
  clear_custom_headers: boolean;
  session_header_mode: string;
  session_header_key: string;
  session_recovery_mode: string;
  prompt_cache_key_mode: string;
  rate_per_second: string;
  rate_per_minute: string;
  price_input_per_m: string;
  price_output_per_m: string;
  price_cache_read_per_m: string;
  price_cache_write_per_m: string;
  priority: string;
  pool_exclude: boolean;
  enabled: boolean;
  retry: RetryOverride;
}

function formFromProfile(profile: LLMProfile | null): ProfileFormState {
  if (!profile) {
    return {
      name: "",
      format: "openai",
      base_url: "",
      model: "",
      api_key: "",
      is_default: false,
      max_tokens: "0",
      max_tokens_field: NONE_SENTINEL,
      streaming: true,
      temperature: "",
      context_window_k: "0",
      thinking_type: NONE_SENTINEL,
      reasoning_effort: NONE_SENTINEL,
      proxy: "",
      user_agent: "",
      custom_headers: "",
      clear_custom_headers: false,
      session_header_mode: "auto",
      session_header_key: "",
      session_recovery_mode: "auto",
      prompt_cache_key_mode: "auto",
      rate_per_second: "0",
      rate_per_minute: "0",
      price_input_per_m: "0",
      price_output_per_m: "0",
      price_cache_read_per_m: "0",
      price_cache_write_per_m: "0",
      priority: "0",
      pool_exclude: false,
      enabled: true,
      retry: {
        connect: { ...ZERO_RULE },
        empty: { ...ZERO_RULE },
        stream: { ...ZERO_RULE },
        error_rules: [],
      },
    };
  }
  return {
    name: profile.name,
    format: profile.format,
    base_url: profile.base_url,
    model: profile.model,
    api_key: "",
    is_default: profile.is_default,
    max_tokens: String(profile.max_tokens),
    max_tokens_field: profile.max_tokens_field ? profile.max_tokens_field : NONE_SENTINEL,
    streaming: profile.streaming !== false,
    temperature: profile.temperature !== null && profile.temperature !== undefined ? String(profile.temperature) : "",
    context_window_k: String(profile.context_window_k),
    thinking_type: profile.thinking_type ? profile.thinking_type : NONE_SENTINEL,
    reasoning_effort: profile.reasoning_effort ? profile.reasoning_effort : NONE_SENTINEL,
    proxy: profile.proxy ?? "",
    user_agent: profile.user_agent ?? "",
    custom_headers: "",
    clear_custom_headers: false,
    session_header_mode: profile.session_header_mode ? profile.session_header_mode : "auto",
    session_header_key: profile.session_header_key ?? "",
    session_recovery_mode: profile.session_recovery_mode ? profile.session_recovery_mode : "auto",
    prompt_cache_key_mode: profile.prompt_cache_key_mode ? profile.prompt_cache_key_mode : "auto",
    rate_per_second: String(profile.rate_per_second),
    rate_per_minute: String(profile.rate_per_minute),
    price_input_per_m: String(profile.price_input_per_m),
    price_output_per_m: String(profile.price_output_per_m),
    price_cache_read_per_m: String(profile.price_cache_read_per_m),
    price_cache_write_per_m: String(profile.price_cache_write_per_m),
    priority: String(profile.priority),
    pool_exclude: Boolean(profile.pool_exclude),
    enabled: profile.enabled !== false,
    retry: {
      connect: { ...profile.retry.connect },
      empty: { ...profile.retry.empty },
      stream: { ...profile.retry.stream },
      error_rules: profile.retry.error_rules ? profile.retry.error_rules.map((r) => ({ ...r })) : [],
    },
  };
}

function parseOptionalNumber(raw: string): number | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  const n = Number(trimmed);
  return Number.isFinite(n) ? n : Number.NaN;
}

function parseNonNegative(raw: string): number {
  const trimmed = raw.trim();
  if (!trimmed) return 0;
  const n = Number(trimmed);
  return Number.isFinite(n) ? n : Number.NaN;
}

function validateForm(form: ProfileFormState): string | null {
  if (!form.name.trim()) return t("Profile name is required");
  if (!form.model.trim()) return t("Model name is required");

  const baseUrl = form.base_url.trim();
  if ((form.format === "anthropic" || form.format === "bedrock-gateway") && !baseUrl) {
    return t("Base URL is required for {format}", { format: form.format });
  }
  if (baseUrl && !/^https?:\/\//i.test(baseUrl)) {
    return t("Base URL must start with http:// or https://");
  }

  const proxy = form.proxy.trim();
  if (proxy && !/^(https?|socks5h?):\/\//i.test(proxy)) {
    return t("Proxy URL must start with http://, https:// or socks5://");
  }

  const maxTokens = parseNonNegative(form.max_tokens);
  if (Number.isNaN(maxTokens) || maxTokens < 0) return t("Max tokens must be 0 or greater");

  const cw = parseNonNegative(form.context_window_k);
  if (Number.isNaN(cw) || cw < 0 || cw > 1000) return t("Context window must be between 0 and 1000 (K tokens)");

  const temp = parseOptionalNumber(form.temperature);
  if (temp !== null && (Number.isNaN(temp) || temp < 0 || temp > 2)) {
    return t("Temperature must be between 0 and 2");
  }

  const rps = parseNonNegative(form.rate_per_second);
  const rpm = parseNonNegative(form.rate_per_minute);
  if (Number.isNaN(rps) || rps < 0 || Number.isNaN(rpm) || rpm < 0) {
    return t("Rate limits must be 0 or greater");
  }

  const prices = [
    parseNonNegative(form.price_input_per_m),
    parseNonNegative(form.price_output_per_m),
    parseNonNegative(form.price_cache_read_per_m),
    parseNonNegative(form.price_cache_write_per_m),
  ];
  if (prices.some((p) => Number.isNaN(p) || p < 0)) {
    return t("Prices must be 0 or greater");
  }

  const prio = Number(form.priority.trim() || "0");
  if (!Number.isFinite(prio)) return t("Priority must be a valid number");

  return validateErrorRules(form.retry.error_rules);
}

export function ProfileSheet({
  open,
  profile,
  onOpenChange,
  onSaved,
}: {
  open: boolean;
  profile: LLMProfile | null;
  onOpenChange: (open: boolean) => void;
  onSaved: () => void;
}) {
  const isEditing = profile !== null;
  const [form, setForm] = React.useState<ProfileFormState>(() => formFromProfile(profile));
  const [formError, setFormError] = React.useState("");
  const [saving, setSaving] = React.useState(false);
  const [testing, setTesting] = React.useState(false);
  const [testResult, setTestResult] = React.useState<LLMTestResult | null>(null);
  const [fetchingModels, setFetchingModels] = React.useState(false);
  const [modelsList, setModelsList] = React.useState<string[]>([]);
  const [modelsOpen, setModelsOpen] = React.useState(false);

  React.useEffect(() => {
    if (open) {
      setForm(formFromProfile(profile));
      setFormError("");
      setTestResult(null);
      setModelsList([]);
      setModelsOpen(false);
    }
  }, [open, profile]);

  const patch = (next: Partial<ProfileFormState>) => {
    setForm((prev) => ({ ...prev, ...next }));
    setFormError("");
  };

  function handleFormatChange(nextFormat: LlmFormat) {
    setForm((prev) => {
      let base_url = prev.base_url;
      if (nextFormat === "ollama" && !base_url.trim()) {
        base_url = OLLAMA_DEFAULT_URL;
      } else if (prev.format === "ollama" && base_url === OLLAMA_DEFAULT_URL) {
        base_url = "";
      }
      return { ...prev, format: nextFormat, base_url };
    });
    setFormError("");
  }

  const supportsMaxTokensField =
    form.format === "openai" || form.format === "openai-responses" || form.format === "bedrock-gateway";
  const isCompatFormat = form.format === "openai-responses" || form.format === "bedrock-gateway";
  const routeChanged =
    isEditing &&
    (profile.format !== form.format ||
      profile.base_url !== form.base_url.trim() ||
      (profile.proxy ?? "") !== form.proxy.trim());

  async function handleFetchModels() {
    setFetchingModels(true);
    try {
      const res = await api.listLLMModels({
        provider: form.format,
        base_url: form.base_url.trim() || undefined,
        api_key: form.api_key.trim() || undefined,
        proxy: form.proxy.trim() || undefined,
        profile_id: profile?.id,
      });
      if (!res.ok) {
        toast.error(res.error ? res.error : t("Failed to fetch models"));
        return;
      }
      const list = res.models ?? [];
      setModelsList(list);
      if (list.length === 0) {
        toast.info(t("No models returned by this endpoint"));
      } else {
        setModelsOpen(true);
        toast.success(t("Loaded {count} models", { count: list.length }));
      }
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      setFetchingModels(false);
    }
  }

  async function handleTestConnection() {
    if (!form.model.trim()) {
      setFormError(t("Model name is required"));
      return;
    }
    setTesting(true);
    setTestResult(null);
    setFormError("");
    try {
      const res = await api.testLLM({
        provider: form.format,
        model: form.model.trim(),
        base_url: form.base_url.trim() || undefined,
        proxy: form.proxy.trim() || undefined,
        api_key: form.api_key.trim() || undefined,
        thinking_type: form.thinking_type === NONE_SENTINEL ? undefined : form.thinking_type,
        reasoning_effort: form.reasoning_effort === NONE_SENTINEL ? undefined : form.reasoning_effort,
        profile_id: profile?.id,
        streaming: form.streaming,
        user_agent: form.user_agent.trim() || undefined,
        custom_headers: form.custom_headers.trim() || undefined,
        max_tokens_field:
          supportsMaxTokensField && form.max_tokens_field !== NONE_SENTINEL ? form.max_tokens_field : undefined,
      });
      setTestResult(res);
    } catch (err) {
      setTestResult({ ok: false, error: (err as Error).message });
    } finally {
      setTesting(false);
    }
  }

  async function handleSave(e: React.FormEvent) {
    e.preventDefault();
    const validationError = validateForm(form);
    if (validationError) {
      setFormError(validationError);
      return;
    }

    const temp = parseOptionalNumber(form.temperature);
    const payload: LLMProfileInput = {
      ...(profile ? { id: profile.id } : {}),
      name: form.name.trim(),
      format: form.format,
      base_url: form.base_url.trim(),
      model: form.model.trim(),
      ...(form.api_key.trim() ? { api_key: form.api_key.trim() } : {}),
      is_default: form.is_default,
      proxy: form.proxy.trim(),
      ...(form.custom_headers.trim() ? { custom_headers: form.custom_headers.trim() } : {}),
      ...(form.clear_custom_headers ? { clear_custom_headers: true } : {}),
      session_header_mode: form.session_header_mode,
      session_header_key: form.session_header_mode === "custom" ? form.session_header_key.trim() : "",
      session_recovery_mode: form.session_recovery_mode,
      prompt_cache_key_mode: form.prompt_cache_key_mode,
      user_agent: form.user_agent.trim(),
      rate_per_second: parseNonNegative(form.rate_per_second),
      rate_per_minute: parseNonNegative(form.rate_per_minute),
      context_window_k: Math.trunc(parseNonNegative(form.context_window_k)),
      max_tokens: Math.trunc(parseNonNegative(form.max_tokens)),
      max_tokens_field: supportsMaxTokensField && form.max_tokens_field !== NONE_SENTINEL ? form.max_tokens_field : "",
      streaming: form.streaming,
      temperature: temp ?? undefined,
      thinking_type: form.thinking_type === NONE_SENTINEL ? "" : form.thinking_type,
      reasoning_effort: form.reasoning_effort === NONE_SENTINEL ? "" : form.reasoning_effort,
      price_input_per_m: parseNonNegative(form.price_input_per_m),
      price_output_per_m: parseNonNegative(form.price_output_per_m),
      price_cache_read_per_m: parseNonNegative(form.price_cache_read_per_m),
      price_cache_write_per_m: parseNonNegative(form.price_cache_write_per_m),
      priority: Math.trunc(Number(form.priority.trim() || "0")),
      pool_exclude: form.pool_exclude,
      enabled: form.enabled,
      retry: {
        connect: form.retry.connect,
        empty: form.retry.empty,
        stream: form.retry.stream,
        error_rules: (form.retry.error_rules ?? []).map((r) => ({
          status: r.status.trim(),
          action: r.status.trim() === "413" ? "reject" : r.action,
          ...(r.hard_failure ? { hard_failure: true } : {}),
        })),
      },
    };

    setSaving(true);
    setFormError("");
    try {
      await api.saveLLMProfile(payload);
      toast.success(isEditing ? t("Profile updated") : t("Profile created"));
      onOpenChange(false);
      onSaved();
    } catch (err) {
      const msg = (err as Error).message;
      setFormError(msg);
      toast.error(msg);
    } finally {
      setSaving(false);
    }
  }

  let keyPlaceholder: string;
  if (isEditing && profile.has_key) {
    keyPlaceholder = profile.key_hint
      ? t("Configured ({hint}), leave blank to keep", { hint: profile.key_hint })
      : t("Configured, leave blank to keep");
  } else if (form.format === "ollama") {
    keyPlaceholder = t("Optional for local Ollama");
  } else {
    keyPlaceholder = t("Enter API key");
  }

  let baseUrlPlaceholder = "https://api.openai.com/v1";
  if (form.format === "ollama") baseUrlPlaceholder = OLLAMA_DEFAULT_URL;
  else if (form.format === "anthropic") baseUrlPlaceholder = "https://api.anthropic.com";

  let baseUrlHelp = t("Optional for official OpenAI; set a custom base URL for compatible gateways.");
  if (form.format === "anthropic" || form.format === "bedrock-gateway") {
    baseUrlHelp = t("Required. Must start with http:// or https://.");
  } else if (form.format === "ollama") {
    baseUrlHelp = t("Leave empty to default to http://127.0.0.1:11434/v1.");
  }

  return (
    <Sheet open={open} onOpenChange={onOpenChange}>
      <SheetContent className="flex h-dvh max-h-dvh flex-col gap-0 overflow-hidden p-0 data-[side=right]:w-full data-[side=right]:sm:max-w-2xl">
        <SheetHeader className="shrink-0 border-b px-5 py-4">
          <SheetTitle>{isEditing ? t("Edit profile") : t("New profile")}</SheetTitle>
          <SheetDescription>
            {isEditing
              ? t("Update model channel configuration. Stored secrets are never shown back.")
              : t("Configure an upstream LLM channel for agent execution and failover.")}
          </SheetDescription>
        </SheetHeader>

        <form id="llm-profile-form" onSubmit={(e) => void handleSave(e)} className="flex min-h-0 flex-1 flex-col">
          <div className="min-h-0 flex-1 space-y-6 overflow-y-auto px-5 py-4">
            {formError && (
              <Alert variant="destructive">
                <AlertCircleIcon />
                <AlertDescription>{formError}</AlertDescription>
              </Alert>
            )}

            {/* 1. Basic */}
            <section className="grid gap-3.5">
              <h3 className="text-sm font-semibold">{t("Basic")}</h3>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-name">{t("Profile name")}</Label>
                  <Input
                    id="pf-name"
                    value={form.name}
                    placeholder="primary-openai"
                    disabled={saving}
                    onChange={(e) => patch({ name: e.target.value })}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-format">{t("Format")}</Label>
                  <Select
                    value={form.format}
                    disabled={saving}
                    onValueChange={(v) => handleFormatChange(v as LlmFormat)}
                  >
                    <SelectTrigger id="pf-format" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="openai">openai</SelectItem>
                      <SelectItem value="anthropic">anthropic</SelectItem>
                      <SelectItem value="openai-responses">openai-responses (compat)</SelectItem>
                      <SelectItem value="ollama">ollama</SelectItem>
                      <SelectItem value="bedrock-gateway">bedrock-gateway (compat)</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>

              {isCompatFormat && (
                <p className="text-muted-foreground text-xs">
                  {t("compat: runs on the OpenAI-compatible wire")}
                  {form.format === "bedrock-gateway" ? ` · ${t("Base URL is required for bedrock-gateway.")}` : ""}
                </p>
              )}

              <div className="grid gap-1.5">
                <Label htmlFor="pf-base-url">{t("Base URL")}</Label>
                <Input
                  id="pf-base-url"
                  value={form.base_url}
                  disabled={saving}
                  placeholder={baseUrlPlaceholder}
                  onChange={(e) => patch({ base_url: e.target.value })}
                  className="font-mono text-xs"
                />
                <p className="text-muted-foreground text-xs">{baseUrlHelp}</p>
              </div>

              <div className="grid gap-1.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Label htmlFor="pf-model">{t("Model")}</Label>
                  <div className="flex items-center gap-1.5">
                    {modelsList.length > 0 && (
                      <Popover open={modelsOpen} onOpenChange={setModelsOpen}>
                        <PopoverTrigger asChild>
                          <Button type="button" size="xs" variant="outline">
                            {t("Pick model ({count})", { count: modelsList.length })}
                            <ChevronsUpDownIcon className="size-3" aria-hidden="true" />
                          </Button>
                        </PopoverTrigger>
                        <PopoverContent align="end" className="w-72 p-0">
                          <Command>
                            <CommandInput placeholder={t("Filter models…")} />
                            <CommandList>
                              <CommandEmpty>{t("No matching models.")}</CommandEmpty>
                              <CommandGroup>
                                {modelsList.map((m) => (
                                  <CommandItem
                                    key={m}
                                    value={m}
                                    onSelect={() => {
                                      patch({ model: m });
                                      setModelsOpen(false);
                                    }}
                                  >
                                    <span className="truncate font-mono text-xs">{m}</span>
                                  </CommandItem>
                                ))}
                              </CommandGroup>
                            </CommandList>
                          </Command>
                        </PopoverContent>
                      </Popover>
                    )}
                    <Button
                      type="button"
                      size="xs"
                      variant="outline"
                      disabled={fetchingModels || saving}
                      onClick={() => void handleFetchModels()}
                    >
                      {fetchingModels ? <Loader2Icon className="animate-spin" /> : <RefreshCwIcon />}
                      {t("Fetch models")}
                    </Button>
                  </div>
                </div>
                <Input
                  id="pf-model"
                  value={form.model}
                  placeholder="gpt-5.2"
                  disabled={saving}
                  onChange={(e) => patch({ model: e.target.value })}
                  className="font-mono text-xs"
                />
              </div>

              <div className="grid gap-1.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Label htmlFor="pf-api-key">{t("API key")}</Label>
                  {isEditing && profile.has_key && (
                    <Badge
                      variant="outline"
                      className="border-emerald-500/30 bg-emerald-500/10 font-mono text-[11px] text-emerald-700 dark:text-emerald-300"
                    >
                      {profile.key_hint ? t("Key set · {hint}", { hint: profile.key_hint }) : t("Key set")}
                    </Badge>
                  )}
                </div>
                <Input
                  id="pf-api-key"
                  type="password"
                  autoComplete="new-password"
                  value={form.api_key}
                  disabled={saving}
                  placeholder={keyPlaceholder}
                  onChange={(e) => patch({ api_key: e.target.value })}
                  className="font-mono text-xs"
                />
                <p
                  className={
                    routeChanged && !form.api_key.trim()
                      ? "text-xs text-amber-600 dark:text-amber-400"
                      : "text-muted-foreground text-xs"
                  }
                >
                  {t("Changing format, base URL or proxy requires entering the key again.")}
                </p>
              </div>

              <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
                <div className="grid gap-0.5">
                  <Label htmlFor="pf-is-default" className="cursor-pointer">
                    {t("Set as active profile")}
                  </Label>
                  <p className="text-muted-foreground text-xs">
                    {t("Used first for new runs and placed at the head of the failover chain.")}
                  </p>
                </div>
                <Switch
                  id="pf-is-default"
                  checked={form.is_default}
                  disabled={saving}
                  onCheckedChange={(checked) => patch({ is_default: checked })}
                />
              </div>
            </section>

            <Separator />

            {/* 2. Request */}
            <section className="grid gap-3.5">
              <h3 className="text-sm font-semibold">{t("Request")}</h3>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-max-tokens">{t("Max output tokens")}</Label>
                  <Input
                    id="pf-max-tokens"
                    type="number"
                    min={0}
                    value={form.max_tokens}
                    disabled={saving}
                    onChange={(e) => patch({ max_tokens: e.target.value })}
                  />
                  <p className="text-muted-foreground text-xs">{t("0 = do not send max_tokens")}</p>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-max-tokens-field">{t("Max tokens field")}</Label>
                  <Select
                    value={supportsMaxTokensField ? form.max_tokens_field : NONE_SENTINEL}
                    disabled={saving || !supportsMaxTokensField}
                    onValueChange={(v) => patch({ max_tokens_field: v })}
                  >
                    <SelectTrigger id="pf-max-tokens-field" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={NONE_SENTINEL}>{t("max_tokens (default)")}</SelectItem>
                      <SelectItem value="max_completion_tokens">max_completion_tokens</SelectItem>
                    </SelectContent>
                  </Select>
                  {!supportsMaxTokensField && (
                    <p className="text-muted-foreground text-xs">
                      {t("Only applicable to OpenAI-compatible formats.")}
                    </p>
                  )}
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-temperature">{t("Temperature")}</Label>
                  <Input
                    id="pf-temperature"
                    type="text"
                    inputMode="decimal"
                    value={form.temperature}
                    placeholder={t("Not sent")}
                    disabled={saving}
                    onChange={(e) => patch({ temperature: e.target.value })}
                  />
                  <p className="text-muted-foreground text-xs">{t("0–2; leave blank to omit")}</p>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-cw">{t("Context window (K tokens)")}</Label>
                  <Input
                    id="pf-cw"
                    type="number"
                    min={0}
                    max={1000}
                    value={form.context_window_k}
                    disabled={saving}
                    onChange={(e) => patch({ context_window_k: e.target.value })}
                  />
                  <p className="text-muted-foreground text-xs">{t("0 = default 200K (max 1000)")}</p>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-thinking">{t("Thinking mode")}</Label>
                  <Select
                    value={form.thinking_type}
                    disabled={saving}
                    onValueChange={(v) => patch({ thinking_type: v })}
                  >
                    <SelectTrigger id="pf-thinking" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={NONE_SENTINEL}>{t("Not sent (default)")}</SelectItem>
                      <SelectItem value="disabled">disabled</SelectItem>
                      <SelectItem value="enabled">enabled</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-effort">{t("Reasoning effort")}</Label>
                  <Select
                    value={form.reasoning_effort}
                    disabled={saving}
                    onValueChange={(v) => patch({ reasoning_effort: v })}
                  >
                    <SelectTrigger id="pf-effort" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value={NONE_SENTINEL}>{t("Not sent (default)")}</SelectItem>
                      <SelectItem value="low">low</SelectItem>
                      <SelectItem value="medium">medium</SelectItem>
                      <SelectItem value="high">high</SelectItem>
                      <SelectItem value="xhigh">xhigh</SelectItem>
                      <SelectItem value="max">max</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>

              <div className="flex items-center justify-between gap-3 rounded-lg border px-3 py-2.5">
                <div className="grid gap-0.5">
                  <Label htmlFor="pf-streaming" className="cursor-pointer">
                    {t("Streaming responses")}
                  </Label>
                  <p className="text-muted-foreground text-xs">{t("Recommended for lower time-to-first-token.")}</p>
                </div>
                <Switch
                  id="pf-streaming"
                  checked={form.streaming}
                  disabled={saving}
                  onCheckedChange={(checked) => patch({ streaming: checked })}
                />
              </div>
            </section>

            <Separator />

            {/* 3. Routing */}
            <section className="grid gap-3.5">
              <h3 className="text-sm font-semibold">{t("Routing")}</h3>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-proxy">{t("Proxy URL")}</Label>
                  <Input
                    id="pf-proxy"
                    value={form.proxy}
                    placeholder="http://127.0.0.1:7890"
                    disabled={saving}
                    onChange={(e) => patch({ proxy: e.target.value })}
                    className="font-mono text-xs"
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-ua">{t("User-Agent")}</Label>
                  <Input
                    id="pf-ua"
                    value={form.user_agent}
                    placeholder={t("Default User-Agent")}
                    disabled={saving}
                    onChange={(e) => patch({ user_agent: e.target.value })}
                  />
                </div>
              </div>

              <div className="grid gap-1.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Label htmlFor="pf-headers">{t("Custom headers")}</Label>
                  {isEditing && profile.custom_headers_set && (
                    <Badge variant="outline" className="text-[11px]">
                      {t("Saved headers configured")}
                    </Badge>
                  )}
                </div>
                <Textarea
                  id="pf-headers"
                  rows={3}
                  value={form.custom_headers}
                  disabled={saving}
                  placeholder={
                    isEditing && profile.custom_headers_set
                      ? t("Saved headers are kept when left blank. Enter Name: Value lines to replace.")
                      : "X-Custom-Header: value"
                  }
                  onChange={(e) => patch({ custom_headers: e.target.value, clear_custom_headers: false })}
                  className="font-mono text-xs"
                />
                {isEditing && profile.custom_headers_set && (
                  <div className="flex items-center gap-2 pt-0.5">
                    <Checkbox
                      id="pf-clear-headers"
                      checked={form.clear_custom_headers}
                      disabled={saving}
                      onCheckedChange={(checked) =>
                        patch({
                          clear_custom_headers: checked === true,
                          custom_headers: checked === true ? "" : form.custom_headers,
                        })
                      }
                    />
                    <Label htmlFor="pf-clear-headers" className="cursor-pointer text-xs font-normal">
                      {t("Clear saved custom headers")}
                    </Label>
                  </div>
                )}
              </div>

              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-sess-mode">{t("Session header mode")}</Label>
                  <Select
                    value={form.session_header_mode}
                    disabled={saving}
                    onValueChange={(v) => patch({ session_header_mode: v })}
                  >
                    <SelectTrigger id="pf-sess-mode" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="auto">auto</SelectItem>
                      <SelectItem value="custom">custom</SelectItem>
                      <SelectItem value="off">off</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-sess-key">{t("Session header key")}</Label>
                  <Input
                    id="pf-sess-key"
                    value={form.session_header_key}
                    placeholder="X-Session-Id"
                    disabled={saving || form.session_header_mode !== "custom"}
                    onChange={(e) => patch({ session_header_key: e.target.value })}
                    className="font-mono text-xs"
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-sess-recovery">{t("Session recovery mode")}</Label>
                  <Select
                    value={form.session_recovery_mode}
                    disabled={saving}
                    onValueChange={(v) => patch({ session_recovery_mode: v })}
                  >
                    <SelectTrigger id="pf-sess-recovery" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="auto">auto</SelectItem>
                      <SelectItem value="off">off</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-cache-key">{t("Prompt cache key mode")}</Label>
                  <Select
                    value={form.prompt_cache_key_mode}
                    disabled={saving}
                    onValueChange={(v) => patch({ prompt_cache_key_mode: v })}
                  >
                    <SelectTrigger id="pf-cache-key" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="auto">auto</SelectItem>
                      <SelectItem value="session">session</SelectItem>
                      <SelectItem value="off">off</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>
            </section>

            <Separator />

            {/* 4. Limits */}
            <section className="grid gap-3.5">
              <h3 className="text-sm font-semibold">{t("Rate limits")}</h3>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-rps">{t("Requests per second")}</Label>
                  <Input
                    id="pf-rps"
                    type="number"
                    min={0}
                    step="any"
                    value={form.rate_per_second}
                    disabled={saving}
                    onChange={(e) => patch({ rate_per_second: e.target.value })}
                  />
                  <p className="text-muted-foreground text-xs">{t("0 = unlimited")}</p>
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-rpm">{t("Requests per minute")}</Label>
                  <Input
                    id="pf-rpm"
                    type="number"
                    min={0}
                    step="any"
                    value={form.rate_per_minute}
                    disabled={saving}
                    onChange={(e) => patch({ rate_per_minute: e.target.value })}
                  />
                  <p className="text-muted-foreground text-xs">{t("0 = unlimited")}</p>
                </div>
              </div>
            </section>

            <Separator />

            {/* 5. Pricing */}
            <section className="grid gap-3.5">
              <div className="grid gap-0.5">
                <h3 className="text-sm font-semibold">{t("Pricing (EUR per 1M tokens)")}</h3>
                <p className="text-muted-foreground text-xs">
                  {t("Used for cost estimation on the Usage analytics page. Set 0 if unpriced.")}
                </p>
              </div>
              <div className="grid gap-3 sm:grid-cols-2">
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-price-in">{t("Input price")}</Label>
                  <Input
                    id="pf-price-in"
                    type="number"
                    min={0}
                    step="any"
                    value={form.price_input_per_m}
                    disabled={saving}
                    onChange={(e) => patch({ price_input_per_m: e.target.value })}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-price-out">{t("Output price")}</Label>
                  <Input
                    id="pf-price-out"
                    type="number"
                    min={0}
                    step="any"
                    value={form.price_output_per_m}
                    disabled={saving}
                    onChange={(e) => patch({ price_output_per_m: e.target.value })}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-price-cr">{t("Cache read price")}</Label>
                  <Input
                    id="pf-price-cr"
                    type="number"
                    min={0}
                    step="any"
                    value={form.price_cache_read_per_m}
                    disabled={saving}
                    onChange={(e) => patch({ price_cache_read_per_m: e.target.value })}
                  />
                </div>
                <div className="grid gap-1.5">
                  <Label htmlFor="pf-price-cw">{t("Cache write price")}</Label>
                  <Input
                    id="pf-price-cw"
                    type="number"
                    min={0}
                    step="any"
                    value={form.price_cache_write_per_m}
                    disabled={saving}
                    onChange={(e) => patch({ price_cache_write_per_m: e.target.value })}
                  />
                </div>
              </div>
            </section>

            <Separator />

            {/* 6. Pool */}
            <section className="grid gap-3.5">
              <h3 className="text-sm font-semibold">{t("Failover pool")}</h3>
              <div className="grid gap-1.5">
                <Label htmlFor="pf-priority">{t("Priority")}</Label>
                <Input
                  id="pf-priority"
                  type="number"
                  value={form.priority}
                  disabled={saving}
                  onChange={(e) => patch({ priority: e.target.value })}
                />
                <p className="text-muted-foreground text-xs">
                  {t("Higher values are tried earlier after the active profile.")}
                </p>
              </div>
              <div className="grid gap-2.5 sm:grid-cols-2">
                <div className="flex items-center justify-between gap-2 rounded-lg border px-3 py-2.5">
                  <Label htmlFor="pf-pool-exclude" className="cursor-pointer text-xs">
                    {t("Exclude from failover pool")}
                  </Label>
                  <Switch
                    id="pf-pool-exclude"
                    checked={form.pool_exclude}
                    disabled={saving}
                    onCheckedChange={(checked) => patch({ pool_exclude: checked })}
                  />
                </div>
                <div className="flex items-center justify-between gap-2 rounded-lg border px-3 py-2.5">
                  <Label htmlFor="pf-enabled" className="cursor-pointer text-xs">
                    {t("Enabled")}
                  </Label>
                  <Switch
                    id="pf-enabled"
                    checked={form.enabled}
                    disabled={saving}
                    onCheckedChange={(checked) => patch({ enabled: checked })}
                  />
                </div>
              </div>
            </section>

            <Separator />

            {/* 7. Retry override */}
            <section className="grid gap-3.5">
              <h3 className="text-sm font-semibold">{t("Retry override")}</h3>
              <ProfileRetryOverrideEditor value={form.retry} disabled={saving} onChange={(retry) => patch({ retry })} />
            </section>

            {testResult && (
              <Alert variant={testResult.ok ? "default" : "destructive"}>
                {testResult.ok ? (
                  <CheckCircle2Icon className="text-emerald-600 dark:text-emerald-400" />
                ) : (
                  <AlertCircleIcon />
                )}
                <AlertDescription className="font-mono text-xs">
                  {testResult.ok
                    ? t("OK · {latency}ms · {reply}", {
                        latency: testResult.latency_ms ?? 0,
                        reply: testResult.reply ? testResult.reply : "ok",
                      })
                    : (testResult.error ?? t("Connection test failed"))}
                </AlertDescription>
              </Alert>
            )}
          </div>

          <SheetFooter className="bg-muted/30 shrink-0 flex-row flex-wrap items-center justify-between gap-2 border-t px-5 py-3">
            <Button
              type="button"
              variant="outline"
              disabled={testing || saving}
              onClick={() => void handleTestConnection()}
            >
              {testing ? <Loader2Icon className="animate-spin" /> : <PlayIcon />}
              {testing ? t("Testing…") : t("Test connection")}
            </Button>
            <div className="flex items-center gap-2">
              <Button type="button" variant="outline" disabled={saving} onClick={() => onOpenChange(false)}>
                {t("Cancel")}
              </Button>
              <Button type="submit" disabled={saving}>
                {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
                {saving ? t("Saving…") : t("Save")}
              </Button>
            </div>
          </SheetFooter>
        </form>
      </SheetContent>
    </Sheet>
  );
}
