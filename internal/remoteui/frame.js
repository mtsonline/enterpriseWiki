// The go-between in the sandboxed frame of a view of way 2 (Apache-2.0,
// part of the wiki; internal/remoteui). It runs the plugin's script in a
// Web Worker started from a blob: the worker has no DOM, cannot navigate
// and, under the frame's CSP, no network. The go-between only passes
// messages: from the worker to the page of the wiki, and from the page to
// the worker. It never runs code of the plugin itself.
(function () {
  'use strict';
  var cfg = JSON.parse(document.getElementById('ewiki-config').textContent);
  var src = JSON.parse(document.getElementById('ewiki-plugin').textContent);
  var prelude = JSON.parse(document.getElementById('ewiki-worker').textContent);
  var url = URL.createObjectURL(new Blob([prelude, '\n', src], { type: 'text/javascript' }));
  var worker = new Worker(url);
  URL.revokeObjectURL(url);
  var CH = 'ewiki-ui';
  // to the page: only to the wiki's own origin
  worker.onmessage = function (ev) {
    var m = ev.data;
    if (!m || typeof m !== 'object' || typeof m.type !== 'string') return;
    window.parent.postMessage({ ch: CH, type: m.type, id: m.id, tree: m.tree, action: m.action, body: m.body }, cfg.origin);
  };
  worker.onerror = function () {
    window.parent.postMessage({ ch: CH, type: 'error' }, cfg.origin);
  };
  // from the page: only from the parent window and the wiki's origin
  window.addEventListener('message', function (ev) {
    if (ev.source !== window.parent || ev.origin !== cfg.origin) return;
    var m = ev.data;
    if (!m || m.ch !== CH) return;
    worker.postMessage({ type: m.type, id: m.id, name: m.name, values: m.values, ok: m.ok, data: m.data, context: m.context });
  });
  window.parent.postMessage({ ch: CH, type: 'ready' }, cfg.origin);
})();
