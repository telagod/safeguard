"use client";

import * as React from "react";

import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { t } from "@/i18n";
import { ApiError, api } from "@/lib/api";
import { canReviewDelivery, reviewReason } from "@/lib/delivery-review";
import { formatShortDateTime } from "@/lib/format";
import type { NotificationDelivery } from "@/lib/types";

// Translate only internal hold messages. Keep provider details verbatim.
export function deliveryHoldMessage(row: NotificationDelivery) {
  if (!row.held) return row.last_error;
  switch (row.last_error) {
    case "Held: delivery acknowledgement could not be confirmed":
      return t("No delivery receipt was recorded.");
    case "Held: delivery acknowledgement unknown before upgrade":
      return t("The delivery receipt was missing before the upgrade.");
    case "Held: recipient and scope were not recorded before migration":
      return t("The previous version did not record the recipient or scope.");
    case "Held: notification recipient or event scope has changed or cannot be verified":
      return t("The recipient or scope changed or could not be verified.");
    case "Held: task archived":
      return t("The task was archived.");
    default:
      return row.last_error;
  }
}

export function DeliveryReview({
  row,
  close,
  changed,
}: {
  row: NotificationDelivery;
  close: () => void;
  changed: () => void;
}) {
  const [reason, setReason] = React.useState("");
  const [sending, setSending] = React.useState(false);
  const [error, setError] = React.useState("");
  const [stale, setStale] = React.useState(false);
  const id = React.useId();
  const [choice, setChoice] = React.useState<"closed" | "received">();
  const write = React.useRef(false);
  const decision = row.unconfirmed ? choice : "closed";
  const { bytes: size, valid } = reviewReason(reason);
  const ready = decision && !sending && valid && canReviewDelivery(row, decision, stale);
  async function save() {
    if (!ready || !decision || !row.review_revision || write.current) return;
    write.current = true;
    setSending(true);
    setError("");
    try {
      const receipt = await api.notifyReviewDelivery(row.id, row.review_revision, decision, reason);
      if (receipt?.ok !== true) throw new Error();
      toast.success(t("Review saved"));
      changed();
      close();
    } catch (e) {
      // A lost response might follow a final decision. Keep a copyable
      // draft attached to its original row until the operator reopens it.
      setStale(true);
      setError(
        e instanceof ApiError && (e.status === 412 || e.status === 428)
          ? t("Request changed. Review it again.")
          : t("Review unconfirmed. Close this dialog and check the delivery log."),
      );
      changed();
    } finally {
      write.current = false;
      setSending(false);
    }
  }
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !sending) close();
      }}
    >
      <DialogContent className="max-h-[90dvh] overflow-auto">
        <DialogHeader>
          <DialogTitle>
            {t("Review delivery")} #{row.id}
          </DialogTitle>
          <DialogDescription>
            {row.unconfirmed
              ? t("Delivery is uncertain. Verify receipt with the recipient before confirming.")
              : t("This delivery was held because its original audience could not be verified.")}{" "}
            {t("This decision is final and never sends a message.")}
          </DialogDescription>
        </DialogHeader>
        <div className="bg-muted/60 space-y-1 rounded-md p-3 text-sm [overflow-wrap:anywhere]">
          <p className="font-medium">{row.title || t("(untitled)")}</p>
          <p>
            {row.channel_name} · {formatShortDateTime(row.created_at, { year: true })}
          </p>
          {row.last_error && (
            <p className="text-muted-foreground text-xs" title={row.last_error}>
              {deliveryHoldMessage(row)}
            </p>
          )}
        </div>
        {row.unconfirmed && (
          <fieldset className="grid min-w-0 gap-1" disabled={stale || sending}>
            <legend className="mb-1 font-medium text-sm">{t("Review decision")}</legend>
            {(["closed", "received"] as const).map((value) => (
              <label
                key={value}
                className="flex min-h-10 cursor-pointer items-center gap-2 rounded-lg border px-3 py-2 text-sm has-checked:border-primary has-checked:bg-muted has-disabled:cursor-default has-disabled:opacity-70"
              >
                <input
                  type="radio"
                  name={id + "-decision"}
                  value={value}
                  checked={choice === value}
                  required
                  onChange={() => setChoice(value)}
                  className="size-4 shrink-0 accent-primary"
                />
                {value === "closed" ? t("Close without sending") : t("Confirm receipt")}
              </label>
            ))}
          </fieldset>
        )}
        <div className="space-y-2">
          <Label htmlFor={id}>{t("Review reason")}</Label>
          <Textarea
            id={id}
            rows={3}
            value={reason}
            onChange={(event) => setReason(event.target.value)}
            maxLength={2000}
            required
            disabled={sending}
            readOnly={stale}
            aria-invalid={size > 2000}
            aria-describedby={id + "-size"}
          />
          <p id={id + "-size"} className={size > 2000 ? "text-destructive text-xs" : "text-muted-foreground text-xs"}>
            {size} / 2000 {t("bytes")}
          </p>
        </div>
        {error && (
          <p role="alert" className="text-destructive text-sm [overflow-wrap:anywhere]">
            {error}
          </p>
        )}
        <DialogFooter className="flex-wrap">
          <Button variant="ghost" disabled={sending} onClick={close}>
            {t("Cancel")}
          </Button>
          <Button
            className="h-auto min-h-10 max-w-full whitespace-normal py-2 sm:min-h-9"
            disabled={!ready}
            onClick={() => void save()}
          >
            {row.unconfirmed ? t("Save review") : t("Close without sending")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
