"use strict";

const chartHeight = 260;
const chartMargin = { top: 14, right: 16, bottom: 28, left: 56 };
// Large values keep every whole digit and small ones keep 5 significant digits.
const numberFormat = new Intl.NumberFormat(undefined, { maximumSignificantDigits: 5, maximumFractionDigits: 2, roundingPriority: "morePrecision" });
const timeFormat = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });

function svg(name, attributes, text) {
  const node = document.createElementNS("http://www.w3.org/2000/svg", name);
  for (const [key, value] of Object.entries(attributes)) {
    node.setAttribute(key, value);
  }
  if (text !== undefined) {
    node.textContent = text;
  }
  return node;
}

// niceTicks returns round numbers that cover low to high in about four steps.
function niceTicks(low, high) {
  // Values that differ only by floating-point noise would need steps too small to count.
  if (high - low <= Math.abs(low) * 1e-12) {
    const room = Math.abs(low) / 10 || 1;
    low -= room;
    high += room;
  }
  const rough = (high - low) / 4;
  const power = 10 ** Math.floor(Math.log10(rough));
  const step = [1, 2, 5, 10].map((n) => n * power).find((n) => n >= rough);
  const ticks = [];
  for (let i = Math.floor(low / step); i <= Math.ceil(high / step); i++) {
    ticks.push(i * step);
  }
  return ticks;
}

function timeLabel(time, span) {
  const day = 24 * 3600e3;
  const options = span <= day ? { hour: "2-digit", minute: "2-digit" }
    : span <= 60 * day ? { day: "numeric", month: "short" } : { month: "short", year: "numeric" };
  return new Intl.DateTimeFormat(undefined, options).format(time);
}

// segments cuts the line where maxGap passed without a value, so an outage does not look like a trend.
function segments(points, maxGap) {
  const parts = [];
  points.forEach((point, i) => {
    if (i === 0 || point.time - points[i - 1].time > maxGap) {
      parts.push([]);
    }
    parts.at(-1).push(point);
  });
  return parts;
}

function nearest(points, time) {
  let low = 0;
  let high = points.length - 1;
  while (low < high) {
    const middle = (low + high) >> 1;
    if (points[middle].time < time) {
      low = middle + 1;
    } else {
      high = middle;
    }
  }
  return low > 0 && time - points[low - 1].time < points[low].time - time ? low - 1 : low;
}

// drawChart fills container with one line; points are {time, value} in time order, with min and max for hourly values.
function drawChart(container, { points, from, to, unit, label, maxGap }) {
  const width = Math.max(container.clientWidth, 280);
  const { top, right, bottom, left } = chartMargin;
  let low = Infinity;
  let high = -Infinity;
  for (const p of points) {
    low = Math.min(low, p.min ?? p.value);
    high = Math.max(high, p.max ?? p.value);
  }
  const ticks = niceTicks(low, high);
  const [bottomValue, topValue] = [ticks[0], ticks.at(-1)];
  const x = (time) => left + (time - from) / (to - from) * (width - left - right);
  const y = (value) => chartHeight - bottom - (value - bottomValue) / (topValue - bottomValue) * (chartHeight - top - bottom);
  const at = (time, value) => `${x(time).toFixed(1)},${y(value).toFixed(1)}`;

  const root = svg("svg", { height: chartHeight, viewBox: `0 0 ${width} ${chartHeight}`, role: "img", tabindex: 0, "aria-label": label });
  for (const tick of ticks) {
    root.append(
      svg("line", { class: "grid", x1: left, x2: width - right, y1: y(tick), y2: y(tick) }),
      svg("text", { x: left - 8, y: y(tick) + 4, "text-anchor": "end" }, numberFormat.format(tick)),
    );
  }
  const labels = Math.max(2, Math.floor(width / 170));
  for (let i = 0; i <= labels; i++) {
    const time = from + (to - from) * i / labels;
    const anchor = i === 0 ? "start" : i === labels ? "end" : "middle";
    root.append(svg("text", { x: x(time), y: chartHeight - 8, "text-anchor": anchor }, timeLabel(time, to - from)));
  }
  for (const part of segments(points, maxGap)) {
    if (part[0].min !== undefined) {
      const outline = part.map((p) => at(p.time, p.max)).concat(part.toReversed().map((p) => at(p.time, p.min)));
      root.append(svg("polygon", { class: "band", points: outline.join(" ") }));
    }
    root.append(part.length === 1
      ? svg("circle", { class: "dot", r: 4, cx: x(part[0].time), cy: y(part[0].value) })
      : svg("polyline", { class: "series", points: part.map((p) => at(p.time, p.value)).join(" ") }));
  }

  const crosshair = svg("line", { class: "crosshair", y1: top, y2: chartHeight - bottom });
  const dot = svg("circle", { class: "dot", r: 4.5 });
  const tip = svg("g", { class: "tip" });
  const hover = svg("g", { visibility: "hidden" });
  hover.append(crosshair, dot, tip);
  root.append(hover);
  let shown = points.length - 1;

  function show(index) {
    shown = Math.max(0, Math.min(points.length - 1, index));
    const p = points[shown];
    const lines = [`${numberFormat.format(p.value)} ${unit}`.trim(), timeFormat.format(p.time)];
    if (p.min !== undefined) {
      lines.splice(1, 0, `${numberFormat.format(p.min)} to ${numberFormat.format(p.max)}`);
    }
    crosshair.setAttribute("x1", x(p.time));
    crosshair.setAttribute("x2", x(p.time));
    dot.setAttribute("cx", x(p.time));
    dot.setAttribute("cy", y(p.value));
    hover.setAttribute("visibility", "visible");
    const texts = lines.map((line, i) => svg("text", { x: 8, y: 18 + i * 17 }, line));
    const box = svg("rect", { rx: 4, height: lines.length * 17 + 9 });
    tip.replaceChildren(box, ...texts);
    const boxWidth = Math.max(...texts.map((text) => text.getComputedTextLength())) + 16;
    box.setAttribute("width", boxWidth);
    const beside = x(p.time) + 10 + boxWidth > width ? x(p.time) - 10 - boxWidth : x(p.time) + 10;
    tip.setAttribute("transform", `translate(${Math.max(0, beside)},${top})`);
  }
  const hide = () => hover.setAttribute("visibility", "hidden");
  root.addEventListener("pointermove", (event) => {
    const bounds = root.getBoundingClientRect();
    const position = (event.clientX - bounds.left) / bounds.width * width;
    show(nearest(points, from + (position - left) / (width - left - right) * (to - from)));
  });
  root.addEventListener("pointerleave", hide);
  root.addEventListener("focus", () => show(shown));
  root.addEventListener("blur", hide);
  root.addEventListener("keydown", (event) => {
    const step = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (step) {
      event.preventDefault();
      show(shown + step);
    }
  });
  container.replaceChildren(root);
}
