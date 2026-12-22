// Small SVG charts: horizontal bars (one or two stacked series) and a log-log scatter. Each has a tooltip and a table.
(() => {
  const NS = "http://www.w3.org/2000/svg";
  const el = (p, n, a = {}, t) => { const e = document.createElementNS(NS, n); for (const k in a) e.setAttribute(k, a[k]); if (t != null) e.textContent = t; p.append(e); return e; };
  const html = (p, n, c, t) => { const e = document.createElement(n); if (c) e.className = c; if (t != null) e.textContent = t; p.append(e); return e; };
  const tip = html(document.body, "div"); tip.id = "tip"; tip.setAttribute("role", "status");
  const show = (e, t) => { tip.textContent = t; tip.classList.add("on"); const r = tip.getBoundingClientRect(), b = e.target.getBoundingClientRect();
    const x = e.clientX || b.x + b.width / 2, y = e.clientY || b.y; tip.style.left = Math.max(8, Math.min(innerWidth - r.width - 8, x + 14)) + "px"; tip.style.top = Math.max(8, y - r.height - 12) + "px"; };
  const hover = (n, t) => { n.addEventListener("pointermove", e => show(e, t)); n.addEventListener("pointerleave", () => tip.classList.remove("on")); };
  const table = (root, head, rows) => { const d = html(root, "details"); html(d, "summary", "", "Show the numbers as a table"); const s = html(d, "div", "scroll"), t = html(s, "table");
    const h = html(html(t, "thead"), "tr"); head.forEach(x => html(h, "th", "", x)); const b = html(t, "tbody"); rows.forEach(r => { const tr = html(b, "tr"); r.forEach(x => html(tr, "td", "", x)); }); };
  const legend = (root, names, vars, turn) => { const l = html(root, "div", "legend"); names.forEach((n, i) => { const s = html(l, "span"); const m = html(s, "i"); m.style.background = `var(${vars[i]})`; if (i === turn) m.style.transform = "rotate(45deg) scale(.85)"; s.append(n); }); };
  const right = (x, y, w, h, r) => { r = Math.min(r, w, h / 2); return `M${x},${y}h${w - r}a${r},${r} 0 0 1 ${r},${r}v${h - 2 * r}a${r},${r} 0 0 1 ${-r},${r}h${-(w - r)}z`; };

  function draw(root, f) { const holder = html(root, "div"); let w = 0; new ResizeObserver(() => { const n = Math.round(holder.clientWidth); if (n && n !== w) { w = n; holder.replaceChildren(); f(holder, w); } }).observe(holder); }

  // rows: [label, value, second value or note]; opts: unit, max, ticks, ref, stacked: [name, name]
  function bars(root, rows, o) {
    if (o.stacked) legend(root, o.stacked, ["--series-1", "--series-2"]);
    draw(root, (holder, W) => {
      const narrow = W < 560, left = narrow ? 0 : Math.min(230, W * .34), step = narrow ? 46 : 32, h = 16, top = o.ref ? 22 : 4, H = top + rows.length * step + 24, pad = 58;
      const s = el(holder, "svg", { viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": o.label });
      const x = v => left + (W - left - pad) * v / o.max;
      o.ticks.forEach(t => { el(s, "line", { x1: x(t), x2: x(t), y1: top, y2: H - 20, stroke: "var(--grid)" }); el(s, "text", { x: x(t), y: H - 5, "text-anchor": t ? "middle" : "start" }, t + (o.unit || "")); });
      rows.forEach((r, i) => {
        const y = top + i * step + (narrow ? 20 : 7), total = r[1] + (o.stacked ? r[2] : 0), g = el(s, "g", { tabindex: 0 });
        el(g, "rect", { x: 0, y: y - (narrow ? 20 : 7), width: W, height: step, fill: "transparent" });
        el(g, "text", { class: "l", x: narrow ? 0 : left - 12, y: narrow ? y - 6 : y + 12, "text-anchor": narrow ? "start" : "end" }, r[0]);
        const a = x(r[1]) - left;
        if (o.stacked) { el(g, "rect", { x: left, y, width: Math.max(1, a - 1), height: h, fill: "var(--series-1)" }); el(g, "path", { d: right(x(r[1]) + 1, y, Math.max(2, x(total) - x(r[1]) - 1), h, 4), fill: "var(--series-2)" }); }
        else el(g, "path", { d: right(left, y, Math.max(2, a), h, 4), fill: "var(--series-1)" });
        el(g, "text", { class: "v", x: Math.max(x(total), o.ref && total <= o.ref[0] ? x(o.ref[0]) : 0) + 7, y: y + 12.5 }, (Math.round(total * 10) / 10) + (o.unit || ""));
        const t = o.stacked ? `${r[0]}: ${o.stacked[0]} ${r[1]}${o.unit}, ${o.stacked[1]} ${r[2]}${o.unit}` : `${r[0]}: ${r[1]}${o.unit}${r[2] ? ". " + r[2] : ""}`;
        hover(g, t); g.addEventListener("focus", e => show(e, t)); g.addEventListener("blur", () => tip.classList.remove("on"));
      });
      if (o.ref) { el(s, "line", { x1: x(o.ref[0]), x2: x(o.ref[0]), y1: top - 2, y2: H - 20, stroke: "var(--ink)", "stroke-width": 1.5 }); el(s, "text", { x: x(o.ref[0]) + 5, y: 12 }, o.ref[1]); }
    });
    table(root, o.head, rows.map(r => r.map(v => typeof v === "number" ? v + (o.unit || "") : v)));
  }

  // rows: [name, x seconds, y seconds, passed]
  function scatter(root, rows, o) {
    draw(root, (holder, W) => {
      const L = 46, B = 40, T = 10, R = 14, H = Math.min(520, Math.max(320, W * .62)), lo = Math.log10(o.min), hi = Math.log10(o.max);
      const s = el(holder, "svg", { viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": o.label });
      const x = v => L + (W - L - R) * (Math.log10(v) - lo) / (hi - lo), y = v => H - B - (H - B - T) * (Math.log10(v) - lo) / (hi - lo);
      o.ticks.forEach(([v, t]) => { el(s, "line", { x1: x(v), x2: x(v), y1: T, y2: H - B, stroke: "var(--grid)" }); el(s, "line", { x1: L, x2: W - R, y1: y(v), y2: y(v), stroke: "var(--grid)" }); el(s, "text", { x: x(v), y: H - B + 18, "text-anchor": "middle" }, t); el(s, "text", { x: L - 8, y: y(v) + 4, "text-anchor": "end" }, t); });
      el(s, "text", { x: W - R, y: H - 4, "text-anchor": "end" }, o.x); el(s, "text", { x: L + 6, y: T + 12 }, o.y);
      [[1, "same speed"], [2, "2× slower"]].forEach(([k, t]) => { const a = o.min, b = o.max / k; el(s, "line", { x1: x(a), y1: y(a * k), x2: x(b), y2: y(b * k), stroke: "var(--muted)", "stroke-width": 1.2, "stroke-dasharray": k > 1 ? "4 4" : "none" }); const m = k > 1 ? 2.6 : 3; el(s, "text", { x: x(m) + (k > 1 ? -8 : 10), y: y(m * k) + (k > 1 ? -6 : 14), "text-anchor": k > 1 ? "end" : "start" }, t); });
      rows.forEach(r => { const cx = x(r[1]), cy = y(r[2]), g = el(s, "g"); 
        if (r[3]) el(g, "circle", { cx, cy, r: 5, fill: "var(--series-1)", stroke: "var(--bg)", "stroke-width": 2 });
        else { el(g, "rect", { x: cx - 5.5, y: cy - 5.5, width: 11, height: 11, fill: "var(--series-2)", stroke: "var(--bg)", "stroke-width": 2, transform: `rotate(45 ${cx} ${cy})` }); if (W > 560) el(g, "text", { class: "l", x: cx - 11, y: cy - 7, "text-anchor": "end" }, r[0]); }
        el(g, "circle", { cx, cy, r: 12, fill: "transparent" }); hover(g, `${r[0]}: ${r[1]} s native, ${r[2]} s in a sandbox (${(r[2] / r[1]).toFixed(1)}×)${r[3] ? "" : ", fails in the sandbox"}`); });
    });
    legend(root, ["passes in both", "passes natively, fails in the sandbox"], ["--series-1", "--series-2"], 1);
    table(root, ["Task", "Native, s", "Sandbox, s", "Ratio", "Result in the sandbox"], [...rows].sort((a, b) => b[2] / b[1] - a[2] / a[1]).map(r => [r[0], r[1], r[2], (r[2] / r[1]).toFixed(2), r[3] ? "pass" : "fail"]));
  }
  window.charts = { bars, scatter };
  document.querySelectorAll("[data-chart]").forEach(n => { const c = DATA[n.dataset.chart]; charts[c.type](n, c.rows, c); });
})();
