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

  // Integrated mode polls a token-free, loopback-only read-only snapshot.
  var uploadState = document.getElementById("upload-service-state");
  if (uploadState) {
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
        uploadState.textContent = st.uploadReady ? "就绪" : "未就绪";
        if (sendState) sendState.textContent = st.sendReady ? "就绪" : "未就绪";
        if (phoneState) phoneState.textContent = st.connected ? String(st.device || "已连接") : "未连接";
        if (currentDirectory && typeof st.uploadDir === "string") currentDirectory.textContent = st.uploadDir;
      } catch (_) { /* keep the last successful state */ }
    };
    refreshStatus();
    setInterval(refreshStatus, 1000);
    document.addEventListener("visibilitychange", refreshStatus);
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
})();
