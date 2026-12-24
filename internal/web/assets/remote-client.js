(function () {
  "use strict";
  var body = document.body;
  if (!body) return;
  var enc = new TextEncoder();
  var dec = new TextDecoder();
  var READY = "vapralan-relay-ready-v1";
  var MAGIC = [0x56, 0x50, 0x52, 0x31];
  var ROLE_AGENT = 1;
  var ROLE_PHONE = 2;
  var HS_LABEL = "vapralan-remote-handshake-v1";
  var INFO = "vapralan-remote-session-v1";
  var RECORD_AAD = "vapralan-remote-record-v1";
  var ROOM_LABEL = "vapralan-remote-room-v1\u0000";
  var statusEl = document.getElementById("remote-status");

  function setStatus(text, kind) {
    if (!statusEl) return;
    statusEl.textContent = text;
    statusEl.dataset.kind = kind || "";
  }

  var params = new URLSearchParams(location.search);
  var maxBytes = Number(params.get("max"));
  var chunkSize = Number(params.get("chunk"));
  if (!Number.isSafeInteger(maxBytes) || maxBytes <= 0 || maxBytes > 9007199254740991) maxBytes = 16 * 1024 * 1024 * 1024;
  if (!Number.isSafeInteger(chunkSize) || chunkSize <= 0) chunkSize = 4 * 1024 * 1024;
  body.dataset.chunkSize = String(chunkSize);
  body.dataset.maxBytes = String(maxBytes);

  var token = "";
  try { token = new URLSearchParams(location.hash.slice(1)).get("token") || ""; } catch (_) { token = ""; }
  var roomHex = (location.pathname.split("/").filter(Boolean)[1] || "");
  var configError = "";
  if (!token) configError = "缺少本次上传凭据，请重新扫描电脑上的二维码。";
  else if (!/^[0-9a-f]{64}$/.test(roomHex)) configError = "远程链接无效，请重新扫描电脑上的二维码。";
  else if (location.protocol !== "https:") configError = "远程模式只接受 HTTPS/WSS，已拒绝不加密连接。";
  else if (!window.crypto || !window.crypto.subtle) configError = "当前浏览器不支持远程模式所需的加密能力，请使用最新版 Chrome 或系统浏览器。";
  else if (!window.WebSocket) configError = "当前浏览器不支持 WebSocket。";

  var fatalError = configError;
  var active = null;
  var waiters = [];
  var queue = Promise.resolve();
  var hmacKeyPromise = null;
  if (!configError) {
    hmacKeyPromise = crypto.subtle.importKey("raw", enc.encode(token), { name: "HMAC", hash: "SHA-256" }, false, ["sign", "verify"]);
  }

  function concat(parts) {
    var total = 0;
    for (var i = 0; i < parts.length; i++) total += parts[i].length;
    var out = new Uint8Array(total), off = 0;
    for (var j = 0; j < parts.length; j++) { out.set(parts[j], off); off += parts[j].length; }
    return out;
  }
  function hexOf(bytes) {
    var s = "";
    for (var i = 0; i < bytes.length; i++) s += bytes[i].toString(16).padStart(2, "0");
    return s;
  }
  function hexToBytes(hex) {
    var out = new Uint8Array(hex.length / 2);
    for (var i = 0; i < out.length; i++) out[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
    return out;
  }
  async function sha256(bytes) { return new Uint8Array(await crypto.subtle.digest("SHA-256", bytes)); }
  function sleep(ms) { return new Promise(function (resolve) { setTimeout(resolve, ms); }); }
  function rejectWaiters(err) {
    var w = waiters; waiters = [];
    for (var i = 0; i < w.length; i++) w[i].reject(err);
  }
  function resolveWaiters(session) {
    var w = waiters; waiters = [];
    for (var i = 0; i < w.length; i++) w[i].resolve(session);
  }
  function waitForActive() {
    if (active) return Promise.resolve(active);
    if (fatalError) return Promise.reject(new Error(fatalError));
    return new Promise(function (resolve, reject) { waiters.push({ resolve: resolve, reject: reject }); });
  }
  function rejectPending(session, err) {
    session.pending.forEach(function (w) { w.reject(err); });
    session.pending.clear();
  }
  function makeResponse(status, payload) {
    return {
      ok: status >= 200 && status < 300, status: status,
      json: function () { return Promise.resolve(payload); },
      text: function () { return Promise.resolve(typeof payload === "string" ? payload : JSON.stringify(payload)); }
    };
  }

  function openConnection() {
    return new Promise(function (resolve, reject) {
      var settle = { resolve: resolve, reject: reject };
      var wsUrl = location.origin.replace(/^http/, "ws") + "/remote-ws?room=" + encodeURIComponent(roomHex);
      var ws;
      try { ws = new WebSocket(wsUrl); } catch (err) { reject(err); return; }
      ws.binaryType = "arraybuffer";
      var session = {
        ws: ws, pending: new Map(), nextID: 1, sendSeq: 0n, recvSeq: 0n, sendKey: null, recvKey: null,
        localPrivateKey: null, localHandshake: null, closed: null, phase: "wait-ready", resolved: false
      };
      var resolveClosed;
      session.closed = new Promise(function (r) { resolveClosed = r; });
      var closedOnce = false;
      var incoming = Promise.resolve();
      function finishClosed() {
        if (closedOnce) return;
        closedOnce = true;
        session.phase = "closed";
        rejectPending(session, new Error("远程连接中断"));
        if (!session.resolved) { session.resolved = true; reject(new Error("远程连接已关闭")); }
        resolveClosed();
      }
      ws.onclose = finishClosed;
      ws.onerror = function () {};
      ws.onopen = function () { setStatus("已连接中继，等待电脑确认…", "wait"); };
      ws.onmessage = function (ev) {
        incoming = incoming.then(function () { return onMessage(ev); }).catch(function () {
          try { ws.close(); } catch (_) { /* no-op */ }
          finishClosed();
        });
      };
      async function startHandshake() {
        var pair = await crypto.subtle.generateKey({ name: "ECDH", namedCurve: "P-256" }, true, ["deriveBits"]);
        var pub = new Uint8Array(await crypto.subtle.exportKey("raw", pair.publicKey));
        if (pub.length !== 65) throw new Error("浏览器生成的 ECDH 公钥长度异常");
        var nonce = new Uint8Array(32); crypto.getRandomValues(nonce);
        var room = hexToBytes(roomHex);
        var msg = new Uint8Array(166);
        msg.set(MAGIC, 0); msg[4] = ROLE_PHONE; msg.set(room, 5); msg.set(pub, 37); msg.set(nonce, 102);
        var hmacKey = await hmacKeyPromise;
        var signed = concat([enc.encode(HS_LABEL), new Uint8Array([ROLE_PHONE]), room, pub, nonce]);
        msg.set(new Uint8Array(await crypto.subtle.sign("HMAC", hmacKey, signed)), 134);
        session.localPrivateKey = pair.privateKey; session.localHandshake = msg;
        ws.send(msg); session.phase = "handshake-wait";
      }
      async function finishHandshake(data) {
        var peer = new Uint8Array(data), room = hexToBytes(roomHex);
        if (peer.length !== 166) throw new Error("远程握手长度无效");
        for (var i = 0; i < 4; i++) if (peer[i] !== MAGIC[i]) throw new Error("远程握手版本无效");
        if (peer[4] !== ROLE_AGENT) throw new Error("远程握手角色无效");
        for (var j = 0; j < 32; j++) if (peer[5 + j] !== room[j]) throw new Error("远程握手房间不匹配");
        var peerPub = peer.slice(37, 102), peerNonce = peer.slice(102, 134), peerTag = peer.slice(134, 166);
        var signed = concat([enc.encode(HS_LABEL), new Uint8Array([ROLE_AGENT]), room, peerPub, peerNonce]);
        var hmacKey = await hmacKeyPromise;
        if (!(await crypto.subtle.verify("HMAC", hmacKey, peerTag, signed))) throw new Error("远程握手认证失败，上传凭据可能无效");
        var peerKey = await crypto.subtle.importKey("raw", peerPub, { name: "ECDH", namedCurve: "P-256" }, false, []);
        var shared = new Uint8Array(await crypto.subtle.deriveBits({ name: "ECDH", public: peerKey }, session.localPrivateKey, 256));
        var salt = await sha256(concat([peer, session.localHandshake]));
        var hkdfKey = await crypto.subtle.importKey("raw", shared, "HKDF", false, ["deriveBits"]);
        var material = new Uint8Array(await crypto.subtle.deriveBits(
          { name: "HKDF", hash: "SHA-256", salt: salt, info: enc.encode(INFO) }, hkdfKey, 512
        ));
        session.recvKey = await crypto.subtle.importKey("raw", material.slice(0, 32), { name: "AES-GCM" }, false, ["decrypt"]);
        session.sendKey = await crypto.subtle.importKey("raw", material.slice(32, 64), { name: "AES-GCM" }, false, ["encrypt"]);
        session.sendSeq = 0n; session.recvSeq = 0n; session.phase = "secure";
        session.resolved = true;
        setStatus("已连接 · 端到端加密", "ok");
        settle.resolve(session);
      }
      async function decryptRecord(data) {
        var bytes = new Uint8Array(data);
        if (bytes.length < 24) throw new Error("远程加密记录长度无效");
        var seq = new DataView(bytes.buffer, bytes.byteOffset, 8).getBigUint64(0, false);
        if (seq !== session.recvSeq) throw new Error("远程记录序号无效或连接被重放");
        var nonce = new Uint8Array(12);
        new DataView(nonce.buffer).setBigUint64(4, seq, false);
        var plainBuf = await crypto.subtle.decrypt(
          { name: "AES-GCM", iv: nonce, additionalData: enc.encode(RECORD_AAD), tagLength: 128 },
          session.recvKey, bytes.subarray(8)
        );
        session.recvSeq += 1n;
        return new Uint8Array(plainBuf);
      }
      function dispatchRecord(plain) {
        if (plain.length < 2 || plain[0] !== 1) throw new Error("远程响应记录类型无效");
        var msg = JSON.parse(dec.decode(plain.subarray(1)));
        if (!msg || typeof msg.id !== "number" || !session.pending.has(msg.id)) throw new Error("远程响应关联无效");
        var p = session.pending.get(msg.id);
        session.pending.delete(msg.id);
        if (msg.ok) p.resolve(makeResponse(200, msg.data));
        else p.resolve(makeResponse(msg.status || 500, { error: msg.error || "INTERNAL_ERROR", message: msg.message || "远程请求失败", details: msg.details || {} }));
      }
      async function encryptAndSend(plaintext) {
        var seq = session.sendSeq;
        var nonce = new Uint8Array(12);
        new DataView(nonce.buffer).setBigUint64(4, seq, false);
        var cipher = new Uint8Array(await crypto.subtle.encrypt(
          { name: "AES-GCM", iv: nonce, additionalData: enc.encode(RECORD_AAD), tagLength: 128 },
          session.sendKey, plaintext
        ));
        if (active !== session || session.ws.readyState !== WebSocket.OPEN) throw new Error("远程连接中断");
        var record = new Uint8Array(8 + cipher.length);
        new DataView(record.buffer).setBigUint64(0, seq, false); record.set(cipher, 8);
        session.ws.send(record);
        session.sendSeq += 1n;
      }
      async function onMessage(ev) {
        if (session.phase === "wait-ready") {
          if (typeof ev.data === "string" && ev.data === READY) await startHandshake();
          else throw new Error("中继握手顺序无效");
          return;
        }
        if (session.phase === "handshake-wait") {
          if (typeof ev.data === "string") throw new Error("远程握手格式无效");
          await finishHandshake(ev.data);
          return;
        }
        if (session.phase !== "secure") throw new Error("远程连接状态无效");
        if (typeof ev.data === "string") throw new Error("远程加密记录格式无效");
        dispatchRecord(await decryptRecord(ev.data));
      }
      session.perform = async function (request) {
        var id = session.nextID++;
        request.msg.id = id;
        var plaintext;
        if (request.chunk) {
          var header = enc.encode(JSON.stringify({ id: id, op: "chunk", uploadId: request.msg.uploadId, index: request.msg.index, length: request.chunk.byteLength }));
          plaintext = new Uint8Array(1 + 4 + header.length + request.chunk.byteLength);
          plaintext[0] = 2;
          new DataView(plaintext.buffer).setUint32(1, header.length, false);
          plaintext.set(header, 5);
          plaintext.set(new Uint8Array(request.chunk), 5 + header.length);
        } else {
          var json = enc.encode(JSON.stringify(request.msg));
          plaintext = new Uint8Array(1 + json.length); plaintext[0] = 1; plaintext.set(json, 1);
        }
        return new Promise(function (resolveReq, rejectReq) {
          session.pending.set(id, { resolve: resolveReq, reject: rejectReq });
          encryptAndSend(plaintext).catch(function (err) {
            if (session.pending.delete(id)) rejectReq(err);
          });
        });
      };
    });
  }

  function parseRequest(path, options) {
    var method = String((options && options.method) || "GET").toUpperCase();
    var p = new URL(path, location.origin).pathname;
    var parts = p.split("/").filter(Boolean);
    if (parts[0] !== "remote" || parts[1] !== "api" || parts[2] !== "uploads") throw new Error("意外的远程 API 路径");
    if (parts.length === 3 && method === "POST") {
      var init = JSON.parse((options && options.body) || "{}");
      if (!init || typeof init !== "object") throw new Error("远程初始化请求无效");
      var msg = Object.assign({}, init, { op: "init" });
      delete msg.id;
      return { msg: msg };
    }
    if (parts.length === 4 && method === "GET") {
      return { msg: { op: "status", uploadId: decodeURIComponent(parts[3]) } };
    }
    if (parts.length === 5 && parts[4] === "complete" && method === "POST") {
      var complete = JSON.parse((options && options.body) || "{}") || {};
      return { msg: { op: "complete", uploadId: decodeURIComponent(parts[3]), sha256: complete.sha256 } };
    }
    if (parts.length === 6 && parts[4] === "chunks" && method === "PUT") {
      var input = options && options.body;
      var bytes;
      if (input instanceof ArrayBuffer) bytes = input;
      else if (ArrayBuffer.isView(input)) bytes = input.buffer.slice(input.byteOffset, input.byteOffset + input.byteLength);
      else throw new Error("远程分片请求缺少二进制内容");
      return { msg: { op: "chunk", uploadId: decodeURIComponent(parts[3]), index: Number(parts[5]) }, chunk: bytes };
    }
    throw new Error("意外的远程 API 请求");
  }

  async function performRequest(path, options) {
    var request = parseRequest(path, options);
    var session = await waitForActive();
    return session.perform(request);
  }

  function request(path, options) {
    var job = queue.then(function () { return performRequest(path, options); }, function () { return performRequest(path, options); });
    queue = job.catch(function () { /* keep the queue alive after an error */ });
    return job;
  }

  window.VapraRemoteTransport = { token: token, fetch: request, getConnected: function () { return !!active; } };

  async function connectionLoop() {
    if (configError) { setStatus(configError, "error"); return; }
    var expected;
    try {
      expected = hexOf(await sha256(concat([enc.encode(ROOM_LABEL), enc.encode(token)])));
    } catch (err) {
      fatalError = "当前浏览器无法派生远程会话。"; setStatus(fatalError, "error"); rejectWaiters(new Error(fatalError)); return;
    }
    if (expected !== roomHex) {
      fatalError = "远程链接的房间校验不匹配，请重新扫描电脑上的二维码。";
      setStatus(fatalError, "error");
      rejectWaiters(new Error(fatalError));
      return;
    }
    var delay = 300;
    while (true) {
      try {
        var session = await openConnection();
        active = session;
        resolveWaiters(session);
        await session.closed;
        active = null;
        if (session.phase !== "closed") { session.phase = "closed"; }
        setStatus("远程连接中断，正在重连…", "warn");
        delay = 300;
      } catch (err) {
        active = null;
        setStatus("无法连接远程中继，正在重试…", "error");
      }
      await sleep(delay);
      delay = Math.min(delay * 2, 5000);
    }
  }

  if (configError) setStatus(configError, "error");
  connectionLoop();
})();
