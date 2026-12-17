"use strict";

// From a low to a high value, away from the background in both schemes.
const lowToHigh = ["#b6d5f8", "#6aabf1", "#257de0", "#1757ac", "#0e3d7e"];
const yesColor = "#e8702a";
const noColor = "#8a9499";
const darkScheme = matchMedia("(prefers-color-scheme: dark)");

// building is what the 3D view shows: the file of one asset, and the IDs of the entities placed on its nodes, by node name.
// turn marks the last load that started, so that a slower one before it never shows.
const building = { view: null, asset: null, turn: null, failed: false, idsOf: new Map(), colorBy: null, hovered: null, painting: null };

const fileOf = (id) => places.get(id)?.node?.hasFile ? places.get(id).node : null;

// nearestNode is the node of an entity, or of the closest one that it is part of.
function nearestNode(id) {
  for (const seen = new Set(); entities.has(id) && !seen.has(id); id = entities.get(id).isPartOf?.object) {
    if (fileOf(id)) {
      return fileOf(id);
    }
    seen.add(id);
  }
  return null;
}

// entityAt returns the entity on a node, and first the one that gives the node its color.
function entityAt(node) {
  const placed = (building.idsOf.get(node) ?? []).map((id) => entities.get(id)).filter(Boolean);
  return placed.find((entity) => isColorable(entity[building.colorBy])) ?? placed[0];
}

const isColorable = (attribute) => attribute?.type === "Property" && typeof attribute.value !== "string";

// showBuilding follows the selected entity to its 3D file, and stays on the current file when it has none.
// It reads the file again only when it changes, or when again is true.
async function showBuilding(again = false) {
  const assets = [...new Set([...places.keys()].filter((id) => entities.has(id)).map((id) => fileOf(id)?.asset).filter(Boolean))].sort(collator.compare);
  byId("building").hidden = assets.length === 0;
  const asset = nearestNode(selected)?.asset ?? (assets.includes(building.asset) ? building.asset : assets[0]) ?? null;
  const placed = [...places].filter(([id]) => entities.has(id) && asset !== null && fileOf(id)?.asset === asset);
  building.idsOf = Map.groupBy(placed.map(([id]) => id), (id) => fileOf(id).node);
  if (asset === building.asset && !again) {
    refreshBuilding();
    return;
  }
  if (asset !== building.asset) {
    building.colorBy = null;
  }
  const turn = building.turn = {};
  building.asset = asset;
  building.failed = false;
  building.view?.clear();
  describeNode(null);
  if (asset === null) {
    return;
  }
  const status = byId("building-status");
  status.textContent = "Loading the 3D view…";
  byId("view3d").hidden = true;
  try {
    const { createView } = await import("/view3d.js");
    building.view ??= createView(byId("view3d"), { pick: pickNode, hover: describeNode });
    const response = await fetch(`/api/places/${encodeURIComponent(placed[0][0])}/file`);
    if (response.status === 404) {
      throw new Error(`${asset} is not uploaded yet.`);
    }
    if (!response.ok) {
      throw new Error(`Cannot read ${asset}: ${response.status} ${response.statusText}`);
    }
    const content = await response.arrayBuffer();
    const file = await building.view.parse(content);
    if (building.turn !== turn) {
      return;
    }
    byId("view3d").hidden = false;
    building.view.show(file);
    status.textContent = "";
    refreshBuilding();
  } catch (error) {
    if (building.turn === turn) {
      building.failed = true;
      byId("view3d").hidden = true;
      status.textContent = `No 3D view. ${error.message}`;
    }
  }
}

function pickNode(node) {
  const entity = entityAt(node);
  if (!entity) {
    return;
  }
  const colored = entity[building.colorBy]?.value;
  openEntity(entity.id, typeof colored === "number" ? building.colorBy : undefined);
}

function describeNode(node) {
  building.hovered = node;
  const entity = entityAt(node);
  const attribute = entity?.[building.colorBy];
  const value = attribute ? `: ${building.colorBy} ${show(attribute.value)} ${unitOf(attribute)}`.trimEnd() : "";
  byId("building-hover").textContent = entity ? nameOf(entity) + value : "";
}

// refreshBuilding joins the changes of one moment into one drawing.
function refreshBuilding() {
  if (!building.view || building.painting !== null) {
    return;
  }
  building.painting = requestAnimationFrame(() => {
    building.painting = null;
    building.view.setNodes(building.idsOf);
    const found = colorable();
    listColorChoices(found);
    paintBuilding(found);
    describeNode(building.hovered);
    building.view.select(nearestNode(selected)?.node ?? null);
  });
}

// colorable returns the numbers and booleans of the placed entities, by property.
function colorable() {
  const found = new Map();
  for (const id of [...building.idsOf.values()].flat()) {
    for (const [name, attribute] of Object.entries(entities.get(id) ?? {})) {
      if (isColorable(attribute)) {
        found.has(name) ? found.get(name).push(attribute) : found.set(name, [attribute]);
      }
    }
  }
  return found;
}

function listColorChoices(found) {
  const latest = (attributes) => Math.max(...attributes.map((attribute) => Date.parse(attribute.observedAt)));
  // Until the reader chooses, the view shows what most places have, then what was read last.
  building.colorBy ??= [...found].sort(([, a], [, b]) => b.length - a.length || latest(b) - latest(a))[0]?.[0] ?? null;
  const names = [...new Set([...found.keys(), ...building.colorBy ? [building.colorBy] : []])].sort(collator.compare);
  const choice = byId("color-by");
  // Replacing the options would close a list that is open.
  if (names.join("\n") !== [...choice.options].slice(1).map((option) => option.value).join("\n")) {
    choice.replaceChildren(new Option("Colors of the file", ""), ...names.map((name) => new Option(name, name)));
  }
  choice.value = building.colorBy ?? "";
}

// mix returns the color at share, from 0 to 1, along colors.
function mix(colors, share) {
  const position = share * (colors.length - 1);
  const index = Math.min(Math.floor(position), colors.length - 2);
  const channel = (color, i) => parseInt(color.slice(1 + 2 * i, 3 + 2 * i), 16);
  const between = (i) => Math.round(channel(colors[index], i) + (channel(colors[index + 1], i) - channel(colors[index], i)) * (position - index));
  return `#${[0, 1, 2].map((i) => between(i).toString(16).padStart(2, "0")).join("")}`;
}

function swatch(color, label) {
  const box = element("span");
  box.className = "swatch";
  box.style.background = color;
  return element("span", box, label);
}

function paintBuilding(found) {
  const name = building.colorBy;
  const legend = byId("building-legend");
  if (!name) {
    building.view.paint(null);
    legend.replaceChildren();
    return;
  }
  const attributes = found.get(name) ?? [];
  const numbers = attributes.filter((attribute) => typeof attribute.value === "number");
  const low = numbers.reduce((least, { value }) => Math.min(least, value), Infinity);
  const high = numbers.reduce((most, { value }) => Math.max(most, value), -Infinity);
  const scale = darkScheme.matches ? lowToHigh.toReversed() : lowToHigh;
  const colorOf = (value) => typeof value === "number" ? mix(scale, high > low ? (value - low) / (high - low) : 0.5) : value ? yesColor : noColor;
  building.view.paint((node) => {
    const attribute = entityAt(node)?.[name];
    return isColorable(attribute) ? colorOf(attribute.value) : null;
  });

  const units = new Set(numbers.map(unitOf));
  const text = (value) => `${show(value)} ${units.size === 1 ? [...units][0] : ""}`.trim();
  const parts = [];
  if (numbers.length > 0 && high > low) {
    const bar = element("span");
    bar.className = "scale";
    bar.style.background = `linear-gradient(to right, ${scale.join(", ")})`;
    parts.push(element("span", text(low), bar, text(high)));
  } else if (numbers.length > 0) {
    parts.push(swatch(colorOf(low), text(low)));
  }
  if (numbers.length < attributes.length) {
    parts.push(swatch(yesColor, "true"), swatch(noColor, "false"));
  }
  parts.push(element("span", "Transparent: no value"));
  legend.replaceChildren(...parts);
}

byId("color-by").addEventListener("change", (event) => {
  building.colorBy = event.target.value;
  refreshBuilding();
});
darkScheme.addEventListener("change", refreshBuilding);
