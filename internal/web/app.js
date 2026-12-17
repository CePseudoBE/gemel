"use strict";

const pageSize = 1000;
const retryMilliseconds = 10_000;
const hour = 3600e3;
const maxTableRows = 500;
const unitNames = {
  CEL: "°C", FAH: "°F", KEL: "K", P1: "%", 59: "ppm", PAL: "Pa", A97: "hPa", LUX: "lx", "2N": "dB",
  WTT: "W", KWT: "kW", KWH: "kWh", MTR: "m", MTK: "m²", MTQ: "m³", KMH: "km/h", MTS: "m/s",
};

const collator = new Intl.Collator(undefined, { numeric: true });
const byId = (id) => document.getElementById(id);
const entities = new Map();
const places = new Map();
let selected = new URLSearchParams(location.search).get("id");
let property = null;
// chart is what drawChart shows; a live value is added to it, and the window is redrawn on resize.
let chart = null;
let reloading = null;
let retry;
let streaming = false;
let loaded = false;
// waiting holds the changes that arrive during a load, whose answer may be older than they are.
let waiting = [];

function element(name, ...children) {
  const node = document.createElement(name);
  node.append(...children);
  return node;
}

async function send(path, options) {
  const response = await fetch(path, options);
  if (response.status === 401) {
    location.assign("/login");
    throw new Error("login required");
  }
  if (!response.ok) {
    const isJSON = (response.headers.get("Content-Type") ?? "").includes("json");
    const problem = isJSON ? await response.json() : { title: `${response.status} ${response.statusText}` };
    throw new Error(problem.title + (problem.detail ? `: ${problem.detail}` : ""));
  }
  return response;
}

const getJSON = async (path) => (await send(path)).json();

const shortId = (id) => id.split(":").slice(3).join(":");
const nameOf = (entity) => String(entity.name?.value ?? shortId(entity.id));
const unitOf = (attribute) => unitNames[attribute.unitCode] ?? attribute.unitCode ?? "";

function show(value) {
  return typeof value === "number" ? numberFormat.format(value) : String(value);
}

// loadEntities replaces everything known, because changes sent while the stream was down are not sent again.
async function loadEntities() {
  const [access, placeList] = await Promise.all([getJSON("/api/access"), getJSON("/api/places")]);
  byId("account").hidden = !access.login;
  byId("files-button").hidden = !access.manageFiles;
  const found = new Map();
  for (let offset = 0; ; offset += pageSize) {
    const page = await getJSON(`/ngsi-ld/v1/entities?limit=${pageSize}&offset=${offset}`);
    page.forEach((entity) => found.set(entity.id, entity));
    if (page.length < pageSize) {
      break;
    }
  }
  entities.clear();
  found.forEach((entity, id) => entities.set(id, entity));
  places.clear();
  Object.entries(placeList).forEach(([id, place]) => places.set(id, place));
  renderTree();
  renderEntity();
  showPlace();
  showBuilding(building.failed);
}

// reload joins the calls made while one load runs, such as a burst of changes from new entities.
function reload() {
  clearTimeout(retry);
  reloading ??= loadEntities()
    .then(() => {
      loaded = true;
      if (entities.has(selected) && property === null) {
        select(selected);
      }
    })
    .catch((error) => {
      loaded = false;
      byId("list-status").textContent = `Cannot load the entities: ${error.message}`;
      retry = setTimeout(reload, retryMilliseconds);
    })
    .finally(() => {
      reloading = null;
      showConnection();
      // Loading again for an entity that is still unknown would never end.
      waiting.splice(0).filter((change) => entities.has(change.id)).forEach(applyChange);
    });
  return reloading;
}

function showConnection() {
  byId("connection").textContent = !streaming ? "Connection lost, trying again" : loaded ? "Live" : "Loading";
}

function link(entity) {
  const a = element("a", nameOf(entity), " ", element("small", entity.type));
  a.href = `/?id=${encodeURIComponent(entity.id)}`;
  a.dataset.id = entity.id;
  if (entity.id === selected) {
    a.setAttribute("aria-current", "page");
  }
  return a;
}

function branch(siblings, children, open) {
  const ul = element("ul");
  for (const entity of siblings) {
    const below = children.get(entity.id);
    if (!below) {
      const li = element("li", link(entity));
      li.className = "leaf";
      ul.append(li);
      continue;
    }
    const details = element("details", element("summary", link(entity)), branch(below, children, open));
    details.open = open.has(entity.id);
    details.dataset.id = entity.id;
    ul.append(element("li", details));
  }
  return ul;
}

function renderTree() {
  const filter = byId("filter").value.trim().toLowerCase();
  const sorted = [...entities.values()].sort((a, b) => collator.compare(nameOf(a), nameOf(b)));
  if (filter) {
    const matches = sorted.filter((entity) => `${nameOf(entity)} ${entity.id}`.toLowerCase().includes(filter));
    byId("list-status").textContent = `${matches.length} of ${entities.size} entities`;
    byId("tree").replaceChildren(branch(matches, new Map(), new Set()));
    return;
  }
  // A parent outside what the reader may see is missing here, so its children start the tree.
  const children = Map.groupBy(sorted, (entity) => entities.has(entity.isPartOf?.object) ? entity.isPartOf.object : null);
  const closed = new Set([...document.querySelectorAll("#tree details:not([open])")].map((details) => details.dataset.id));
  const known = new Set([...document.querySelectorAll("#tree details")].map((details) => details.dataset.id));
  const open = new Set([...entities.keys()].filter((id) => known.has(id) ? !closed.has(id) : entities.size <= 200));
  for (let id = entities.get(selected)?.isPartOf?.object; entities.has(id) && !open.has(id); id = entities.get(id).isPartOf?.object) {
    open.add(id);
  }
  byId("list-status").textContent = entities.size === 1 ? "1 entity" : `${entities.size} entities`;
  byId("tree").replaceChildren(branch(children.get(null) ?? [], children, open));
}

function renderEntity() {
  const entity = entities.get(selected);
  byId("entity").hidden = !entity;
  byId("message").hidden = Boolean(entity);
  if (!entity) {
    document.title = "Gemel";
    byId("message").textContent = selected ? `No entity ${selected}, or you may not read it.` : "Choose an entity.";
    return;
  }
  document.title = `${nameOf(entity)} · Gemel`;
  byId("entity-name").textContent = nameOf(entity);
  byId("entity-id").textContent = entity.id;
  renderProperties(entity);
}

function renderProperties(entity) {
  const focused = document.activeElement?.dataset?.property;
  const rows = Object.entries(entity).filter(([, value]) => value?.type === "Property").sort(([a], [b]) => a.localeCompare(b));
  if (rows.length === 0) {
    const cell = element("td", "No value yet.");
    cell.colSpan = 3;
    byId("properties").replaceChildren(element("tr", cell));
    return;
  }
  byId("properties").replaceChildren(...rows.map(([name, attribute]) => {
    let title = name;
    if (typeof attribute.value === "number") {
      title = element("button", name);
      title.type = "button";
      title.dataset.property = name;
      title.setAttribute("aria-pressed", name === property);
    }
    const heading = element("th", title);
    heading.scope = "row";
    return element("tr", heading, element("td", `${show(attribute.value)} ${unitOf(attribute)}`.trim()),
      element("td", timeFormat.format(new Date(attribute.observedAt))));
  }));
  if (focused) {
    byId("properties").querySelector(`[data-property="${CSS.escape(focused)}"]`)?.focus();
  }
}

function placeText(place) {
  if (place.gps) {
    return `${place.gps.lat.toFixed(5)}°, ${place.gps.lon.toFixed(5)}°, altitude ${show(place.gps.alt)} m`;
  }
  if (place.local) {
    return `Floor ${place.local.floor}, x ${show(place.local.x)} m, y ${show(place.local.y)} m, z ${show(place.local.z)} m`;
  }
  return place.node ? `Node ${place.node.node} of ${place.node.asset}` : "";
}

function showPlace() {
  const place = places.get(selected);
  byId("place").replaceChildren(place ? placeText(place) : "");
  if (place?.node?.hasFile) {
    const download = element("a", "Download the 3D file");
    download.href = `/api/places/${encodeURIComponent(selected)}/file`;
    byId("place").append(" · ", download);
  }
}

function firstNumber(entity) {
  return Object.entries(entity)
    .filter(([, attribute]) => attribute?.type === "Property" && typeof attribute.value === "number")
    .sort(([, a], [, b]) => Date.parse(b.observedAt) - Date.parse(a.observedAt))[0]?.[0] ?? null;
}

function select(id, name) {
  selected = id;
  property = null;
  renderTree();
  renderEntity();
  showBuilding();
  const entity = entities.get(id);
  if (!entity) {
    return;
  }
  showPlace();
  showHistory(name ?? firstNumber(entity));
  // While the stream is down, choosing an entity still shows its current values.
  getJSON(`/ngsi-ld/v1/entities/${encodeURIComponent(id)}`).then(applyChange, () => {});
}

function openEntity(id, name) {
  history.pushState(null, "", `/?id=${encodeURIComponent(id)}`);
  select(id, name);
}

async function readPoints(id, name, from, to, hourly) {
  const query = new URLSearchParams({
    attrs: name, timerel: "between", timeAt: new Date(from).toISOString(), endTimeAt: new Date(to).toISOString(),
  });
  if (!hourly) {
    const body = await getJSON(`/ngsi-ld/v1/temporal/entities/${encodeURIComponent(id)}?${query}`);
    return body[name].filter((p) => typeof p.value === "number").map((p) => ({ time: Date.parse(p.observedAt), value: p.value }));
  }
  query.set("options", "aggregatedValues");
  query.set("aggrPeriodDuration", "PT1H");
  query.set("aggrMethods", "avg,min,max");
  const { avg, min, max } = (await getJSON(`/ngsi-ld/v1/temporal/entities/${encodeURIComponent(id)}?${query}`))[name];
  return avg.map(([value, start], i) => ({ time: Date.parse(start), value, min: min[i][0], max: max[i][0] }));
}

async function showHistory(name) {
  const id = selected;
  const days = Number(byId("period").value);
  property = name;
  chart = null;
  byId("history").hidden = name === null;
  renderProperties(entities.get(id));
  if (name === null) {
    return;
  }
  const unit = unitOf(entities.get(id)[name]);
  byId("history-title").textContent = unit ? `${name} (${unit})` : name;
  byId("history-note").textContent = "Loading the history…";
  const current = () => id === selected && name === property && days === Number(byId("period").value);
  try {
    const to = Date.now();
    const from = to - days * 24 * hour;
    const points = await readPoints(id, name, from, to, days > 1);
    if (!current()) {
      return;
    }
    const latest = entities.get(id)[name];
    const time = Date.parse(latest.observedAt);
    // A reading that arrived during the request may be missing from its answer.
    if (days === 1 && typeof latest.value === "number" && time >= from && time > (points.at(-1)?.time ?? 0)) {
      points.push({ time, value: latest.value });
    }
    chart = { points, from, to: Math.max(to, points.at(-1)?.time ?? 0), unit, hourly: days > 1, maxGap: days > 1 ? 3 * hour : Infinity, label: `${name} over time; use the arrow keys to read values` };
    renderChart();
  } catch (error) {
    if (current()) {
      byId("chart").replaceChildren();
      byId("points").replaceChildren();
      byId("history-note").textContent = `Cannot read the history: ${error.message}`;
    }
  }
}

function renderChart() {
  const { points, hourly } = chart;
  if (points.length === 0) {
    byId("history-note").textContent = "No value in this period.";
    byId("chart").replaceChildren();
    byId("points").replaceChildren();
    return;
  }
  byId("history-note").textContent = hourly ? "Hourly average; the band runs from the lowest to the highest value." : "Every value.";
  const focused = byId("chart").contains(document.activeElement);
  drawChart(byId("chart"), chart);
  if (focused) {
    byId("chart").firstElementChild.focus();
  }
  const titles = hourly ? ["Hour", "Average", "Lowest", "Highest"] : ["Observed", "Value"];
  byId("points-head").replaceChildren(element("tr", ...titles.map((title) => {
    const th = element("th", title);
    th.scope = "col";
    return th;
  })));
  byId("points").replaceChildren(...points.slice(-maxTableRows).reverse().map((p) => {
    const values = hourly ? [p.value, p.min, p.max] : [p.value];
    return element("tr", element("td", timeFormat.format(p.time)), ...values.map((value) => element("td", show(value))));
  }));
}

function applyChange(change) {
  if (reloading) {
    waiting.push(change);
    return;
  }
  const entity = entities.get(change.id);
  if (!entity) {
    waiting.push(change);
    reload();
    return;
  }
  for (const [name, attribute] of Object.entries(change)) {
    // Late data is history, not the current value.
    if (attribute?.type !== "Property" || Date.parse(entity[name]?.observedAt) > Date.parse(attribute.observedAt)) {
      continue;
    }
    // The store keeps the first of two values observed at the same time.
    if (entity[name]?.observedAt !== attribute.observedAt) {
      entity[name] = attribute;
    }
    const { value } = entity[name];
    if (places.get(change.id)?.node?.asset === building.asset) {
      refreshBuilding();
    }
    if (change.id !== selected) {
      continue;
    }
    renderEntity();
    const time = Date.parse(attribute.observedAt);
    if (name !== property || !chart || chart.hourly || typeof value !== "number" || time <= (chart.points.at(-1)?.time ?? 0)) {
      continue;
    }
    const span = chart.to - chart.from;
    chart.to = Math.max(chart.to, time);
    chart.from = chart.to - span;
    chart.points = chart.points.filter((p) => p.time >= chart.from).concat(time >= chart.from ? [{ time, value }] : []);
    renderChart();
  }
}

function follow() {
  const stream = new EventSource("/api/stream");
  stream.onopen = async () => {
    streaming = true;
    const stale = property;
    await reload();
    if (stale !== null && stale === property && entities.get(selected)?.[stale]) {
      showHistory(stale);
    }
  };
  stream.onmessage = (event) => applyChange(JSON.parse(event.data));
  stream.onerror = () => {
    streaming = false;
    showConnection();
    // The browser gives up after an answer such as 401 or 503; the reload sends a logged-out reader to the login.
    if (stream.readyState === EventSource.CLOSED) {
      reload();
      setTimeout(follow, retryMilliseconds);
    }
  };
}

byId("tree").addEventListener("click", (event) => {
  const a = event.target.closest("a");
  if (!a || event.ctrlKey || event.metaKey || event.shiftKey) {
    return;
  }
  event.preventDefault();
  openEntity(a.dataset.id);
  byId("tree").querySelector("[aria-current]")?.focus();
});
byId("properties").addEventListener("click", (event) => {
  const name = event.target.closest("button")?.dataset.property;
  if (name) {
    showHistory(name);
  }
});
byId("filter").addEventListener("input", renderTree);
byId("period").addEventListener("change", () => showHistory(property));
addEventListener("popstate", () => select(new URLSearchParams(location.search).get("id")));
new ResizeObserver(() => {
  if (chart?.points.length) {
    drawChart(byId("chart"), chart);
  }
}).observe(byId("chart"));

follow();
