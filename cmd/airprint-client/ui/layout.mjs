const paperSizes = {
  A3: [297, 420],
  A4: [210, 297],
  A5: [148, 210],
  letter: [215.9, 279.4],
  legal: [215.9, 355.6]
};
const point = 72 / 25.4;
const maximum = 128 * 1024 * 1024;
const dialog = document.getElementById("print-layout");
const fields = dialog.querySelector("fieldset");
const paper = dialog.querySelector("#paper");
const orientation = dialog.querySelector("#orientation");
const scale = dialog.querySelector("#scale");
const percent = dialog.querySelector("#percent");
const pages = dialog.querySelector("#pages");
const copies = dialog.querySelector("#copies");
const pageNumber = dialog.querySelector("#page-number");
const previous = dialog.querySelector("#previous-page");
const next = dialog.querySelector("#next-page");
const preview = dialog.querySelector("#print-preview");
const apply = dialog.querySelector("#apply-layout");
const reset = dialog.querySelector("#reset-layout");
const status = dialog.querySelector("#layout-status");
let loadLibraries;
let session;

function libraries() {
  loadLibraries ??= Promise.all([
    import("./vendor/pdf.min.mjs"),
    new Promise((resolve, reject) => {
      const script = document.createElement("script");
      script.src = new URL("./vendor/pdf-lib.min.js", import.meta.url);
      script.onload = () => resolve(globalThis.PDFLib);
      script.onerror = reject;
      document.head.append(script);
    })
  ]).catch(() => {
    loadLibraries = undefined;
    throw new Error("Компоненты предпросмотра недоступны. Установите сборку AirPrint Client из релиза.");
  });
  return loadLibraries;
}

function readOptions(count) {
  const size = paperSizes[paper.value];
  if (!size) throw new Error("Выберите формат бумаги.");
  const multiplier = Number(percent.value) / 100;
  if (scale.value === "custom" && (!percent.value || multiplier < 0.1 || multiplier > 4)) {
    throw new Error("Введите масштаб от 10 до 400%.");
  }
  if (!copies.checkValidity() || !copies.value) throw new Error("Введите число копий от 1 до 99.");
  const list = pages.value.trim();
  const selected = new Set();
  if (list) {
    for (const range of list.replace(/[–—]/g, "-").split(",")) {
      const match = range.trim().match(/^(\d+)(?:\s*-\s*(\d+))?$/);
      const first = Number(match?.[1]);
      const last = Number(match?.[2] ?? match?.[1]);
      if (!(first >= 1 && last >= first && last <= count)) {
        throw new Error(`Укажите страницы от 1 до ${count}, например 1, 3–5.`);
      }
      for (let n = first; n <= last; n++) selected.add(n - 1);
    }
  } else {
    for (let n = 0; n < count; n++) selected.add(n);
  }
  const dimensions = size.map(mm => mm * point);
  return {
    paper: paper.value, orientation: orientation.value, scale: scale.value,
    percent: percent.value, pages: pages.value, copies: copies.value,
    dimensions: orientation.value === "landscape" ? dimensions.reverse() : dimensions,
    selected: [...selected].sort((a, b) => a - b),
    multiplier
  };
}

function placement(width, height, rotation, settings) {
  const [sheetWidth, sheetHeight] = settings.dimensions;
  const [w, h] = rotation % 180 ? [height, width] : [width, height];
  const margin = 5 * point;
  const fit = Math.min((sheetWidth - 2 * margin) / w, (sheetHeight - 2 * margin) / h);
  const factor = {fit, actual: 1, custom: settings.multiplier}[settings.scale];
  const x = (sheetWidth - w * factor) / 2;
  const y = (sheetHeight - h * factor) / 2;
  return {
    x: x + (rotation >= 180 ? w * factor : 0),
    y: y + (rotation === 90 || rotation === 180 ? h * factor : 0),
    width: width * factor,
    height: height * factor
  };
}

function intersection(a, b) {
  const left = Math.max(a.x, b.x);
  const bottom = Math.max(a.y, b.y);
  return {left, bottom, right: Math.min(a.x + a.width, b.x + b.width),
    top: Math.min(a.y + a.height, b.y + b.height)};
}

function pdfTask(pdfjs, data) {
  return pdfjs.getDocument({
    data, isEvalSupported: false, useSystemFonts: true,
    cMapUrl: new URL("./vendor/cmaps/", import.meta.url).href,
    cMapPacked: true,
    standardFontDataUrl: new URL("./vendor/standard_fonts/", import.meta.url).href
  });
}

async function drawAnnotatedPage(source, output, page, index, settings) {
  source.renderSource ??= pdfTask(source.pdfjs, new Uint8Array(source.bytes.slice(0)));
  const original = await (await source.renderSource.promise).getPage(index + 1);
  const size = original.getViewport({scale: 1});
  const viewport = original.getViewport({scale: Math.min(3, 3200 / Math.max(size.width, size.height))});
  const canvas = document.createElement("canvas");
  canvas.width = Math.ceil(viewport.width);
  canvas.height = Math.ceil(viewport.height);
  try {
    await original.render({
      canvasContext: canvas.getContext("2d"),
      viewport,
      intent: "print"
    }).promise;
    const blob = await new Promise(resolve => canvas.toBlob(resolve));
    if (!blob) throw new Error("Не удалось подготовить страницу с примечаниями.");
    const image = await output.embedPng(await blob.arrayBuffer());
    page.drawImage(image, placement(size.width, size.height, 0, settings));
  } finally {
    canvas.width = canvas.height = 0;
  }
}

async function makePDF(source, settings, selected) {
  const {PDFDocument, degrees} = source.pdfLib;
  const output = await PDFDocument.create();
  const image = source.image && await (source.mime === "image/png"
    ? output.embedPng(source.image) : output.embedJpg(source.image));
  for (const index of selected) {
    const page = output.addPage(settings.dimensions);
    if (image) {
      // Image files without a defined size use 96 pixels per inch.
      page.drawImage(image, placement(image.width * 0.75, image.height * 0.75, 0, settings));
      continue;
    }
    const original = source.pdf.getPage(index);
    if (original.node.Annots()?.size()) {
      // Preserve printable annotations and form appearances when embedding a page.
      await drawAnnotatedPage(source, output, page, index, settings);
      continue;
    }
    const box = intersection(original.getCropBox(), original.getMediaBox());
    // An empty PDF page has no content stream to embed.
    if (!original.node.Contents() || box.right <= box.left || box.top <= box.bottom) continue;
    const embedded = await output.embedPage(original, box);
    const rotation = (original.getRotation().angle % 360 + 360) % 360;
    page.drawPage(embedded, {
      ...placement(embedded.width, embedded.height, rotation, settings),
      rotate: degrees(-rotation)
    });
  }
  return output.save();
}

async function drawPreview(current, settings, index, revision) {
  const data = await makePDF(current.source, settings, [index]);
  if (session !== current || current.revision !== revision) return;
  const pdfjs = current.source.pdfjs;
  const task = pdfTask(pdfjs, data);
  current.task = task;
  try {
    const document = await task.promise;
    const page = await document.getPage(1);
    const viewport = page.getViewport({scale: 1.4});
    const canvas = preview.ownerDocument.createElement("canvas");
    canvas.width = Math.ceil(viewport.width);
    canvas.height = Math.ceil(viewport.height);
    canvas.setAttribute("aria-label", `Предпросмотр страницы ${index + 1}`);
    await page.render({canvasContext: canvas.getContext("2d"), viewport}).promise;
    if (session === current && current.revision === revision) preview.replaceChildren(canvas);
  } finally {
    if (current.task === task) current.task = undefined;
    await task.destroy();
  }
}

async function refresh() {
  const current = session;
  if (!current?.source || current.saving) return;
  const revision = ++current.revision;
  const oldTask = current.task;
  current.task = undefined;
  if (oldTask) oldTask.destroy().catch(() => {});
  apply.disabled = true;
  try {
    const settings = readOptions(current.source.count);
    current.page = Math.min(current.page, settings.selected.length - 1);
    const index = settings.selected[current.page];
    pageNumber.textContent = `${current.page + 1} / ${settings.selected.length} · стр. ${index + 1}`;
    previous.disabled = current.page === 0;
    next.disabled = current.page === settings.selected.length - 1;
    status.textContent = "Обновляем предпросмотр…";
    await drawPreview(current, settings, index, revision);
    if (session === current && current.revision === revision) {
      current.settings = settings;
      status.textContent = "";
      apply.disabled = false;
    }
  } catch (error) {
    if (session === current && current.revision === revision) {
      preview.replaceChildren();
      pageNumber.textContent = "";
      previous.disabled = next.disabled = true;
      status.textContent = error.message || "Не удалось показать страницу.";
    }
  }
}

fields.addEventListener("input", event => {
  if (event.target === percent) scale.value = "custom";
  refresh();
});
previous.onclick = () => { session.page--; refresh(); };
next.onclick = () => { session.page++; refresh(); };
dialog.querySelector("#close-layout").onclick = () => dialog.close();
reset.onclick = () => {
  delete session.entry.layout;
  session.changed();
  dialog.close();
};

dialog.addEventListener("close", () => {
  session?.abort.abort();
  session?.task?.destroy().catch(() => {});
  session?.source?.renderSource?.destroy().catch(() => {});
  session = undefined;
  preview.replaceChildren();
});

apply.onclick = async () => {
  const current = session;
  current.saving = true;
  fields.disabled = apply.disabled = previous.disabled = next.disabled = true;
  status.textContent = "Готовим файл для печати…";
  try {
    const settings = current.settings;
    const data = await makePDF(current.source, settings, settings.selected);
    if (session !== current) return;
    if (data.length > maximum) throw new Error("Итоговый PDF больше 128 МБ. Укажите меньший диапазон страниц.");
    current.entry.layout = {settings, file: new Blob([data], {type: "application/pdf"})};
    current.changed();
    dialog.close();
  } catch (error) {
    if (session !== current) return;
    status.textContent = error.message || "Не удалось подготовить PDF.";
    fields.disabled = apply.disabled = false;
    previous.disabled = current.page === 0;
    next.disabled = current.page === current.settings.selected.length - 1;
  } finally {
    current.saving = false;
  }
};

export async function openLayout(entry, address, request, changed) {
  const current = {entry, changed, page: 0, revision: 0, abort: new AbortController()};
  if (dialog.open) return;
  session = current;
  const saved = entry.layout?.settings;
  const options = {method: "POST", signal: current.abort.signal};
  fields.disabled = apply.disabled = previous.disabled = next.disabled = true;
  reset.hidden = !saved;
  pageNumber.textContent = "";
  preview.replaceChildren();
  status.textContent = "Готовим документ…";
  dialog.querySelector("h2").textContent = entry.name;
  dialog.showModal();
  try {
    const hostQuery = new URLSearchParams({address});
    const host = await (await request("api/host?" + hostQuery, options)).json();
    const available = (host.papers || []).filter(name => Object.hasOwn(paperSizes, name));
    if (!available.length) {
      throw new Error("Хост не сообщил доступные форматы. Обновите хост или проверьте драйвер принтера.");
    }
    paper.replaceChildren(...available.map(name => new Option(name, name)));
    paper.value = available.includes(saved?.paper) ? saved.paper : available[0];
    orientation.value = saved?.orientation || "portrait";
    scale.value = saved?.scale || "fit";
    percent.value = saved?.percent || "100";
    pages.value = saved?.pages || "";
    copies.value = saved?.copies || "1";

    const [pdfjs, pdfLib] = await libraries();
    pdfjs.GlobalWorkerOptions.workerSrc = new URL("./vendor/pdf.worker.min.mjs", import.meta.url).href;
    const query = new URLSearchParams(entry.file ? {name: entry.name} : {id: entry.id});
    const response = await request("api/document?" + query, {...options, body: entry.file});
    const source = {pdfjs, pdfLib, mime: response.headers.get("Content-Type")};
    const bytes = await response.arrayBuffer();
    if (source.mime === "application/pdf") {
      source.bytes = bytes;
      source.pdf = await pdfLib.PDFDocument.load(bytes);
      source.count = source.pdf.getPageCount();
    } else {
      source.image = bytes;
      source.count = 1;
    }
    if (!source.count) throw new Error("В документе нет страниц.");
    if (session !== current) return;
    current.source = source;
    fields.disabled = false;
    await refresh();
  } catch (error) {
    if (session === current) status.textContent = error.message || "Не удалось открыть документ.";
  }
}
