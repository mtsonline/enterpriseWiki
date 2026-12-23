// The go-between in the sandboxed frame of a view of way 2 (Apache-2.0,
// part of the wiki; internal/remoteui). It runs the plugin's script in a
// Web Worker started from a blob: the worker has no DOM, cannot navigate
// and, under the frame's CSP, no network. The go-between only passes
// messages: from the worker to the page of the wiki, and from the page to
// the worker. It never runs code of the plugin itself. For way 3
// (cfg.canvas > 0) the frame is shown: the go-between makes a canvas,
// hands it to the worker (OffscreenCanvas; the worker sizes it, at most
// cfg.canvas pixels a side) and passes on its size and the pointer, and
// the pictures the page fetched for the script (ImageBitmap, handed on).
(function () {
  'use strict';
  var cfg = JSON.parse(document.getElementById('ewiki-config').textContent);
  var src = JSON.parse(document.getElementById('ewiki-plugin').textContent);
  var prelude = JSON.parse(document.getElementById('ewiki-worker').textContent);
  var url = URL.createObjectURL(new Blob([prelude, '\n', src], { type: 'text/javascript' }));
  var worker = new Worker(url);
  URL.revokeObjectURL(url);
  var CH = 'ewiki-ui';
  if (cfg.canvas > 0) {
    document.documentElement.style.height = '100%';
    document.body.style.margin = '0';
    document.body.style.height = '100%';
    document.body.style.overflow = 'hidden';
    var canvas = document.createElement('canvas');
    canvas.style.display = 'block';
    canvas.style.width = '100%';
    canvas.style.height = '100%';
    canvas.style.touchAction = 'none';
    document.body.appendChild(canvas);
    var off = canvas.transferControlToOffscreen();
    worker.postMessage({ type: 'canvas', canvas: off, max: cfg.canvas }, [off]);
    var size = function () {
      var r = canvas.getBoundingClientRect();
      worker.postMessage({ type: 'resize', width: r.width, height: r.height, dpr: window.devicePixelRatio || 1 });
    };
    new ResizeObserver(size).observe(canvas);
    // the pointer, in CSS pixels of the canvas; moves at most once a frame
    var moved = null;
    var point = function (kind, ev) {
      var r = canvas.getBoundingClientRect();
      return { type: 'pointer', kind: kind, x: ev.clientX - r.left, y: ev.clientY - r.top, buttons: ev.buttons };
    };
    canvas.addEventListener('pointerdown', function (ev) { worker.postMessage(point('down', ev)); });
    canvas.addEventListener('pointerup', function (ev) { worker.postMessage(point('up', ev)); });
    canvas.addEventListener('pointerleave', function (ev) { worker.postMessage(point('leave', ev)); });
    canvas.addEventListener('pointermove', function (ev) {
      if (moved === null) requestAnimationFrame(function () { worker.postMessage(moved); moved = null; });
      moved = point('move', ev);
    });
  }
  // to the page: only to the wiki's own origin
  worker.onmessage = function (ev) {
    var m = ev.data;
    if (!m || typeof m !== 'object' || typeof m.type !== 'string') return;
    window.parent.postMessage({ ch: CH, type: m.type, id: m.id, tree: m.tree, action: m.action, body: m.body, height: m.height, ref: m.ref }, cfg.origin);
  };
  worker.onerror = function () {
    window.parent.postMessage({ ch: CH, type: 'error' }, cfg.origin);
  };
  // from the page: only from the parent window and the wiki's origin
  window.addEventListener('message', function (ev) {
    if (ev.source !== window.parent || ev.origin !== cfg.origin) return;
    var m = ev.data;
    if (!m || m.ch !== CH) return;
    // a picture for the canvas (way 3) is handed on, not copied
    var bitmap = cfg.canvas > 0 && m.type === 'image' && typeof ImageBitmap !== 'undefined' && m.bitmap instanceof ImageBitmap ? m.bitmap : undefined;
    worker.postMessage({ type: m.type, id: m.id, name: m.name, values: m.values, ok: m.ok, data: m.data, context: m.context, bitmap: bitmap }, bitmap ? [bitmap] : []);
  });
  window.parent.postMessage({ ch: CH, type: 'ready' }, cfg.origin);
})();
