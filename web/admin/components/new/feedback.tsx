"use client";

import theme from "./button-theme/classes.json";

import { motion } from "framer-motion";
import Link from "next/link";

export function PageHeader({
  title,
  description,
  actions,
  breadcrumbs,
  meta,
}: {
  title: React.ReactNode;
  description?: React.ReactNode;
  actions?: React.ReactNode;
  breadcrumbs?: { label: React.ReactNode; href?: string }[];
  meta?: React.ReactNode;
}) {
  return (
    <motion.div
      initial={{ opacity: 0, y: -4 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.25 }}
      className={theme.pageHeader}
    >
      {/* basis-[320px] на телефоне шире экрана — ниже sm колонка заголовка
          занимает всю строку, и блок действий переносится под неё. */}
      <div className={theme.pageIntro}>
        {breadcrumbs && breadcrumbs.length > 0 && (
          <div className="flex items-center gap-1.5 text-[12px] text-[var(--axo-text-muted)] mb-2">
            {breadcrumbs.map((b, i) => (
              <span key={i} className="inline-flex items-center gap-1.5">
                {i > 0 && (
                  <span className="text-[var(--axo-text-faint)]">/</span>
                )}
                {b.href ? (
                  <Link
                    href={b.href}
                    className="hover:text-[var(--axo-text)] transition-colors"
                  >
                    {b.label}
                  </Link>
                ) : (
                  <span>{b.label}</span>
                )}
              </span>
            ))}
          </div>
        )}
        <h1 className={theme.pageTitle}>
          {title}
        </h1>
        {description && (
          <p className={theme.pageDescription}>
            {description}
          </p>
        )}
        {meta && <div className="mt-3">{meta}</div>}
      </div>
      {/* Actions wrap below the title; hidden desktop tools stay hidden on phones. */}
      {actions && (
        <div className={theme.pageActions}>
          {actions}
        </div>
      )}
    </motion.div>
  );
}
