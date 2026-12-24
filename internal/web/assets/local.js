(function () {
  "use strict";
  var body = document.body;
  if (!body || !body.classList.contains("local-shell")) return;
  var token = decodeURIComponent(location.pathname.split("/")[2] || "");
  function endpoint(action) {
    return "/local/" + encodeURIComponent(token) + "/api/" + action;
  }
  function show(el, text, bad) {
    if (!el) return;
    el.textContent = text;
    el.dataset.kind = bad ? "error" : "ok";
  }
  async function post(action, payload) {
    var res = await fetch(endpoint(action), {
      method: "POST", cache: "no-store",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(payload)
    });
    var data = null;
    try { data = await res.json(); } catch (_) { data = null; }
    if (!res.ok) {
      throw new Error(data && typeof data.message === "string" ? data.message : "设置失败，请查看电脑终端输出");
    }
    return data;
  }

  var directoryForm = document.getElementById("directory-form");
  var directoryInput = document.getElementById("save-dir");
  var directoryMessage = document.getElementById("directory-message");
  if (directoryForm && directoryInput) {
    directoryForm.addEventListener("submit", async function (event) {
      event.preventDefault();
      var button = directoryForm.querySelector("button[type=submit]");
      if (button) button.disabled = true;
      show(directoryMessage, "正在校验目录可创建、可写…", false);
      try {
        var saved = await post("directory", { saveDir: directoryInput.value });
        var activeDir = saved && typeof saved.saveDir === "string" ? saved.saveDir : directoryInput.value;
        document.getElementById("current-directory").textContent = activeDir;
        document.getElementById("current-directory-live") && (document.getElementById("current-directory-live").textContent = activeDir);
        directoryInput.value = activeDir;
        show(directoryMessage, "保存目录已切换（只影响新上传）；已进行的上传继续使用原目录。", false);
        if (button) button.disabled = false;
      } catch (err) {
        show(directoryMessage, err.message || "保存目录设置失败", true);
        if (button) button.disabled = false;
      }
    });
    Array.from(document.querySelectorAll(".quick-dir")).forEach(function (button) {
      button.addEventListener("click", function () {
        directoryInput.value = button.dataset.dir || "";
        if (typeof directoryForm.requestSubmit === "function") directoryForm.requestSubmit();
        else directoryForm.dispatchEvent(new Event("submit", { cancelable: true }));
      });
    });
  }

  var modeForm = document.getElementById("mode-form");
  var modeMessage = document.getElementById("mode-message");
  if (modeForm) {
    modeForm.addEventListener("submit", async function (event) {
      event.preventDefault();
      var checked = modeForm.querySelector("input[name=mode]:checked");
      if (!checked) { show(modeMessage, "请选择一种传输模式", true); return; }
      var relay = document.getElementById("remote-relay");
      var ca = document.getElementById("remote-ca");
      var button = modeForm.querySelector("button[type=submit]");
      if (button) button.disabled = true;
      show(modeMessage, checked.value === "remote" ? "正在连接中继并校验加密配置…" : "正在切换到局域网直连…", false);
      try {
        var changed = await post("mode", {
          mode: checked.value,
          relayUrl: relay ? relay.value : "",
          caFile: ca ? ca.value : ""
        });
        if (changed && typeof changed.mode === "string") document.body.dataset.mode = changed.mode;
        show(modeMessage, "传输模式已切换；刷新页面可查看该模式的二维码和状态。", false);
        if (button) button.disabled = false;
      } catch (err) {
        show(modeMessage, err.message || "传输模式设置失败", true);
        if (button) button.disabled = false;
      }
    });
  }

  function byteCount(n) {
    n = Number(n) || 0;
    if (n < 1024) return n + " B";
    if (n < 1048576) return (n / 1024).toFixed(1) + " KiB";
    if (n < 1073741824) return (n / 1048576).toFixed(1) + " MiB";
    return (n / 1073741824).toFixed(2) + " GiB";
  }
  function sendStateText(it) {
    var st = String(it.state || "");
    var pct = 0;
    if (st === "packing") {
      pct = Math.max(0, Math.min(99, Number(it.archiveProgress) || 0));
      return (pct > 0 ? "打包中 " + pct + "%" : "正在压缩") + " · 临时 ZIP " + byteCount(it.archiveBytes);
    }
    if (st === "sending") {
      pct = it.size > 0 ? Math.floor(it.sent * 100 / it.size) : 0;
      return "发送中 " + pct + "% · " + byteCount(it.sent) + " / " + byteCount(it.size);
    }
    if (st === "verifying") return "已发完，手机校验并发布中…";
    if (st === "canceling") return "正在取消…";
    if (st === "waiting") return "等待手机重连后重发";
    if (st === "done") return "已完成并校验" + (it.savedName ? "：已保存 " + it.savedName : "");
    if (st === "failed") return "失败" + (it.errorCode ? " " + it.errorCode : "") + (it.errorMessage ? " · " + it.errorMessage : "");
    if (st === "canceled") return "已取消" + (it.errorMessage ? " · " + it.errorMessage : "");
    return it.kind === "folder" ? "排队等待压缩" : "排队中";
  }
  function sendStatePercent(it) {
    var st = String(it.state || "");
    if (st === "packing") return Math.max(0, Math.min(99, Number(it.archiveProgress) || 0));
    if (st === "sending") return it.size > 0 ? Math.floor(it.sent * 100 / it.size) : 0;
    if (st === "done" || st === "verifying") return 100;
    return 0;
  }
  function renderSendQueue(st) {
    var list = document.getElementById("local-send-queue-list");
    if (!list) return;
    var items = Array.isArray(st.sendQueue) ? st.sendQueue : [];
    while (list.firstChild) list.removeChild(list.firstChild);
    if (!items.length) {
      var empty = document.createElement("li");
      empty.className = "queue-empty";
      empty.textContent = "还没有发送任务。把文件或文件夹拖到上方，或使用“选择文件/选择文件夹”。";
      list.appendChild(empty);
      return;
    }
    items.forEach(function (it) {
      var li = document.createElement("li");
      var name = document.createElement("span");
      name.className = "queue-name";
      name.textContent = it.originalName && it.originalName !== it.name ? it.originalName + " → " + it.name : String(it.name || "未命名");
      li.appendChild(name);
      var state = document.createElement("span");
      state.className = "queue-state";
      state.dataset.state = String(it.state || "");
      state.textContent = sendStateText(it);
      li.appendChild(state);
      var bar = document.createElement("progress");
      bar.className = "queue-progress";
      bar.max = 100;
      bar.value = sendStatePercent(it);
      li.appendChild(bar);
      list.appendChild(li);
    });
  }
  function renderLocalImport(st) {
    var el = document.getElementById("local-import-status");
    if (!el) return;
    var imp = st.localImport;
    if (!imp) { el.textContent = ""; return; }
    var pct = Number(imp.percent) || 0;
    el.textContent = "正在打包：" + imp.name + " · " + (pct > 0 ? pct + "%" : "正在压缩") + " · 已上传 " + byteCount(imp.rawBytes) + (imp.totalBytes > 0 ? " / " + byteCount(imp.totalBytes) : "") + " · 临时 ZIP " + byteCount(imp.zipBytes);
  }

  // Integrated mode polls a token-free, loopback-only read-only snapshot.
  var uploadState = document.getElementById("upload-service-state");
  var sendDrop = document.getElementById("send-drop-zone");
  if (uploadState || sendDrop) {
    var phoneState = document.getElementById("phone-state");
    var sendState = document.getElementById("send-service-state");
    var currentDirectory = document.getElementById("current-directory-live");
    var refreshStatus = async function () {
      if (document.visibilityState !== "visible") return;
      try {
        var res = await fetch("/local/" + encodeURIComponent(token) + "/api/status", {cache: "no-store"});
        if (!res.ok) return;
        var st = await res.json();
        if (!st || st.integrated !== true) return;
        if (uploadState) uploadState.textContent = st.uploadReady ? "就绪" : "未就绪";
        if (sendState) sendState.textContent = st.sendReady ? "就绪" : "未就绪";
        if (phoneState) phoneState.textContent = st.connected ? String(st.device || "已连接") : "未连接";
        if (currentDirectory && typeof st.uploadDir === "string") currentDirectory.textContent = st.uploadDir;
        renderSendQueue(st);
        renderLocalImport(st);
      } catch (_) { /* keep the last successful state */ }
    };
    var statusTimer = null;
    var startStatusPolling = function () {
      if (document.visibilityState !== "visible" || statusTimer !== null) return;
      refreshStatus();
      statusTimer = setInterval(refreshStatus, 1000);
    };
    var stopStatusPolling = function () {
      if (statusTimer !== null) { clearInterval(statusTimer); statusTimer = null; }
    };
    document.addEventListener("visibilitychange", function () {
      if (document.visibilityState === "visible") startStatusPolling(); else stopStatusPolling();
    });
    startStatusPolling();
  }

  // Local page timing is reported only on loopback and with its token.
  window.addEventListener("load", function () {
    setTimeout(function () {
      try {
        var nav = performance.getEntriesByType("navigation")[0];
        if (!nav || !(nav.loadEventEnd > 0)) return;
        fetch("/local/" + encodeURIComponent(token) + "/api/perf", {
          method: "POST", cache: "no-store", headers: {"Content-Type": "application/json"},
          body: JSON.stringify({ ttfbMs: Math.max(0, nav.responseStart - nav.startTime),
            dclMs: Math.max(0, nav.domContentLoadedEventEnd - nav.startTime),
            loadMs: Math.max(0, nav.loadEventEnd - nav.startTime) })
        }).catch(function () {});
      } catch (_) {}
    }, 0);
  }, { once: true });

  // Local management page: files go straight to the PC send queue; folder
  // contents are sent one file at a time and zipped streaming by the Go server.
  (function initSendDrop() {
    var zone = document.getElementById("send-drop-zone");
    if (!zone) return;
    var fileButton = document.getElementById("send-pick-files");
    var folderButton = document.getElementById("send-pick-folder");
    var fileInput = document.getElementById("send-file-input");
    var folderInput = document.getElementById("send-folder-input");
    var cancelButton = document.getElementById("send-import-cancel");
    var statusEl = document.getElementById("send-drop-status");
    var busy = false;
    var userCanceled = false;
    var abortControl = null;
    var activeArchive = null;
    var fallback = " 可改用 PC 浮窗拖拽或“选择文件夹”。";
    function tell(text, bad) {
      if (!statusEl) return;
      statusEl.textContent = text;
      statusEl.dataset.kind = bad ? "error" : "ok";
    }
    function api(action) { return "/local/" + encodeURIComponent(token) + "/api/send/" + action; }
    async function errorMessage(res) {
      try { var j = await res.json(); if (j && j.message) return String(j.message); } catch (_) {}
      return "导入失败（HTTP " + res.status + "）" + fallback;
    }
    function checked(signal) { if (signal && signal.aborted) { var e = new Error("canceled"); e.name = "AbortError"; throw e; } }
    async function postJSON(action, payload, signal) {
      var res = await fetch(api(action), {
        method: "POST", cache: "no-store", signal: signal,
        headers: {"Content-Type": "application/json"},
        body: JSON.stringify(payload || {})
      });
      if (!res.ok) throw new Error(await errorMessage(res));
      return res.json();
    }
    async function cancelArchive(id) {
      if (!id) return;
      try {
        await fetch(api("archive/" + encodeURIComponent(id) + "/cancel"), {
          method: "POST", cache: "no-store", keepalive: true,
          headers: {"Content-Type": "application/json"}, body: "{}"
        });
      } catch (_) { /* the aborted request already discards its partial ZIP */ }
    }
    async function uploadRegular(file, signal) {
      var res = await fetch(api("file") + "?name=" + encodeURIComponent(file.name), {
        method: "POST", cache: "no-store", signal: signal,
        headers: {"Content-Type": "application/octet-stream"}, body: file
      });
      if (!res.ok) throw new Error(await errorMessage(res));
      tell("已加入发送队列：" + file.name, false);
    }
    function entryFile(entry) {
      return new Promise(function (resolve, reject) {
        if (!entry || typeof entry.file !== "function") { reject(new Error("当前浏览器不支持文件夹读取")); return; }
        entry.file(resolve, function (err) { reject(err || new Error("浏览器拒绝读取该文件")); });
      });
    }
    function readEntries(reader) {
      return new Promise(function (resolve, reject) {
        var all = [];
        function more() {
          reader.readEntries(function (batch) {
            if (!batch.length) { resolve(all); return; }
            all = all.concat(Array.prototype.slice.call(batch));
            more();
          }, function (err) { reject(err || new Error("浏览器拒绝读取文件夹内容")); });
        }
        more();
      });
    }
    async function collectFolder(root) {
      var files = [], dirs = [], total = 0;
      async function visit(entry, rel) {
        if (entry.isDirectory) {
          if (typeof entry.createReader !== "function") throw new Error("当前浏览器不支持文件夹读取");
          if (rel) dirs.push(rel);
          var children = await readEntries(entry.createReader());
          for (var i = 0; i < children.length; i++) {
            var child = children[i];
            await visit(child, rel ? rel + "/" + child.name : child.name);
          }
          return;
        }
        if (entry.isFile) {
          var f = await entryFile(entry);
          files.push({ path: rel || f.name, file: f });
          total += f.size;
          return;
        }
        throw new Error("无法读取拖入的条目");
      }
      await visit(root, "");
      return {files: files, dirs: dirs, totalBytes: total};
    }
    async function uploadFolder(name, tree, signal) {
      checked(signal);
      tell("正在准备打包：" + name, false);
      var begin = await postJSON("archive", {name: name, totalBytes: tree.totalBytes}, signal);
      activeArchive = begin.id;
      for (var d = 0; d < tree.dirs.length; d++) {
        checked(signal);
        await postJSON("archive/" + encodeURIComponent(activeArchive) + "/dir", {path: tree.dirs[d]}, signal);
      }
      for (var i = 0; i < tree.files.length; i++) {
        checked(signal);
        var it = tree.files[i];
        var res = await fetch(api("archive/" + encodeURIComponent(activeArchive) + "/file") + "?path=" + encodeURIComponent(it.path), {
          method: "POST", cache: "no-store", signal: signal,
          headers: {"Content-Type": "application/octet-stream"}, body: it.file
        });
        if (!res.ok) throw new Error(await errorMessage(res));
        tell("正在打包 " + name + "（" + (i + 1) + "/" + tree.files.length + " 个文件）…", false);
      }
      checked(signal);
      var done = await postJSON("archive/" + encodeURIComponent(activeArchive) + "/complete", {}, signal);
      activeArchive = null;
      tell("已加入发送队列：" + name + " → " + (done.zipName || (name + ".zip")) + "（手机保存 ZIP，不自动解压）", false);
    }
    async function runSequence(job) {
      if (busy) { tell("已有导入仍在进行，请等待完成或点“取消导入”。" + fallback, true); return; }
      busy = true; userCanceled = false; abortControl = new AbortController(); activeArchive = null;
      if (cancelButton) cancelButton.hidden = false;
      if (fileButton) fileButton.disabled = true;
      if (folderButton) folderButton.disabled = true;
      try {
        await job(abortControl.signal);
      } catch (err) {
        if (activeArchive) { await cancelArchive(activeArchive); activeArchive = null; }
        if (userCanceled || (err && err.name === "AbortError")) {
          tell("已取消导入，临时文件已清理。" + fallback, false);
        } else {
          tell("导入失败：" + ((err && err.message) || "未知错误") + fallback, true);
        }
      } finally {
        if (activeArchive) { await cancelArchive(activeArchive); activeArchive = null; }
        busy = false; abortControl = null;
        if (cancelButton) cancelButton.hidden = true;
        if (fileButton) fileButton.disabled = false;
        if (folderButton) folderButton.disabled = false;
      }
    }
    function filesFromInput(list) {
      var out = [];
      for (var i = 0; i < list.length; i++) out.push(list[i]);
      return out;
    }
    function treeFromFolderInput(files) {
      var dirSet = {};
      var out = {files: [], dirs: [], totalBytes: 0};
      var root = "";
      for (var i = 0; i < files.length; i++) {
        var f = files[i];
        var raw = String(f.webkitRelativePath || f.name).replace(/^\/+/, "");
        var slash = raw.indexOf("/");
        if (slash < 0) continue;
        if (!root) root = raw.slice(0, slash);
        var rel = raw.slice(slash + 1);
        if (!rel) continue;
        var parts = rel.split("/");
        for (var p = 1; p < parts.length; p++) dirSet[parts.slice(0, p).join("/")] = true;
        out.files.push({path: rel, file: f});
        out.totalBytes += f.size;
      }
      out.dirs = Object.keys(dirSet).sort();
      out.name = root;
      return out;
    }
    async function handleEntries(entries) {
      await runSequence(async function (signal) {
        for (var i = 0; i < entries.length; i++) {
          checked(signal);
          var entry = entries[i];
          if (entry.isFile) {
            var file = await entryFile(entry);
            await uploadRegular(file, signal);
          } else if (entry.isDirectory) {
            var tree = await collectFolder(entry);
            await uploadFolder(entry.name, tree, signal);
          }
        }
        if (entries.length) tell("拖入内容已全部加入发送队列。", false);
      });
    }
    async function handleDropFiles(files) {
      await runSequence(async function (signal) {
        for (var i = 0; i < files.length; i++) { checked(signal); await uploadRegular(files[i], signal); }
        if (files.length) tell("拖入的文件已加入发送队列。", false);
      });
    }
    if (fileButton && fileInput) {
      fileButton.addEventListener("click", function () { if (!busy) fileInput.click(); });
      fileInput.addEventListener("change", function () {
        var files = filesFromInput(fileInput.files || []); fileInput.value = "";
        if (files.length) handleDropFiles(files);
      });
    }
    if (folderButton && folderInput) {
      folderButton.addEventListener("click", function () { if (!busy) folderInput.click(); });
      folderInput.addEventListener("change", function () {
        var files = filesFromInput(folderInput.files || []); folderInput.value = "";
        if (!files.length) return;
        var tree = treeFromFolderInput(files);
        if (!tree.name || !tree.files.length) {
          tell("没有从选择中读取到文件夹内容。" + fallback, true); return;
        }
        runSequence(async function (signal) { await uploadFolder(tree.name, tree, signal); });
      });
    }
    if (cancelButton) {
      cancelButton.addEventListener("click", function () {
        if (!busy) return; userCanceled = true;
        tell("正在取消导入并清理临时文件…", false);
        if (abortControl) abortControl.abort();
      });
    }
    var dragDepth = 0;
    zone.addEventListener("dragenter", function (ev) { ev.preventDefault(); dragDepth++; zone.classList.add("drag-active"); });
    zone.addEventListener("dragover", function (ev) { ev.preventDefault(); if (ev.dataTransfer) ev.dataTransfer.dropEffect = "copy"; });
    zone.addEventListener("dragleave", function (ev) { ev.preventDefault(); dragDepth--; if (dragDepth <= 0) { dragDepth = 0; zone.classList.remove("drag-active"); } });
    zone.addEventListener("drop", function (ev) {
      ev.preventDefault(); dragDepth = 0; zone.classList.remove("drag-active");
      var dt = ev.dataTransfer; if (!dt) return;
      var entries = [];
      if (dt.items && dt.items.length) {
        for (var i = 0; i < dt.items.length; i++) {
          var item = dt.items[i];
          if (item.kind !== "file") continue;
          if (typeof item.webkitGetAsEntry !== "function") {
            tell("当前浏览器不支持读取拖入的文件夹，请用 PC 浮窗拖拽或“选择文件夹”。" + fallback, true);
            return;
          }
          var entry = item.webkitGetAsEntry();
          if (entry) entries.push(entry);
        }
      }
      if (entries.length) { handleEntries(entries); return; }
      var files = dt.files ? filesFromInput(dt.files) : [];
      if (files.length) handleDropFiles(files);
      else tell("没有读取到可发送的文件。" + fallback, true);
    });
  })();
})();
