"use client";

import { useEffect, useReducer } from "react";

import { useRouter } from "next/navigation";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";

import { initialSetupPageState, setupPageReducer } from "./_state/setup-page.reducer";

export default function SetupPage() {
  const router = useRouter();
  const [state, dispatch] = useReducer(setupPageReducer, initialSetupPageState);
  const { password, confirm, setupToken } = state.form;
  // when the initialization state cannot be fetched, do not default to "not initialized" — that would show the setup form to an
  // instance that already has a password, and following it would overwrite the original. Close the entrance instead.
  const { checking, unavailable, submitting: loading, error } = state.status;

  useEffect(() => {
    const controller = new AbortController();
    api
      .authStatus(controller.signal)
      .then(({ initialized }) => {
        if (controller.signal.aborted) return;
        if (initialized === true) {
          router.replace("/login");
          return;
        }
        if (initialized !== false) throw new Error(t("Cannot confirm initialization state"));
        dispatch({ type: "statusChecked" });
      })
      .catch(() => {
        if (controller.signal.aborted) return;
        dispatch({ type: "statusCheckFailed", error: t("Unable to connect to the backend service") });
        dispatch({ type: "statusChecked" });
      });
    return () => controller.abort();
  }, [router]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (checking || unavailable || loading || !setupToken.trim()) return;
    if (password !== confirm) {
      dispatch({ type: "validationFailed", error: t("The two passwords do not match") });
      return;
    }
    if (password.length < 12) {
      dispatch({ type: "validationFailed", error: t("Password must be at least 12 characters") });
      return;
    }
    dispatch({ type: "submitStarted" });
    try {
      const { token } = await api.initPassword(password, setupToken.trim());
      auth.setToken(token);
      router.replace("/dashboard");
    } catch (err) {
      dispatch({ type: "submitFailed", error: err instanceof Error ? err.message : t("Initialization failed") });
    } finally {
      dispatch({ type: "submitFinished" });
    }
  }

  if (checking)
    return (
      <p role="status" suppressHydrationWarning className="text-sm text-muted-foreground">
        {t("Checking login state…")}
      </p>
    );

  return (
    <>
      <div className="space-y-1.5">
        <h1 className="text-xl font-semibold tracking-tight">
          {unavailable ? t("Cannot confirm initialization state") : t("Set initial password")}
        </h1>
        <p className="text-sm leading-relaxed text-muted-foreground">
          {unavailable
            ? t(
                "The backend or database is temporarily unavailable. To avoid overwriting a password already set on this instance, setup is temporarily closed — restore the service and try again.",
              )
            : t("Use the setup token from the server log. Choose a password with at least 12 characters.")}
        </p>
      </div>
      {unavailable ? (
        <div className="flex flex-col gap-4">
          {error && <p className="text-center text-sm text-destructive">{error}</p>}
          <Button type="button" className="w-full" onClick={() => window.location.reload()}>
            {t("Retry")}
          </Button>
        </div>
      ) : (
        <form onSubmit={handleSubmit} className="flex flex-col gap-4">
          <div className="space-y-1.5">
            <Label htmlFor="setup-token">{t("Setup token")}</Label>
            <Input
              id="setup-token"
              type="password"
              spellCheck={false}
              autoCapitalize="none"
              required
              value={setupToken}
              onChange={(e) => dispatch({ type: "formFieldChanged", patch: { setupToken: e.target.value } })}
              placeholder={t("Printed in the server log at startup")}
              autoFocus
              autoComplete="off"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="password">{t("New password")}</Label>
            <Input
              id="password"
              type="password"
              value={password}
              onChange={(e) => dispatch({ type: "formFieldChanged", patch: { password: e.target.value } })}
              placeholder={t("At least 12 characters")}
              required
              minLength={12}
              autoComplete="new-password"
            />
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="confirm">{t("Confirm password")}</Label>
            <Input
              id="confirm"
              type="password"
              value={confirm}
              onChange={(e) => dispatch({ type: "formFieldChanged", patch: { confirm: e.target.value } })}
              placeholder={t("Enter the password again")}
              required
              minLength={12}
              autoComplete="new-password"
            />
          </div>
          {error && (
            <p role="alert" className="text-sm text-destructive">
              {error}
            </p>
          )}
          <Button type="submit" className="w-full" disabled={loading || !setupToken.trim() || !password || !confirm}>
            {loading ? t("Saving...") : t("Set password and sign in")}
          </Button>
          <p className="rounded-md border bg-muted/40 px-3 py-2 text-xs text-muted-foreground">
            {t(
              "Traffic capture is off by default. Enable it in System settings after setup if you need provable HTTP findings — captured traffic is required for findings to prove goals.",
            )}
          </p>
        </form>
      )}
    </>
  );
}
