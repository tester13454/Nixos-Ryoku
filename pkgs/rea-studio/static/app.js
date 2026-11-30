(function () {
  "use strict";

  const $ = (id) => document.getElementById(id);
  const token = document.querySelector('meta[name="rea-token"]').content;
  const defaultModel = document.querySelector('meta[name="rea-default-model"]').content || "auto";
  const provider = document.querySelector('meta[name="rea-provider"]').content || "ollama";

  const state = {
    job: null,
    health: null,
    log: "",
    logOffset: 0,
    report: "",
    events: "",
    pollTimer: null,
    elapsedTimer: null,
    loadingJob: false,
    tab: "setup",
  };

  const ACTIVE = new Set(["queued", "hashing", "running", "finalizing", "cancelling"]);
  const TERMINAL = new Set(["done", "failed", "cancelled"]);

  function esc(value) {
    return String(value == null ? "" : value)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  function fmtDate(value) {
    if (!value) return "";
    const date = new Date(value);
    if (Number.isNaN(date.getTime())) return String(value);
    return date.toLocaleString(undefined, {
      month: "short",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
    });
  }

  function fmtSeconds(seconds) {
    const total = Math.max(0, Math.floor(seconds));
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    if (h) return `${h}h ${String(m).padStart(2, "0")}m`;
    if (m) return `${m}m ${String(s).padStart(2, "0")}s`;
    return `${s}s`;
  }

  function jobSeconds(job) {
    if (!job) return 0;
    const start = new Date(job.started || job.created || Date.now()).getTime();
    const end = job.finished ? new Date(job.finished).getTime() : Date.now();
    return Math.max(0, (end - start) / 1000);
  }

  function statusLabel(status) {
    return String(status || "idle").replace(/_/g, " ");
  }

  async function api(path, options) {
    const opts = Object.assign({}, options || {});
    const headers = Object.assign({}, opts.headers || {});
    headers["X-Rea-Token"] = token;
    if (opts.body) headers["Content-Type"] = "application/json";
    opts.headers = headers;
    const response = await fetch(path, opts);
    const text = await response.text();
    let data = {};
    if (text) {
      try {
        data = JSON.parse(text);
      } catch (_) {
        data = { error: text };
      }
    }
    if (!response.ok) {
      throw new Error(data.error || `${response.status} ${response.statusText}`);
    }
    return data;
  }

  function setTab(name) {
    state.tab = name;
    document.querySelectorAll(".tab-btn").forEach((button) => {
      button.classList.toggle("active", button.dataset.tab === name);
    });
    ["setup", "live", "report", "prompt", "raw"].forEach((tab) => {
      $(`tab-${tab}`).hidden = tab !== name;
    });
    if (name === "report" && state.job) loadReport();
    if (name === "prompt" && state.job) loadPrompt();
    if (name === "raw" && state.job) loadRaw();
  }

  function showError(message) {
    const box = $("setupError");
    box.textContent = message;
    box.hidden = !message;
  }

  function renderHealth(data) {
    state.health = data;
    const pills = $("statusPills");
    pills.innerHTML = "";
    const checks = data.checks || {};
    const order = [
      ["rea", "REA"],
      ["opencode", "opencode"],
      ["ghidra", "Ghidra"],
      ["java", "JDK 21"],
      ["modelEndpoint", "Model endpoint"],
    ];
    for (const [key, label] of order) {
      const check = checks[key] || { ok: false, detail: "missing" };
      const pill = document.createElement("span");
      pill.className = "pill " + (check.ok ? "ok" : "bad");
      pill.title = check.detail || "";
      const dot = document.createElement("span");
      dot.className = "dot";
      pill.appendChild(dot);
      pill.appendChild(document.createTextNode(label));
      pills.appendChild(pill);
    }

    const endpoint = checks.modelEndpoint || {};
    const box = $("healthError");
    if (!endpoint.ok) {
      box.textContent = `The model endpoint is not reachable at ${data.base_url || "the configured URL"} (${endpoint.detail || "unknown error"}). Start the local model service before running an analysis.`;
      box.hidden = false;
    } else if (!data.ok) {
      const missing = order
        .filter(([key]) => !(checks[key] || {}).ok)
        .map(([, label]) => label)
        .join(", ");
      box.textContent = `Missing or broken prerequisites: ${missing}.`;
      box.hidden = false;
    } else {
      box.hidden = true;
    }

    if (Array.isArray(data.models) && data.models.length) {
      fillModels(data.models);
    }
  }

  function fillModels(models) {
    const list = $("modelList");
    list.innerHTML = "";
    models.forEach((id) => {
      const option = document.createElement("option");
      option.value = id;
      list.appendChild(option);
    });
  }

  async function loadHealth() {
    try {
      renderHealth(await api("/api/health"));
    } catch (error) {
      const pills = $("statusPills");
      pills.innerHTML = "";
      for (const label of ["REA", "opencode", "Ghidra", "JDK 21", "Model endpoint"]) {
        const pill = document.createElement("span");
        pill.className = "pill bad";
        const dot = document.createElement("span");
        dot.className = "dot";
        pill.appendChild(dot);
        pill.appendChild(document.createTextNode(label));
        pills.appendChild(pill);
      }
      const box = $("healthError");
      box.textContent = `Cannot reach Rea Studio: ${error.message}`;
      box.hidden = false;
    }
  }

  async function loadModels() {
    const button = $("refreshModels");
    button.disabled = true;
    try {
      const data = await api("/api/models");
      if (Array.isArray(data.models) && data.models.length) {
        fillModels(data.models);
      }
    } catch (_) {
    } finally {
      button.disabled = false;
    }
  }

  async function loadConfig() {
    try {
      const data = await api("/api/config");
      const status = $("keyStatus");
      status.textContent = data.has_api_key
        ? "API key is configured."
        : "No API key configured. The model endpoint will reject requests with 401.";
      status.style.color = data.has_api_key ? "var(--green)" : "var(--amber)";
      if (data.key_file) $("keyPath").textContent = data.key_file;
    } catch (_) {
      $("keyStatus").textContent = "Could not read configuration.";
    }
  }

  async function saveKey() {
    const input = $("apiKey");
    const key = input.value.trim();
    if (!key) {
      $("keyStatus").textContent = "Paste a key first.";
      $("keyStatus").style.color = "var(--amber)";
      return;
    }
    try {
      await api("/api/config/key", {
        method: "POST",
        body: JSON.stringify({ key }),
      });
      input.value = "";
      await Promise.all([loadConfig(), loadHealth(), loadModels()]);
    } catch (error) {
      $("keyStatus").textContent = error.message;
      $("keyStatus").style.color = "var(--red)";
    }
  }

  async function clearKey() {
    try {
      await api("/api/config/key/clear", { method: "POST", body: "{}" });
      await Promise.all([loadConfig(), loadHealth()]);
    } catch (error) {
      $("keyStatus").textContent = error.message;
      $("keyStatus").style.color = "var(--red)";
    }
  }

  function renderRuns(runs) {
    const box = $("runs");
    box.innerHTML = "";
    if (!runs.length) {
      const empty = document.createElement("div");
      empty.className = "empty-runs";
      empty.textContent = "No runs yet.";
      box.appendChild(empty);
      return;
    }
    for (const run of runs) {
      const button = document.createElement("button");
      button.type = "button";
      button.className = "run" + (state.job && state.job.id === run.id ? " active" : "");
      button.dataset.id = run.id;

      const dot = document.createElement("span");
      dot.className = "dot " + (run.status || "");
      const text = document.createElement("span");
      const name = document.createElement("div");
      name.className = "run-name";
      name.textContent = run.target_name || run.target || "run";
      const sub = document.createElement("div");
      sub.className = "run-sub";
      sub.textContent = `${statusLabel(run.status)} \u00b7 ${fmtDate(run.created)}`;
      text.appendChild(name);
      text.appendChild(sub);
      button.appendChild(dot);
      button.appendChild(text);
      button.addEventListener("click", () => loadJob(run.id));
      box.appendChild(button);
    }
  }

  async function loadRuns() {
    try {
      const data = await api("/api/runs");
      renderRuns(data.runs || []);
    } catch (_) {
    }
  }

  function renderJob(job) {
    state.job = job;
    $("viewTitle").textContent = job.target_name || "Analysis";
    $("viewSub").textContent = job.target || "";
    $("jobStage").textContent = job.stage || statusLabel(job.status);
    $("jobMeta").textContent = [
      job.target,
      `mode: ${job.mode}`,
      `model: ${job.model}`,
      job.session_id ? `session: ${job.session_id}` : null,
    ]
      .filter(Boolean)
      .join(" \u00b7 ");

    const badge = $("jobStatus");
    badge.textContent = statusLabel(job.status);
    badge.className = "badge " + (job.status || "");

    const activeBadge = $("activeBadge");
    activeBadge.textContent = ACTIVE.has(job.status) ? statusLabel(job.status) : "";
    activeBadge.className = "badge " + (job.status || "");
    activeBadge.hidden = !ACTIVE.has(job.status);

    const cancel = $("cancelBtn");
    cancel.hidden = !ACTIVE.has(job.status);
    cancel.disabled = job.status === "cancelling";

    const bar = $("progressBar");
    bar.classList.remove("indeterminate");
    if (ACTIVE.has(job.status)) {
      bar.style.width = "35%";
      bar.style.background = "";
      bar.classList.add("indeterminate");
    } else if (job.status === "done") {
      bar.style.width = "100%";
      bar.style.background = "linear-gradient(90deg,#34d399,#2dd4bf)";
    } else if (job.status === "failed") {
      bar.style.width = "100%";
      bar.style.background = "linear-gradient(90deg,#fb7185,#f43f5e)";
    } else {
      bar.style.width = "100%";
      bar.style.background = "#64788d";
    }

    $("jobElapsed").textContent = fmtSeconds(jobSeconds(job));

    if (job.error && TERMINAL.has(job.status)) {
      $("jobStage").textContent = `${job.stage || statusLabel(job.status)} \u2014 ${job.error}`;
    }
  }

  function appendLog(data) {
    if (!data) return;
    state.log += data;
    const limit = 3 * 1024 * 1024;
    if (state.log.length > limit) state.log = state.log.slice(-limit);
    const log = $("log");
    log.textContent = state.log;
    if ($("autoscroll").checked) log.scrollTop = log.scrollHeight;
  }

  function updateElapsed() {
    if (state.job && ACTIVE.has(state.job.status)) {
      $("jobElapsed").textContent = fmtSeconds(jobSeconds(state.job));
    }
  }

  function stopPolling() {
    if (state.pollTimer) {
      clearInterval(state.pollTimer);
      state.pollTimer = null;
    }
    if (state.elapsedTimer) {
      clearInterval(state.elapsedTimer);
      state.elapsedTimer = null;
    }
  }

  async function pollJob() {
    const job = state.job;
    if (!job || state.loadingJob) return;
    try {
      const data = await api(`/api/jobs/${job.id}?t=${Date.now()}`);
      renderJob(data);
      const chunk = await api(`/api/jobs/${job.id}/log?offset=${state.logOffset}`);
      if (chunk.data) {
        state.logOffset = chunk.next;
        appendLog(chunk.data);
      }
      if (TERMINAL.has(data.status)) {
        await drainLog(data.id);
        stopPolling();
        await Promise.all([loadReport(), loadPrompt(), loadRaw(), loadRuns()]);
      }
    } catch (error) {
      $("jobStage").textContent = `Connection error: ${error.message}`;
    }
  }

  async function drainLog(id) {
    for (let i = 0; i < 40; i += 1) {
      try {
        const chunk = await api(`/api/jobs/${id}/log?offset=${state.logOffset}`);
        if (!chunk.data) break;
        state.logOffset = chunk.next;
        appendLog(chunk.data);
        if (!chunk.data.length) break;
      } catch (_) {
        break;
      }
    }
  }

  function startPolling() {
    stopPolling();
    pollJob();
    state.pollTimer = setInterval(pollJob, 1000);
    state.elapsedTimer = setInterval(updateElapsed, 1000);
  }

  async function loadJob(id) {
    state.loadingJob = true;
    stopPolling();
    try {
      const job = await api(`/api/jobs/${id}?t=${Date.now()}`);
      state.job = job;
      state.log = "";
      state.logOffset = 0;
      state.report = "";
      state.events = "";
      $("log").textContent = "";
      $("report").innerHTML = '<p class="muted">Loading report...</p>';
      $("prompt").textContent = "Loading prompt...";
      $("raw").textContent = "Loading events...";
      renderJob(job);
      setTab("live");
      await drainLog(id);
      if (ACTIVE.has(job.status)) startPolling();
      else await Promise.all([loadReport(), loadPrompt(), loadRaw()]);
      await loadRuns();
    } catch (error) {
      showError(error.message);
    } finally {
      state.loadingJob = false;
    }
  }

  async function startJob(event) {
    event.preventDefault();
    showError("");
    const target = $("target").value.trim();
    if (!target) {
      showError("Choose a target first.");
      return;
    }
    const button = $("startBtn");
    button.disabled = true;
    button.textContent = "Starting...";
    try {
      const job = await api("/api/jobs", {
        method: "POST",
        body: JSON.stringify({
          target,
          mode: $("mode").value,
          model: $("model").value.trim() || defaultModel,
          focus: $("focus").value.trim(),
          runtime: $("runtime").checked,
        }),
      });
      state.job = job;
      state.log = "";
      state.logOffset = 0;
      state.report = "";
      $("log").textContent = "";
      renderJob(job);
      setTab("live");
      startPolling();
      await loadRuns();
    } catch (error) {
      showError(error.message);
    } finally {
      button.disabled = false;
      button.textContent = "Start analysis";
    }
  }

  async function cancelJob() {
    if (!state.job) return;
    const button = $("cancelBtn");
    button.disabled = true;
    try {
      renderJob(await api(`/api/jobs/${state.job.id}/cancel`, { method: "POST", body: "{}" }));
    } catch (error) {
      $("jobStage").textContent = `Cancel failed: ${error.message}`;
    } finally {
      button.disabled = false;
    }
  }

  async function pick(mode) {
    showError("");
    try {
      const data = await api("/api/pick", {
        method: "POST",
        body: JSON.stringify({ mode }),
      });
      if (data.path) $("target").value = data.path;
    } catch (error) {
      showError(error.message);
    }
  }

  async function loadReport() {
    if (!state.job) return;
    const article = $("report");
    try {
      const response = await fetch(`/api/jobs/${state.job.id}/report?t=${Date.now()}`, {
        headers: { "X-Rea-Token": token },
      });
      if (response.status === 404) {
        const message = state.job.error || "The report is not available yet.";
        article.innerHTML = `<p class="muted">${esc(message)}</p>`;
        state.report = "";
        return;
      }
      if (!response.ok) throw new Error(`${response.status} ${response.statusText}`);
      const text = await response.text();
      state.report = text;
      article.innerHTML = renderMarkdown(text);
    } catch (error) {
      article.innerHTML = `<p class="muted">Could not load report: ${esc(error.message)}</p>`;
      state.report = "";
    }
  }

  async function loadPrompt() {
    if (!state.job) return;
    try {
      const response = await fetch(`/api/jobs/${state.job.id}/prompt?t=${Date.now()}`, {
        headers: { "X-Rea-Token": token },
      });
      $("prompt").textContent = response.ok
        ? await response.text()
        : "Prompt is not available yet.";
    } catch (_) {
      $("prompt").textContent = "Prompt is not available yet.";
    }
  }

  async function loadRaw() {
    if (!state.job) return;
    try {
      const response = await fetch(`/api/jobs/${state.job.id}/events?t=${Date.now()}`, {
        headers: { "X-Rea-Token": token },
      });
      if (!response.ok) {
        $("raw").textContent = "Raw events are not available yet.";
        return;
      }
      state.events = await response.text();
      const limit = 1500000;
      $("raw").textContent =
        state.events.length > limit
          ? `[showing the last ${limit} characters]\n` + state.events.slice(-limit)
          : state.events;
    } catch (_) {
      $("raw").textContent = "Raw events are not available yet.";
    }
  }

  function inlineMarkdown(raw) {
    const codes = [];
    let text = String(raw).replace(/`([^`\n]+)`/g, (_, code) => {
      codes.push(code);
      return `\u0000IC${codes.length - 1}\u0000`;
    });
    text = esc(text);
    text = text.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
    text = text.replace(/(^|[^*])\*([^*\n]+)\*/g, "$1<em>$2</em>");
    text = text.replace(
      /\[([^\]]+)\]\((https?:\/\/[^)\s]+)\)/g,
      '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>'
    );
    text = text.replace(/\u0000IC(\d+)\u0000/g, (_, index) => `<code>${esc(codes[Number(index)])}</code>`);
    return text;
  }

  function renderMarkdown(markdown) {
    const lines = String(markdown || "").replace(/\r\n/g, "\n").split("\n");
    const output = [];
    let paragraph = [];
    let list = null;
    let inCode = false;
    let codeLines = [];
    let codeLang = "";

    function flushParagraph() {
      if (paragraph.length) {
        output.push(`<p>${inlineMarkdown(paragraph.join(" "))}</p>`);
        paragraph = [];
      }
    }
    function flushList() {
      if (list) {
        output.push(`</${list}>`);
        list = null;
      }
    }
    function closeBlocks() {
      flushParagraph();
      flushList();
    }

    for (let i = 0; i < lines.length; i += 1) {
      const line = lines[i];
      const fence = line.match(/^```([\w-]*)\s*$/);
      if (fence) {
        if (inCode) {
          output.push(
            `<pre><code class="language-${esc(codeLang)}">${esc(codeLines.join("\n"))}</code></pre>`
          );
          inCode = false;
          codeLines = [];
          codeLang = "";
        } else {
          closeBlocks();
          inCode = true;
          codeLang = fence[1] || "";
        }
        continue;
      }
      if (inCode) {
        codeLines.push(line);
        continue;
      }

      if (!line.trim()) {
        closeBlocks();
        continue;
      }

      const heading = line.match(/^(#{1,6})\s+(.*)$/);
      if (heading) {
        closeBlocks();
        const level = heading[1].length;
        output.push(`<h${level}>${inlineMarkdown(heading[2])}</h${level}>`);
        continue;
      }

      if (/^\s*(-{3,}|\*{3,}|_{3,})\s*$/.test(line)) {
        closeBlocks();
        output.push("<hr>");
        continue;
      }

      const quote = line.match(/^>\s?(.*)$/);
      if (quote) {
        closeBlocks();
        output.push(`<blockquote>${inlineMarkdown(quote[1])}</blockquote>`);
        continue;
      }

      const unordered = line.match(/^\s*[-*+]\s+(.*)$/);
      const ordered = line.match(/^\s*\d+[.)]\s+(.*)$/);
      if (unordered || ordered) {
        flushParagraph();
        const kind = unordered ? "ul" : "ol";
        if (list !== kind) {
          flushList();
          output.push(`<${kind}>`);
          list = kind;
        }
        output.push(`<li>${inlineMarkdown((unordered || ordered)[1])}</li>`);
        continue;
      }

      if (line.includes("|") && i + 1 < lines.length && /^\s*\|?\s*:?-{2,}/.test(lines[i + 1])) {
        closeBlocks();
        const headerCells = line.replace(/^\s*\|/, "").replace(/\|\s*$/, "").split("|");
        const rows = [];
        i += 2;
        while (i < lines.length && lines[i].includes("|") && lines[i].trim()) {
          rows.push(lines[i].replace(/^\s*\|/, "").replace(/\|\s*$/, "").split("|"));
          i += 1;
        }
        i -= 1;
        output.push("<table><thead><tr>");
        headerCells.forEach((cell) => output.push(`<th>${inlineMarkdown(cell.trim())}</th>`));
        output.push("</tr></thead><tbody>");
        rows.forEach((row) => {
          output.push("<tr>");
          row.forEach((cell) => output.push(`<td>${inlineMarkdown(cell.trim())}</td>`));
          output.push("</tr>");
        });
        output.push("</tbody></table>");
        continue;
      }

      flushList();
      paragraph.push(line.trim());
    }

    if (inCode) {
      output.push(`<pre><code>${esc(codeLines.join("\n"))}</code></pre>`);
    }
    closeBlocks();
    return output.join("\n");
  }

  function downloadReport() {
    if (!state.report) return;
    const blob = new Blob([state.report], { type: "text/markdown;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = `rea-report-${state.job ? state.job.id : "run"}.md`;
    document.body.appendChild(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 2000);
  }

  function newAnalysis() {
    if (state.job && ACTIVE.has(state.job.status)) {
      setTab("live");
      return;
    }
    showError("");
    $("viewTitle").textContent = "New analysis";
    $("viewSub").textContent =
      "Point REA at a binary or application directory. The agent uses Ghidra through the local model endpoint.";
    setTab("setup");
    $("target").focus();
  }

  function bind() {
    $("jobForm").addEventListener("submit", startJob);
    $("newBtn").addEventListener("click", newAnalysis);
    $("cancelBtn").addEventListener("click", cancelJob);
    $("browse").addEventListener("click", () => pick("file"));
    $("browseDir").addEventListener("click", () => pick("directory"));
    $("refreshRuns").addEventListener("click", loadRuns);
    $("refreshModels").addEventListener("click", loadModels);
    $("saveKey").addEventListener("click", saveKey);
    $("clearKey").addEventListener("click", clearKey);
    $("refreshReport").addEventListener("click", loadReport);
    $("downloadReport").addEventListener("click", downloadReport);
    document.querySelectorAll(".tab-btn").forEach((button) => {
      button.addEventListener("click", () => setTab(button.dataset.tab));
    });
    document.querySelectorAll("#target, #focus").forEach((input) => {
      input.addEventListener("keydown", (event) => {
        if ((event.ctrlKey || event.metaKey) && event.key === "Enter") {
          $("jobForm").requestSubmit();
        }
      });
    });
  }

  async function boot() {
    $("model").value = defaultModel;
    bind();
    await Promise.all([loadHealth(), loadConfig(), loadModels(), loadRuns()]);
    setInterval(loadHealth, 20000);
    if ("serviceWorker" in navigator) {
      navigator.serviceWorker.register("/sw.js").catch(() => {});
    }
  }

  boot();
})();
