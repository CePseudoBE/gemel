"use strict";

const sizeFormat = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 });
const filePath = (name) => `/api/files/${name.split("/").map(encodeURIComponent).join("/")}`;
const showSize = (bytes) => bytes < 1e6 ? `${sizeFormat.format(bytes / 1e3)} kB` : `${sizeFormat.format(bytes / 1e6)} MB`;
let storedFiles = [];

const usersOf = (name) => [...places.values()].filter((place) => place.node?.asset === name).length;

function plural(count, one, many) {
  return `${count} ${count === 1 ? one : many}`;
}

async function listFiles() {
  storedFiles = await getJSON("/api/files");
  const missing = [...new Set([...places.values()].map((place) => place.node?.asset).filter(Boolean))]
    .filter((name) => !storedFiles.some((file) => file.name === name));
  byId("file-names").replaceChildren(...missing.map((name) => new Option(name)));
  byId("files-missing").textContent = missing.length > 0 ? `The model also names: ${missing.join(", ")}.` : "";
  byId("files-table").hidden = storedFiles.length === 0;
  byId("files-list").replaceChildren(...storedFiles.map((file) => {
    const heading = element("th", file.name);
    heading.scope = "row";
    const remove = element("button", "Delete");
    remove.type = "button";
    remove.dataset.name = file.name;
    remove.setAttribute("aria-label", `Delete ${file.name}`);
    return element("tr", heading, element("td", showSize(file.size)),
      element("td", timeFormat.format(new Date(file.modifiedAt))), element("td", plural(usersOf(file.name), "entity", "entities")), element("td", remove));
  }));
}

// changeFile runs one change at a time, shows the files as they are, and returns whether it worked.
async function changeFile(name, options, doing, done) {
  const status = byId("files-status");
  const controls = byId("files").querySelectorAll("#upload button, #upload input, #files-list button");
  status.textContent = doing;
  controls.forEach((control) => { control.disabled = true; });
  let worked = false;
  try {
    await send(filePath(name), options);
    status.textContent = done;
    worked = true;
    if (building.asset === name) {
      showBuilding(true);
    }
  } catch (error) {
    status.textContent = error.message;
  } finally {
    controls.forEach((control) => { control.disabled = false; });
  }
  await refreshFiles();
  // Disabling or removing the button that was used drops the focus.
  if (document.activeElement === document.body || document.activeElement === byId("files")) {
    byId("file").focus();
  }
  return worked;
}

async function refreshFiles() {
  try {
    await listFiles();
  } catch (error) {
    byId("files-status").textContent = `Cannot list the files: ${error.message}`;
  }
}

byId("files-button").addEventListener("click", () => {
  if (!byId("file").disabled) {
    byId("files-status").textContent = "";
  }
  byId("files").showModal();
  refreshFiles();
});
byId("file").addEventListener("change", (event) => {
  const chosen = event.target.files[0]?.name.replace(/[^A-Za-z0-9._-]+/g, "-").replace(/^[.-]+/, "");
  if (chosen && byId("file-name").value === "") {
    byId("file-name").value = chosen;
  }
});
byId("upload").addEventListener("submit", async (event) => {
  event.preventDefault();
  const name = byId("file-name").value;
  await refreshFiles();
  if (storedFiles.some((file) => file.name === name) && !confirm(`Replace ${name}?`)) {
    return;
  }
  const uploaded = await changeFile(name, { method: "PUT", body: byId("file").files[0] }, `Uploading ${name}…`, `Uploaded ${name}.`);
  if (uploaded) {
    byId("upload").reset();
  }
});
byId("files-list").addEventListener("click", (event) => {
  const name = event.target.closest("button")?.dataset.name;
  if (name && confirm(`Delete ${name}? ${plural(usersOf(name), "entity uses", "entities use")} it. This cannot be undone.`)) {
    changeFile(name, { method: "DELETE" }, `Deleting ${name}…`, `Deleted ${name}.`);
  }
});
