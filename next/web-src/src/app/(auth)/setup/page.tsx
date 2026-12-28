"use client";

import * as React from "react";

import { useRouter } from "next/navigation";

import { ShieldCheck } from "lucide-react";

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t } from "@/i18n";
import { authApi } from "@/lib/api";

export default function SetupPage() {
  const router = useRouter();
  const [password, setPassword] = React.useState("");
  const [confirm, setConfirm] = React.useState("");
  const [setupToken, setSetupToken] = React.useState("");
  const [error, setError] = React.useState("");
  const [checking, setChecking] = React.useState(true);
  const [unavailable, setUnavailable] = React.useState(false);
  const [loading, setLoading] = React.useState(false);

  React.useEffect(() => {
    const ctl = new AbortController();
    authApi
      .status(ctl.signal)
      .then(({ initialized }) => {
        if (ctl.signal.aborted) return;
        if (initialized === true) {
          router.replace("/login/");
          return;
        }
        setChecking(false);
      })
      .catch(() => {
        if (ctl.signal.aborted) return;
        setUnavailable(true);
        setChecking(false);
      });
    return () => ctl.abort();
  }, [router]);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (password.length < 8) {
      setError(t("Password must be at least 8 characters"));
      return;
    }
    if (password !== confirm) {
      setError(t("The two passwords do not match"));
      return;
    }
    if (!setupToken.trim()) {
      setError(t("Enter the one-time setup token printed by the server at startup"));
      return;
    }
    setLoading(true);
    setError("");
    try {
      await authApi.init(password, setupToken.trim());
      const res = await authApi.login("admin", password);
      // Store the token only after the login succeeds; the login page redirects on token presence.
      window.localStorage.setItem("safeguard_token", res.token);
      window.location.replace("/");
    } catch (err) {
      setError((err as Error).message);
      setLoading(false);
    }
  }

  return (
    <div className="space-y-5">
      <div className="space-y-1">
        <h1 suppressHydrationWarning className="font-semibold text-xl tracking-tight">{t("First-time setup")}</h1>
        <p className="text-muted-foreground text-sm">
          {t(
            "Create the administrator password. The one-time setup token is printed in the server logs on first start.",
          )}
        </p>
      </div>
      {unavailable ? (
        <Alert variant="destructive">
          <AlertTitle>{t("Cannot confirm initialization state")}</AlertTitle>
          <AlertDescription>{t("Unable to connect to the backend service")}</AlertDescription>
        </Alert>
      ) : checking ? (
        <p suppressHydrationWarning className="text-muted-foreground text-sm">{t("Checking the backend service…")}</p>
      ) : (
        <form onSubmit={submit} className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="setup-token">{t("Setup token")}</Label>
            <Input
              id="setup-token"
              autoComplete="off"
              spellCheck={false}
              value={setupToken}
              disabled={loading}
              onChange={(e) => setSetupToken(e.target.value)}
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="setup-password">{t("Administrator password")}</Label>
            <Input
              id="setup-password"
              type="password"
              autoComplete="new-password"
              value={password}
              disabled={loading}
              onChange={(e) => setPassword(e.target.value)}
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="setup-confirm">{t("Confirm password")}</Label>
            <Input
              id="setup-confirm"
              type="password"
              autoComplete="new-password"
              value={confirm}
              disabled={loading}
              onChange={(e) => setConfirm(e.target.value)}
            />
          </div>
          {error && (
            <p role="alert" className="text-destructive text-sm">
              {error}
            </p>
          )}
          <Button type="submit" className="w-full" disabled={loading}>
            <ShieldCheck className="size-4" aria-hidden="true" />
            {loading ? t("Creating…") : t("Create administrator password")}
          </Button>
        </form>
      )}
    </div>
  );
}
