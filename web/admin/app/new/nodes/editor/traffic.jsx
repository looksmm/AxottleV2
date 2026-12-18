'use client';
import React, { useMemo, useState } from 'react';
import { channels, chartWindow, number, segments, timeLabel } from './detail-model.mjs';
import s from './detail.module.css';

function Line({ points, axis, max, i }) {
  const runs = segments(points, axis, max);
  return (
    <g className={i === 0 ? s.firstLine : s.secondLine}>
      {runs.map((run, j) => {
        const path = run.map((p) => p.join(',')).join(' ');
        if (run.length === 1)
          return <circle key={j} cx={run[0][0]} cy={run[0][1]} r="2.5" fill="currentColor" />;
        return (
          <g key={j}>
            {i === 0 && (
              <polygon
                points={run[0][0] + ',160 ' + path + ' ' + run[run.length - 1][0] + ',160'}
                fill="currentColor"
                fillOpacity=".08"
              />
            )}
            <polyline
              points={path}
              vectorEffect="non-scaling-stroke"
              stroke="currentColor"
              strokeLinejoin="round"
              strokeLinecap="round"
              strokeWidth="2"
              fill="none"
            />
          </g>
        );
      })}
    </g>
  );
}

function Plot({ window: { points, max }, channel, events }) {
  const [index, select] = useState(null);
  const last = points.length - 1;
  // A report arriving once a minute can still belong to the previous
  // bucket. Show its actual time, leaving the current minute empty.
  const latest = channel.axes.some(([key]) => Number.isFinite(points[last][key]))
    ? last
    : channel.axes.some(([key]) => Number.isFinite(points[last - 1][key]))
      ? last - 1
      : last;
  const cursor = Math.min(index ?? latest, last);
  const active = points[cursor];
  const unit = channel.id === 'network' ? ' Мбит/с' : '%';
  const pos = (event) => ((event.at - points[0].ms) / (60000 * last)) * 100;
  const marks = events.filter((e) => e.marker && pos(e) >= 0 && pos(e) < 100 + 100 / last);
  const event = marks.find((e) => e.tab === 'services') || marks[0];
  const left = event && Math.min(100, pos(event));
  const value = (key) => (Number.isFinite(active[key]) ? number(active[key]) + unit : '—');
  const legend = channel.axes.map(([key, label]) => label + ' ' + value(key)).join(', ');
  return (
    <>
      <div className={s.plot}>
        <div className={s.axisY}>
          {[0, 1, 2, 3, 4].map((i) => (
            <span style={{ top: i * 25 + '%' }} key={i}>
              {number(max - (i * max) / 4)}
            </span>
          ))}
        </div>
        <svg
          role="img"
          aria-label={channel.label + ' · средние значения за минуту'}
          viewBox="0 0 600 160"
          preserveAspectRatio="none"
        >
          {channel.axes.map(([key], i) => (
            <Line key={key} axis={key} i={i} max={max} points={points} />
          ))}
        </svg>
        {event && (
          <div className={s.mark} data-tone={event.tone} style={{ left: left + '%' }}>
            <span data-right={left > 50}>
              {timeLabel(event.at)} · {event.marker}
            </span>
          </div>
        )}
        <div className={s.axisX}>
          {[0, 1, 2, 3, 4].map((i) => (
            <span style={{ left: i * 25 + '%' }} key={i}>
              {timeLabel(points[(last * i) / 4].ms)}
            </span>
          ))}
        </div>
        {index != null && <div className={s.pointer} style={{ left: (cursor * 100) / last + '%' }} />}
        <input
          type="range"
          min="0"
          max={last}
          step="1"
          value={cursor}
          aria-label="Показатели по минутам"
          aria-valuetext={timeLabel(active.ms) + ' · ' + legend}
          onChange={(e) => select(Number(e.target.value))}
          onPointerMove={(e) => {
            if (e.pointerType === 'mouse') {
              const r = e.currentTarget.getBoundingClientRect();
              select(Math.max(0, Math.round(((e.clientX - r.left) * last) / r.width)));
            }
          }}
          onPointerLeave={(e) => {
            if (e.pointerType === 'mouse' && document.activeElement !== e.currentTarget) select(null);
          }}
          onBlur={() => select(null)}
        />
      </div>
      <div className={s.legend}>
        <time>{timeLabel(active.ms)}</time>
        <div>
          {channel.axes.map(([key, label], i) => (
            <span key={key}>
              <i className={i === 0 ? s.firstLine : s.secondLine} />
              {label} <b>{value(key)}</b>
            </span>
          ))}
        </div>
      </div>
    </>
  );
}
export function Traffic({ chart, hours, setHours, series, setSeries, events }) {
  const channel = channels.find((c) => c.id === series) || channels[0];
  const data = useMemo(() => chartWindow(chart.data, hours, channel), [chart.data, hours, channel]);
  return (
    <section className={s.panel}>
      <div className={s.line}>
        <h2>{series === 'network' ? 'Трафик · Мбит/с' : 'Нагрузка · %'}</h2>
        <div className={s.switcher} role="group" aria-label="Интервал">
          {[1, 6].map((h) => (
            <button type="button" aria-pressed={hours === h} onClick={() => setHours(h)} key={h}>
              {h} ч
            </button>
          ))}
        </div>
      </div>
      <div className={s.channels} role="group" aria-label="Показатель">
        {channels.map((c) => (
          <button type="button" aria-pressed={c === channel} key={c.id} onClick={() => setSeries(c.id)}>
            {c.label}
          </button>
        ))}
      </div>
      {data?.hasSamples ? (
        <Plot key={series + hours} window={data} channel={channel} events={events} />
      ) : (
        <p className={s.empty}>
          {chart.error
            ? 'Не удалось получить историю замеров'
            : chart.loading
              ? 'Загружаем график…'
              : 'За выбранное время нет замеров'}
        </p>
      )}
    </section>
  );
}
