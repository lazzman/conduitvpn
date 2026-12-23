/* Minimal zero-dependency ISO/IEC 18004 QR Code SVG renderer (Byte mode, ECC L, V1–V15). */
"use strict";

(() => {
  // [ecPerBlock, g1Blocks, g1Data, g2Blocks, g2Data, alignCenters]
  const VERSIONS = [
    null,
    [7, 1, 19, 0, 0, []],
    [10, 1, 34, 0, 0, [6, 18]],
    [15, 1, 55, 0, 0, [6, 22]],
    [20, 1, 80, 0, 0, [6, 26]],
    [26, 1, 108, 0, 0, [6, 30]],
    [18, 2, 68, 0, 0, [6, 34]],
    [20, 2, 78, 0, 0, [6, 22, 38]],
    [24, 2, 97, 0, 0, [6, 24, 42]],
    [30, 2, 116, 0, 0, [6, 26, 46]],
    [18, 2, 68, 2, 69, [6, 28, 50]],
    [20, 4, 81, 0, 0, [6, 30, 54]],
    [24, 2, 92, 2, 93, [6, 32, 58]],
    [26, 4, 107, 0, 0, [6, 34, 62]],
    [30, 3, 115, 1, 116, [6, 26, 46, 66]],
    [22, 5, 87, 1, 88, [6, 26, 48, 70]],
  ];

  // GF(256) log/exp tables (primitive polynomial 0x11d)
  const EXP = new Uint8Array(512);
  const LOG = new Uint8Array(256);
  {
    let x = 1;
    for (let i = 0; i < 255; i++) {
      EXP[i] = x;
      LOG[x] = i;
      x <<= 1;
      if (x & 0x100) x ^= 0x11d;
    }
    for (let i = 255; i < 512; i++) EXP[i] = EXP[i - 255];
  }

  function gfMul(a, b) {
    return a === 0 || b === 0 ? 0 : EXP[LOG[a] + LOG[b]];
  }

  function rsGenerator(degree) {
    let poly = [1];
    for (let i = 0; i < degree; i++) {
      const next = new Array(poly.length + 1).fill(0);
      const root = EXP[i];
      for (let j = 0; j < poly.length; j++) {
        next[j] ^= poly[j];
        next[j + 1] ^= gfMul(poly[j], root);
      }
      poly = next;
    }
    return poly;
  }

  function rsRemainder(data, ecLen) {
    const gen = rsGenerator(ecLen);
    const rem = new Uint8Array(ecLen);
    for (let i = 0; i < data.length; i++) {
      const factor = data[i] ^ rem[0];
      for (let j = 0; j < ecLen - 1; j++) rem[j] = rem[j + 1];
      rem[ecLen - 1] = 0;
      if (factor !== 0) {
        for (let j = 0; j < ecLen; j++) rem[j] ^= gfMul(gen[j + 1], factor);
      }
    }
    return rem;
  }

  function encodeData(bytes) {
    let version = 0;
    for (let v = 1; v < VERSIONS.length; v++) {
      const [, g1, d1, g2, d2] = VERSIONS[v];
      const capBytes = g1 * d1 + g2 * d2;
      const countBits = v <= 9 ? 8 : 16;
      const neededBits = 4 + countBits + bytes.length * 8;
      if (neededBits <= capBytes * 8) {
        version = v;
        break;
      }
    }
    if (!version) return null;

    const [ecLen, g1, d1, g2, d2] = VERSIONS[version];
    const totalData = g1 * d1 + g2 * d2;
    const bits = [];
    const pushBits = (val, len) => {
      for (let i = len - 1; i >= 0; i--) bits.push((val >>> i) & 1);
    };
    pushBits(0b0100, 4); // Byte mode
    pushBits(bytes.length, version <= 9 ? 8 : 16);
    for (const b of bytes) pushBits(b, 8);

    const maxBits = totalData * 8;
    const term = Math.min(4, maxBits - bits.length);
    for (let i = 0; i < term; i++) bits.push(0);
    while (bits.length % 8 !== 0) bits.push(0);

    const cw = [];
    for (let i = 0; i < bits.length; i += 8) {
      let b = 0;
      for (let j = 0; j < 8; j++) b = (b << 1) | bits[i + j];
      cw.push(b);
    }
    let padToggle = 0;
    while (cw.length < totalData) {
      cw.push(padToggle ? 0x11 : 0xec);
      padToggle ^= 1;
    }

    // Split into RS blocks and interleave
    const dataBlocks = [];
    const ecBlocks = [];
    let offset = 0;
    for (let i = 0; i < g1; i++) {
      const blk = cw.slice(offset, offset + d1);
      offset += d1;
      dataBlocks.push(blk);
      ecBlocks.push(rsRemainder(blk, ecLen));
    }
    for (let i = 0; i < g2; i++) {
      const blk = cw.slice(offset, offset + d2);
      offset += d2;
      dataBlocks.push(blk);
      ecBlocks.push(rsRemainder(blk, ecLen));
    }

    const out = [];
    const maxDataLen = Math.max(d1, d2);
    for (let i = 0; i < maxDataLen; i++) {
      for (const blk of dataBlocks) if (i < blk.length) out.push(blk[i]);
    }
    for (let i = 0; i < ecLen; i++) {
      for (const ec of ecBlocks) out.push(ec[i]);
    }
    return { version, codewords: out };
  }

  function formatBitsL(mask) {
    const data = (0b01 << 3) | mask; // ECC level L = 01
    let rem = data << 10;
    for (let i = 14; i >= 10; i--) {
      if ((rem >>> i) & 1) rem ^= 0x537 << (i - 10);
    }
    return ((data << 10) | rem) ^ 0x5412;
  }

  function versionBits(v) {
    let rem = v << 12;
    for (let i = 17; i >= 12; i--) {
      if ((rem >>> i) & 1) rem ^= 0x1f25 << (i - 12);
    }
    return (v << 12) | rem;
  }

  function buildMatrix(version, codewords) {
    const size = version * 4 + 17;
    const mod = Array.from({ length: size }, () => new Uint8Array(size));
    const fixed = Array.from({ length: size }, () => new Uint8Array(size));

    const setFixed = (r, c, val) => {
      if (r < 0 || c < 0 || r >= size || c >= size) return;
      mod[r][c] = val ? 1 : 0;
      fixed[r][c] = 1;
    };

    const drawFinder = (r0, c0) => {
      for (let dr = -1; dr <= 7; dr++) {
        for (let dc = -1; dc <= 7; dc++) {
          const r = r0 + dr, c = c0 + dc;
          if (r < 0 || c < 0 || r >= size || c >= size) continue;
          const on =
            (dr >= 0 && dr <= 6 && (dc === 0 || dc === 6)) ||
            (dc >= 0 && dc <= 6 && (dr === 0 || dr === 6)) ||
            (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4);
          setFixed(r, c, on);
        }
      }
    };
    drawFinder(0, 0);
    drawFinder(0, size - 7);
    drawFinder(size - 7, 0);

    // Alignment patterns
    const centers = VERSIONS[version][5];
    for (const r0 of centers) {
      for (const c0 of centers) {
        if ((r0 === 6 && c0 === 6) || (r0 === 6 && c0 === size - 7) || (r0 === size - 7 && c0 === 6)) continue;
        for (let dr = -2; dr <= 2; dr++) {
          for (let dc = -2; dc <= 2; dc++) {
            const d = Math.max(Math.abs(dr), Math.abs(dc));
            setFixed(r0 + dr, c0 + dc, d !== 1);
          }
        }
      }
    }

    // Timing patterns
    for (let i = 8; i < size - 8; i++) {
      setFixed(6, i, i % 2 === 0);
      setFixed(i, 6, i % 2 === 0);
    }

    // Reserve format areas, then set the mandatory dark module (size-8, 8)
    for (let i = 0; i < 9; i++) {
      if (i !== 6) { setFixed(8, i, 0); setFixed(i, 8, 0); }
    }
    for (let i = 0; i < 8; i++) {
      setFixed(8, size - 1 - i, 0);
      if (i < 7) setFixed(size - 1 - i, 8, 0);
    }
    setFixed(size - 8, 8, 1);

    // Version info for V >= 7
    if (version >= 7) {
      const vb = versionBits(version);
      for (let i = 0; i < 18; i++) {
        const bit = (vb >>> i) & 1;
        const r = Math.floor(i / 3);
        const c = size - 11 + (i % 3);
        setFixed(r, c, bit);
        setFixed(c, r, bit);
      }
    }

    // Place data bits in zigzag columns
    let bitIdx = 0;
    const totalBits = codewords.length * 8;
    for (let right = size - 1; right >= 1; right -= 2) {
      if (right === 6) right = 5;
      const upward = (((size - 1 - right) / 2) | 0) % 2 === 0;
      for (let step = 0; step < size; step++) {
        const r = upward ? size - 1 - step : step;
        for (let dx = 0; dx < 2; dx++) {
          const c = right - dx;
          if (fixed[r][c]) continue;
          let bit = 0;
          if (bitIdx < totalBits) {
            bit = (codewords[bitIdx >>> 3] >>> (7 - (bitIdx & 7))) & 1;
          }
          mod[r][c] = bit;
          bitIdx++;
        }
      }
    }

    const maskPred = [
      (r, c) => (r + c) % 2 === 0,
      (r) => r % 2 === 0,
      (_, c) => c % 3 === 0,
      (r, c) => (r + c) % 3 === 0,
      (r, c) => (Math.floor(r / 2) + Math.floor(c / 3)) % 2 === 0,
      (r, c) => ((r * c) % 2) + ((r * c) % 3) === 0,
      (r, c) => (((r * c) % 2) + ((r * c) % 3)) % 2 === 0,
      (r, c) => (((r + c) % 2) + ((r * c) % 3)) % 2 === 0,
    ];

    const applyFormat = (grid, mask) => {
      const fb = formatBitsL(mask);
      // Top-left copy: bits 14..9 on row 8 cols 0..5, bit 8 at (8,7), bit 7 at (8,8), bit 6 at (7,8), bits 5..0 on col 8 rows 5..0
      for (let i = 0; i <= 5; i++) grid[8][i] = (fb >>> (14 - i)) & 1;
      grid[8][7] = (fb >>> 8) & 1;
      grid[8][8] = (fb >>> 7) & 1;
      grid[7][8] = (fb >>> 6) & 1;
      for (let i = 0; i <= 5; i++) grid[5 - i][8] = (fb >>> (5 - i)) & 1;
      // Split copy: bits 14..8 on col 8 rows (size-1)..(size-7), bits 7..0 on row 8 cols (size-8)..(size-1)
      for (let i = 0; i < 7; i++) grid[size - 1 - i][8] = (fb >>> (14 - i)) & 1;
      for (let i = 0; i < 8; i++) grid[8][size - 8 + i] = (fb >>> (7 - i)) & 1;
    };

    const scoreGrid = (grid) => {
      let score = 0;
      for (let r = 0; r < size; r++) {
        let run = 1;
        for (let c = 1; c < size; c++) {
          if (grid[r][c] === grid[r][c - 1]) {
            run++;
            if (run === 5) score += 3;
            else if (run > 5) score += 1;
          } else run = 1;
        }
      }
      for (let c = 0; c < size; c++) {
        let run = 1;
        for (let r = 1; r < size; r++) {
          if (grid[r][c] === grid[r - 1][c]) {
            run++;
            if (run === 5) score += 3;
            else if (run > 5) score += 1;
          } else run = 1;
        }
      }
      let dark = 0;
      for (let r = 0; r < size; r++) {
        for (let c = 0; c < size; c++) {
          if (grid[r][c]) dark++;
          if (r + 1 < size && c + 1 < size) {
            const v = grid[r][c];
            if (v === grid[r][c + 1] && v === grid[r + 1][c] && v === grid[r + 1][c + 1]) score += 3;
          }
        }
      }
      // N3: finder-like 1:1:3:1:1 ratio preceded or followed by 4 light modules (+40 each).
      const isFinderLike = (a, b, c, d, e, f, g, h, i, j, k) =>
        (a === 1 && b === 0 && c === 1 && d === 1 && e === 1 && f === 0 && g === 1 && h === 0 && i === 0 && j === 0 && k === 0) ||
        (a === 0 && b === 0 && c === 0 && d === 0 && e === 1 && f === 0 && g === 1 && h === 1 && i === 1 && j === 0 && k === 1);
      for (let r = 0; r < size; r++) {
        const row = grid[r];
        for (let c = 0; c <= size - 11; c++) {
          if (isFinderLike(row[c], row[c + 1], row[c + 2], row[c + 3], row[c + 4], row[c + 5], row[c + 6], row[c + 7], row[c + 8], row[c + 9], row[c + 10])) {
            score += 40;
          }
        }
      }
      for (let c = 0; c < size; c++) {
        for (let r = 0; r <= size - 11; r++) {
          if (isFinderLike(grid[r][c], grid[r + 1][c], grid[r + 2][c], grid[r + 3][c], grid[r + 4][c], grid[r + 5][c], grid[r + 6][c], grid[r + 7][c], grid[r + 8][c], grid[r + 9][c], grid[r + 10][c])) {
            score += 40;
          }
        }
      }
      const pct = Math.abs((dark * 100) / (size * size) - 50);
      score += Math.floor(pct / 5) * 10;
      return score;
    };

    let bestGrid = null;
    let bestScore = Infinity;
    for (let m = 0; m < 8; m++) {
      const cand = mod.map((row) => row.slice());
      const pred = maskPred[m];
      for (let r = 0; r < size; r++) {
        for (let c = 0; c < size; c++) {
          if (!fixed[r][c] && pred(r, c)) cand[r][c] ^= 1;
        }
      }
      applyFormat(cand, m);
      const sc = scoreGrid(cand);
      if (sc < bestScore) {
        bestScore = sc;
        bestGrid = cand;
      }
    }
    return bestGrid;
  }

  function renderSVG(text, ariaLabel) {
    if (!text) return null;
    const bytes = new TextEncoder().encode(String(text));
    const enc = encodeData(bytes);
    if (!enc) return null;
    const grid = buildMatrix(enc.version, enc.codewords);
    const size = grid.length;
    const quiet = 4;
    const total = size + quiet * 2;
    const ns = "http://www.w3.org/2000/svg";

    const svg = document.createElementNS(ns, "svg");
    svg.setAttribute("viewBox", `0 0 ${total} ${total}`);
    svg.setAttribute("class", "qr-svg");
    svg.setAttribute("shape-rendering", "crispEdges");
    svg.setAttribute("role", "img");
    if (ariaLabel) svg.setAttribute("aria-label", ariaLabel);

    const bg = document.createElementNS(ns, "rect");
    bg.setAttribute("width", String(total));
    bg.setAttribute("height", String(total));
    bg.setAttribute("fill", "#ffffff");
    svg.appendChild(bg);

    const parts = [];
    for (let r = 0; r < size; r++) {
      for (let c = 0; c < size; c++) {
        if (grid[r][c]) parts.push(`M${c + quiet},${r + quiet}h1v1h-1z`);
      }
    }
    const path = document.createElementNS(ns, "path");
    path.setAttribute("d", parts.join(""));
    path.setAttribute("fill", "#111113");
    svg.appendChild(path);
    return svg;
  }

  window.ConduitQR = { renderSVG, encodeData, buildMatrix };
})();
