import * as React from 'react';
import { appearance, blockMime, disabled, visibleBlocks, type Graph, type Icon, type PaletteScope } from './blocks';

type Props = {
  compact?: boolean;
  scope: PaletteScope;
  graph: Graph;
  icons: Record<Icon, React.ElementType>;
  t: (key: string, fallback?: string) => string;
  label: (name: string) => string;
  select: (key: string) => void;
  children?: React.ReactNode;
};

export function Palette({ scope, graph, icons, t, label, select, children, compact = false }: Props) {
  if (scope.readOnly) return <>{children}</>;
  return (
    <div className="space-y-2" data-flow-palette="axottle">
      {!compact && (
        <>
          <div className="text-[10px] uppercase tracking-[0.14em] text-[var(--axo-text-faint)] font-semibold px-1">
            {t('connectionUnits.palette')}
          </div>
          <div className="text-[11px] text-[var(--axo-text-muted)] px-1 leading-snug">
            {t('connectionUnits.paletteHint')}
          </div>
        </>
      )}
      <div className={compact ? 'flex gap-2' : 'space-y-1.5 mt-3'}>
        {visibleBlocks(scope)
          .filter((item) => !compact || !!item.backend)
          .map((item) => {
            const Icon = icons[item.icon];
            const { accent, bg, border } = appearance(item);
            const locked = disabled(item, scope, graph);
            return (
              <button
                key={item.key}
                type="button"
                disabled={locked}
                draggable={!locked && !compact}
                data-onboarding={'canvas.palette.' + item.key}
                title={locked ? t('connectionUnits.standaloneSingleTarget') : undefined}
                onClick={() => select(item.key)}
                onDragStart={(e) => {
                  e.dataTransfer.setData(blockMime, item.key);
                  e.dataTransfer.effectAllowed = 'move';
                }}
                className={
                  (compact ? '' : 'w-full ') +
                  'flex items-center gap-2 px-2.5 py-2 border border-[var(--axo-border)] bg-[var(--axo-surface-2)] transition-colors ' +
                  (locked
                    ? 'opacity-45 cursor-not-allowed'
                    : 'hover:bg-[var(--axo-surface-3)] hover:border-[var(--axo-border-strong)] cursor-grab active:cursor-grabbing')
                }
                style={{ borderRadius: 'var(--axo-radius-sm)' }}
              >
                <span
                  className={'shrink-0 w-7 h-7 inline-flex items-center justify-center border ' + border + ' ' + bg}
                  style={{ borderRadius: 'var(--axo-radius-xs)' }}
                >
                  <Icon className={'w-3.5 h-3.5 ' + accent} strokeWidth={1.75} />
                </span>
                <span className="text-[12px] text-[var(--axo-text)] text-left font-medium">
                  {item.label || label(item.key)}
                </span>
              </button>
            );
          })}
      </div>
      {children}
    </div>
  );
}
