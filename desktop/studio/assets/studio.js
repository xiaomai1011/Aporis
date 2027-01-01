(() => {
  "use strict";

  const state = {
    tokens: null,
    dark: false,
    mode: "pdf", // "pdf" | "handout" | "text"
    sessionId: "",
    fileId: "",
    pdfUrl: "",
    pdfDoc: null,
    pageCount: 0,
    currentPage: 1,
    zoom: 1.0,
    extractedText: "",
    spineTicks: [],
    handout: null,
    hasPdf: false,
    cropMode: false,
    renderedPages: new Set(),
    pageObserver: null,
    pageReportTimer: null,
    drag: null,
  };

  const els = {
    root: document.getElementById("studioRoot"),
    stageWrap: document.querySelector(".stage-wrap"),
    tabPdf: document.getElementById("tabPdf"),
    tabHandout: document.getElementById("tabHandout"),
    telemetry: document.getElementById("telemetry"),
    pdfTools: document.getElementById("pdfTools"),
    zoomOutBtn: document.getElementById("zoomOutBtn"),
    zoomInBtn: document.getElementById("zoomInBtn"),
    cropToggleBtn: document.getElementById("cropToggleBtn"),
    moreBtn: document.getElementById("moreBtn"),
    moreMenu: document.getElementById("moreMenu"),
    menuTextFallback: document.getElementById("menuTextFallback"),
    menuZoomReset: document.getElementById("menuZoomReset"),
    pdfPane: document.getElementById("pdfPane"),
    pdfEmpty: document.getElementById("pdfEmpty"),
    pdfScroll: document.getElementById("pdfScroll"),
    pdfPages: document.getElementById("pdfPages"),
    loupeOverlay: document.getElementById("loupeOverlay"),
    loupeBox: document.getElementById("loupeBox"),
    spineRail: document.getElementById("spineRail"),
    selBar: document.getElementById("selBar"),
    selAskBtn: document.getElementById("selAskBtn"),
    selPitfallBtn: document.getElementById("selPitfallBtn"),
    handoutPane: document.getElementById("handoutPane"),
    handoutScroll: document.getElementById("handoutScroll"),
    textPane: document.getElementById("textPane"),
    extractedPre: document.getElementById("extractedPre"),
    backToPdfBtn: document.getElementById("backToPdfBtn"),
    curtainLayer: document.getElementById("curtainLayer"),
    curtainMsg: document.getElementById("curtainMsg"),
  };

  if (window.pdfjsLib) {
    window.pdfjsLib.GlobalWorkerOptions.workerSrc = "vendor/pdf.worker.min.js";
  }

  function callGo(method, ...args) {
    if (window.mygo && typeof window.mygo.call === "function") {
      return window.mygo.call(method, ...args).catch(() => {});
    }
    return Promise.resolve();
  }

  function onGoEvent(name, fn) {
    if (window.mygo && typeof window.mygo.on === "function") {
      window.mygo.on(name, fn);
    }
  }

  function applyTokens(dark) {
    state.dark = !!dark;
    const t = state.tokens ? (state.dark ? state.tokens.dark : state.tokens.light) : null;
    if (!t) return;
    const r = document.documentElement.style;
    r.setProperty("--bg", t.bg);
    r.setProperty("--fg", t.fg);
    r.setProperty("--fg-2", t.fg2);
    r.setProperty("--faint", t.faint);
    r.setProperty("--card", t.card);
    r.setProperty("--canvas", t.canvas);
    r.setProperty("--border", t.border);
    r.setProperty("--tech", t.tech);
    r.setProperty("--tech-soft", t.techSoft);
    r.setProperty("--tech-flash", t.techFlash);
    r.setProperty("--ok", t.ok);
    r.setProperty("--warn", t.warn);
    r.setProperty("--neutral-dot", t.neutralDot);
    r.setProperty("--flat", t.flat);
    r.setProperty("--flat-hover", t.flatHover);
    r.setProperty("--flat-pressed", t.flatPressed);
    r.setProperty("--flat-thumb", t.flatThumb);
    r.setProperty("--r-from", t.rFrom);
    r.setProperty("--r-to", t.rTo);
    r.setProperty("--r-pressed", t.rPressed);
    r.setProperty("--r-edge", t.rEdge);
    r.setProperty("--r-hi", t.rHi);
    r.setProperty("--p-from", t.pFrom);
    r.setProperty("--p-to", t.pTo);
    r.setProperty("--p-sheen", t.pSheen);
    r.setProperty("--p-edge", t.pEdge);
    r.setProperty("--p-hi", t.pHi);
    r.setProperty("--frost-bg", t.frostBg);
  }

  function updateTelemetry() {
    if (state.mode === "pdf") {
      if (state.pageCount > 0) {
        els.telemetry.textContent = `${state.currentPage} / ${state.pageCount} · ${Math.round(state.zoom * 100)}%`;
      } else {
        els.telemetry.textContent = "未挂接课件";
      }
    } else if (state.mode === "handout") {
      els.telemetry.textContent = "随对话更新";
    } else {
      els.telemetry.textContent = "提取文本";
    }
  }

  function setViewMode(mode, notifyGo = false) {
    if (mode !== "pdf" && mode !== "handout" && mode !== "text") mode = "pdf";
    state.mode = mode;
    els.tabPdf.classList.toggle("active", mode === "pdf");
    els.tabHandout.classList.toggle("active", mode === "handout");
    els.pdfPane.classList.toggle("hidden", mode !== "pdf");
    els.handoutPane.classList.toggle("hidden", mode !== "handout");
    els.textPane.classList.toggle("hidden", mode !== "text");
    els.pdfTools.classList.toggle("hidden", mode !== "pdf" || !state.hasPdf);
    els.moreMenu.classList.add("hidden");
    if (mode !== "pdf") setCropMode(false);
    hideSelectionBar();
    updateTelemetry();
    if (notifyGo) {
      callGo("StudioBridge.OnModeChanged", state.sessionId, mode);
    }
  }

  function setCropMode(active) {
    state.cropMode = !!active && state.mode === "pdf" && state.hasPdf;
    els.cropToggleBtn.classList.toggle("on", state.cropMode);
    els.loupeOverlay.classList.toggle("hidden", !state.cropMode);
    els.loupeBox.classList.add("hidden");
    state.drag = null;
    if (state.cropMode) hideSelectionBar();
  }

  // ---------- Optical Spine Scrubber ----------
  function renderSpine() {
    els.spineRail.innerHTML = "";
    if (!state.hasPdf || state.pageCount <= 0) {
      els.spineRail.classList.add("hidden");
      return;
    }
    els.spineRail.classList.remove("hidden");
    const byPage = new Map();
    for (const tick of state.spineTicks || []) {
      const prev = byPage.get(tick.page);
      if (!prev || tick.kind === "pitfall") byPage.set(tick.page, tick);
    }
    const maxTicks = Math.min(state.pageCount, 36);
    const step = state.pageCount / maxTicks;
    for (let i = 0; i < maxTicks; i++) {
      const p = Math.min(state.pageCount, Math.max(1, Math.round(i * step + 1)));
      const div = document.createElement("div");
      div.className = "spine-tick";
      const meta = byPage.get(p);
      if (p === state.currentPage) {
        div.classList.add("current");
        div.title = `P${p} · 当前页`;
      } else if (meta && meta.kind === "pitfall") {
        div.classList.add("pitfall");
        div.title = meta.label || `P${p} · 待巩固易错点`;
      } else if (meta && meta.kind === "asked") {
        div.classList.add("asked");
        div.title = meta.label || `P${p} · 曾提问`;
      } else {
        div.title = `P${p}`;
      }
      div.addEventListener("click", () => {
        scrollToPage(p, true);
        callGo("StudioBridge.OnSpineJump", state.sessionId, p);
      });
      els.spineRail.appendChild(div);
    }
  }

  // ---------- PDF.js Renderer ----------
  async function loadPDF(payload) {
    state.sessionId = payload.sessionId || "";
    state.fileId = payload.fileId || "";
    state.extractedText = payload.extractedText || "";
    els.extractedPre.textContent = state.extractedText || "（当前课件未提取到可读文本）";
    state.spineTicks = Array.isArray(payload.spineTicks) ? payload.spineTicks : [];

    if (!payload.url || !window.pdfjsLib) {
      state.hasPdf = false;
      state.pdfDoc = null;
      state.pageCount = 0;
      els.pdfPages.innerHTML = "";
      els.pdfEmpty.classList.remove("hidden");
      els.pdfTools.classList.add("hidden");
      renderSpine();
      updateTelemetry();
      return;
    }

    state.hasPdf = true;
    els.pdfEmpty.classList.add("hidden");
    if (state.mode === "pdf") els.pdfTools.classList.remove("hidden");

    const sameFile = state.pdfUrl === payload.url && state.pdfDoc;
    if (!sameFile) {
      state.pdfUrl = payload.url;
      state.renderedPages.clear();
      els.pdfPages.innerHTML = "";
      try {
        const task = window.pdfjsLib.getDocument({ url: payload.url, withCredentials: false });
        state.pdfDoc = await task.promise;
        state.pageCount = state.pdfDoc.numPages;
        await buildPageShells();
      } catch (err) {
        els.pdfPages.innerHTML = "";
        const box = document.createElement("div");
        box.className = "empty-card";
        box.textContent = "PDF 预览加载失败，可在右上角「···」查看提取文本。";
        els.pdfPages.appendChild(box);
        state.pageCount = payload.totalPages || 0;
        updateTelemetry();
        return;
      }
    }

    const targetPage = Math.max(1, Math.min(state.pageCount || 1, payload.page || 1));
    state.currentPage = targetPage;
    renderSpine();
    updateTelemetry();
    scrollToPage(targetPage, false);
    ensurePagesRenderedAround(targetPage);
  }

  async function buildPageShells() {
    if (!state.pdfDoc) return;
    if (state.pageObserver) state.pageObserver.disconnect();
    els.pdfPages.innerHTML = "";
    state.renderedPages.clear();

    const first = await state.pdfDoc.getPage(1);
    const availW = Math.max(320, els.pdfScroll.clientWidth - 46);
    const baseVp = first.getViewport({ scale: 1 });
    const fitScale = (availW / baseVp.width) * state.zoom;
    const defaultW = Math.round(baseVp.width * fitScale);
    const defaultH = Math.round(baseVp.height * fitScale);

    const frag = document.createDocumentFragment();
    for (let p = 1; p <= state.pageCount; p++) {
      const card = document.createElement("div");
      card.className = "pdf-page-card";
      card.dataset.page = String(p);
      card.style.width = `${defaultW}px`;
      card.style.minHeight = `${defaultH}px`;

      const badge = document.createElement("div");
      badge.className = "pdf-page-badge";
      badge.textContent = `P${p}`;
      card.appendChild(badge);

      const canvas = document.createElement("canvas");
      canvas.className = "pdf-canvas";
      canvas.width = 1;
      canvas.height = 1;
      card.appendChild(canvas);

      const textLayer = document.createElement("div");
      textLayer.className = "pdf-text-layer";
      card.appendChild(textLayer);

      frag.appendChild(card);
    }
    els.pdfPages.appendChild(frag);

    state.pageObserver = new IntersectionObserver((entries) => {
      let bestPage = state.currentPage;
      let bestRatio = 0;
      for (const e of entries) {
        const p = Number(e.target.dataset.page || 0);
        if (e.isIntersecting && p > 0) {
          renderPDFPage(p);
          if (e.intersectionRatio > bestRatio) {
            bestRatio = e.intersectionRatio;
            bestPage = p;
          }
        }
      }
      if (bestRatio > 0.25 && bestPage !== state.currentPage) {
        state.currentPage = bestPage;
        updateTelemetry();
        renderSpine();
        scheduleReportPage();
      }
    }, { root: els.pdfScroll, threshold: [0.1, 0.35, 0.65] });

    els.pdfPages.querySelectorAll(".pdf-page-card").forEach((card) => {
      state.pageObserver.observe(card);
    });
  }

  function scheduleReportPage() {
    if (state.pageReportTimer) clearTimeout(state.pageReportTimer);
    state.pageReportTimer = setTimeout(() => {
      callGo("StudioBridge.OnPageChanged", state.sessionId, state.currentPage, state.pageCount);
    }, 90);
  }

  async function ensurePagesRenderedAround(page) {
    for (let p = Math.max(1, page - 1); p <= Math.min(state.pageCount, page + 2); p++) {
      await renderPDFPage(p);
    }
  }

  async function renderPDFPage(pageNum) {
    if (!state.pdfDoc || state.renderedPages.has(pageNum)) return;
    const card = els.pdfPages.querySelector(`.pdf-page-card[data-page="${pageNum}"]`);
    if (!card) return;
    state.renderedPages.add(pageNum);
    try {
      const page = await state.pdfDoc.getPage(pageNum);
      const availW = Math.max(320, els.pdfScroll.clientWidth - 46);
      const baseVp = page.getViewport({ scale: 1 });
      const scale = (availW / baseVp.width) * state.zoom;
      const vp = page.getViewport({ scale });
      const dpr = Math.min(window.devicePixelRatio || 1, 2);

      card.style.width = `${Math.round(vp.width)}px`;
      card.style.minHeight = `${Math.round(vp.height)}px`;

      const canvas = card.querySelector(".pdf-canvas");
      canvas.width = Math.round(vp.width * dpr);
      canvas.height = Math.round(vp.height * dpr);
      canvas.style.width = `${Math.round(vp.width)}px`;
      canvas.style.height = `${Math.round(vp.height)}px`;

      const ctx = canvas.getContext("2d");
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      await page.render({ canvasContext: ctx, viewport: vp }).promise;

      const textLayer = card.querySelector(".pdf-text-layer");
      textLayer.innerHTML = "";
      textLayer.style.width = `${Math.round(vp.width)}px`;
      textLayer.style.height = `${Math.round(vp.height)}px`;
      const tc = await page.getTextContent();
      for (const item of tc.items) {
        if (!item.str) continue;
        const span = document.createElement("span");
        span.textContent = item.str;
        const tx = window.pdfjsLib.Util.transform(vp.transform, item.transform);
        const fontHeight = Math.hypot(tx[2], tx[3]) || 12;
        span.style.left = `${tx[4]}px`;
        span.style.top = `${tx[5] - fontHeight}px`;
        span.style.fontSize = `${fontHeight}px`;
        span.style.fontFamily = "sans-serif";
        textLayer.appendChild(span);
      }
    } catch {
      state.renderedPages.delete(pageNum);
    }
  }

  function scrollToPage(pageNum, smooth) {
    const card = els.pdfPages.querySelector(`.pdf-page-card[data-page="${pageNum}"]`);
    if (!card) return;
    card.scrollIntoView({ behavior: smooth ? "smooth" : "auto", block: "start" });
    ensurePagesRenderedAround(pageNum);
  }

  function highlightCitation(payload) {
    if (!payload || !payload.page) return;
    if (state.mode !== "pdf" && state.hasPdf) setViewMode("pdf", false);
    const p = Math.max(1, Math.min(state.pageCount || payload.page, payload.page));
    state.currentPage = p;
    renderSpine();
    updateTelemetry();
    scrollToPage(p, true);

    const card = els.pdfPages.querySelector(`.pdf-page-card[data-page="${p}"]`);
    if (!card) return;
    card.classList.remove("flash");
    void card.offsetWidth;
    card.classList.add("flash");
    setTimeout(() => card.classList.remove("flash"), 1300);

    const needle = (payload.snippet || "").trim().slice(0, 24).toLowerCase();
    if (needle) {
      setTimeout(() => {
        const spans = card.querySelectorAll(".pdf-text-layer span");
        spans.forEach((sp) => {
          sp.classList.remove("cite-hl");
          if (sp.textContent && sp.textContent.toLowerCase().includes(needle.slice(0, 8))) {
            sp.classList.add("cite-hl");
            setTimeout(() => sp.classList.remove("cite-hl"), 1600);
          }
        });
      }, 180);
    }
  }

  function hoverSightline(payload) {
    els.pdfPages.querySelectorAll(".pdf-page-card.sightline").forEach((c) => c.classList.remove("sightline"));
    if (!payload || !payload.active || !payload.page) return;
    const card = els.pdfPages.querySelector(`.pdf-page-card[data-page="${payload.page}"]`);
    if (card) card.classList.add("sightline");
  }

  // ---------- Frosted Glass Curtain ----------
  function setCurtain(payload) {
    const active = !!(payload && payload.active);
    if (payload && payload.message) {
      els.curtainMsg.textContent = payload.message;
    }
    els.stageWrap.classList.toggle("curtained", active);
    els.curtainLayer.classList.toggle("show", active);
    els.curtainLayer.setAttribute("aria-hidden", active ? "false" : "true");
    if (!active && payload && payload.revealPage > 0) {
      setTimeout(() => {
        highlightCitation({ page: payload.revealPage, snippet: payload.revealSnippet || "", flash: true });
      }, 240);
    }
  }

  // ---------- Text Selection Action Bar ----------
  function hideSelectionBar() {
    els.selBar.classList.add("hidden");
  }

  let lastSelectedText = "";
  let lastSelectedPage = 1;
  document.addEventListener("mouseup", () => {
    if (state.cropMode || state.mode !== "pdf") return;
    const sel = window.getSelection();
    const txt = sel ? sel.toString().trim() : "";
    if (!txt || txt.length < 2) {
      hideSelectionBar();
      return;
    }
    const range = sel.rangeCount > 0 ? sel.getRangeAt(0) : null;
    if (!range) return;
    const hostCard = range.startContainer.parentElement?.closest(".pdf-page-card");
    if (!hostCard) {
      hideSelectionBar();
      return;
    }
    lastSelectedText = txt.slice(0, 600);
    lastSelectedPage = Number(hostCard.dataset.page || state.currentPage);
    const rect = range.getBoundingClientRect();
    const paneRect = els.pdfPane.getBoundingClientRect();
    const top = Math.max(10, rect.top - paneRect.top - 48);
    const left = Math.max(10, Math.min(paneRect.width - 210, rect.left - paneRect.left));
    els.selBar.style.top = `${top}px`;
    els.selBar.style.left = `${left}px`;
    els.selBar.classList.remove("hidden");
  });

  els.selAskBtn.addEventListener("click", () => {
    if (!lastSelectedText) return;
    callGo("StudioBridge.OnTextSelected", state.sessionId, lastSelectedPage, lastSelectedText, "ask");
    window.getSelection()?.removeAllRanges();
    hideSelectionBar();
  });

  els.selPitfallBtn.addEventListener("click", () => {
    if (!lastSelectedText) return;
    callGo("StudioBridge.OnTextSelected", state.sessionId, lastSelectedPage, lastSelectedText, "pitfall");
    window.getSelection()?.removeAllRanges();
    hideSelectionBar();
  });

  // ---------- Precision Loupe Formula Crop ----------
  els.loupeOverlay.addEventListener("mousedown", (e) => {
    if (!state.cropMode) return;
    const r = els.loupeOverlay.getBoundingClientRect();
    state.drag = { x0: e.clientX - r.left, y0: e.clientY - r.top, x1: e.clientX - r.left, y1: e.clientY - r.top };
    els.loupeBox.style.left = `${state.drag.x0}px`;
    els.loupeBox.style.top = `${state.drag.y0}px`;
    els.loupeBox.style.width = "0px";
    els.loupeBox.style.height = "0px";
    els.loupeBox.classList.remove("hidden");
  });

  els.loupeOverlay.addEventListener("mousemove", (e) => {
    if (!state.drag) return;
    const r = els.loupeOverlay.getBoundingClientRect();
    state.drag.x1 = Math.max(0, Math.min(r.width, e.clientX - r.left));
    state.drag.y1 = Math.max(0, Math.min(r.height, e.clientY - r.top));
    const left = Math.min(state.drag.x0, state.drag.x1);
    const top = Math.min(state.drag.y0, state.drag.y1);
    const w = Math.abs(state.drag.x1 - state.drag.x0);
    const h = Math.abs(state.drag.y1 - state.drag.y0);
    els.loupeBox.style.left = `${left}px`;
    els.loupeBox.style.top = `${top}px`;
    els.loupeBox.style.width = `${w}px`;
    els.loupeBox.style.height = `${h}px`;
  });

  els.loupeOverlay.addEventListener("mouseup", () => {
    if (!state.drag) return;
    const overlayRect = els.loupeOverlay.getBoundingClientRect();
    const selLeft = overlayRect.left + Math.min(state.drag.x0, state.drag.x1);
    const selTop = overlayRect.top + Math.min(state.drag.y0, state.drag.y1);
    const selW = Math.abs(state.drag.x1 - state.drag.x0);
    const selH = Math.abs(state.drag.y1 - state.drag.y0);
    setCropMode(false);
    if (selW < 12 || selH < 12) return;

    // Find overlapping rendered PDF canvas
    let bestCard = null;
    let bestArea = 0;
    els.pdfPages.querySelectorAll(".pdf-page-card").forEach((card) => {
      const cr = card.getBoundingClientRect();
      const ox = Math.max(0, Math.min(selLeft + selW, cr.right) - Math.max(selLeft, cr.left));
      const oy = Math.max(0, Math.min(selTop + selH, cr.bottom) - Math.max(selTop, cr.top));
      if (ox * oy > bestArea) {
        bestArea = ox * oy;
        bestCard = card;
      }
    });
    if (!bestCard) return;
    const canvas = bestCard.querySelector(".pdf-canvas");
    if (!canvas || canvas.width <= 1) return;
    const cr = canvas.getBoundingClientRect();
    const sx = Math.max(0, (selLeft - cr.left) * (canvas.width / cr.width));
    const sy = Math.max(0, (selTop - cr.top) * (canvas.height / cr.height));
    const sw = Math.min(canvas.width - sx, selW * (canvas.width / cr.width));
    const sh = Math.min(canvas.height - sy, selH * (canvas.height / cr.height));
    if (sw < 4 || sh < 4) return;

    const out = document.createElement("canvas");
    out.width = Math.round(sw);
    out.height = Math.round(sh);
    out.getContext("2d").drawImage(canvas, sx, sy, sw, sh, 0, 0, out.width, out.height);
    const dataURL = out.toDataURL("image/png");
    const b64 = dataURL.replace(/^data:image\/png;base64,/, "");
    const page = Number(bestCard.dataset.page || state.currentPage);
    callGo("StudioBridge.OnRegionCropped", state.sessionId, page, b64);
  });

  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && state.cropMode) {
      setCropMode(false);
    }
  });

  // ---------- Dynamic Handout Renderer (KaTeX + Controlled Safe Widgets) ----------
  function renderFormula(target, tex, displayMode) {
    if (window.katex && tex) {
      try {
        window.katex.render(tex, target, { displayMode: !!displayMode, throwOnError: false });
        return;
      } catch {}
    }
    target.textContent = tex || "";
  }

  function appendRichProse(container, text) {
    const parts = String(text || "").split(/(\$\$[\s\S]+?\$\$|\$[^$\n]+?\$)/g);
    for (const part of parts) {
      if (!part) continue;
      if (part.startsWith("$$") && part.endsWith("$$") && part.length > 4) {
        const div = document.createElement("div");
        div.className = "sheet-eq";
        renderFormula(div, part.slice(2, -2), true);
        container.appendChild(div);
      } else if (part.startsWith("$") && part.endsWith("$") && part.length > 2) {
        const sp = document.createElement("span");
        renderFormula(sp, part.slice(1, -1), false);
        container.appendChild(sp);
      } else {
        container.appendChild(document.createTextNode(part));
      }
    }
  }

  function renderWidget(w) {
    const sheet = document.createElement("div");
    sheet.className = "sheet";
    const data = w.data || {};

    if (w.kind === "stepper") {
      const steps = Array.isArray(data.steps) ? data.steps : [];
      let idx = Math.max(0, Math.min(steps.length - 1, Number(data.initial || 0)));
      const meta = document.createElement("div");
      meta.className = "sheet-meta";
      const left = document.createElement("span");
      left.textContent = w.title || "步骤推演";
      const right = document.createElement("span");
      right.style.color = "var(--fg)";
      right.style.fontWeight = "600";
      meta.append(left, right);
      sheet.appendChild(meta);

      const cells = document.createElement("div");
      cells.className = "dp-cells";
      sheet.appendChild(cells);

      const range = document.createElement("input");
      range.type = "range";
      range.className = "widget-range";
      range.min = "0";
      range.max = String(Math.max(0, steps.length - 1));
      range.value = String(idx);
      sheet.appendChild(range);

      const note = document.createElement("div");
      note.className = "widget-note";
      sheet.appendChild(note);

      const paint = (i) => {
        const cur = steps[i] || {};
        right.textContent = cur.caption || `第 ${i + 1} 步`;
        note.textContent = cur.note || "";
        cells.innerHTML = "";
        const items = Array.isArray(cur.cells) ? cur.cells : [];
        items.forEach((cell) => {
          const d = document.createElement("div");
          d.className = "dp-cell" + (cell.active ? " active" : "");
          const sm = document.createElement("small");
          sm.textContent = cell.label || "";
          d.append(sm, document.createTextNode(String(cell.value ?? "–")));
          cells.appendChild(d);
        });
      };
      range.addEventListener("input", () => paint(Number(range.value)));
      paint(idx);
      return sheet;
    }

    if (w.kind === "compare_table") {
      const meta = document.createElement("div");
      meta.className = "sheet-meta";
      meta.textContent = w.title || "概念对照";
      sheet.appendChild(meta);
      const table = document.createElement("table");
      table.className = "cmp-table";
      const headers = Array.isArray(data.headers) ? data.headers : [];
      const rows = Array.isArray(data.rows) ? data.rows : [];
      if (headers.length) {
        const thead = document.createElement("thead");
        const tr = document.createElement("tr");
        headers.forEach((h) => {
          const th = document.createElement("th");
          th.textContent = String(h);
          tr.appendChild(th);
        });
        thead.appendChild(tr);
        table.appendChild(thead);
      }
      const tbody = document.createElement("tbody");
      rows.forEach((row) => {
        const tr = document.createElement("tr");
        (Array.isArray(row) ? row : []).forEach((col) => {
          const td = document.createElement("td");
          td.textContent = String(col);
          tr.appendChild(td);
        });
        tbody.appendChild(tr);
      });
      table.appendChild(tbody);
      sheet.appendChild(table);
      return sheet;
    }

    if (w.kind === "param_slider") {
      const min = Number(data.min ?? 1);
      const max = Number(data.max ?? 10);
      const step = Number(data.step ?? 1);
      const init = Number(data.value ?? min);
      const paramName = String(data.param || "k");
      const meta = document.createElement("div");
      meta.className = "sheet-meta";
      const left = document.createElement("span");
      left.textContent = w.title || "参数变化直觉";
      const right = document.createElement("span");
      right.style.color = "var(--fg)";
      right.style.fontWeight = "600";
      meta.append(left, right);
      sheet.appendChild(meta);

      const range = document.createElement("input");
      range.type = "range";
      range.className = "widget-range";
      range.min = String(min);
      range.max = String(max);
      range.step = String(step);
      range.value = String(init);
      sheet.appendChild(range);

      const note = document.createElement("div");
      note.className = "widget-note";
      sheet.appendChild(note);

      const presets = Array.isArray(data.bands) ? data.bands : [];
      const paint = (val) => {
        right.textContent = `${paramName} = ${val}`;
        let desc = String(data.summary || "");
        for (const b of presets) {
          if (val >= Number(b.from) && val <= Number(b.to)) {
            desc = b.note || desc;
            break;
          }
        }
        note.textContent = desc;
      };
      range.addEventListener("input", () => paint(Number(range.value)));
      paint(init);
      return sheet;
    }

    return null;
  }

  function renderHandout(payload) {
    state.handout = payload || null;
    state.sessionId = payload?.sessionId || state.sessionId;
    if (typeof payload?.hasPdf === "boolean") {
      state.hasPdf = payload.hasPdf;
      els.pdfTools.classList.toggle("hidden", state.mode !== "pdf" || !state.hasPdf);
    }
    els.handoutScroll.innerHTML = "";

    const hasSteps = payload && Array.isArray(payload.steps) && payload.steps.length > 0;
    const hasSections = payload && Array.isArray(payload.sections) && payload.sections.length > 0;
    const hasWidgets = payload && Array.isArray(payload.widgets) && payload.widgets.length > 0;

    if (!hasSteps && !hasSections && !hasWidgets) {
      const empty = document.createElement("div");
      empty.className = "sheet";
      const h = document.createElement("div");
      h.className = "sheet-h";
      h.textContent = (payload && payload.title) || "动态讲义";
      const p = document.createElement("div");
      p.className = "sheet-p";
      p.textContent = "在左侧自由提问或输入你想学的主题，这里会自动整理学习路线、核心公式与交互推演。";
      empty.append(h, p);
      els.handoutScroll.appendChild(empty);
      return;
    }

    if (hasSteps) {
      const sheet = document.createElement("div");
      sheet.className = "sheet";
      const meta = document.createElement("div");
      meta.className = "sheet-meta";
      const l = document.createElement("span");
      l.textContent = payload.title ? `路线 · ${payload.title}` : "学习路线";
      const r = document.createElement("span");
      r.textContent = `${payload.steps.length} 步`;
      meta.append(l, r);
      sheet.appendChild(meta);

      const list = document.createElement("div");
      list.className = "steps";
      payload.steps.forEach((st, idx) => {
        const row = document.createElement("div");
        row.className = "step" + (st.status === "current" ? " now" : "");
        const dot = document.createElement("span");
        dot.className = "dot " + (st.status === "done" ? "ok" : st.status === "current" ? "tech" : "muted");
        const txt = document.createElement("span");
        txt.textContent = `${idx + 1}. ${st.title}`;
        row.append(dot, txt);
        list.appendChild(row);
      });
      sheet.appendChild(list);
      els.handoutScroll.appendChild(sheet);
    }

    if (hasSections) {
      for (const sec of payload.sections) {
        const sheet = document.createElement("div");
        sheet.className = "sheet";
        if (sec.heading) {
          const h = document.createElement("div");
          h.className = "sheet-h";
          h.textContent = sec.heading;
          sheet.appendChild(h);
        }
        if (sec.body) {
          const p = document.createElement("div");
          p.className = "sheet-p";
          appendRichProse(p, sec.body);
          sheet.appendChild(p);
        }
        if (sec.formula) {
          const eq = document.createElement("div");
          eq.className = "sheet-eq";
          renderFormula(eq, sec.formula, true);
          sheet.appendChild(eq);
        }
        if (sec.sourceNote) {
          const foot = document.createElement("div");
          foot.className = "sheet-foot";
          const dot = document.createElement("span");
          dot.className = "dot ok";
          const sp = document.createElement("span");
          sp.textContent = sec.sourceNote;
          foot.append(dot, sp);
          sheet.appendChild(foot);
        }
        els.handoutScroll.appendChild(sheet);
      }
    }

    if (hasWidgets) {
      for (const w of payload.widgets) {
        const node = renderWidget(w);
        if (node) els.handoutScroll.appendChild(node);
      }
    }

    if (payload.citations && payload.citations.length) {
      const sheet = document.createElement("div");
      sheet.className = "sheet";
      const meta = document.createElement("div");
      meta.className = "sheet-meta";
      meta.textContent = "参考与核实来源";
      sheet.appendChild(meta);
      for (const c of payload.citations) {
        const foot = document.createElement("div");
        foot.className = "sheet-foot";
        const dot = document.createElement("span");
        dot.className = "dot " + (c.verified ? "ok" : "muted");
        const sp = document.createElement("span");
        sp.textContent = c.url ? `${c.label} · ${c.url}` : c.label;
        foot.append(dot, sp);
        sheet.appendChild(foot);
      }
      els.handoutScroll.appendChild(sheet);
    }
  }

  async function applyZoom(action) {
    if (action === "in") {
      state.zoom = Math.min(2.2, Math.round((state.zoom + 0.15) * 100) / 100);
    } else if (action === "out") {
      state.zoom = Math.max(0.6, Math.round((state.zoom - 0.15) * 100) / 100);
    } else if (action === "reset") {
      state.zoom = 1.0;
    }
    els.moreMenu.classList.add("hidden");
    updateTelemetry();
    callGo("StudioBridge.OnZoomChanged", state.sessionId, state.zoom);
    if (state.pdfDoc) {
      const keepPage = state.currentPage;
      await buildPageShells();
      scrollToPage(keepPage, false);
    }
  }

  // ---------- Controls Wiring ----------
  els.tabPdf.addEventListener("click", () => setViewMode("pdf", true));
  els.tabHandout.addEventListener("click", () => setViewMode("handout", true));
  els.backToPdfBtn.addEventListener("click", () => setViewMode("pdf", true));
  els.cropToggleBtn.addEventListener("click", () => setCropMode(!state.cropMode));
  els.zoomInBtn.addEventListener("click", () => applyZoom("in"));
  els.zoomOutBtn.addEventListener("click", () => applyZoom("out"));
  els.moreBtn.addEventListener("click", (e) => {
    e.stopPropagation();
    els.moreMenu.classList.toggle("hidden");
  });
  document.addEventListener("click", () => els.moreMenu.classList.add("hidden"));
  els.menuTextFallback.addEventListener("click", () => setViewMode("text", true));
  els.menuZoomReset.addEventListener("click", () => applyZoom("reset"));

  // ---------- Go -> JS Events ----------
  onGoEvent("studio:load_pdf", (p) => loadPDF(p || {}));
  onGoEvent("studio:highlight_citation", (p) => highlightCitation(p || {}));
  onGoEvent("studio:hover_sightline", (p) => hoverSightline(p || {}));
  onGoEvent("studio:set_curtain", (p) => setCurtain(p || {}));
  onGoEvent("studio:render_handout", (p) => renderHandout(p || {}));
  onGoEvent("studio:sync_theme", (p) => applyTokens(p && p.dark));
  onGoEvent("studio:set_view_mode", (p) => setViewMode((p && p.mode) || "pdf", false));
  onGoEvent("studio:toggle_crop_mode", (p) => setCropMode(p && p.active));
  onGoEvent("studio:set_zoom", (p) => applyZoom((p && p.action) || "reset"));
  onGoEvent("studio:update_spine", (p) => {
    if (!p) return;
    if (p.currentPage > 0) state.currentPage = p.currentPage;
    if (Array.isArray(p.ticks)) state.spineTicks = p.ticks;
    renderSpine();
    updateTelemetry();
  });

  // ---------- Bootstrap ----------
  async function boot() {
    const params = new URLSearchParams(window.location.search);
    const initDark = params.get("theme") === "dark";
    if (params.get("chrome") === "native") {
      els.root.classList.add("native-chrome");
    }
    try {
      const res = await fetch("tokens.json", { cache: "no-store" });
      if (res.ok) state.tokens = await res.json();
    } catch {}
    applyTokens(initDark);
    renderHandout(null);
    updateTelemetry();
    callGo("StudioBridge.OnStudioReady", state.sessionId);
  }

  boot();
})();
