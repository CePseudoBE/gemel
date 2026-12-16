"use strict";

const refreshMilliseconds = 2000;
const id = new URLSearchParams(location.search).get("id");
const statusLine = document.getElementById("status");
const rows = document.getElementById("properties");

function cell(text) {
  const td = document.createElement("td");
  td.textContent = text;
  return td;
}

function render(entity) {
  rows.replaceChildren();
  for (const [name, property] of Object.entries(entity)) {
    if (property?.type !== "Property") {
      continue;
    }
    const tr = document.createElement("tr");
    tr.append(cell(name), cell(property.value), cell(property.unitCode ?? ""), cell(property.observedAt));
    rows.append(tr);
  }
}

async function errorMessage(response) {
  const contentType = response.headers.get("Content-Type") ?? "";
  if (!contentType.includes("json")) {
    return response.status + " " + response.statusText;
  }
  const problem = await response.json();
  return problem.title + (problem.detail ? ": " + problem.detail : "");
}

async function refresh() {
  try {
    const response = await fetch("/ngsi-ld/v1/entities/" + encodeURIComponent(id));
    if (response.status === 401) {
      location.assign("/login");
      return;
    }
    if (!response.ok) {
      statusLine.textContent = await errorMessage(response);
      rows.replaceChildren();
      return;
    }
    const entity = await response.json();
    statusLine.textContent = entity.id;
    render(entity);
  } catch (error) {
    statusLine.textContent = "Cannot reach Gemel: " + error.message;
    rows.replaceChildren();
  }
}

// Waiting for each response keeps a slow request from overwriting a newer reading.
async function poll() {
  await refresh();
  setTimeout(poll, refreshMilliseconds);
}

if (id) {
  document.getElementById("id").value = id;
  poll();
} else {
  statusLine.textContent = "Enter an entity ID.";
}
