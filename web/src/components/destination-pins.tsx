"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { snapshotLabel, useSnapshot } from "@/hooks/use-snapshot";
import { t } from "@/i18n";
import { api } from "@/lib/api";
import { formatShortDateTime } from "@/lib/format";
import type { DestinationPin, PinScope } from "@/lib/types";

function scopeLabel(scope: PinScope) {
  return scope.kind === "tasks" ? t("Task #{id}", { id: scope.id }) : t("Conversation #{id}", { id: scope.id });
}

function pinLabel(pin: DestinationPin) {
  return `#${pin.id} · ${pin.host} · ${pin.port || t("All ports")} · v${pin.version}`;
}

export function DestinationPins({ scope }: { scope: PinScope }) {
  const [open, setOpen] = React.useState(false);
  return (
    <details className="min-w-0 rounded-md border p-3 text-sm" onToggle={(e) => setOpen(e.currentTarget.open)}>
      <summary className="cursor-pointer">
        {t("Destination bindings")} · {scopeLabel(scope)}
      </summary>
      {open && <Bindings key={`${scope.kind}:${scope.id}`} scope={scope} />}
    </details>
  );
}

function Bindings({ scope }: { scope: PinScope }) {
  const pins = useSnapshot(`${scope.kind}:${scope.id}`, (signal) => api.destinationPins(scope, signal), 15000);
  const [busy, setBusy] = React.useState(false);
  const [requested, setRequested] = React.useState<DestinationPin>();
  const receipt = pins.value?.find((pin) => pin.id === requested?.id);
  const active = pins.value?.filter((pin) => pin.status === "active");

  async function revoke(pin: DestinationPin) {
    if (busy || pins.error || pin.status !== "active") return;
    if (
      !window.confirm(
        `${t("Revoke")} · ${scopeLabel(scope)}\n${pinLabel(pin)}\n${pin.pinned_ips?.join(", ") ?? ""}\n${t("Other bindings may still apply. Running calls are not stopped.")}`,
      )
    )
      return;
    setBusy(true);
    setRequested(pin);
    try {
      await api.revokeDestinationPin(scope, pin.id);
    } catch {
      // The response can be lost after commit. Display only the refreshed state.
    } finally {
      await pins.refresh(true);
      setBusy(false);
    }
  }

  return (
    <div className="mt-3 space-y-3 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center gap-2 text-xs">
        {snapshotLabel(pins)}
        <Button variant="outline" size="sm" disabled={busy} onClick={() => pins.refresh()}>
          {t("Refresh")}
        </Button>
      </div>
      <p>{t("Other bindings may still apply. Running calls are not stopped.")}</p>
      {requested && (
        <p role="status" className="font-medium">
          {pinLabel(requested)} ·{" "}
          {busy
            ? t("Pending")
            : pins.error || !receipt
              ? t("Receipt unknown")
              : receipt.status === "revoked"
                ? t("Revoked")
                : receipt.status === "active"
                  ? t("Active")
                  : t("Superseded")}
        </p>
      )}
      {active?.length === 0 && !pins.error && <p>{t("No active bindings")}</p>}
      <ul className="max-h-80 divide-y overflow-y-auto">
        {active?.map((pin) => (
          <li key={pin.id} className="flex flex-wrap items-start justify-between gap-3 py-2">
            <div className="min-w-0">
              <strong>{pinLabel(pin)}</strong>
              <p>{pin.pinned_ips?.join(", ") || t("Addresses unavailable")}</p>
              {pin.name_only_effective && <p>{t("The proxy chooses the address. Only the name is bound.")}</p>}
              <span className="text-muted-foreground text-xs">{formatShortDateTime(pin.created_at)}</span>
            </div>
            <Button size="sm" variant="outline" disabled={busy || !!pins.error} onClick={() => revoke(pin)}>
              {t("Revoke")} #{pin.id}
            </Button>
          </li>
        ))}
      </ul>
    </div>
  );
}
