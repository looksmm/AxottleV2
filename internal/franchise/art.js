"use strict";

function graphic(id, w, h, scale = 2) {
  const el = document.querySelector("#" + id);
  el.width = w * scale;
  el.height = h * scale;
  const c = el.getContext("2d");
  c.scale(scale, scale);
  return c;
}
function seed(start) {
  return () => (start = (1664525 * start + 1013904223) >>> 0) / 4294967296;
}
function grad(c, x, y, u, v, cols) {
  let g = c.createLinearGradient(x, y, u, v);
  cols.forEach((s, i) => g.addColorStop(i / (cols.length - 1), s));
  return g;
}
function drawHorizon(c, rnd, tint, t, variation) {
  const w = 1520,
    h = 606;
  function noise(x, z) {
    let a = Math.floor(x),
      s = x - a,
      t = s * s * (3 - 2 * s);
    function hash(n) {
      let v = Math.sin(n * 118.41 + z * 28.352) * 18737.152;
      return v - Math.floor(v) - 0.5;
    }
    return (1 - t) * hash(a) + t * hash(a + 1);
  }
  function fbm(x, z, m = 6) {
    let v = 0;
    for (let i = 0; i < m; i++) v += noise(x * 2.13 ** i, z + i) * 0.545 ** i;
    return v;
  }
  function glow(x, y, rx, ry, col) {
    c.save();
    c.translate(x, y);
    c.scale(rx, ry);
    let g = c.createRadialGradient(0, 0, 0.001, 0, 0, 1);
    g.addColorStop(0, col);
    g.addColorStop(1, col.slice(0, 7) + "00");
    c.fillStyle = g;
    c.fillRect(-1, -1, 2, 2);
    c.restore();
  }
  c.fillStyle = grad(c, 0, 0, 0, 375, [
    tint("#b1d6fa"),
    tint("#d3eaff"),
    tint("#f8f6e8"),
    tint("#efc69f"),
  ]);
  c.fillRect(0, 0, w, h);
  glow(778, 138, 645, 256, tint("#ffffffaa"));
  glow(1040, 270, 480, 88, tint("#ffecb4cc"));
  for (let i = 0; i < 36; i++) {
    let x = rnd() * w,
      y = rnd() * 178 + 35;
    for (let k = 0; k < 8; k++)
      glow(
        x + rnd() * 174 - 60,
        y + rnd() * 14,
        8 + 94 * rnd(),
        3 + 12 * rnd(),
        tint("#ffffff24"),
      );
  }
  for (let i = 0; i < 158; i++) {
    let x = rnd() * w,
      y = 150 + rnd() * 95;
    glow(x, y, 80 + rnd() * 95, rnd() * 12 + 1, tint("#ffffff3c"));
  }
  // Successive ridgelines with crags, snow and conifer silhouettes.
  const ridges = [
    [
      [
        194, 158, 213, 167, 240, 182, 242, 212, 267, 238, 270, 230, 195, 229,
        182, 170, 215, 167, 169,
      ],
      tint("#90bde2"),
      tint("#fafcff"),
      34,
      0,
    ],
    [
      [
        177, 206, 130, 212, 172, 251, 236, 265, 280, 253, 274, 260, 234, 203,
        231, 123, 185, 159, 223,
      ],
      tint("#6c9fd0"),
      tint("#d3e5f7"),
      55,
      0,
    ],
    [
      [
        173, 112, 186, 246, 218, 206, 257, 286, 290, 309, 293, 275, 243, 216,
        132, 203, 224, 145, 124,
      ],
      tint("#477bb7"),
      tint("#c2daf1"),
      51,
      0,
    ],
    [
      [
        159, 232, 224, 261, 274, 265, 306, 325, 338, 333, 334, 290, 259, 281,
        242, 271, 211, 243, 197,
      ],
      tint("#477fb8"),
      tint("#b9d1eb"),
      30,
      2,
    ],
    [
      [
        235, 256, 302, 274, 307, 331, 337, 356, 379, 365, 364, 333, 308, 339,
        316, 287, 278, 219, 195,
      ],
      tint("#265f9b"),
      tint("#87b4d7"),
      25,
      5,
    ],
    [
      [
        269, 298, 331, 345, 359, 364, 389, 401, 380, 386, 431, 417, 362, 363,
        341, 345, 341, 303, 262,
      ],
      tint("#183f70"),
      tint("#4e86be"),
      21,
      9,
    ],
    [
      [
        327, 347, 370, 398, 417, 414, 412, 444, 464, 432, 458, 444, 432, 393,
        371, 404, 383, 348, 325,
      ],
      tint("#10365b"),
      tint("#175483"),
      18,
      20,
    ],
  ];
  const shore = 398;
  for (let j = 0; j < ridges.length; j++) {
    const [ys, top, bot, sz, trees] = ridges[j],
      a = 78 + j * 17 + variation * 61;
    function level(x) {
      let v = (x / w) * (ys.length - 1),
        i = Math.min(Math.floor(v), ys.length - 2);
      return (
        85 * Math.exp(-(((x - 760) / 291) ** 4)) +
        ys[i] +
        (ys[i + 1] - ys[i]) * (v - i) +
        sz * fbm(x / 49, a, 7)
      );
    }
    let line = [];
    c.beginPath();
    c.moveTo(0, shore);
    for (let i = 0; i <= w * 2; i++) {
      let x = i / 2,
        y = Math.min(shore, level(x));
      line.push(y);
      c.lineTo(x, y);
    }
    c.lineTo(w, shore);
    c.closePath();
    c.fillStyle = grad(c, 0, Math.min(...ys), 0, shore, [top, bot]);
    c.fill();
    if (j < 3) {
      c.save();
      c.clip();
      for (let i = 0; i < w * 2; i += 1) {
        let x = i / 2,
          y = line[i],
          slope = (line[Math.min(w * 2, i + 4)] - line[Math.max(0, i - 4)]) / 4;
        let light = slope * (x > w / 2 ? -1 : 1) + fbm(x / 22, a + 6) * 1.5;
        let ln = 30 + rnd() * 16 + fbm(x / 33, a + 1) * 29,
          dir = x < w / 2 ? 1 : -1;
        c.beginPath();
        c.moveTo(x, y);
        c.lineTo(x + dir * ln * 0.48, y + ln);
        c.lineTo(x + 0.72, y);
        c.closePath();
        c.fillStyle = light > 0 ? tint("#ecf6ff27") : tint("#13468917");
        c.fill();
        let snow = Math.max(
          0,
          (210 - y) * (0.16 + 0.13 * rnd()) +
            fbm(x / 18, a + 2) * 22 +
            light * 6,
        );
        if (snow > 0) {
          c.beginPath();
          c.moveTo(x - 1, y);
          c.lineTo(x + dir * snow * 0.32, y + snow);
          c.lineTo(x + 2, y - 0.5);
          c.closePath();
          c.fillStyle = light > 0 ? tint("#f7faffc9") : tint("#d7eaff94");
          c.fill();
        }
      }
      c.restore();
    }
    if (trees) {
      c.fillStyle = top;
      for (let x = 0; x < w; x += 0.5 + rnd() * 1.5) {
        let y = line[Math.trunc(x * 2)],
          s = (0.1 + rnd() ** 1.5) * trees;
        if (y >= shore - 1) continue;
        c.beginPath();
        c.moveTo(x, y - s);
        for (let q = 1; q <= 5; q++) {
          c.lineTo(x + 0.034 * q * s, y - s + s * q * 0.24);
          c.lineTo(x + 0.013 * q * s, y - s + s * q * 0.2);
        }
        c.lineTo(x - 0.16 * s, y + 1);
        c.fill();
      }
    }
    if (j < 6) glow(740, shore - 28, 1150, 80 + j * 2, tint("#deeffd61"));
  }
  c.save();
  c.beginPath();
  c.rect(0, shore, w, h - shore);
  c.clip();
  c.translate(0, 2 * shore);
  c.scale(1, -1);
  c.drawImage(c.canvas, 0, 0, w, h);
  c.restore();
  c.fillStyle = grad(c, 0, shore, 0, h, [
    tint("#a5e1fc9c"),
    tint("#a1d6efd9"),
    tint("#d0edff"),
  ]);
  c.fillRect(0, shore, w, h - shore);
  for (let i = 0; i < 2100; i++) {
    c.fillStyle = i % 3 ? tint("#d8f6ff47") : tint("#497ca633");
    c.fillRect(
      rnd() * w,
      shore + rnd() * 207,
      2 + rnd() * 45,
      0.3 + rnd() * 0.8,
    );
  }
  for (let j of [0, 1]) {
    c.save();
    if (j) {
      c.translate(w, 0);
      c.scale(-1, 1);
    }
    let color = j ? tint("#0c294d") : tint("#103457");
    c.fillStyle = color;
    for (let i = 0; i <= 326; i++) {
      let x = i,
        base = 379 + i * 0.145 + fbm(i / 75, 11 + j) * 10;
      let t = (1 - i / 330) ** 1.8 * (12 + rnd() ** 4 * 61);
      c.fillRect(x, base, 1, 44 - i * 0.128);
      c.beginPath();
      c.moveTo(x, base - t);
      for (let q = 1; q < 9; q++) {
        c.lineTo(x + q * 0.015 * t, base - t + q * 0.16 * t);
        c.lineTo(x + q * 0.01 * t, base - t + q * 0.12 * t);
      }
      c.lineTo(x - t * 0.13, base + t * 0.18);
      c.fill();
    }
    c.restore();
  }
  pines(c, rnd, t);
  // Thin, distant birds.
  c.lineWidth = 1.5;
  c.lineCap = "round";
  c.strokeStyle = tint("#325472b0");
  for (const [x, y, s] of [
    [437, 122, 10],
    [475, 131, 6],
    [1112, 99, 8],
    [1135, 89, 6],
    [1164, 94, 5],
  ]) {
    c.beginPath();
    c.moveTo(x - s, y - 3);
    c.quadraticCurveTo(x - 2, y - 2, x, y + 1);
    c.quadraticCurveTo(x + 1, y - 2, x + s * 0.8, y - 5);
    c.stroke();
  }
}

const markH = [
  "M1 30 9 4a3 3 0 0 1 3-2h8l-3.4 11.6H23l-2.7 8.8h-6.6l-2.9 9.3A3 3 0 0 1 8 34H2.9A2 2 0 0 1 1 30Z",
  "m20.6 34 9.3-30a3 3 0 0 1 2.9-2h4.5a2 2 0 0 1 2 2.7l-8.5 27.1a3 3 0 0 1-3 2.2h-7.2Z",
  "M16 13.6h14l-2.8 8.8h-14Z",
];
const themes = {
  horizon: {
    name: "Горизонт",
    color: "#2568DE",
    sky: ["#8abbef", "#ffffff", "#ffe1b7"],
    deep: "#062348",
    ridge: "#87c7fe",
    light: "#ebf7ff",
    lake: "#328acd",
    dark: "#052342",
  },
  north: {
    name: "Север",
    color: "#087569",
    sky: ["#76cbd3", "#ebfff9", "#ffe7b5"],
    deep: "#042e37",
    ridge: "#66c9cb",
    light: "#ddfff6",
    lake: "#13a49c",
    dark: "#052f39",
  },
  orbit: {
    name: "Орбита",
    color: "#6750C6",
    sky: ["#9993ee", "#fff5fa", "#ffc09a"],
    deep: "#1d1741",
    ridge: "#bca5eb",
    light: "#fff1ff",
    lake: "#7251a1",
    dark: "#251d50",
  },
  forma: {
    name: "Янтарь",
    color: "#AD461D",
    sky: ["#f6b673", "#fff3dc", "#ffd2a7"],
    deep: "#331925",
    ridge: "#edaf84",
    light: "#ffeada",
    lake: "#c66c49",
    dark: "#40222a",
  },
};
const scenes = [
  ["start", "Главное меню"],
  ["subscriptions", "Моя подписка"],
  ["buy", "Оплата"],
  ["devices", "Устройства"],
  ["traffic", "Трафик"],
  ["gift", "Подарки"],
  ["support", "Поддержка"],
  ["partner", "Партнёр"],
  ["promo", "Промокод"],
];
const mix = (u, v, t) =>
  "#" +
  [1, 3, 5]
    .map((i) =>
      Math.round(
        parseInt(u.slice(i, i + 2), 16) * (1 - t) +
          parseInt(v.slice(i, i + 2), 16) * t,
      )
        .toString(16)
        .padStart(2, "0"),
    )
    .join("");
function canvas(w, h) {
  let el = document.createElement("canvas");
  el.width = w;
  el.height = h;
  return el;
}
function tintPalette(t) {
  let sky = t.sky,
    colors = {
      "#b1d6fa": sky[0],
      "#d3eaff": mix(sky[0], sky[1], 0.5),
      "#f8f6e8": sky[1],
      "#efc69f": sky[2],
      "#fafcff": t.light,
      "#d3e5f7": mix(t.light, t.ridge, 0.22),
      "#c2daf1": mix(t.light, t.ridge, 0.45),
      "#a5e1fc9c": t.ridge + "49",
      "#a1d6efd9": t.lake + "89",
      "#d0edff": t.dark,
      "#d8f6ff47": t.light + "49",
      "#497ca633": t.dark + "31",
      "#deeffd61": t.light + "58",
      "#325472b0": t.dark + "a1",
      "#0c294d": t.deep,
      "#103457": mix(t.deep, t.ridge, 0.06),
      "#ecf6ff27": t.light + "3c",
      "#13468917": t.dark + "26",
      "#87b4d7": t.ridge,
      "#4e86be": mix(t.ridge, t.deep, 0.21),
      "#175483": mix(t.ridge, t.deep, 0.61),
      "#f7faffc9": t.light + "ea",
      "#d7eaff94": t.light + "ae",
    };
  [
    "#90bde2",
    "#6c9fd0",
    "#477bb7",
    "#477fb8",
    "#265f9b",
    "#183f70",
    "#10365b",
  ].forEach(
    (col, i) =>
      (colors[col] = mix(
        t.ridge,
        t.deep,
        [0.06, 0.17, 0.37, 0.45, 0.58, 0.76, 0.93][i],
      )),
  );
  return (c) => colors[c] || c;
}
function pines(c, r, t) {
  for (let side of [0, 1]) {
    c.save();
    if (side) {
      c.translate(1520, 0);
      c.scale(-1, 1);
    }
    for (let j = 0; j < 3; j++) {
      let edge = [405, 291, 190][j],
        floor = (x) =>
          409 +
          (edge - x) * (0.12 + j * 0.14) +
          Math.sin(x * 0.021) * 6 +
          (j === 2 ? 10 : 1);
      c.fillStyle = mix(t.deep, t.ridge, [0.17, 0.06, 0][j]);
      c.beginPath();
      c.moveTo(0, floor(0));
      for (let x = 0; x <= edge; x += 3) c.lineTo(x, floor(x) + r() * 3);
      c.lineTo(0, floor(0) + 45);
      c.closePath();
      c.fill();
      for (let x = 0; x < edge; x += 5 + r() * 7) {
        const base = floor(x) + 5,
          size = (1 - x / edge) ** 0.65 * (22 + r() ** 3 * 125 + j * 39) + 7;
        const w = size * (0.095 + r() * 0.04),
          y = base - size;
        c.fillRect(x - size * 0.008, y, size * 0.016, size);
        for (let b = 0; b < 17; b++) {
          let a = b / 18,
            off = y + a * size * 0.86,
            ww = w * (a + 0.19);
          c.beginPath();
          c.moveTo(x, off - size * 0.04);
          c.lineTo(x - ww * (r() * 0.44 + 0.72), off + size * 0.113);
          c.lineTo(x - ww * 0.62, off + size * 0.095);
          c.lineTo(x - ww * 0.82, off + size * 0.143);
          c.lineTo(x, off + size * 0.115);
          c.lineTo(x + ww * 0.93, off + size * 0.138);
          c.lineTo(x + ww * 0.63, off + size * 0.081);
          c.lineTo(x + ww * (0.86 + r() * 0.32), off + size * 0.097);
          c.closePath();
          c.fill();
        }
      }
    }
    c.restore();
  }
}
function landscape(t, variation) {
  let art = canvas(3040, 1212),
    c = art.getContext("2d");
  c.scale(2, 2);
  drawHorizon(c, seed(3388 + variation * 471), tintPalette(t), t, variation);
  return art;
}
function drawMark(c, kind, x, y, size, flat = false) {
  c.save();
  c.translate(x, y);
  let unit = size / 100;
  c.scale(unit, unit);
  const dark = mix(state.color, "#06172e", 0.27);
  let ink = flat
    ? state.color
    : grad(c, 0, -54, 0, 50, [
        mix(state.color, "#ffffff", 0.12),
        state.color,
        dark,
      ]);
  c.fillStyle = ink;
  c.strokeStyle = ink;
  c.lineJoin = "round";
  c.lineCap = "round";
  if (!flat && kind !== "start") {
    c.shadowColor = "#ffffffac";
    c.shadowBlur = size * 0.06;
  }
  let path = (d) => {
      c.fill(new Path2D(d), "evenodd");
    },
    line = (d, w = 9) => {
      c.lineWidth = w;
      c.stroke(new Path2D(d));
    };
  if (kind === "start") {
    if (custom) {
      let scale = 104 / Math.max(custom.width, custom.height);
      c.drawImage(
        custom,
        (-custom.width * scale) / 2,
        (-custom.height * scale) / 2,
        custom.width * scale,
        custom.height * scale,
      );
    } else if (state.letter === "H" || state.letter === "Н") {
      c.scale(2.72, 2.77);
      c.translate(-20, -18);
      for (const d of markH) path(d);
    } else {
      c.font = "800 116px Manrope";
      c.textBaseline = "alphabetic";
      c.textAlign = "left";
      const m = c.measureText(state.letter);
      let w = m.actualBoundingBoxLeft + m.actualBoundingBoxRight,
        h = m.actualBoundingBoxAscent + m.actualBoundingBoxDescent;
      c.transform(1, 0, -0.16, 1, 0, 0);
      let ratio = Math.min(110 / (w || 100), 94 / (h || 100));
      c.scale(ratio, ratio);
      c.fillText(
        state.letter,
        (m.actualBoundingBoxLeft - m.actualBoundingBoxRight) * 0.5,
        (m.actualBoundingBoxAscent - m.actualBoundingBoxDescent) * 0.5,
      );
    }
  } else if (kind === "subscriptions") {
    path(
      "M-42 -34 Q-43 -38 -37 -40 L-6 -52 Q0 -54 6 -52 L37 -40 Q43 -38 42 -34 L42 -6 Q42 32 0 52 Q-42 32 -42 -6 Z M-13 22 Q-18 22 -18 17 L-18 -1 Q-18 -6 -13 -6 L-13 -12 A13 13 0 0 1 13 -12 L13 -6 Q18 -6 18 -1 L18 17 Q18 22 13 22 Z M-8 -6 L-8 -12 A8 8 0 0 1 8 -12 L8 -6 Z M-3 6 A5 5 0 1 1 3 6 L5 15 L-5 15 Z",
    );
  } else if (kind === "buy") {
    path(
      "M-51 -20 Q-51 -34 -37 -34 H37 Q51 -34 51 -20 V-16 H-51 Z M-51 -6 H51 V21 Q51 35 37 35 H-37 Q-51 35 -51 21 Z M-38 10 Q-38 7 -35 7 H-18 Q-14 7 -14 11 V15 Q-14 19 -18 19 H-35 Q-38 19 -38 15 Z",
    );
  } else if (kind === "devices") {
    line(
      "M-12 22 H-43 Q-47 22 -47 17 V-25 Q-47 -31 -40 -31 H21 Q26 -31 26 -24 V-18 M-12 36 H-28 M-19 22 V36",
      8,
    );
    path(
      "M0 0 Q0 -10 10 -10 H37 Q47 -10 47 0 V35 Q47 44 37 44 H10 Q0 44 0 35 Z M8 0 L8 30 H39 V0 Z M19 37 A4 3 0 1 0 27 37 A4 3 0 1 0 19 37",
    );
  } else if (kind === "traffic") {
    line(
      "M-22 35 V-38 L-44 -16 M-22 -38 L0 -16 M22 -35 V38 L44 16 M22 38 L0 16",
      12,
    );
  } else if (kind === "support") {
    line("M-41 4 V-5 A41 39 0 0 1 41 -5 V16 Q41 42 13 42 H3", 8);
    path(
      "M-47 -2 Q-47 -10 -40 -10 H-29 Q-22 -10 -22 -3 V21 Q-22 29 -29 29 H-40 Q-47 29 -47 22 Z M47 -2 Q47 -10 40 -10 H29 Q22 -10 22 -3 V21 Q22 29 29 29 H40 Q47 29 47 22 Z M-12 42 A8 7 0 1 0 4 42 A8 7 0 1 0 -12 42 Z",
    );
  } else if (kind === "gift") {
    line(
      "M0 -16 C-6 -61 -41 -47 -30 -25 Q-23 -16 0 -16 C6 -61 41 -47 30 -25 Q23 -16 0 -16",
      7.4,
    );
    path(
      "M-45 -19 H-5 V2 H-47 V-15 Q-47 -19 -45 -19 Z M45 -19 H5 V2 H47 V-15 Q47 -19 45 -19 Z M-39 9 H-5 V44 H-31 Q-39 44 -39 36 Z M39 9 H5 V44 H31 Q39 44 39 36 Z",
    );
  } else if (kind === "partner") {
    line("M-37 34 V8 M-12 34 V-12 M13 34 V2 M38 34 V-25", 12);
    line("M-43 -12 L-12 -37 L9 -20 L34 -42 M14 -42 H34 V-23", 6);
  } else if (kind === "promo") {
    c.rotate(-0.16);
    path(
      "M-49 -27 Q-49 -35 -41 -35 H41 Q49 -35 49 -27 V-10 A10 10 0 0 0 49 10 V27 Q49 35 41 35 H-41 Q-49 35 -49 27 V10 A10 10 0 0 0 -49 -10 Z M-14 -11 m-7 0 a7 7 0 1 0 14 0 a7 7 0 1 0 -14 0 M14 11 m-7 0 a7 7 0 1 0 14 0 a7 7 0 1 0 -14 0 M-20 18 L14 -21 L20 -16 L-14 23 Z",
    );
  }
  c.restore();
}
function renderAsset(surface, key) {
  let c = surface.getContext("2d"),
    w = surface.width,
    h = surface.height;
  c.clearRect(0, 0, w, h);
  if (key === "icon" || key === "logo") {
    if (key === "icon") {
      c.fillStyle = "#fff";
      c.beginPath();
      c.roundRect(0, 0, w, h, w * 0.228);
      c.fill();
    }
    drawMark(
      c,
      "start",
      w / 2,
      h / 2,
      w * (key === "logo" ? 0.85 : 0.72),
      true,
    );
    return;
  }
  c.drawImage(backdrop, 0, 0, w, h);
  let y = h * (key === "avatar" ? 0.47 : 0.441);
  c.save();
  c.translate(w / 2, y);
  c.scale(1.13, 1);
  let light = gradHalo(c, h * (key === "avatar" ? 0.465 : 0.46));
  c.fillStyle = light;
  c.fillRect(-w, -h, 2 * w, 2 * h);
  c.restore();
  drawMark(
    c,
    key === "avatar" ? "start" : key,
    w / 2,
    y,
    h * (key === "avatar" ? 0.486 : 0.39),
  );
}
function gradHalo(c, r) {
  let g = c.createRadialGradient(0, 0, r * 0.25, 0, 0, r);
  g.addColorStop(0, "#fffffff2");
  g.addColorStop(0.4, "#ffffffad");
  g.addColorStop(1, "#ffffff00");
  return g;
}

const $ = (q) => document.querySelector(q);
const icon = (i) =>
  `<svg class="ic" aria-hidden="true"><use href="#i-${i}"/></svg>`;
for (const i of document.querySelectorAll("i[data-icon]"))
  i.outerHTML = icon(i.dataset.icon);
let state = {
  format: "axottle-style-1",
  brand: "Мой сервис",
  letter: "М",
  theme: "horizon",
  color: "#2568DE",
  variation: 0,
  logo: "",
};
let custom = null,
  backdrop,
  manual = false,
  ready = false;
const family = () =>
  state.brand.replace(/[^\p{L}\p{N}-]+/gu, "-").slice(0, 40) || "bot";
const files = { avatar: "avatar.jpeg", icon: "favicon.ico", logo: "logo.png" };
const getCanvas = (k) => $("#" + k);
function say(message) {
  $("#notify").hidden = false;
  $("#notify").textContent = message;
  clearTimeout(say.t);
  say.t = setTimeout(() => ($("#notify").hidden = true), 3300);
}
function render(newBG) {
  if (newBG || !backdrop)
    backdrop = landscape(themes[state.theme], state.variation);
  for (const key of Object.keys(files)) renderAsset(getCanvas(key), key);
  $("#crumb").textContent = $("#name").textContent = state.brand || "Бот";
  for (const el of document.querySelectorAll("[data-theme]"))
    el.setAttribute(
      "aria-pressed",
      el.dataset.theme === state.theme ? "true" : "false",
    );
  $("#color").value = state.color;
  $("#code").value = state.color.toUpperCase();
  $("#remove").hidden = !custom;
  $("#initial").disabled = !!custom;
  $("#upload").hidden = !!custom;
}
function replaceLetter(v) {
  let next = (v
    .trim()
    .toUpperCase()
    .match(/[\p{L}\p{N}]/u) || ["H"])[0];
  state.letter = next;
  $("#initial").value = next;
  for (const k of ["start", "avatar", "icon", "logo"])
    renderAsset(getCanvas(k), k);
}
function getPreview(key) {
  const box = $("#large");
  box.replaceChildren();
  let orig = getCanvas(key);
  let out = canvas(orig.width, orig.height);
  out.getContext("2d").drawImage(orig, 0, 0);
  box.append(out);
  $("#modalTitle").textContent = scenes.find((s) => s[0] === key)[1];
  $("#modal").style.width = "min(92vw,940px)";
  $("#modal").showModal();
}
function telegram() {
  let b = $("#large");
  b.replaceChildren();
  let box = document.createElement("div");
  box.style =
    "color:white;border-radius:15px;overflow:hidden;padding-bottom:14px;background:#0f1822;font:15px/1.4 Onest,sans-serif;";
  box.innerHTML = `<div style="padding:10px 14px;background:#1d2b3a;display:flex;align-items:center;gap:12px"><img style="width:39px;border-radius:50%" src="${$("#avatar").toDataURL()}"><div><strong style="display:block;overflow-wrap:anywhere"></strong><small style="color:#acbdcd">бот</small></div></div><div style="margin:12px 14px 5px;background:#203143;border-radius:14px;overflow:hidden"><img style="width:100%;display:block" src="${$("#start").toDataURL()}"><div style="padding:12px 14px"><b style="overflow-wrap:anywhere"></b><p style="margin-top:7px">Подписка активна до 19.01.2027<br>Устройства · 2 из 3</p></div></div>`;
  box.querySelector("strong").textContent = box.querySelector("b").textContent =
    state.brand;
  [
    "Моя подписка",
    "Продлить подписку",
    "Пригласить друзей",
    "Поддержка",
  ].forEach((t, i) => {
    let d = document.createElement("div");
    d.style =
      "display:flex;align-items:center;justify-content:center;gap:8px;font-size:14px;font-weight:550;padding:10px;margin:4px 14px 0;border-radius:8px;background:" +
      ([state.color, "#197657"][i] || "#263a4d");
    d.innerHTML =
      icon(["key-round", "calendar-plus", "gift", "headphones"][i]) + t;
    box.append(d);
  });
  b.append(box);
  $("#modalTitle").textContent = "Предпросмотр Telegram";
  $("#modal").style.width = "min(92vw,440px)";
  $("#modal").showModal();
}
const blobOf = (el, type = "image/png") =>
  new Promise((res, rej) =>
    el.toBlob(
      (v) => (v ? res(v) : rej(new Error("Ошибка экспорта"))),
      type,
      0.955,
    ),
  );
const read = async (blob) => new Uint8Array(await blob.arrayBuffer());
function word(size) {
  let a = new Uint8Array(size);
  let v = new DataView(a.buffer);
  return [
    a,
    (p, n) => v.setUint16(p, n, true),
    (p, n) => v.setUint32(p, n, true),
  ];
}
async function icoFile() {
  const sizes = [16, 32, 48, 256],
    parts = [],
    [head, s, l] = word(6 + 16 * sizes.length);
  s(2, 1);
  s(4, sizes.length);
  let offset = head.length;
  for (let i = 0; i < sizes.length; i++) {
    const n = sizes[i],
      el = canvas(n, n),
      ctx = el.getContext("2d");
    ctx.imageSmoothingQuality = "high";
    ctx.drawImage($("#icon"), 0, 0, n, n);
    let img = await blobOf(el),
      byte = 6 + 16 * i;
    head[byte] = head[byte + 1] = n % 256;
    s(byte + 4, 1);
    s(byte + 6, 32);
    l(byte + 8, img.size);
    l(byte + 12, offset);
    parts.push(img);
    offset += img.size;
  }
  return new Blob([head, ...parts], { type: "image/x-icon" });
}
const table = Uint32Array.from({ length: 256 }, (_, n) => {
  for (let i = 0; i < 8; i++) n = (n >>> 1) ^ (n & 1 ? 0xedb88320 : 0);
  return n >>> 0;
});
function sum(data) {
  let c = 0xffffffff;
  for (let i of data) c = table[(c ^ i) & 255] ^ (c >>> 8);
  return ~c >>> 0;
}
async function zip(entries) {
  let files = [],
    directory = [],
    offset = 0,
    size = 0;
  for (const [path, b] of entries) {
    let bytes = await read(b),
      name = new TextEncoder().encode(path),
      crc = sum(bytes);
    const [fh, s, l] = word(30),
      [cd, c, d] = word(46);
    l(0, 0x04034b50);
    s(4, 20);
    s(6, 0x800);
    s(12, 0x5d94);
    l(14, crc);
    l(18, b.size);
    l(22, b.size);
    s(26, name.length);
    d(0, 0x02014b50);
    c(4, 20);
    cd.set(fh.slice(4), 6);
    d(42, offset);
    directory.push(cd, name);
    files.push(fh, name, b);
    offset += name.length + fh.length + b.size;
    size += name.length + cd.length;
  }
  const [end, s, l] = word(22);
  l(0, 0x06054b50);
  s(8, entries.length);
  s(10, entries.length);
  l(12, size);
  l(16, offset);
  return new Blob([...files, ...directory, end], { type: "application/zip" });
}
const save = (name, data) => {
  const a = document.createElement("a");
  a.href = URL.createObjectURL(data);
  a.download = name;
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(a.href), 60000);
};
function styleFile() {
  return new Blob([JSON.stringify(state, null, 2)], {
    type: "application/json",
  });
}
const output = async (k) =>
  k === "icon"
    ? icoFile()
    : blobOf(getCanvas(k), k === "logo" ? "image/png" : "image/jpeg");
async function collect() {
  const preset = styleFile();
  const entries = await Promise.all(
    Object.entries(files).map(async ([k, name]) => [name, await output(k)]),
  );
  entries.push(["style.json", preset]);
  return zip(entries);
}
function decodeLogo(src) {
  return new Promise((ok, fail) => {
    const i = new Image();
    i.onload = () => {
      let scale = Math.min(1, 1024 / Math.max(i.width, i.height));
      const dest = canvas(
        Math.max(1, i.width * scale),
        Math.max(1, i.height * scale),
      );
      dest.getContext("2d").drawImage(i, 0, 0, dest.width, dest.height);
      ok(dest);
    };
    i.onerror = fail;
    i.src = src;
  });
}
async function readLogo(src) {
  if (!/^data:image\/png;base64,iVBORw0KGgo/.test(src) || src.length > 12000000)
    throw Error();
  const h = atob(src.split(",")[1].slice(0, 40)),
    view = new DataView(Uint8Array.from(h, (c) => c.charCodeAt(0)).buffer);
  if (view.getUint32(16) > 5000 || view.getUint32(20) > 5000) throw Error();
  return decodeLogo(src);
}
async function restore(f) {
  if (f.size > 8000000) throw Error();
  let a = JSON.parse(await f.text());
  if (
    a.format !== "axottle-style-1" ||
    typeof a.brand !== "string" ||
    a.brand.length > 48 ||
    typeof a.letter !== "string" ||
    !/^[\p{L}\p{N}]$/u.test(a.letter) ||
    !Object.hasOwn(themes, a.theme) ||
    typeof a.color !== "string" ||
    !/^#[0-9a-f]{6}$/i.test(a.color) ||
    !Number.isInteger(a.variation) ||
    a.variation < 0 ||
    a.variation >= 10000 ||
    typeof a.logo !== "string"
  )
    throw Error();
  const next = a.logo ? await readLogo(a.logo) : null;
  state = Object.fromEntries(Object.keys(state).map((k) => [k, a[k]]));
  custom = next;
  $("#brand").value = a.brand;
  $("#initial").value = a.letter;
  manual = true;
  render(true);
  say("Стиль загружен");
}
function asData(file) {
  return new Promise((resolve, reject) => {
    let r = new FileReader();
    r.onload = () => resolve(r.result);
    r.onerror = reject;
    r.readAsDataURL(file);
  });
}
function setup() {
  for (const [k, t] of Object.entries(themes)) {
    let el = document.createElement("button");
    el.className = "theme";
    el.dataset.theme = k;
    el.style.setProperty("--dot", t.color);
    el.innerHTML = `<img alt=""><span><i></i>${t.name}</span>`;
    $("#themes").append(el);
  }
  for (const [k, title] of scenes) {
    files[k] = "images/" + k + ".jpeg";
    $("#gallery").insertAdjacentHTML(
      "beforeend",
      `<div class="tile"><button data-large="${k}" aria-label="Увеличить · ${title}"><canvas id="${k}" width="1920" height="1080"></canvas></button><div class="tilefoot">${title}<button class="quiet" data-save="${k}" aria-label="Скачать · ${title}">${icon("download")}</button></div></div>`,
    );
  }
  $("#close").onclick = () => $("#modal").close();
  $("#preview").onclick = telegram;
  $("#brand").oninput = (e) => {
    state.brand = e.target.value.trim();
    $("#crumb").textContent = $("#name").textContent = state.brand || "Бот";
    if (!manual) replaceLetter(state.brand);
  };
  $("#initial").oninput = (e) => {
    manual = !!e.target.value;
    if (manual) replaceLetter(e.target.value);
  };
  $("#initial").onblur = (e) => {
    if (!e.target.value) replaceLetter(state.brand);
  };
  $("#remove").onclick = () => {
    custom = null;
    state.logo = "";
    render(false);
  };
  $("#file").onchange = async (e) => {
    const f = e.target.files[0];
    if (!f) return;
    try {
      if (f.size > 8000000 || f.type !== "image/png") throw Error();
      custom = await readLogo(await asData(f));
      state.logo = custom.toDataURL();
      render(false);
    } catch {
      say("Выберите PNG до 8 МБ и 5 000 пикселей по каждой стороне");
    } finally {
      e.target.value = "";
    }
  };
  $("#load").onchange = async (e) => {
    let f = e.target.files[0];
    if (!f) return;
    try {
      await restore(f);
    } catch {
      say("Выберите файл стиля из генератора");
    } finally {
      e.target.value = "";
    }
  };
  $("#store").onclick = () => save(family() + "-style.json", styleFile());
  $("#shuffle").onclick = () => {
    state.variation = (state.variation + 1) % 10000;
    render(true);
  };
  $("#restore").onclick = () => {
    state.color = themes[state.theme].color;
    render(false);
  };
  $("#color").onchange = (e) => {
    state.color = e.target.value.toUpperCase();
    render(false);
  };
  $("#code").onchange = (e) => {
    if (/^#[0-9a-f]{6}$/i.test(e.target.value))
      state.color = e.target.value.toUpperCase();
    else say("Введите цвет в формате #2568DE");
    render(false);
  };
  $("#zip").onclick = async (e) => {
    let button = e.currentTarget,
      original = button.innerHTML;
    button.disabled = true;
    button.textContent = "Готовим архив…";
    let name = family();
    try {
      save(name + "-bot.zip", await collect());
    } catch {
      say("Не удалось создать архив");
    } finally {
      button.disabled = false;
      button.innerHTML = original;
    }
  };
  document.addEventListener("click", async (e) => {
    let btn = e.target.closest("button");
    if (!btn) return;
    let { theme, save: key, large } = btn.dataset;
    if (theme) {
      state.theme = theme;
      state.color = themes[theme].color;
      render(true);
    }
    if (large) getPreview(large);
    if (key) save(files[key].split("/").pop(), await output(key));
  });
}
async function init() {
  setup();
  await Promise.all(
    ["800 114px Manrope", "500 15px GS", "500 15px Onest"].map((f) =>
      document.fonts.load(f, "H Я"),
    ),
  );
  render(true);
  const thumb = canvas(236, 106);
  for (const [k, t] of Object.entries(themes)) {
    let s = k === state.theme ? backdrop : landscape(t, 0);
    thumb.getContext("2d").drawImage(s, 0, 0, 236, 106);
    document.querySelector('[data-theme="' + k + '"] img').src =
      thumb.toDataURL("image/jpeg", 0.9);
    if (s !== backdrop) s.width = 1;
  }
  ready = true;
  document.documentElement.dataset.loaded = 1;
}
const initial = new URLSearchParams(location.hash.slice(1));
state.brand = (initial.get("brand") || "Мой сервис").trim().slice(0, 48);
state.letter = (state.brand.toUpperCase().match(/[\p{L}\p{N}]/u) || ["М"])[0];
state.theme = Object.hasOwn(themes, initial.get("theme"))
  ? initial.get("theme")
  : "horizon";
state.color = /^#[0-9a-f]{6}$/i.test(initial.get("color"))
  ? initial.get("color")
  : themes[state.theme].color;
$("#brand").value = state.brand;
$("#initial").value = state.letter;
init();
