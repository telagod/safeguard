import { type ClassValue, clsx } from "clsx";
import { twMerge } from "tailwind-merge";

import { intlLocale } from "@/i18n";

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

// Read-only lists may contain repeated labels or rows without an ID. Count
// duplicates per identity so inserting another item does not change their keys.
// Editable rows need their own persistent IDs instead.
export function mapOccurrences<T, R>(
  items: readonly T[],
  identity: (item: T) => string,
  render: (item: T, key: string, index: number) => R,
): R[] {
  const counts = new Map<string, number>();
  return items.map((item, index) => {
    const id = identity(item);
    const occurrence = counts.get(id) ?? 0;
    counts.set(id, occurrence + 1);
    return render(item, `${occurrence}:${id}`, index);
  });
}

// Helper for onInteractOutside close decisions in sheets/dialogs (Sheet/Dialog).
//
// Background: Radix popovers inside a sheet (Select dropdowns, DropdownMenu, Popover, etc.)
// portal outside the sheet. With a popover open, clicking the overlay or outside the sheet
// to dismiss it makes this one pointerdown get handled by both the Select and the Sheet
// DismissableLayers; Select closes first as a discrete event React flushes synchronously, so
// by the time Sheet's handler runs the popover's data-state has long flipped to closed — detecting "right now" whether a popover is open is inherently unreliable (verified empirically).
//
// Correct approach: Radix listens for pointerdown in the bubble phase; we record in the
// capture phase (earlier) whether any popover is open right now, and onInteractOutside reads that recorded value to decide whether to allow closing.
function isRadixOverlayOpenNow(): boolean {
  if (typeof document === "undefined") return false;
  return !!document.querySelector(
    [
      "[data-slot='select-trigger'][data-state='open']",
      "[data-slot='select-content'][data-state='open']",
      "[role='listbox'][data-state='open']",
      "[data-radix-popper-content-wrapper]",
      // Base UI Combobox popup (New task sheet etc.): open state is data-open, not data-state.
      "[data-slot='combobox-content'][data-open]",
      // An open menu-type trigger (DropdownMenu etc.). Only triggers that announce a popup count: the trigger of the
      // open sheet/dialog itself (aria-haspopup="dialog") and an expanded Collapsible/Accordion (no aria-haspopup) also
      // carry aria-expanded + data-state=open, and counting them would stop every overlay click from closing that sheet/dialog.
      // A Popover trigger is aria-haspopup="dialog" too; its open content is already matched by the popper wrapper above.
      "[aria-haspopup]:not([aria-haspopup='dialog'])[aria-expanded='true'][data-state='open']",
    ].join(","),
  );
}

let overlayOpenAtLastPointerDown = false;
if (typeof document !== "undefined") {
  document.addEventListener(
    "pointerdown",
    () => {
      overlayOpenAtLastPointerDown = isRadixOverlayOpenNow();
    },
    true, // capture: record before Radix's bubble-phase pointerdown handlers
  );
}

// The event Radix passes to a Dialog/Sheet onInteractOutside handler (pointer-down-outside or focus-outside).
type InteractOutsideEvent = { detail: { originalEvent: Event }; preventDefault(): void };

// preventDismissUnlessOverlayClick is the shared onInteractOutside guard of SheetContent and DialogContent.
// The only outside interaction it lets close the sheet/dialog: a click on its own overlay (the gray backdrop,
// matched by overlaySlot) while no Radix popover (Select dropdown etc.) was open at that pointerdown.
// Everything else is blocked (Esc and the ✕ button still close it):
//  · clicking an option in the popover → destination is not the overlay → blocked;
//  · clicking inside the sheet/dialog or on the overlay to dismiss an open popover → a popover was open →
//    blocked (dismiss only the popover, keep the sheet/dialog and what was typed in it);
//  · when the popover closes, Radix misreads the focus move as focus leaving → destination is not the overlay → blocked.
export function preventDismissUnlessOverlayClick(
  e: InteractOutsideEvent,
  overlaySlot: "sheet-overlay" | "dialog-overlay",
): void {
  const target = e.detail.originalEvent.target as Element | null;
  const onOverlay = !!target?.closest?.(`[data-slot='${overlaySlot}']`);
  if (!onOverlay || overlayOpenAtLastPointerDown) e.preventDefault();
}

// copyText writes text to the clipboard and returns whether it succeeded.
// Background: navigator.clipboard is only available in secure contexts (HTTPS /
// localhost); it is undefined when accessed via IP + HTTP, so we fall back to execCommand("copy").
export async function copyText(text: string): Promise<boolean> {
  if (navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch {
      // continue with the fallback
    }
  }
  try {
    const textarea = document.createElement("textarea");
    textarea.value = text;
    textarea.style.position = "fixed";
    textarea.style.left = "-9999px";
    textarea.style.top = "0";
    const previous = document.activeElement;
    document.body.appendChild(textarea);
    try {
      textarea.focus();
      textarea.select();
      return document.execCommand("copy");
    } finally {
      // Never leave clipboard contents in a hidden field after a failed copy.
      textarea.value = "";
      textarea.remove();
      if (previous instanceof HTMLElement && previous.isConnected) previous.focus({ preventScroll: true });
    }
  } catch {
    return false;
  }
}

export const getInitials = (str: string): string => {
  if (typeof str !== "string" || !str.trim()) return "?";

  return (
    str
      .trim()
      .split(/\s+/)
      .filter(Boolean)
      .map((word) => word[0])
      .join("")
      .toUpperCase() || "?"
  );
};

export function formatCurrency(
  amount: number,
  opts?: {
    currency?: string;
    locale?: string;
    minimumFractionDigits?: number;
    maximumFractionDigits?: number;
    noDecimals?: boolean;
  },
) {
  const {
    currency = "USD",
    locale = intlLocale,
    minimumFractionDigits,
    maximumFractionDigits,
    noDecimals,
  } = opts ?? {};

  const formatOptions: Intl.NumberFormatOptions = {
    style: "currency",
    currency,
    minimumFractionDigits: noDecimals ? 0 : minimumFractionDigits,
    maximumFractionDigits: noDecimals ? 0 : maximumFractionDigits,
  };

  return new Intl.NumberFormat(locale, formatOptions).format(amount);
}
