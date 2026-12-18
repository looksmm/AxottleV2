import React from 'react';
import { Globe2 } from 'lucide-react';
import s from './node-visuals.module.css';

// Flow names may begin with a pair of regional indicators. Leave the stored
// name intact for searching, editing and subscription generation.
export function CountryFlag({ code, emoji, width = 28 }) {
  if (emoji) {
    const iso = Array.from(emoji, (ch) => String.fromCharCode(ch.codePointAt(0) - 0x1f1e6 + 97)).join('');
    if (iso === 'eu')
      return (
        <span aria-hidden className={s.region}>
          {emoji}
        </span>
      );
    code = iso;
  }
  return /^[a-z]{2}$/.test(code) ? (
    <img
      alt=""
      className={s.flag}
      width={width}
      height={(width * 3) / 4}
      src={'/assets/flags/' + code + '.svg'}
    />
  ) : (
    <Globe2 size={(width * 3) / 4} aria-hidden />
  );
}

export function ResourceMeter({ metric: { key, value, tone } }) {
  return (
    <span className={s.track} aria-hidden data-resource={key} data-tone={tone} data-missing={value == null}>
      {value != null && <span style={{ width: value + '%' }} />}
    </span>
  );
}
