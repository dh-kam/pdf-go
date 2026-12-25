const worker = new Worker("./pdf_worker.js");

const fileInput = document.querySelector("#file");
const pageInput = document.querySelector("#page");
const dpiInput = document.querySelector("#dpi");
const scaleInput = document.querySelector("#scale");
const backendInput = document.querySelector("#backend");
const renderButton = document.querySelector("#render");
const prevPageButton = document.querySelector("#prev-page");
const nextPageButton = document.querySelector("#next-page");
const fileNameNode = document.querySelector("#file-name");
const pageCountNode = document.querySelector("#page-count");
const statusNode = document.querySelector("#status");
const logNode = document.querySelector("#log");
const canvasWrap = document.querySelector("#canvas-wrap");
const canvas = document.querySelector("#canvas");
const context = canvas.getContext("2d");
const viewModeButtons = Array.from(document.querySelectorAll("button[data-view-mode]"));

let documentID = 0;
let pageCount = 0;
let busy = false;
let viewMode = "fit-width";

worker.addEventListener("message", (event) => {
  const message = event.data;
  if (message.type === "log") {
    appendLog(message.message, message.detail);
    return;
  }
  if (message.type === "ready") {
    setStatus(`Renderer ready · pdf-go ${message.version || "unknown"}`, "ready");
    updateRenderState();
    return;
  }
  if (message.type === "opened") {
    documentID = message.id;
    pageCount = message.pageCount;
    pageInput.max = String(pageCount);
    pageInput.value = "1";
    setStatus(`Opened ${pageCount} page(s) with ${message.backend}.`, "busy");
    busy = false;
    updateRenderState();
    renderCurrentPage();
    return;
  }
  if (message.type === "rendered") {
    const pixels = new Uint8ClampedArray(message.buffer);
    const renderDPR = Number(message.dpr) > 1 ? Number(message.dpr) : 1;
    const logicalWidth = Math.max(1, Math.round(message.width / renderDPR));
    canvas.width = message.width;
    canvas.height = message.height;
    canvas.style.setProperty("--canvas-logical-width", `${logicalWidth}px`);
    canvasWrap.dataset.rendered = "true";
    context.putImageData(new ImageData(pixels, message.width, message.height), 0, 0);
    canvas.setAttribute("aria-label", `Rendered PDF page ${message.pageIndex + 1} of ${pageCount}`);
    const hidpiSuffix = renderDPR > 1 ? ` · ${renderDPR}× HiDPI` : "";
    setStatus(`Page ${message.pageIndex + 1} of ${pageCount} · ${message.width} × ${message.height} px${hidpiSuffix}`, "ready");
    busy = false;
    updateRenderState();
    return;
  }
  if (message.type === "error") {
    setStatus(message.error || "Unknown WASM renderer error.", "error");
    busy = false;
    updateRenderState();
  }
});

worker.addEventListener("error", (event) => {
  setStatus(event.message || "The PDF renderer could not start.", "error");
  busy = false;
  updateRenderState();
});

fileInput.addEventListener("change", async () => {
  const file = fileInput.files && fileInput.files[0];
  if (!file) {
    return;
  }
  if (busy) {
    appendLog("main: file change ignored while busy");
    return;
  }
  busy = true;
  documentID = 0;
  pageCount = 0;
  canvasWrap.dataset.rendered = "false";
  fileNameNode.textContent = file.name;
  fileNameNode.title = file.name;
  updateRenderState();
  setStatus(`Opening ${file.name}…`, "busy");
  appendLog("main: file selected", { file: file.name, size: file.size, backend: backendInput.value });
  let buffer;
  try {
    appendLog("main: file arrayBuffer start", { file: file.name });
    buffer = await file.arrayBuffer();
    appendLog("main: file arrayBuffer done", { bytes: buffer.byteLength });
  } catch (error) {
    setStatus(error && error.message ? error.message : String(error), "error");
    busy = false;
    updateRenderState();
    return;
  }
  appendLog("main: open requested", {
    file: file.name,
    size: file.size,
    backend: backendInput.value,
  });
  worker.postMessage(
    {
      type: "open",
      buffer,
      options: {
        backend: backendInput.value,
        maxWorkers: 1,
        cacheSize: 4,
      },
    },
    [buffer],
  );
});

renderButton.addEventListener("click", () => {
  renderCurrentPage();
});

prevPageButton.addEventListener("click", () => {
  renderAdjacentPage(-1);
});

nextPageButton.addEventListener("click", () => {
  renderAdjacentPage(1);
});

for (const button of viewModeButtons) {
  button.addEventListener("click", () => {
    setViewMode(button.dataset.viewMode);
  });
}

pageInput.addEventListener("keydown", (event) => {
  if (event.key === "Enter") {
    renderCurrentPage();
  }
});

pageInput.addEventListener("input", () => {
  updateRenderState();
});

function renderAdjacentPage(delta) {
  if (!documentID || busy) {
    return;
  }
  const currentPage = clampNumber(Number(pageInput.value || 1), 1, pageCount || 1);
  const nextPage = clampNumber(currentPage + delta, 1, pageCount || 1);
  if (nextPage === currentPage) {
    return;
  }
  pageInput.value = String(nextPage);
  renderCurrentPage();
}

function renderCurrentPage() {
  if (!documentID || busy) {
    return;
  }
  const pageNumber = clampNumber(Number(pageInput.value || 1), 1, pageCount || 1);
  pageInput.value = String(pageNumber);
  const requestedDPI = Number(dpiInput.value || 144);
  const requestedScale = Number(scaleInput.value || 1);
  const renderDPR = computeRenderDPR(requestedDPI, requestedScale);
  busy = true;
  updateRenderState();
  setStatus(`Rendering page ${pageNumber}…`, "busy");
  appendLog("main: render requested", {
    documentID,
    pageIndex: pageNumber - 1,
    dpi: requestedDPI,
    scale: requestedScale,
    dpr: renderDPR,
  });
  worker.postMessage({
    type: "render",
    id: documentID,
    pageIndex: pageNumber - 1,
    dpr: renderDPR,
    options: {
      dpi: requestedDPI,
      scale: requestedScale * renderDPR,
      timeoutMs: 0,
      maxPagePixels: 80000000,
      enableCache: true,
    },
  });
}

function computeRenderDPR(dpi, scale) {
  const raw = Number(window.devicePixelRatio || 1);
  if (!Number.isFinite(raw) || raw <= 1) {
    return 1;
  }
  const capped = Math.min(raw, 2);
  const effective = dpi * scale;
  if (!Number.isFinite(effective) || effective <= 0) {
    return 1;
  }
  // Keep Retina backing resolution sharp while avoiding excessive pixel counts at extreme DPI/scale.
  if (effective * capped > 600) {
    return 1;
  }
  return capped;
}

function updateRenderState() {
  const currentPage = clampNumber(Number(pageInput.value || 1), 1, pageCount || 1);
  fileInput.disabled = busy;
  backendInput.disabled = busy;
  renderButton.disabled = busy || !documentID;
  prevPageButton.disabled = busy || !documentID || currentPage <= 1;
  nextPageButton.disabled = busy || !documentID || currentPage >= pageCount;
  pageCountNode.textContent = pageCount ? `${currentPage} / ${pageCount}` : "— / —";
}

function setViewMode(nextMode) {
  if (nextMode !== "actual-size" && nextMode !== "fit-width") {
    return;
  }
  viewMode = nextMode;
  canvasWrap.dataset.viewMode = viewMode;
  for (const button of viewModeButtons) {
    button.setAttribute("aria-pressed", String(button.dataset.viewMode === viewMode));
  }
  appendLog("main: view mode changed", { viewMode });
}

function setStatus(text, state) {
  statusNode.textContent = text;
  statusNode.dataset.state = state;
  appendLog(`status: ${text}`);
}

function clampNumber(value, min, max) {
  if (!Number.isFinite(value)) {
    return min;
  }
  return Math.max(min, Math.min(max, Math.trunc(value)));
}

function appendLog(message, detail) {
  const timestamp = new Date().toISOString();
  const suffix = detail === undefined ? "" : ` ${JSON.stringify(detail)}`;
  const line = `[${timestamp}] ${message}${suffix}`;
  console.log("[pdf-go]", message, detail || "");
  logNode.textContent += `${line}\n`;
  logNode.scrollTop = logNode.scrollHeight;
}
