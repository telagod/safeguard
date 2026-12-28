"use client";

import * as React from "react";

import { AlertCircleIcon, CheckCircle2Icon, Loader2Icon, PlayIcon, SaveIcon } from "lucide-react";
import { toast } from "sonner";

import { emptySecretState, type SecretFieldState, SecretInput, serializeSecretField } from "@/components/secret-input";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { toneClasses } from "@/lib/status";
import type { IntelSettings, IntelTestResult, PublicIntel, WebSearchSettings } from "@/lib/types";
import { cn } from "@/lib/utils";

function TestResultInline({ result }: { result: IntelTestResult | null }) {
  if (!result) return null;
  return (
    <span
      role="status"
      className={cn(
        "inline-flex items-center gap-1.5 rounded-md border px-2.5 py-1 text-xs",
        result.ok ? toneClasses.green : toneClasses.red,
      )}
    >
      {result.ok ? (
        <>
          <CheckCircle2Icon className="size-3.5 shrink-0" aria-hidden="true" />
          {result.message ? result.message : t("Connection OK")}
        </>
      ) : (
        <>
          <AlertCircleIcon className="size-3.5 shrink-0" aria-hidden="true" />
          {result.error ? result.error : t("Test failed")}
        </>
      )}
    </span>
  );
}

export function IntelSection({ intel, onSaved }: { intel: PublicIntel; onSaved: () => Promise<void> }) {
  // Web search
  const [wsEnabled, setWsEnabled] = React.useState(intel.web_search.enabled);
  const [wsProvider, setWsProvider] = React.useState<WebSearchSettings["provider"]>(
    (intel.web_search.provider as WebSearchSettings["provider"]) || "ddgs",
  );
  const [braveKey, setBraveKey] = React.useState<SecretFieldState>(emptySecretState);
  const [tavilyKey, setTavilyKey] = React.useState<SecretFieldState>(emptySecretState);
  const [keenableKey, setKeenableKey] = React.useState<SecretFieldState>(emptySecretState);
  const [keenableTitle, setKeenableTitle] = React.useState(intel.web_search.keenable_title ?? "SAFEGUARD");
  const [wsProxy, setWsProxy] = React.useState<SecretFieldState>(emptySecretState);

  // Shodan
  const [shodanEnabled, setShodanEnabled] = React.useState(intel.shodan.enabled);
  const [shodanKey, setShodanKey] = React.useState<SecretFieldState>(emptySecretState);
  const [shodanProxy, setShodanProxy] = React.useState<SecretFieldState>(emptySecretState);

  // FOFA
  const [fofaEnabled, setFofaEnabled] = React.useState(intel.fofa.enabled);
  const [fofaEmail, setFofaEmail] = React.useState(intel.fofa.email ?? "");
  const [fofaKey, setFofaKey] = React.useState<SecretFieldState>(emptySecretState);
  const [fofaProxy, setFofaProxy] = React.useState<SecretFieldState>(emptySecretState);

  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");
  const [testingProvider, setTestingProvider] = React.useState<string | null>(null);
  const [wsTest, setWsTest] = React.useState<IntelTestResult | null>(null);
  const [shodanTest, setShodanTest] = React.useState<IntelTestResult | null>(null);
  const [fofaTest, setFofaTest] = React.useState<IntelTestResult | null>(null);

  const lastKey = React.useRef("");
  React.useEffect(() => {
    const key = JSON.stringify(intel);
    if (key === lastKey.current) return;
    lastKey.current = key;
    setWsEnabled(intel.web_search.enabled);
    setWsProvider((intel.web_search.provider as WebSearchSettings["provider"]) || "ddgs");
    setKeenableTitle(intel.web_search.keenable_title ?? "SAFEGUARD");
    setShodanEnabled(intel.shodan.enabled);
    setFofaEnabled(intel.fofa.enabled);
    setFofaEmail(intel.fofa.email ?? "");
  }, [intel]);

  function buildIntelPayload(): IntelSettings {
    const bKey = serializeSecretField(braveKey);
    const tKey = serializeSecretField(tavilyKey);
    const kKey = serializeSecretField(keenableKey);
    const wp = serializeSecretField(wsProxy);
    const sk = serializeSecretField(shodanKey);
    const sp = serializeSecretField(shodanProxy);
    const fk = serializeSecretField(fofaKey);
    const fp = serializeSecretField(fofaProxy);

    return {
      web_search: {
        enabled: wsEnabled,
        provider: wsProvider,
        keenable_title: keenableTitle.trim(),
        ...(bKey !== undefined ? { brave_key: bKey } : {}),
        ...(tKey !== undefined ? { tavily_key: tKey } : {}),
        ...(kKey !== undefined ? { keenable_key: kKey } : {}),
        ...(wp !== undefined ? { proxy: wp } : {}),
      },
      shodan: {
        enabled: shodanEnabled,
        ...(sk !== undefined ? { api_key: sk } : {}),
        ...(sp !== undefined ? { proxy: sp } : {}),
      },
      fofa: {
        enabled: fofaEnabled,
        email: fofaEmail.trim(),
        ...(fk !== undefined ? { api_key: fk } : {}),
        ...(fp !== undefined ? { proxy: fp } : {}),
      },
    };
  }

  async function handleSave(e: React.FormEvent) {
    e.preventDefault();
    setSaving(true);
    setError("");
    try {
      await api.putSettings({ intel: buildIntelPayload() } as unknown as Record<string, unknown>);
      setBraveKey(emptySecretState());
      setTavilyKey(emptySecretState());
      setKeenableKey(emptySecretState());
      setWsProxy(emptySecretState());
      setShodanKey(emptySecretState());
      setShodanProxy(emptySecretState());
      setFofaKey(emptySecretState());
      setFofaProxy(emptySecretState());
      toast.success(t("External intelligence settings saved"));
      await onSaved();
    } catch (err) {
      const msg = (err as Error).message;
      setError(msg);
      toast.error(msg);
    } finally {
      setSaving(false);
    }
  }

  async function handleTest(provider: "web_search" | "shodan" | "fofa") {
    setTestingProvider(provider);
    const full = buildIntelPayload();
    let cardPayload: Record<string, unknown>;
    if (provider === "web_search") cardPayload = { web_search: full.web_search };
    else if (provider === "shodan") cardPayload = { shodan: full.shodan };
    else cardPayload = { fofa: full.fofa };

    try {
      const res = await api.testIntel(provider, { intel: cardPayload });
      if (provider === "web_search") setWsTest(res);
      else if (provider === "shodan") setShodanTest(res);
      else setFofaTest(res);
    } catch (err) {
      const res = { ok: false, error: (err as Error).message };
      if (provider === "web_search") setWsTest(res);
      else if (provider === "shodan") setShodanTest(res);
      else setFofaTest(res);
    } finally {
      setTestingProvider(null);
    }
  }

  return (
    <form noValidate onSubmit={(e) => void handleSave(e)} className="grid gap-4">
      <div className="bg-muted/30 text-muted-foreground rounded-lg border p-3.5 text-xs leading-relaxed">
        {t(
          "All external intelligence helpers are disabled by default. Credentials are encrypted at rest and queried strictly from the host side — they never enter the sandbox. Once enabled here, each run can individually opt in to external intelligence helpers.",
        )}
      </div>

      {error && (
        <Alert variant="destructive">
          <AlertCircleIcon />
          <AlertDescription>{error}</AlertDescription>
        </Alert>
      )}

      {/* Web search */}
      <Card>
        <CardHeader>
          <CardTitle>{t("Web search")}</CardTitle>
          <CardDescription>{t("Host-side web search provider for public reconnaissance.")}</CardDescription>
          <CardAction>
            <div className="flex items-center gap-2">
              <Label htmlFor="intel-ws-enabled" className="cursor-pointer text-xs">
                {t("Enabled")}
              </Label>
              <Switch id="intel-ws-enabled" checked={wsEnabled} disabled={saving} onCheckedChange={setWsEnabled} />
            </div>
          </CardAction>
        </CardHeader>
        <CardContent className="grid gap-3.5">
          <div className="grid gap-1.5">
            <Label htmlFor="intel-ws-provider">{t("Provider")}</Label>
            <Select
              value={wsProvider}
              disabled={saving}
              onValueChange={(v) => setWsProvider(v as WebSearchSettings["provider"])}
            >
              <SelectTrigger id="intel-ws-provider" className="w-full sm:max-w-xs">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="ddgs">{t("DuckDuckGo (ddgs, no key required)")}</SelectItem>
                <SelectItem value="brave-free">brave-free</SelectItem>
                <SelectItem value="tavily">tavily</SelectItem>
                <SelectItem value="keenable">keenable</SelectItem>
              </SelectContent>
            </Select>
          </div>

          {wsProvider === "brave-free" && (
            <SecretInput
              id="intel-ws-brave-key"
              label={t("Brave API key")}
              isSet={intel.web_search.brave_key_set}
              hint={intel.web_search.brave_key_hint}
              state={braveKey}
              disabled={saving}
              placeholder={t("Required for brave-free")}
              onChange={setBraveKey}
            />
          )}

          {wsProvider === "tavily" && (
            <SecretInput
              id="intel-ws-tavily-key"
              label={t("Tavily API key")}
              isSet={intel.web_search.tavily_key_set}
              hint={intel.web_search.tavily_key_hint}
              state={tavilyKey}
              disabled={saving}
              placeholder={t("Required for tavily")}
              onChange={setTavilyKey}
            />
          )}

          {wsProvider === "keenable" && (
            <div className="grid gap-3">
              <SecretInput
                id="intel-ws-keenable-key"
                label={t("Keenable API key")}
                isSet={intel.web_search.keenable_key_set}
                hint={intel.web_search.keenable_key_hint}
                state={keenableKey}
                disabled={saving}
                onChange={setKeenableKey}
              />
              <div className="grid gap-1.5">
                <Label htmlFor="intel-ws-keenable-title">{t("Keenable title")}</Label>
                <Input
                  id="intel-ws-keenable-title"
                  value={keenableTitle}
                  disabled={saving}
                  placeholder="SAFEGUARD"
                  onChange={(e) => setKeenableTitle(e.target.value)}
                />
              </div>
            </div>
          )}

          <SecretInput
            id="intel-ws-proxy"
            label={t("Proxy (optional)")}
            isSet={intel.web_search.proxy_set}
            hint={intel.web_search.proxy_hint}
            state={wsProxy}
            disabled={saving}
            placeholder="http://127.0.0.1:7890"
            onChange={setWsProxy}
          />

          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={testingProvider !== null || saving}
              onClick={() => void handleTest("web_search")}
            >
              {testingProvider === "web_search" ? <Loader2Icon className="animate-spin" /> : <PlayIcon />}
              {t("Test web search")}
            </Button>
            <TestResultInline result={wsTest} />
          </div>
        </CardContent>
      </Card>

      {/* Shodan */}
      <Card>
        <CardHeader>
          <CardTitle>Shodan</CardTitle>
          <CardDescription>{t("Query internet-facing host and service banners via Shodan.")}</CardDescription>
          <CardAction>
            <div className="flex items-center gap-2">
              <Label htmlFor="intel-shodan-enabled" className="cursor-pointer text-xs">
                {t("Enabled")}
              </Label>
              <Switch
                id="intel-shodan-enabled"
                checked={shodanEnabled}
                disabled={saving}
                onCheckedChange={setShodanEnabled}
              />
            </div>
          </CardAction>
        </CardHeader>
        <CardContent className="grid gap-3.5">
          <SecretInput
            id="intel-shodan-key"
            label={t("Shodan API key")}
            isSet={intel.shodan.api_key_set}
            hint={intel.shodan.api_key_hint}
            state={shodanKey}
            disabled={saving}
            placeholder={t("Required when Shodan is enabled")}
            onChange={setShodanKey}
          />
          <SecretInput
            id="intel-shodan-proxy"
            label={t("Proxy (optional)")}
            isSet={intel.shodan.proxy_set}
            hint={intel.shodan.proxy_hint}
            state={shodanProxy}
            disabled={saving}
            placeholder="http://127.0.0.1:7890"
            onChange={setShodanProxy}
          />
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={testingProvider !== null || saving}
              onClick={() => void handleTest("shodan")}
            >
              {testingProvider === "shodan" ? <Loader2Icon className="animate-spin" /> : <PlayIcon />}
              {t("Test Shodan")}
            </Button>
            <TestResultInline result={shodanTest} />
          </div>
        </CardContent>
      </Card>

      {/* FOFA */}
      <Card>
        <CardHeader>
          <CardTitle>FOFA</CardTitle>
          <CardDescription>{t("Query asset fingerprints and exposed services via FOFA.")}</CardDescription>
          <CardAction>
            <div className="flex items-center gap-2">
              <Label htmlFor="intel-fofa-enabled" className="cursor-pointer text-xs">
                {t("Enabled")}
              </Label>
              <Switch
                id="intel-fofa-enabled"
                checked={fofaEnabled}
                disabled={saving}
                onCheckedChange={setFofaEnabled}
              />
            </div>
          </CardAction>
        </CardHeader>
        <CardContent className="grid gap-3.5">
          <div className="grid gap-1.5">
            <Label htmlFor="intel-fofa-email">{t("FOFA email")}</Label>
            <Input
              id="intel-fofa-email"
              type="email"
              value={fofaEmail}
              disabled={saving}
              placeholder="security@example.com"
              onChange={(e) => setFofaEmail(e.target.value)}
            />
          </div>
          <SecretInput
            id="intel-fofa-key"
            label={t("FOFA API key")}
            isSet={intel.fofa.api_key_set}
            hint={intel.fofa.api_key_hint}
            state={fofaKey}
            disabled={saving}
            placeholder={t("Required when FOFA is enabled")}
            onChange={setFofaKey}
          />
          <SecretInput
            id="intel-fofa-proxy"
            label={t("Proxy (optional)")}
            isSet={intel.fofa.proxy_set}
            hint={intel.fofa.proxy_hint}
            state={fofaProxy}
            disabled={saving}
            placeholder="http://127.0.0.1:7890"
            onChange={setFofaProxy}
          />
          <div className="flex flex-wrap items-center gap-2">
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={testingProvider !== null || saving}
              onClick={() => void handleTest("fofa")}
            >
              {testingProvider === "fofa" ? <Loader2Icon className="animate-spin" /> : <PlayIcon />}
              {t("Test FOFA")}
            </Button>
            <TestResultInline result={fofaTest} />
          </div>
        </CardContent>
      </Card>

      <div>
        <Button type="submit" disabled={saving}>
          {saving ? <Loader2Icon className="animate-spin" /> : <SaveIcon />}
          {saving ? t("Saving…") : t("Save intelligence settings")}
        </Button>
      </div>
    </form>
  );
}
