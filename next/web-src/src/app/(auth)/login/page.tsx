"use client";

import * as React from "react";

import { useRouter } from "next/navigation";

import { ShieldCheck } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t } from "@/i18n";
import { api, authApi } from "@/lib/api";
import { auth } from "@/lib/auth";

// The single admin account. The backend's Login only checks the password;
// the username field is kept because the payload carries it.
const DEFAULT_USERNAME = "admin";

export default function LoginPage() {
  const router = useRouter();
  const [password, setPassword] = React.useState("");
  const [error, setError] = React.useState("");
  const [checking, setChecking] = React.useState(true);
  const [loading, setLoading] = React.useState(false);

  React.useEffect(() => {
    if (auth.getToken()) {
      window.location.replace("/");
      return;
    }
    authApi
      .status()
      .then(({ initialized }) => {
        if (initialized === false) router.replace("/setup/");
      })
      .catch(() => setError(t("Unable to connect to the backend service")))
      .finally(() => setChecking(false));
  }, [router]);

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    if (!password) {
      setError(t("Enter the password"));
      return;
    }
    setLoading(true);
    setError("");
    try {
      const res = await authApi.login(DEFAULT_USERNAME, password);
      auth.setToken(res.token);
      window.location.replace("/");
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setLoading(false);
    }
  }

  return (
    <div className="space-y-5">
      <div className="space-y-1">
        <h1 suppressHydrationWarning className="font-semibold text-xl tracking-tight">{t("Sign in")}</h1>
        <p className="text-muted-foreground text-sm">{t("Enter the administrator password to open the console.")}</p>
      </div>
      {checking ? (
        <p suppressHydrationWarning className="text-muted-foreground text-sm">{t("Checking the backend service…")}</p>
      ) : (
        <form onSubmit={submit} className="space-y-4">
          <div className="space-y-1.5">
            <Label htmlFor="login-password">{t("Password")}</Label>
            <Input
              id="login-password"
              type="password"
              autoComplete="current-password"
              autoFocus
              value={password}
              disabled={loading}
              onChange={(e) => setPassword(e.target.value)}
            />
          </div>
          {error && (
            <p role="alert" className="text-destructive text-sm">
              {error}
            </p>
          )}
          <Button type="submit" className="w-full" disabled={loading}>
            <ShieldCheck className="size-4" aria-hidden="true" />
            {loading ? t("Signing in…") : t("Sign in")}
          </Button>
        </form>
      )}
    </div>
  );
}
