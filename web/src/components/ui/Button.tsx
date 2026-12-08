import { ButtonHTMLAttributes, forwardRef } from "react";
import { cn } from "../../lib/cn";

export type ButtonVariant = "primary" | "secondary" | "ghost" | "danger";
export type ButtonSize = "xs" | "sm" | "md" | "icon-xs" | "icon-sm";

const VARIANT_CLS: Record<ButtonVariant, string> = {
  primary:
    "bg-inverse text-ink-inverse hover:opacity-90 active:opacity-80 border border-transparent",
  secondary:
    "bg-surface text-ink-primary border border-edge hover:bg-subtle hover:border-edge-strong",
  ghost:
    "bg-transparent text-ink-secondary border border-transparent hover:bg-subtle hover:text-ink-primary",
  danger:
    "bg-rose-500/10 text-rose-700 dark:text-rose-300 border border-rose-500/30 hover:bg-rose-500/15",
};

const SIZE_CLS: Record<ButtonSize, string> = {
  xs: "h-7 px-2.5 text-xs gap-1.5 rounded-md",
  sm: "h-8 px-3 text-xs gap-1.5 rounded-lg",
  md: "h-9 px-3.5 text-[13px] gap-1.5 rounded-lg",
  "icon-xs": "h-7 w-7 p-0 rounded-md",
  "icon-sm": "h-8 w-8 p-0 rounded-lg",
};

export interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
  variant?: ButtonVariant;
  size?: ButtonSize;
}

/** Standardized action button with semantic surface/ink tokens and uniform heights. */
export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
  { variant = "secondary", size = "sm", type = "button", className, ...props },
  ref
) {
  return (
    <button
      ref={ref}
      type={type}
      className={cn(
        "inline-flex items-center justify-center font-medium transition-colors whitespace-nowrap disabled:opacity-45 disabled:pointer-events-none focus:outline-none focus-visible:ring-2 focus-visible:ring-ink-primary/20",
        VARIANT_CLS[variant],
        SIZE_CLS[size],
        className
      )}
      {...props}
    />
  );
});
