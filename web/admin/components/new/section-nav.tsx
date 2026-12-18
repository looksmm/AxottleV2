import type { ComponentPropsWithoutRef } from 'react';
import { CircleAlert, CircleCheck, CircleMinus, Clock3, TriangleAlert } from 'lucide-react';
import styles from './section-nav.module.css';
import { cn } from './utils';

// A section may navigate by URL, filter the current view, or select a tab.
// Preserve the caller's link/button semantics and keyboard behavior.
export function SectionNav({ className, ...props }: ComponentPropsWithoutRef<'nav'>) {
  return <nav {...props} className={cn(styles.nav, className)} />;
}

export function SectionCount({ children }: ComponentPropsWithoutRef<'span'>) {
  return <span className={styles.count}>{children}</span>;
}

const indicators = {
  good: CircleCheck,
  ok: CircleCheck,
  bad: TriangleAlert,
  crit: TriangleAlert,
  warn: CircleAlert,
  muted: Clock3,
  idle: CircleMinus,
};

export function StatusLabel({
  tone,
  children,
  className,
}: ComponentPropsWithoutRef<'span'> & { tone: string }) {
  const Icon = indicators[tone as keyof typeof indicators] ?? CircleMinus;
  return (
    <span className={cn(styles.status, className)} data-tone={tone}>
      <Icon aria-hidden size={14} />
      {children}
    </span>
  );
}
