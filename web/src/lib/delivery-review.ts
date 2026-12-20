import type { NotificationDelivery } from "@/lib/types";

// Legacy rows can start at 0. Preserve the server's decimal int64 spelling
// instead of rounding a large revision through a JavaScript number.
export function validDeliveryRevision(value?: string) {
  return (
    typeof value === "string" &&
    /^(0|[1-9]\d{0,18})$/.test(value) &&
    (value.length < 19 || value <= "9223372036854775807")
  );
}

export function reviewReason(value: string) {
  const text = typeof value === "string" ? value.trim() : "";
  const bytes = new TextEncoder().encode(text).byteLength;
  return { text, bytes, valid: bytes > 0 && bytes <= 2000 };
}

export function canReviewDelivery(row: NotificationDelivery, decision: "closed" | "received", stale: boolean) {
  return (
    !stale &&
    row.held === true &&
    validDeliveryRevision(row.review_revision) &&
    !row.reviewed_at &&
    !row.review_decision &&
    (decision === "closed" || (decision === "received" && row.unconfirmed === true))
  );
}
