(function () {
  "use strict";
  var opts = window.__AGYHUB_OPTS__ || { prewarm: true, snapshot: true };
  // Clean ?_fresh=1 from URL bar after pairing so Add-to-Home-Screen bookmarks clean "/".
  try {
    if (window.location.search.indexOf("_fresh=1") !== -1 && window.history && window.history.replaceState) {
      var cleanUrl = new URL(window.location.href);
      cleanUrl.searchParams.delete("_fresh");
      window.history.replaceState(null, "", cleanUrl.pathname + cleanUrl.search + cleanUrl.hash);
    }
  } catch (_) {}
  var metrics = (window.__AGYHUB_METRICS__ = {
    bootStart: performance.now(),
    prewarmReceived: 0,
    prewarmHits: 0,
    wsReused: false,
    primingBypassed: false,
    snapshotRestored: false,
    handoffMs: 0,
  });

  // ---------------------------------------------------------------------------
  // 0. Sync Antigravity's Real Theme (--background + CSS vars + status bar) at T=0
  // ---------------------------------------------------------------------------
  var THEME_KEY = "agyhub_theme_v1";

  function parseColorToHexAndScheme(raw) {
    if (!raw) return null;
    raw = raw.trim();
    if (/^#[0-9a-fA-F]{6}$/.test(raw)) {
      var r = parseInt(raw.slice(1, 3), 16);
      var g = parseInt(raw.slice(3, 5), 16);
      var b = parseInt(raw.slice(5, 7), 16);
      var lum = 0.2126 * r + 0.7152 * g + 0.0722 * b;
      return { hex: raw.toLowerCase(), scheme: lum < 128 ? "dark" : "light" };
    }
    var m = /rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/.exec(raw);
    if (m) {
      var r2 = Number(m[1]), g2 = Number(m[2]), b2 = Number(m[3]);
      var lum2 = 0.2126 * r2 + 0.7152 * g2 + 0.0722 * b2;
      var hex = "#" + ((1 << 24) + (r2 << 16) + (g2 << 8) + b2).toString(16).slice(1);
      return { hex: hex, scheme: lum2 < 128 ? "dark" : "light" };
    }
    return null;
  }

  function applyBootTheme(themeObj) {
    if (!themeObj || !themeObj.bg) return;
    try {
      var rootEl = document.documentElement;
      if (themeObj.cssVars && typeof themeObj.cssVars === "object") {
        var keys = Object.keys(themeObj.cssVars);
        for (var i = 0; i < keys.length; i++) {
          rootEl.style.setProperty(keys[i], themeObj.cssVars[keys[i]]);
        }
      }
      rootEl.style.setProperty("--agyhub-bg", themeObj.bg);
      rootEl.style.backgroundColor = themeObj.bg;
      if (themeObj.scheme === "dark" || themeObj.scheme === "light") {
        rootEl.style.colorScheme = themeObj.scheme;
      }
      var meta = document.getElementById("agyhub-theme-color");
      if (meta) meta.setAttribute("content", themeObj.bg);
    } catch (_) {}
  }

  var lastThemeSig = "";

  function detectAndSyncLiveTheme() {
    try {
      var rootEl = document.documentElement;
      // Antigravity writes its authoritative theme tokens as inline CSS vars on <html>.
      var appBg = rootEl.style.getPropertyValue("--background").trim() ||
        getComputedStyle(rootEl).getPropertyValue("--background").trim();
      var parsed = parseColorToHexAndScheme(appBg);
      if (!parsed && document.body) {
        parsed = parseColorToHexAndScheme(getComputedStyle(document.body).backgroundColor);
      }
      if (!parsed) return;

      var bodyCls = document.body ? document.body.className : "";
      var sig = parsed.hex + "|" + parsed.scheme + "|" + bodyCls;
      if (sig === lastThemeSig) return;
      lastThemeSig = sig;

      // Capture Antigravity's CSS custom properties so DOM snapshots render pixel-identically at T=0.
      var cssVars = {};
      var st = rootEl.style;
      for (var i = 0; i < st.length; i++) {
        var prop = st[i];
        if (prop && prop.indexOf("--") === 0 && prop !== "--agyhub-bg") {
          cssVars[prop] = st.getPropertyValue(prop).trim();
        }
      }

      var obj = {
        bg: parsed.hex,
        scheme: parsed.scheme,
        bodyClass: bodyCls,
        cssVars: cssVars,
      };
      var meta = document.getElementById("agyhub-theme-color");
      if (meta) meta.setAttribute("content", parsed.hex);
      rootEl.style.setProperty("--agyhub-bg", parsed.hex);
      rootEl.style.backgroundColor = parsed.hex;
      rootEl.style.colorScheme = parsed.scheme;
      localStorage.setItem(THEME_KEY, JSON.stringify(obj));
    } catch (_) {}
  }

  // Apply saved app theme synchronously at T=0 and pass Antigravity's native `hostTheme`
  // boot hint in location.search so main.js never defaults to Dark (themeMode=3) while
  // waiting for JetboxSubscribeToState over 5G.
  var _bootThemeObj = null;
  var _addedHostTheme = false;
  try {
    var savedThemeRaw = localStorage.getItem(THEME_KEY);
    var bootScheme = "light";
    if (savedThemeRaw) {
      _bootThemeObj = JSON.parse(savedThemeRaw);
      applyBootTheme(_bootThemeObj);
      if (_bootThemeObj && (_bootThemeObj.scheme === "dark" || _bootThemeObj.scheme === "light")) {
        bootScheme = _bootThemeObj.scheme;
      }
    } else {
      var sysDark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
      bootScheme = sysDark ? "dark" : "light";
      applyBootTheme({ bg: sysDark ? "#070708" : "#ffffff", scheme: bootScheme });
    }
    if (window.history && window.history.replaceState) {
      var uBoot = new URL(window.location.href);
      if (!uBoot.searchParams.has("hostTheme")) {
        uBoot.searchParams.set("hostTheme", bootScheme);
        window.history.replaceState(window.history.state, "", uBoot.pathname + uBoot.search + uBoot.hash);
        _addedHostTheme = true;
      }
    }
  } catch (_) {}

  // ---------------------------------------------------------------------------
  // 1. Canonical JSON key matching Go's encoding/json map key ordering
  // ---------------------------------------------------------------------------
  function stableStringify(v) {
    if (v === null || v === undefined) return "null";
    if (typeof v !== "object") return JSON.stringify(v);
    if (Array.isArray(v)) {
      var arr = [];
      for (var i = 0; i < v.length; i++) arr.push(stableStringify(v[i]));
      return "[" + arr.join(",") + "]";
    }
    var keys = Object.keys(v).sort();
    var parts = [];
    for (var j = 0; j < keys.length; j++) {
      var k = keys[j];
      if (v[k] === undefined) continue;
      parts.push(JSON.stringify(k) + ":" + stableStringify(v[k]));
    }
    return "{" + parts.join(",") + "}";
  }

  function canonicalKey(procedure, payload) {
    if (payload === null || payload === undefined) return procedure + "|{}";
    return procedure + "|" + stableStringify(payload);
  }

  // ---------------------------------------------------------------------------
  // 2. T=0 Early WebSocket Pre-connect + 0-RTT Boot RPC Prewarm Receiver
  // ---------------------------------------------------------------------------
  var NativeWebSocket = window.WebSocket;
  var NativeFetch = window.fetch ? window.fetch.bind(window) : null;
  var prewarmCache = new Map();
  var preWS = null;
  var preClaimed = false;
  var preClosed = false;
  var preBuffered = [];
  var activeProxy = null;

  function isConnectWSUrl(url) {
    try {
      var u = new URL(String(url), window.location.href);
      return u.host === window.location.host && u.pathname === "/connect-websocket";
    } catch (_) {
      return false;
    }
  }

  function startEarlyWebSocket() {
    if (!NativeWebSocket) return;
    try {
      var proto = window.location.protocol === "https:" ? "wss:" : "ws:";
      var url = proto + "//" + window.location.host + "/connect-websocket" + (opts.prewarm ? "?agyhub_prewarm=1" : "");
      preWS = new NativeWebSocket(url);
      preWS.binaryType = "arraybuffer";
      preWS.onmessage = function (ev) {
        if (typeof ev.data === "string" && ev.data.indexOf('"__agyhub_prewarm"') !== -1) {
          try {
            var frame = JSON.parse(ev.data);
            if (frame && frame.type === "__agyhub_prewarm" && frame.key) {
              prewarmCache.set(frame.key, {
                payload: frame.payload,
                statusCode: frame.statusCode !== undefined ? frame.statusCode : 200,
                ts: Date.now(),
              });
              metrics.prewarmReceived++;
              return;
            }
          } catch (_) {}
        }
        if (activeProxy) {
          activeProxy._dispatch("message", ev);
        } else {
          preBuffered.push(ev);
        }
      };
      preWS.onopen = function (ev) {
        if (activeProxy) {
          activeProxy._flushSendQueue();
          activeProxy._dispatch("open", ev);
        }
      };
      preWS.onerror = function (ev) {
        if (activeProxy) activeProxy._dispatch("error", ev);
      };
      preWS.onclose = function (ev) {
        preClosed = true;
        if (activeProxy) activeProxy._dispatch("close", ev);
      };
    } catch (_) {
      preWS = null;
    }
  }

  startEarlyWebSocket();

  // Short-circuit Q7b's blocking HTTPS priming fetch() to /connect-websocket when preWS is healthy.
  if (NativeFetch) {
    window.fetch = function (input, init) {
      try {
        var reqUrl = typeof input === "string" ? input : (input && input.url) || "";
        if (preWS && !preClosed && isConnectWSUrl(reqUrl)) {
          metrics.primingBypassed = true;
          return Promise.resolve(new Response(null, { status: 204 }));
        }
      } catch (_) {}
      return NativeFetch(input, init);
    };
  }

  // Thin WebSocket wrapper handing main.js our already-open preWS + 0-RTT prewarm hits.
  function PrewarmSocketProxy(realWS, requestedURL) {
    this._ws = realWS;
    this._url = requestedURL;
    this._listeners = { open: [], message: [], error: [], close: [] };
    this._sendQueue = [];
    this.onopen = null;
    this.onmessage = null;
    this.onerror = null;
    this.onclose = null;

    var self = this;
    activeProxy = this;

    if (realWS.readyState === NativeWebSocket.OPEN) {
      queueMicrotask(function () {
        self._flushSendQueue();
        self._dispatch("open", new Event("open"));
        if (preBuffered.length > 0) {
          var copy = preBuffered.splice(0, preBuffered.length);
          for (var i = 0; i < copy.length; i++) self._dispatch("message", copy[i]);
        }
      });
    }
  }

  PrewarmSocketProxy.CONNECTING = 0;
  PrewarmSocketProxy.OPEN = 1;
  PrewarmSocketProxy.CLOSING = 2;
  PrewarmSocketProxy.CLOSED = 3;

  Object.defineProperties(PrewarmSocketProxy.prototype, {
    CONNECTING: { value: 0 },
    OPEN: { value: 1 },
    CLOSING: { value: 2 },
    CLOSED: { value: 3 },
    readyState: { get: function () { return this._ws.readyState; } },
    url: { get: function () { return this._url; } },
    protocol: { get: function () { return this._ws.protocol; } },
    extensions: { get: function () { return this._ws.extensions; } },
    bufferedAmount: { get: function () { return this._ws.bufferedAmount; } },
    binaryType: {
      get: function () { return this._ws.binaryType; },
      set: function (v) { this._ws.binaryType = v; },
    },
  });

  PrewarmSocketProxy.prototype.addEventListener = function (type, fn) {
    if (this._listeners[type] && typeof fn === "function") this._listeners[type].push(fn);
  };

  PrewarmSocketProxy.prototype.removeEventListener = function (type, fn) {
    var list = this._listeners[type];
    if (!list) return;
    var idx = list.indexOf(fn);
    if (idx >= 0) list.splice(idx, 1);
  };

  PrewarmSocketProxy.prototype._dispatch = function (type, ev) {
    var handler = this["on" + type];
    if (typeof handler === "function") {
      try { handler.call(this, ev); } catch (_) {}
    }
    var list = this._listeners[type];
    if (list && list.length) {
      var snap = list.slice();
      for (var i = 0; i < snap.length; i++) {
        try { snap[i].call(this, ev); } catch (_) {}
      }
    }
  };

  PrewarmSocketProxy.prototype._flushSendQueue = function () {
    while (this._sendQueue.length > 0 && this._ws.readyState === NativeWebSocket.OPEN) {
      try { this._ws.send(this._sendQueue.shift()); } catch (_) { break; }
    }
  };

  PrewarmSocketProxy.prototype.send = function (data) {
    if (opts.prewarm && typeof data === "string" && prewarmCache.size > 0) {
      try {
        var msg = JSON.parse(data);
        if (msg && msg.type === "start" && msg.stream === false && msg.procedure && msg.streamId) {
          var key = canonicalKey(msg.procedure, msg.payload);
          var hit = prewarmCache.get(key);
          if (hit && Date.now() - hit.ts < 12000) {
            prewarmCache.delete(key); // Single-use so future refreshes hit live hub.
            metrics.prewarmHits++;
            var self = this;
            var sid = msg.streamId;
            queueMicrotask(function () {
              self._dispatch("message", new MessageEvent("message", {
                data: JSON.stringify({ streamId: sid, type: "data", payload: hit.payload }),
              }));
              self._dispatch("message", new MessageEvent("message", {
                data: JSON.stringify({ streamId: sid, type: "end", statusCode: hit.statusCode }),
              }));
            });
            return;
          }
        }
      } catch (_) {}
    }
    if (this._ws.readyState === NativeWebSocket.CONNECTING) {
      this._sendQueue.push(data);
    } else {
      this._ws.send(data);
    }
  };

  PrewarmSocketProxy.prototype.close = function (code, reason) {
    if (code !== undefined) this._ws.close(code, reason);
    else this._ws.close();
  };

  if (NativeWebSocket) {
    var WrappedWS = function (url, protocols) {
      if (!preClaimed && preWS && !preClosed &&
          preWS.readyState <= NativeWebSocket.OPEN && isConnectWSUrl(url)) {
        preClaimed = true;
        metrics.wsReused = true;
        return new PrewarmSocketProxy(preWS, String(url));
      }
      return protocols !== undefined ? new NativeWebSocket(url, protocols) : new NativeWebSocket(url);
    };
    WrappedWS.CONNECTING = 0;
    WrappedWS.OPEN = 1;
    WrappedWS.CLOSING = 2;
    WrappedWS.CLOSED = 3;
    WrappedWS.prototype = NativeWebSocket.prototype;
    window.WebSocket = WrappedWS;
  }

  // ---------------------------------------------------------------------------
  // 3. Instant Last-Frame DOM Snapshot + Optimistic Input Handoff
  // ---------------------------------------------------------------------------
  var SNAP_KEY = "agyhub_snap_v1";
  var MAX_SNAP_LEN = 260000;
  var pendingDraft = "";
  var snapHidden = false;

  function sanitizeClone(root) {
    var clone = root.cloneNode(true);
    var bad = clone.querySelectorAll("script,iframe,video,audio,canvas,object,embed");
    for (var i = 0; i < bad.length; i++) bad[i].remove();
    var all = clone.querySelectorAll("*");
    for (var j = 0; j < all.length; j++) {
      var el = all[j];
      var attrs = el.attributes;
      for (var k = attrs.length - 1; k >= 0; k--) {
        var name = attrs[k].name.toLowerCase();
        if (name.indexOf("on") === 0 || name === "nonce") el.removeAttribute(attrs[k].name);
      }
      if (el.tagName === "INPUT" && (el.type === "password" || el.type === "hidden")) {
        el.value = "";
        el.removeAttribute("value");
      }
    }
    return clone.innerHTML;
  }

  function isMeaningfulRoot(root) {
    if (!root || root.childElementCount === 0) return false;
    var text = (root.innerText || "").trim();
    if (text.length >= 16) return true;
    return !!root.querySelector("textarea,[contenteditable='true'],nav,aside,article");
  }

  function saveSnapshot() {
    detectAndSyncLiveTheme();
    if (!opts.snapshot) return;
    try {
      var root = document.getElementById("root");
      if (!isMeaningfulRoot(root)) return;
      var html = sanitizeClone(root);
      if (!html || html.length < 64 || html.length > MAX_SNAP_LEN) return;
      var savedTheme = null;
      try { savedTheme = JSON.parse(localStorage.getItem(THEME_KEY) || "null"); } catch (_) {}
      var bg = (savedTheme && savedTheme.bg) || getComputedStyle(document.body).backgroundColor || "";
      var theme = (savedTheme && savedTheme.scheme) || document.documentElement.style.colorScheme || "light";
      localStorage.setItem(SNAP_KEY, JSON.stringify({
        html: html,
        bg: bg,
        theme: theme,
        savedAt: Date.now(),
      }));
    } catch (_) {}
  }

  function transferDraftToRealApp(root) {
    if (!pendingDraft) return;
    var draft = pendingDraft;
    pendingDraft = "";
    try {
      var ta = root.querySelector("textarea:not([disabled]):not([readonly])");
      if (ta) {
        var setter = Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value").set;
        setter.call(ta, draft);
        ta.dispatchEvent(new Event("input", { bubbles: true }));
        ta.focus();
        ta.setSelectionRange(draft.length, draft.length);
        return;
      }
      var ce = root.querySelector("[contenteditable='true']");
      if (ce) {
        ce.focus();
        ce.textContent = draft;
        ce.dispatchEvent(new Event("input", { bubbles: true }));
      }
    } catch (_) {}
  }

  function hideOverlays(root) {
    if (snapHidden) return;
    snapHidden = true;
    metrics.handoffMs = Math.round(performance.now() - metrics.bootStart);
    if (root) transferDraftToRealApp(root);
    if (_addedHostTheme && window.history && window.history.replaceState) {
      try {
        var uClean = new URL(window.location.href);
        uClean.searchParams.delete("hostTheme");
        window.history.replaceState(window.history.state, "", uClean.pathname + uClean.search + uClean.hash);
        _addedHostTheme = false;
      } catch (_) {}
    }
    ["agyhub-snap", "agyhub-splash"].forEach(function (id) {
      var el = document.getElementById(id);
      if (!el) return;
      el.style.opacity = "0";
      el.style.pointerEvents = "none";
      setTimeout(function () { try { el.remove(); } catch (_) {} }, 160);
    });
  }

  // Expose synchronous restore hook called right after <div id="root"></div>
  window.__agyhubRestoreSnap = function () {
    try {
      if (_bootThemeObj && _bootThemeObj.bodyClass && document.body && !document.body.className) {
        document.body.className = _bootThemeObj.bodyClass;
      }
    } catch (_) {}
    if (!opts.snapshot) return;
    try {
      var raw = localStorage.getItem(SNAP_KEY);
      if (!raw) return;
      var snap = JSON.parse(raw);
      if (!snap || !snap.html || snap.html.length < 64) return;
      // Ignore snapshots older than 14 days
      if (snap.savedAt && Date.now() - snap.savedAt > 14 * 86400 * 1000) return;

      var wrap = document.createElement("div");
      wrap.id = "agyhub-snap";
      if (snap.bg && snap.bg !== "rgba(0, 0, 0, 0)" && snap.bg !== "transparent") {
        wrap.style.background = snap.bg;
      }
      wrap.innerHTML = snap.html;

      // Keep composer interactive for optimistic typing while main.js boots.
      var inputs = wrap.querySelectorAll("textarea,[contenteditable='true']");
      for (var i = 0; i < inputs.length; i++) {
        var inp = inputs[i];
        inp.style.pointerEvents = "auto";
        inp.addEventListener("input", function (ev) {
          pendingDraft = ev.target.value !== undefined ? ev.target.value : (ev.target.textContent || "");
        });
      }

      document.body.appendChild(wrap);
      metrics.snapshotRestored = true;
      var splash = document.getElementById("agyhub-splash");
      if (splash) splash.remove();
    } catch (_) {}
  };

  function watchHandoffAndCapture() {
    var root = document.getElementById("root");
    var saveTimer = null;
    var obs = null;

    function scheduleSave() {
      if (saveTimer) clearTimeout(saveTimer);
      saveTimer = setTimeout(saveSnapshot, 2500);
    }

    if (root) {
      if (isMeaningfulRoot(root)) {
        hideOverlays(root);
        scheduleSave();
      } else {
        obs = new MutationObserver(function () {
          if (!snapHidden && isMeaningfulRoot(root)) {
            // Let React commit its frame before removing snapshot, then capture live theme & snapshot.
            requestAnimationFrame(function () {
              hideOverlays(root);
              detectAndSyncLiveTheme();
              setTimeout(saveSnapshot, 1200);
            });
          } else if (snapHidden) {
            scheduleSave();
          }
        });
        obs.observe(root, { childList: true, subtree: true, characterData: true });
      }
    }

    // Watch html/body class/style mutations so switching light/dark updates status bar immediately.
    try {
      var themeObs = new MutationObserver(function () { detectAndSyncLiveTheme(); });
      themeObs.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "style", "data-theme"] });
      if (document.body) {
        themeObs.observe(document.body, { attributes: true, attributeFilter: ["class", "style"] });
      }
    } catch (_) {}

    setTimeout(function () {
      if (root && root.childElementCount > 0) hideOverlays(root);
    }, 10000);
    setTimeout(function () { hideOverlays(root); }, 25000);

    document.addEventListener("visibilitychange", function () {
      if (document.visibilityState === "hidden") saveSnapshot();
    });
    window.addEventListener("pagehide", saveSnapshot);
  }

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", watchHandoffAndCapture);
  } else {
    watchHandoffAndCapture();
  }

  // Register Service Worker & listen for auth/upgrade notifications.
  try {
    if ("serviceWorker" in navigator) {
      navigator.serviceWorker.register("/agyhub/sw.js", { scope: "/" }).catch(function () {});
      navigator.serviceWorker.addEventListener("message", function (ev) {
        var d = ev.data || {};
        if (d.type === "agyhub-auth-required" || d.type === "agyhub-app-updated") {
          try { localStorage.removeItem(SNAP_KEY); } catch (_) {}
          location.reload();
        }
      });
    }
  } catch (_) {}
})();
