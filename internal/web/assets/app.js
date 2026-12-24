(function () {
  "use strict";

  const body = document.body;
  const fileInput = document.getElementById("file-input");
  const list = document.getElementById("file-list");
  const doneSummary = document.getElementById("done-summary");
  if (!body || !fileInput || !list) return;
  const chunkSize = Number(body.dataset.chunkSize);
  const maxBytes = Number(body.dataset.maxBytes);
  const remoteTransport = window.VapraRemoteTransport || null;
  const pathParts = location.pathname.split("/");
  const token = remoteTransport ? String(remoteTransport.token || "") : decodeURIComponent(pathParts[2] || "");
  const apiBase = remoteTransport ? "/remote/api/uploads" : "/u/" + encodeURIComponent(token) + "/api/uploads";
  const retryDelays = [350, 900];

  function requestFetch(path, options) {
    if (remoteTransport) return remoteTransport.fetch(path, options);
    return fetch(path, options);
  }

  const K = new Uint32Array([
    0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
    0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
    0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
    0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
    0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
    0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
    0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
    0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2
  ]);

  function rotr(x, n) {
    return ((x >>> n) | (x << (32 - n))) >>> 0;
  }

  class Sha256 {
    constructor() {
      this.h = new Uint32Array([
        0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a,
        0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19
      ]);
      this.block = new Uint8Array(64);
      this.blockLen = 0;
      this.bytes = 0;
      this.finished = false;
      this.cache = null;
      this.w = new Uint32Array(64);
    }

    update(input) {
      if (this.finished) throw new Error("SHA-256 hasher is already finished");
      let data;
      if (input instanceof Uint8Array) {
        data = input;
      } else if (input instanceof ArrayBuffer) {
        data = new Uint8Array(input);
      } else {
        throw new TypeError("SHA-256 input must be bytes");
      }
      this.bytes += data.byteLength;
      this._write(data);
      return this;
    }

    _write(data) {
      let off = 0;
      if (this.blockLen > 0) {
        const take = Math.min(64 - this.blockLen, data.length);
        this.block.set(data.subarray(0, take), this.blockLen);
        this.blockLen += take;
        off += take;
        if (this.blockLen === 64) {
          this._compress(this.block, 0);
          this.blockLen = 0;
        }
      }
      while (off + 64 <= data.length) {
        this._compress(data, off);
        off += 64;
      }
      if (off < data.length) {
        this.block.set(data.subarray(off), 0);
        this.blockLen = data.length - off;
        if (this.blockLen === 64) {
          this._compress(this.block, 0);
          this.blockLen = 0;
        }
      }
    }

    _compress(data, off) {
      const w = this.w;
      for (let i = 0; i < 16; i++) {
        const j = off + i * 4;
        w[i] = ((data[j] << 24) | (data[j + 1] << 16) | (data[j + 2] << 8) | data[j + 3]) >>> 0;
      }
      for (let i = 16; i < 64; i++) {
        const x = w[i - 15];
        const y = w[i - 2];
        const s0 = (rotr(x, 7) ^ rotr(x, 18) ^ (x >>> 3)) >>> 0;
        const s1 = (rotr(y, 17) ^ rotr(y, 19) ^ (y >>> 10)) >>> 0;
        w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0;
      }
      let a = this.h[0], b = this.h[1], c = this.h[2], d = this.h[3];
      let e = this.h[4], f = this.h[5], g = this.h[6], h = this.h[7];
      for (let i = 0; i < 64; i++) {
        const S1 = (rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)) >>> 0;
        const ch = ((e & f) ^ ((~e) & g)) >>> 0;
        const temp1 = (h + S1 + ch + K[i] + w[i]) >>> 0;
        const S0 = (rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)) >>> 0;
        const maj = ((a & b) ^ (a & c) ^ (b & c)) >>> 0;
        const temp2 = (S0 + maj) >>> 0;
        h = g; g = f; f = e; e = (d + temp1) >>> 0;
        d = c; c = b; b = a; a = (temp1 + temp2) >>> 0;
      }
      this.h[0] = (this.h[0] + a) >>> 0;
      this.h[1] = (this.h[1] + b) >>> 0;
      this.h[2] = (this.h[2] + c) >>> 0;
      this.h[3] = (this.h[3] + d) >>> 0;
      this.h[4] = (this.h[4] + e) >>> 0;
      this.h[5] = (this.h[5] + f) >>> 0;
      this.h[6] = (this.h[6] + g) >>> 0;
      this.h[7] = (this.h[7] + h) >>> 0;
    }

    hex() {
      if (this.cache !== null) return this.cache;
      if (this.finished) throw new Error("SHA-256 state is unavailable");
      const bits = BigInt(this.bytes) * 8n;
      const padLen = this.blockLen < 56 ? 56 - this.blockLen : 120 - this.blockLen;
      const tail = new Uint8Array(padLen + 8);
      tail[0] = 0x80;
      for (let i = 0; i < 8; i++) {
        tail[tail.length - 1 - i] = Number((bits >> BigInt(8 * i)) & 0xffn);
      }
      this._write(tail);
      this.finished = true;
      let out = "";
      for (let i = 0; i < 8; i++) out += this.h[i].toString(16).padStart(8, "0");
      this.cache = out;
      return out;
    }
  }

  class UploadFailure extends Error {
    constructor(code, message, resumable, details) {
      super(message || code);
      this.name = "UploadFailure";
      this.code = code;
      this.resumable = !!resumable;
      this.details = details || {};
    }
  }

  function sleep(ms) {
    return new Promise(function (resolve) { setTimeout(resolve, ms); });
  }

  function formatBytes(n) {
    if (n < 1024) return n + " B";
    if (n < 1024 * 1024) return (n / 1024).toFixed(n < 10240 ? 1 : 0) + " KiB";
    if (n < 1024 * 1024 * 1024) return (n / (1024 * 1024)).toFixed(n < 10485760 ? 1 : 0) + " MiB";
    return (n / (1024 * 1024 * 1024)).toFixed(2) + " GiB";
  }

  async function failureFromResponse(res) {
    let payload = null;
    try { payload = await res.json(); } catch (_) { /* non-JSON transport/proxy error */ }
    const code = payload && typeof payload.error === "string" ? payload.error : "HTTP_" + res.status;
    const message = payload && typeof payload.message === "string" ? payload.message : "服务器返回错误";
    return new UploadFailure(code, message, false, payload && payload.details ? payload.details : {});
  }

  async function effectiveResponse(res) {
    if (res.ok) return res;
    throw await failureFromResponse(res);
  }

  async function fetchWithRetry(factory) {
    for (let attempt = 0; ; attempt++) {
      try {
        const res = await factory();
        if (res.status >= 500 && res.status <= 599 && res.status !== 507 && attempt < retryDelays.length) {
          await sleep(retryDelays[attempt]);
          continue;
        }
        return res;
      } catch (err) {
        if (err instanceof UploadFailure) throw err;
        if (attempt < retryDelays.length) {
          await sleep(retryDelays[attempt]);
          continue;
        }
        throw new UploadFailure("NETWORK_ERROR", "网络中断，请点击重试。", true);
      }
    }
  }

  async function apiJSON(path, options) {
    const opts = Object.assign({ cache: "no-store" }, options || {});
    const res = await fetchWithRetry(function () { return requestFetch(path, opts); });
    await effectiveResponse(res);
    try {
      return await res.json();
    } catch (_) {
      throw new UploadFailure("BAD_RESPONSE", "服务器返回了无法识别的内容", false);
    }
  }

  let pumping = false;
  const items = [];
  let nextLocalId = 1;

  function setStatus(item, text) {
    item.refs.status.textContent = text;
  }

  function setItemState(item, state, text) {
    item.state = state;
    item.element.dataset.state = state;
    setStatus(item, text || "");
    item.refs.retry.hidden = state !== "failed";
    if (state !== "failed") item.refs.retry.disabled = false;
    updateSummary();
  }

  function renderProgress(item) {
    let pct = 0;
    if (item.state === "done") {
      pct = 100;
    } else if (item.size === 0) {
      pct = item.state === "done" ? 100 : 0;
    } else {
      const acknowledged = Math.min(item.size, Math.max(0, item.nextChunk) * (item.chunkSize || chunkSize));
      pct = Math.floor((acknowledged / item.size) * 100);
    }
    item.refs.progress.value = pct;
    item.refs.progress.textContent = pct + "%";
    item.refs.progressText.textContent = pct + "%";
  }

  // Progress is sampled once per animation frame. State changes such as done,
  // failed, retry, zero-byte and completed still use the immediate renderer.
  let progressFrame = 0;
  const pendingProgress = new Set();
  function scheduleProgress(item) {
    pendingProgress.add(item);
    if (progressFrame) return;
    progressFrame = requestAnimationFrame(function () {
      progressFrame = 0;
      pendingProgress.forEach(renderProgress);
      pendingProgress.clear();
    });
  }
  function updateProgress(item) {
    pendingProgress.delete(item);
    renderProgress(item);
  }

  function markFailed(item, err) {
    const failure = err instanceof UploadFailure
      ? err
      : new UploadFailure("INTERNAL_ERROR", "上传失败，请重试", false);
    item.errorCode = failure.code;
    item.errorMessage = failure.message;
    item.autoResumable = failure.resumable;
    item.element.dataset.error = failure.code;
    setItemState(item, "failed", "上传失败：" + failure.code + " · " + failure.message);
    item.refs.retry.disabled = false;
    updateSummary();
  }

  function clearFailure(item) {
    item.errorCode = null;
    item.errorMessage = "";
    item.autoResumable = false;
    delete item.element.dataset.error;
  }

  function updateSummary() {
    const allDone = items.length > 0 && items.every(function (i) { return i.state === "done"; });
    doneSummary.hidden = !allDone;
    doneSummary.textContent = allDone ? "全部 " + items.length + " 个文件上传完成" : "";
  }

  function makeItem(file) {
    const li = document.createElement("li");
    li.className = "file-item";
    li.dataset.state = "queued";
    const top = document.createElement("div");
    top.className = "file-top";
    const nameEl = document.createElement("p");
    nameEl.className = "file-name";
    nameEl.textContent = file.name;
    const sizeEl = document.createElement("span");
    sizeEl.className = "file-size";
    sizeEl.textContent = formatBytes(file.size);
    top.appendChild(nameEl);
    top.appendChild(sizeEl);
    const row = document.createElement("div");
    row.className = "progress-row";
    const progress = document.createElement("progress");
    progress.className = "file-progress";
    progress.max = 100;
    progress.value = 0;
    progress.setAttribute("aria-label", "上传进度");
    const progressText = document.createElement("span");
    progressText.className = "progress-text";
    progressText.textContent = "0%";
    row.appendChild(progress);
    row.appendChild(progressText);
    const status = document.createElement("p");
    status.className = "status-line";
    status.setAttribute("role", "status");
    status.textContent = "等待上传";
    const retry = document.createElement("button");
    retry.className = "retry-button";
    retry.type = "button";
    retry.textContent = "重试";
    retry.hidden = true;
    const receipt = document.createElement("div");
    receipt.className = "receipt";
    receipt.hidden = true;
    const label = document.createElement("span");
    label.className = "receipt-label";
    label.textContent = "保存位置";
    const savedPath = document.createElement("p");
    savedPath.className = "saved-path";
    const digestState = document.createElement("p");
    digestState.className = "digest-state";
    digestState.textContent = "SHA-256 校验一致";
    const digestValue = document.createElement("code");
    digestValue.className = "digest-value";
    digestState.appendChild(digestValue);
    receipt.appendChild(label);
    receipt.appendChild(savedPath);
    receipt.appendChild(digestState);
    li.appendChild(top);
    li.appendChild(row);
    li.appendChild(status);
    li.appendChild(retry);
    li.appendChild(receipt);
    list.appendChild(li);

    const item = {
      localId: nextLocalId++,
      file: file,
      name: file.name,
      size: file.size,
      element: li,
      refs: {
        name: nameEl, progress: progress, progressText: progressText, status: status,
        retry: retry, receipt: receipt, savedPath: savedPath, digestValue: digestValue
      },
      state: "queued", uploadId: null, chunkSize: chunkSize, totalChunks: 0, nextChunk: 0,
      hasher: new Sha256(), digestIncluded: new Set(), digestHex: null, serverReceived: new Set(),
      forceFull: false, checksumResets: 0, errorCode: null, errorMessage: "", autoResumable: false,
      receipt: null
    };
    retry.addEventListener("click", function () {
      if (item.state !== "failed") return;
      clearFailure(item);
      setItemState(item, "queued", "等待重试…");
      updateProgress(item);
      schedule();
    });
    return item;
  }

  function resetDigest(item) {
    item.hasher = new Sha256();
    item.digestIncluded = new Set();
    item.digestHex = null;
    item.nextChunk = 0;
    item.serverReceived = new Set();
    updateProgress(item);
  }

  function finishFromReceipt(item, rc) {
    if (!rc || typeof rc.sha256 !== "string" || typeof rc.path !== "string") {
      throw new UploadFailure("BAD_RESPONSE", "完成回执格式无效", false);
    }
    if (item.digestIncluded.size !== item.totalChunks) {
      throw new UploadFailure("LOCAL_DIGEST_INCOMPLETE", "本地摘要尚未覆盖所有分片", false);
    }
    if (item.digestHex === null) item.digestHex = item.hasher.hex();
    if (item.digestHex !== rc.sha256) {
      throw new UploadFailure("CHECKSUM_MISMATCH", "本地摘要与服务端不一致，请重试", true);
    }
    item.receipt = rc;
    item.nextChunk = item.totalChunks;
    item.refs.savedPath.textContent = rc.path;
    item.refs.digestValue.textContent = rc.sha256;
    item.refs.receipt.hidden = false;
    setItemState(item, "done", "上传完成");
    updateProgress(item);
  }

  async function readChunk(item, index) {
    const start = index * item.chunkSize;
    const end = Math.min(item.size, start + item.chunkSize);
    try {
      return await item.file.slice(start, end).arrayBuffer();
    } catch (_) {
      throw new UploadFailure("LOCAL_READ_ERROR", "无法读取本地文件，请重试", false);
    }
  }

  async function putChunk(item, index) {
    const url = apiBase + "/" + encodeURIComponent(item.uploadId) + "/chunks/" + index;
    for (let attempt = 0; ; attempt++) {
      // Every attempt reads bytes anew. Only the first read of an index updates the digest.
      const buffer = await readChunk(item, index);
      if (!item.digestIncluded.has(index)) {
        item.hasher.update(new Uint8Array(buffer));
        item.digestIncluded.add(index);
      }
      let res;
      try {
        res = await requestFetch(url, { method: "PUT", body: buffer, cache: "no-store" });
      } catch (_) {
        if (attempt < retryDelays.length) {
          await sleep(retryDelays[attempt]);
          continue;
        }
        throw new UploadFailure("NETWORK_ERROR", "网络中断，请点击重试。", true);
      }
      if (res.ok) return;
      if (res.status >= 500 && res.status <= 599 && res.status !== 507 && attempt < retryDelays.length) {
        await sleep(retryDelays[attempt]);
        continue;
      }
      await effectiveResponse(res);
    }
  }

  async function initialize(item) {
    const payload = JSON.stringify({ name: item.name, size: item.size });
    const data = await apiJSON(apiBase, {
      method: "POST", headers: { "Content-Type": "application/json" }, body: payload
    });
    if (!data || typeof data.uploadId !== "string" || !Number.isInteger(data.totalChunks) || data.totalChunks < 0) {
      throw new UploadFailure("BAD_RESPONSE", "初始化响应格式无效", false);
    }
    if (!Number.isSafeInteger(data.chunkSize) || data.chunkSize <= 0) {
      throw new UploadFailure("BAD_RESPONSE", "服务器分片参数无效", false);
    }
    if (data.totalChunks !== Math.ceil(item.size / data.chunkSize)) {
      throw new UploadFailure("BAD_RESPONSE", "服务器分片数量不一致", false);
    }
    item.uploadId = data.uploadId;
    // The initialization response is authoritative; it may negotiate a larger
    // LAN chunk size than the page default. Remote mode stays at its 4 MiB.
    item.chunkSize = data.chunkSize;
    item.totalChunks = data.totalChunks;
    if (typeof data.name === "string" && data.name.length > 0) {
      item.name = data.name;
      item.refs.name.textContent = data.name;
    }
    resetDigest(item);
    item.forceFull = false;
  }

  async function handleStatusCompleted(item, st) {
    if (item.forceFull) return false;
    if (item.digestIncluded.size !== item.totalChunks) {
      // A lost complete response occurs only after every index was hashed. If memory was lost,
      // no local file handle state is promised; refuse to pretend verification.
      throw new UploadFailure("LOCAL_DIGEST_INCOMPLETE", "本地摘要信息不完整，请重新上传", false);
    }
    finishFromReceipt(item, st.receipt);
    return true;
  }

  async function processOnce(item) {
    setItemState(item, "preparing", "正在准备上传…");
    if (item.size > maxBytes) {
      throw new UploadFailure("FILE_TOO_LARGE", "文件超过允许的大小", false);
    }
    if (!item.uploadId) await initialize(item);
    const st = await apiJSON(apiBase + "/" + encodeURIComponent(item.uploadId), { method: "GET" });
    // st.chunkSize is checked below against the session value set by initialize.
    if (!st || st.uploadId !== item.uploadId) throw new UploadFailure("BAD_RESPONSE", "状态响应格式无效", false);
    if (st.state === "completed" && st.receipt) {
      if (await handleStatusCompleted(item, st)) return;
    }
    if (st.totalChunks !== item.totalChunks || (typeof st.chunkSize === "number" && st.chunkSize !== item.chunkSize)) throw new UploadFailure("BAD_RESPONSE", "服务器分片参数不一致", false);

    if (!item.forceFull) {
      const received = new Set(Array.isArray(st.received) ? st.received : []);
      let prefix = 0;
      while (received.has(prefix)) prefix++;
      for (const idx of received) {
        if (idx >= prefix) {
          // This client only uploads ascending, so a non-prefix state cannot be resumed safely.
          // Discard the session and start again rather than reusing ambiguous server state.
          item.uploadId = null;
          resetDigest(item);
          await initialize(item);
          return processOnce(item);
        }
      }
      item.nextChunk = prefix;
      item.serverReceived = new Set();
      for (let i = 0; i < prefix; i++) {
        item.serverReceived.add(i);
        if (!item.digestIncluded.has(i)) {
          const buffer = await readChunk(item, i);
          item.hasher.update(new Uint8Array(buffer));
          item.digestIncluded.add(i);
        }
      }
      updateProgress(item);
    } else {
      item.nextChunk = 0;
      item.serverReceived = new Set();
    }
    item.forceFull = false;

    for (let i = item.nextChunk; i < item.totalChunks; i++) {
      setItemState(item, "uploading", "正在上传第 " + (i + 1) + " / " + item.totalChunks + " 片…");
      await putChunk(item, i);
      item.serverReceived.add(i);
      item.nextChunk = i + 1;
      scheduleProgress(item);
    }
    updateProgress(item);
    if (item.digestIncluded.size !== item.totalChunks) {
      throw new UploadFailure("LOCAL_DIGEST_INCOMPLETE", "本地摘要尚未覆盖所有分片", false);
    }
    item.digestHex = item.hasher.hex();
    setItemState(item, "verifying", "正在合并并计算 SHA-256…");
    const rc = await apiJSON(
      apiBase + "/" + encodeURIComponent(item.uploadId) + "/complete",
      { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ sha256: item.digestHex }) }
    );
    finishFromReceipt(item, rc);
  }

  async function processItem(item) {
    let checksumAttempts = 0;
    for (;;) {
      try {
        await processOnce(item);
        return;
      } catch (err) {
        const failure = err instanceof UploadFailure ? err : new UploadFailure("INTERNAL_ERROR", "上传失败，请重试", false);
        if (failure.code === "CHECKSUM_MISMATCH") {
          // Never keep a digest that includes bytes the server judged different. Re-upload all
          // indexes from zero in ascending order with a fresh digest and fresh included set.
          resetDigest(item);
          item.forceFull = true;
          item.checksumResets += 1;
          if (checksumAttempts < 1) {
            checksumAttempts += 1;
            continue;
          }
        }
        if (failure.code === "CHECKSUM_CONFLICT") {
          item.uploadId = null;
          resetDigest(item);
          item.forceFull = false;
        }
        throw failure;
      }
    }
  }

  function schedule() {
    if (pumping) return;
    pumping = true;
    Promise.resolve().then(async function () {
      try {
        for (;;) {
          const item = items.find(function (i) { return i.state === "queued"; });
          if (!item) break;
          try {
            await processItem(item);
          } catch (err) {
            markFailed(item, err);
          }
        }
      } finally {
        pumping = false;
        if (items.some(function (i) { return i.state === "queued"; })) schedule();
      }
    });
  }

  fileInput.addEventListener("change", function () {
    const chosen = Array.from(fileInput.files || []);
    fileInput.value = "";
    if (chosen.length === 0) return;
    for (const file of chosen) {
      const item = makeItem(file);
      items.push(item);
      updateProgress(item);
    }
    updateSummary();
    schedule();
  });

  function resumeNetworkFailures() {
    let woke = false;
    for (const item of items) {
      if (item.state === "failed" && item.autoResumable) {
        clearFailure(item);
        setItemState(item, "queued", "网络恢复，准备续传…");
        woke = true;
      }
    }
    if (woke) schedule();
  }

  window.addEventListener("online", resumeNetworkFailures);
  document.addEventListener("visibilitychange", function () {
    if (document.visibilityState === "visible") resumeNetworkFailures();
  });


  // One bounded, token-authenticated same-origin report after load. The
  // payload is numeric only; server logs use the redacted route template.
  function reportPagePerf() {
    if (remoteTransport) return;
    try {
      const nav = performance.getEntriesByType("navigation")[0];
      if (!nav || !(nav.loadEventEnd > 0)) return;
      const payload = JSON.stringify({
        ttfbMs: Math.max(0, nav.responseStart - nav.startTime),
        dclMs: Math.max(0, nav.domContentLoadedEventEnd - nav.startTime),
        loadMs: Math.max(0, nav.loadEventEnd - nav.startTime)
      });
      fetch("/u/" + encodeURIComponent(token) + "/api/perf", {
        method: "POST", cache: "no-store", headers: { "Content-Type": "application/json" },
        body: payload
      }).catch(function () {});
    } catch (_) { /* timing stays optional */ }
  }
  if (document.readyState === "complete") setTimeout(reportPagePerf, 0);
  else window.addEventListener("load", function () { setTimeout(reportPagePerf, 0); }, { once: true });

  // Read-only test/inspection hook; no user-visible controls depend on it.
  window.VapraLan = {
    version: 1,
    Sha256: Sha256,
    getItems: function () {
      return items.map(function (i) {
        return {
          name: i.name, size: i.size, state: i.state, uploadId: i.uploadId,
          totalChunks: i.totalChunks, chunkSize: i.chunkSize, nextChunk: i.nextChunk,
          digestIncluded: Array.from(i.digestIncluded).sort(function (a, b) { return a - b; }),
          digestHex: i.digestHex, receipt: i.receipt, errorCode: i.errorCode,
          autoResumable: i.autoResumable, checksumResets: i.checksumResets
        };
      });
    }
  };
})();
