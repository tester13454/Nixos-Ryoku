/* delta-local main-world bridge (v0.7.5)
 *
 * WHY THIS EXISTS: Chrome content scripts run in an isolated world by
 * default. Patching window.fetch/XHR in the isolated world does NOT see
 * the page's own network calls — the app's problemByAssignment/check_answer
 * traffic flowed past the old sniffer untouched, which is why tier-1 truth
 * only ever arrived through the extension's own fetches. This script is
 * declared with content_scripts.world = "MAIN" in the manifest, so it runs
 * in the page's own world where the app's fetch/XHR actually live.
 *
 * IT DOES TWO THINGS:
 *   1. mirrors every response body to the isolated world via postMessage,
 *      so the platform's own payload reaches the truth pipeline;
 *   2. answers a probe request from the isolated world with a dump of the
 *      PAGE'S OWN STATE (window.gon, the Vue instances, the inline
 *      scripts). The isolated world cannot see those: they are JavaScript
 *      globals of the page, not the DOM. The probe exists so the extractor
 *      can be written against the real shape instead of a guess.
 *
 * Read-only: it never modifies any request, response, or page behaviour.
 * It holds no chrome.* APIs (the main world has none), posts only to the
 * same window and origin, and stops at the first patch.
 */
(function () {
  "use strict";
  if (window.__dlocalMainPatched) return;
  window.__dlocalMainPatched = true;

  var post = function (msg) {
    try {
      window.postMessage(msg, window.location.origin);
    } catch (e) { /* never touch the page */ }
  };

  var postBody = function (url, body) {
    post({
      __dlocal: "net",
      url: String(url || ""),
      body: String(body == null ? "" : body).slice(0, 2000000)
    });
  };

  /* ---- 1. mirror the page's own responses -------------------------------- */
  var origFetch = window.fetch;
  if (typeof origFetch === "function") {
    window.fetch = function () {
      var args = arguments;
      var url = (args[0] && args[0].url) || args[0];
      return origFetch.apply(this, arguments).then(function (resp) {
        try {
          resp.clone().text().then(function (t) { postBody(url, t); }).catch(function () {});
        } catch (e) {}
        return resp;
      });
    };
  }

  var origOpen = XMLHttpRequest.prototype.open;
  var origSend = XMLHttpRequest.prototype.send;
  XMLHttpRequest.prototype.open = function (m, u) {
    try { this.__dlocalUrl = u; } catch (e) {}
    return origOpen.apply(this, arguments);
  };
  XMLHttpRequest.prototype.send = function () {
    var xhr = this;
    try {
      xhr.addEventListener("load", function () {
        try { postBody(xhr.__dlocalUrl, xhr.responseText); } catch (e) {}
      });
    } catch (e) {}
    return origSend.apply(this, arguments);
  };

  /* ---- 2. the probe: what does this page actually hold? ----------------- */
  function vueItem(vm, where) {
    var opts = (vm && vm.$options) || {};
    var data = (vm && vm.$data && typeof vm.$data === "object") ? vm.$data : {};
    var keys = [];
    try { keys = Object.keys(data); } catch (e) {}
    var props = [];
    try { props = opts.props ? Object.keys(opts.props) : []; } catch (e) {}
    var raw = null;
    try {
      raw = JSON.parse(JSON.stringify(data, function (k, v) {
        if (typeof v === "function") return undefined;
        if (typeof v === "number" && !isFinite(v)) return String(v);
        return v;
      }));
    } catch (e) { raw = null; }
    /* Vue 3 keeps the props on the instance, not in $data */
    var propsRaw = null;
    try {
      var p = {};
      var pkeys = props.length ? props : Object.keys(vm || {}).filter(function (k) {
        return k.indexOf("$") !== 0 && k.indexOf("_") !== 0 && typeof vm[k] !== "function";
      });
      for (var i = 0; i < pkeys.length && i < 120; i++) {
        var val = vm[pkeys[i]];
        if (val == null || typeof val === "function") continue;
        try { p[pkeys[i]] = JSON.parse(JSON.stringify(val)); } catch (e) { p[pkeys[i]] = String(val).slice(0, 200); }
      }
      propsRaw = p;
    } catch (e) {}
    return {
      where: where,
      name: String(opts.name || opts._componentTag || opts.tag || (opts.__file || "").split("/").pop() || ""),
      keys: keys.slice(0, 120),
      props: props.slice(0, 60),
      data: raw,
      propsData: propsRaw
    };
  }

  function collectWorld() {
    var out = { gon: null, vue: [], scripts: [], resources: [], hasVue: false };
    /* the page's Rails payload */
    try {
      if (window.gon && typeof window.gon === "object") {
        out.gon = JSON.stringify(window.gon).slice(0, 600000);
      }
    } catch (e) {}
    /* the client-side components that hold the task.
     * Vue 2 puts __vue__ on the element; Vue 3 puts __vueParentComponent
     * (and __vnode) there — read both. */
    try {
      var nodes = document.querySelectorAll("*");
      for (var i = 0; i < nodes.length && out.vue.length < 160; i++) {
        var vm = null;
        try { vm = nodes[i].__vueParentComponent || nodes[i].__vue__ || null; } catch (e) {}
        if (!vm) continue;
        /* Vue 3: the element carries the parent component instance */
        var inst = vm;
        try {
          if (vm.$ && vm.$ && vm.$.subTree && vm.$.subTree.component) inst = vm.$.subTree.component.proxy || vm.$.subTree.component;
        } catch (e) {}
        if (!inst) continue;
        out.hasVue = true;
        var where = nodes[i].tagName.toLowerCase() + "." + (String(nodes[i].className || "").split(" ")[0] || "");
        out.vue.push(vueItem(inst, where));
        var kids = [];
        try { kids = inst.$children || []; } catch (e) {}
        for (var c = 0; c < kids.length && out.vue.length < 160; c++) {
          if (!kids[c]) continue;
          out.vue.push(vueItem(kids[c], where + " > child"));
        }
      }
    } catch (e) {}
    /* every script the page loaded — the task often arrives as one */
    try {
      var ss = document.querySelectorAll("script");
      for (var s = 0; s < ss.length && out.scripts.length < 120; s++) {
        var t = "";
        try { t = ss[s].textContent || ""; } catch (e) {}
        var src = "";
        try { src = ss[s].getAttribute("src") || ""; } catch (e) {}
        if (!src && (!t || t.length < 40)) continue;
        out.scripts.push({ src: src.slice(0, 400), len: t.length, text: t.slice(0, 300000) });
      }
    } catch (e) {}
    /* every resource the page fetched — the platform's own data URLs */
    try {
      var perf = window.performance;
      if (perf && typeof perf.getEntriesByType === "function") {
        var entries = perf.getEntriesByType("resource");
        for (var r = 0; r < entries.length && out.resources.length < 300; r++) {
          out.resources.push({
            url: String(entries[r].name || "").slice(0, 400),
            type: String(entries[r].initiatorType || ""),
            size: entries[r].transferSize || 0
          });
        }
      }
    } catch (e) {}
    return out;
  }

  try {
    window.addEventListener("message", function (e) {
      try {
        var d = e.data;
        if (!d || d.__dlocal !== "probe-request") return;
        if (e.source !== window || e.origin !== location.origin) return;
        var world = null;
        try { world = collectWorld(); } catch (err) { world = { error: String(err && err.message || err) }; }
        post({ __dlocal: "probe-result", id: String(d.id || ""), world: world });
      } catch (err) { /* never touch the page */ }
    });
  } catch (e) {}
})();
