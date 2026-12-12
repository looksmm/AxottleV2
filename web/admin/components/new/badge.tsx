"use client";

import theme from "./button-theme/classes.json";

import { forwardRef, type HTMLAttributes } from "react";
import { cn } from "./utils";

type Tone = "neutral" | "ok" | "warn" | "crit" | "info" | "accent" | "muted";

const toneClasses: Record<Tone, string> = {
  neutral: theme.badgeNeutral,
  ok: theme.badgeOk,
  warn: "bg-[var(--axo-status-warn-soft)] text-[var(--axo-status-warn)] border-transparent",
  crit: "bg-[var(--axo-status-crit-soft)] text-[var(--axo-status-crit)] border-transparent",
  info: "bg-[var(--axo-status-info-soft)] text-[var(--axo-status-info)] border-transparent",
  accent: theme.badgeAccent,
  muted: "bg-[var(--axo-status-mute-soft)] text-[var(--axo-text-muted)] border-transparent",
};

export interface BadgeProps extends HTMLAttributes<HTMLSpanElement> {
  tone?: Tone;
  dot?: boolean;
  pulse?: "none" | "ok" | "crit";
  size?: "sm" | "md";
}

export const Badge = forwardRef<HTMLSpanElement, BadgeProps>(function Badge(
  { className, tone = "neutral", dot, pulse = "none", size = "sm", children, ...rest },
  ref,
) {
  return (
    <span
      ref={ref}
      className={cn(
        theme.badgeBase,
        size === "sm" ? theme.badgeSmall : theme.badgeMedium,
        toneClasses[tone],
        className,
      )}
      {...rest}
    >
      {dot && (
        <span
          className={cn(
            "inline-block w-1.5 h-1.5 rounded-full bg-current",
            pulse === "ok" && "axo-pulse-ok",
            pulse === "crit" && "axo-pulse-crit",
          )}
        />
      )}
      {children}
    </span>
  );
});
