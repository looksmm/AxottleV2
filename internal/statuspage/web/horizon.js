'use strict';

function graphic(id, w, h, scale = 2) {
  const el = document.querySelector('#' + id);
  el.width = w * scale;
  el.height = h * scale;
  const c = el.getContext('2d');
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
function mountain() {
  const w = 1520,
    h = 522,
    c = graphic('sky', w, h),
    rnd = seed(3388);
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
    g.addColorStop(1, col.slice(0, 7) + '00');
    c.fillStyle = g;
    c.fillRect(-1, -1, 2, 2);
    c.restore();
  }
  c.fillStyle = grad(c, 0, 0, 0, 375, ['#b1d6fa', '#d3eaff', '#f8f6e8', '#efc69f']);
  c.fillRect(0, 0, w, h);
  glow(778, 138, 645, 256, '#ffffffaa');
  glow(1040, 270, 480, 88, '#ffecb4cc');
  for (let i = 0; i < 36; i++) {
    let x = rnd() * w,
      y = rnd() * 178 + 35;
    for (let k = 0; k < 8; k++)
      glow(x + rnd() * 174 - 60, y + rnd() * 14, 8 + 94 * rnd(), 3 + 12 * rnd(), '#ffffff24');
  }
  for (let i = 0; i < 158; i++) {
    let x = rnd() * w,
      y = 150 + rnd() * 95;
    glow(x, y, 80 + rnd() * 95, rnd() * 12 + 1, '#ffffff3c');
  }
  // Successive ridgelines with crags, snow and conifer silhouettes.
  const ridges = [
    [
      [194, 158, 213, 167, 240, 182, 242, 212, 267, 238, 270, 230, 195, 229, 182, 170, 215, 167, 169],
      '#90bde2',
      '#fafcff',
      34,
      0,
    ],
    [
      [177, 206, 130, 212, 172, 251, 236, 265, 280, 253, 274, 260, 234, 203, 231, 123, 185, 159, 223],
      '#6c9fd0',
      '#d3e5f7',
      55,
      0,
    ],
    [
      [173, 112, 186, 246, 218, 206, 257, 286, 290, 309, 293, 275, 243, 216, 132, 203, 224, 145, 124],
      '#477bb7',
      '#c2daf1',
      51,
      0,
    ],
    [
      [159, 232, 224, 261, 274, 265, 306, 325, 338, 333, 334, 290, 259, 281, 242, 271, 211, 243, 197],
      '#477fb8',
      '#b9d1eb',
      30,
      2,
    ],
    [
      [235, 256, 302, 274, 307, 331, 337, 356, 379, 365, 364, 333, 308, 339, 316, 287, 278, 219, 195],
      '#265f9b',
      '#87b4d7',
      25,
      5,
    ],
    [
      [269, 298, 331, 345, 359, 364, 389, 401, 380, 386, 431, 417, 362, 363, 341, 345, 341, 303, 262],
      '#183f70',
      '#4e86be',
      21,
      9,
    ],
    [
      [327, 347, 370, 398, 417, 414, 412, 444, 464, 432, 458, 444, 432, 393, 371, 404, 383, 348, 325],
      '#10365b',
      '#175483',
      18,
      20,
    ],
  ];
  const shore = 398;
  for (let j = 0; j < ridges.length; j++) {
    const [ys, top, bot, sz, trees] = ridges[j],
      a = 78 + j * 17;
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
        c.fillStyle = light > 0 ? '#ecf6ff27' : '#13468917';
        c.fill();
        let snow = Math.max(0, (210 - y) * (0.16 + 0.13 * rnd()) + fbm(x / 18, a + 2) * 22 + light * 6);
        if (snow > 0) {
          c.beginPath();
          c.moveTo(x - 1, y);
          c.lineTo(x + dir * snow * 0.32, y + snow);
          c.lineTo(x + 2, y - 0.5);
          c.closePath();
          c.fillStyle = light > 0 ? '#f7faffc9' : '#d7eaff94';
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
    if (j < 6) glow(740, shore - 28, 1150, 80 + j * 2, '#deeffd61');
  }
  c.save();
  c.beginPath();
  c.rect(0, shore, w, h - shore);
  c.clip();
  c.translate(0, 2 * shore);
  c.scale(1, -1);
  c.drawImage(c.canvas, 0, 0, w, h);
  c.restore();
  c.fillStyle = grad(c, 0, shore, 0, h, ['#a5e1fc9c', '#a1d6efd9', '#d0edff']);
  c.fillRect(0, shore, w, h - shore);
  for (let i = 0; i < 2100; i++) {
    c.fillStyle = i % 3 ? '#d8f6ff47' : '#497ca633';
    c.fillRect(rnd() * w, shore + rnd() * 120, 2 + rnd() * 45, 0.3 + rnd() * 0.8);
  }
  for (let j of [0, 1]) {
    c.save();
    if (j) {
      c.translate(w, 0);
      c.scale(-1, 1);
    }
    let color = j ? '#0c294d' : '#103457';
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
  // Thin, distant birds.
  c.lineWidth = 1.5;
  c.lineCap = 'round';
  c.strokeStyle = '#325472b0';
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

mountain();
