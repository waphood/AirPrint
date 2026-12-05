"use strict";

const byId = id => document.getElementById(id);
const address = byId("address");
const hostNote = byId("host-note");
const queue = byId("queue");
const drop = byId("drop");
const fileInput = byId("files");
const send = byId("send");
const workspace = byId("workspace");
const flight = byId("flight");
const progress = byId("progress");
const indicator = byId("indicator");
const feedback = byId("feedback");

const formats = new Set("pdf png jpg jpeg doc docx odt rtf xls xlsx ods csv ppt pptx odp txt".split(" "));
const images = new Set(["png", "jpg", "jpeg"]);
const maxSize = 128 * 1024 * 1024;
const previewLimit = 16 * 1024 * 1024;
const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");
const entries = [];
let busy = false;

function extension(name) {
  const pos = name.lastIndexOf(".");
  return pos < 0 ? "" : name.slice(pos + 1).toLowerCase();
}

function describe(name, size) {
  if (!formats.has(extension(name))) return "Сохраните этот файл в PDF.";
  if (!size || size > maxSize) return "Файл должен быть от 1 байта до 128 МБ.";
  return "";
}

function release(entry) {
  if (entry.file && entry.preview) URL.revokeObjectURL(entry.preview);
}

function render() {
  queue.replaceChildren();
  for (const entry of entries) {
    const row = document.createElement("li");
    row.className = "file";
    const icon = document.createElement("span");
    icon.className = "thumb";
    icon.textContent = extension(entry.name).slice(0, 5).toUpperCase() || "ФАЙЛ";
    if (entry.preview) {
      const img = document.createElement("img");
      img.className = "thumb";
      img.alt = "";
      img.draggable = false;
      img.src = entry.preview;
      img.addEventListener("error", () => img.replaceWith(icon), {once: true});
      row.append(img);
    } else {
      row.append(icon);
    }
    const label = document.createElement("div");
    const name = document.createElement("strong");
    name.textContent = entry.name;
    name.title = entry.name;
    const meta = document.createElement("span");
    meta.className = entry.error ? "meta error" : "meta";
    meta.textContent = entry.error || (entry.size < 1024 * 1024
      ? Math.max(1, Math.round(entry.size / 1024)) + " КБ"
      : (entry.size / (1024 * 1024)).toFixed(1) + " МБ");
    const remove = document.createElement("button");
    remove.className = "remove";
    remove.type = "button";
    remove.textContent = "×";
    remove.setAttribute("aria-label", "Убрать " + entry.name);
    remove.disabled = busy;
    remove.onclick = () => {
      entries.splice(entries.indexOf(entry), 1);
      release(entry);
      render();
    };
    const layout = document.createElement("button");
    layout.className = "secondary file-layout";
    layout.type = "button";
    layout.textContent = entry.layout ? "Изменить" : "Настроить";
    layout.setAttribute("aria-label", "Параметры печати для " + entry.name);
    layout.disabled = busy || entry.invalid;
    layout.onclick = async () => {
      const destination = address.value.trim();
      if (!destination) {
        feedback.textContent = "Сначала укажите хост печати.";
        address.focus();
        return;
      }
      try {
        const {openLayout} = await import("./layout.mjs");
        await openLayout(entry, destination, request, render);
      } catch {
        feedback.textContent = "Не удалось открыть параметры печати.";
      }
    };
    if (entry.layout && !entry.error) {
      const {paper, orientation, selected, copies} = entry.layout.settings;
      meta.textContent = `${paper} · ${orientation === "landscape" ? "альбомная" : "книжная"} · стр. ${selected.length} · копий ${copies}`;
    }
    label.append(name, meta);
    row.append(label, layout, remove);
    queue.append(row);
  }
  send.disabled = busy || !entries.some(entry => !entry.invalid);
  send.textContent = entries.some(entry => entry.error && !entry.invalid) ? "Отправить оставшиеся" : "Отправить";
}

function addFiles(files) {
  if (busy || byId("print-layout").open) return;
  for (const file of files) {
    const error = describe(file.name, file.size);
    const preview = !error && images.has(extension(file.name)) && file.size <= previewLimit
      ? URL.createObjectURL(file) : "";
    entries.push({name: file.name, size: file.size, file, preview, error, invalid: !!error});
  }
  feedback.textContent = "";
  render();
}

async function request(path, options) {
  const response = await fetch(path, options);
  if (!response.ok) throw new Error((await response.text()).trim() || "Операция не выполнена.");
  return response;
}

async function discover() {
  const button = byId("discover");
  button.disabled = true;
  hostNote.textContent = "Поиск в локальной сети…";
  try {
    const hosts = await (await request("api/hosts")).json();
    byId("hosts").replaceChildren(...hosts.map(host => {
      const option = document.createElement("option");
      option.value = host.address;
      option.label = host.label;
      return option;
    }));
    if (!address.value.trim() && hosts.length === 1 && !busy) address.value = hosts[0].address;
    hostNote.textContent = hosts.length ? "Найдено хостов: " + hosts.length : "Введите IPv4 из меню трея на хосте.";
  } catch {
    hostNote.textContent = "Поиск недоступен. Введите IPv4 вручную.";
  } finally {
    button.disabled = false;
  }
}

function pause(milliseconds) {
  return new Promise(resolve => setTimeout(resolve, milliseconds));
}

async function showFlight() {
  const cards = [...queue.children].slice(0, 5);
  if (!reducedMotion.matches && cards.length) {
    const center = queue.getBoundingClientRect();
    const animations = cards.map(card => {
      const rect = card.getBoundingClientRect();
      return card.animate([
        {transform: "translate(0, 0) scale(1)", opacity: 1},
        {transform: `translateY(${center.y - rect.y + 25}px) scale(.38)`, opacity: .8, offset: .7},
        {transform: `translateY(${center.y - rect.y - 30}px) scale(.22)`, opacity: 0}
      ], {duration: 460, easing: "cubic-bezier(.3,.5,.3,1)", fill: "forwards"});
    });
    await Promise.allSettled(animations.map(animation => animation.finished));
  }
  workspace.hidden = true;
  indicator.classList.remove("done");
  byId("flight-title").textContent = "Отправляем файлы";
  progress.textContent = "Подключение к хосту…";
  flight.hidden = false;
}

send.addEventListener("click", async () => {
  const batch = entries.filter(entry => !entry.invalid);
  if (busy || !batch.length) return;
  const destination = address.value.trim();
  if (!destination) {
    feedback.textContent = "Сначала укажите хост печати.";
    address.focus();
    return;
  }

  busy = true;
  address.disabled = true;
  render();
  await showFlight();
  let accepted = 0;
  let error;
  try {
    const hostQuery = new URLSearchParams({address: destination});
    const host = await (await request("api/host?" + hostQuery, {method: "POST"})).json();
    for (const entry of batch) {
      const params = new URLSearchParams({address: destination});
      if (entry.layout) {
        params.set("name", "layout.pdf");
        params.set("paper", entry.layout.settings.paper);
        params.set("copies", entry.layout.settings.copies);
      } else if (entry.file) params.set("name", entry.name);
      else params.set("id", entry.id);
      progress.textContent = `${accepted} из ${batch.length} принято · ${host.confirmation ? "Подтвердите на хосте: " : ""}${entry.name}`;
      try {
        await request("api/send?" + params, {method: "POST", body: entry.layout?.file || entry.file});
      } catch (failure) {
        entry.error = failure.message;
        throw failure;
      }
      accepted++;
      entries.splice(entries.indexOf(entry), 1);
      release(entry);
    }
    indicator.classList.add("done");
    byId("flight-title").textContent = "Передано в очередь печати";
    progress.textContent = `${accepted} из ${batch.length} · ${host.printer}`;
    await pause(1350);
  } catch (failure) {
    error = failure.message;
  } finally {
    flight.hidden = true;
    workspace.hidden = false;
    busy = false;
    address.disabled = false;
    feedback.textContent = error ? `Принято ${accepted} из ${batch.length}. ${error}`
      : `Передано в очередь печати: ${accepted}.`;
    render();
  }
});

drop.onclick = () => fileInput.click();
fileInput.onchange = () => {
  addFiles(fileInput.files);
  fileInput.value = "";
};
window.addEventListener("dragover", event => {
  event.preventDefault();
  event.dataTransfer.dropEffect = busy ? "none" : "copy";
  if (!busy) drop.classList.add("over");
});
window.addEventListener("dragleave", event => {
  if (!event.relatedTarget) drop.classList.remove("over");
});
window.addEventListener("drop", event => {
  event.preventDefault();
  drop.classList.remove("over");
  addFiles(event.dataTransfer.files);
});
byId("discover").onclick = discover;

function editingField(target) {
  return target instanceof Element && target.closest("input, textarea, [contenteditable=true]");
}

for (const event of ["copy", "selectstart", "contextmenu"]) {
  document.addEventListener(event, e => {
    if (!editingField(e.target)) e.preventDefault();
  });
}

(async () => {
  try {
    const initial = await (await request("api/init")).json();
    address.value = initial.address || "";
    const exit = byId("exit");
    exit.hidden = !initial.canExit;
    exit.onclick = async () => {
      if (busy) return;
      await request("api/exit", {method: "POST"});
      document.querySelector("main").replaceChildren(Object.assign(document.createElement("p"), {
        textContent: "AirPrint Client закрыт. Вкладку можно закрыть."
      }));
    };
    for (const file of initial.files || []) {
      const error = file.kind === "invalid" ? "Файл недоступен или формат не поддерживается." : "";
      const preview = !error && images.has(extension(file.name)) && file.size <= previewLimit
        ? "api/preview?id=" + file.id : "";
      entries.push({...file, error, invalid: !!error, preview});
    }
    render();
  } catch {
    feedback.textContent = "Не удалось загрузить список файлов.";
  }
  await discover();
})();
