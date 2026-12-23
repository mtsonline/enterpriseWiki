// The API of the wiki inside the worker of a view of ways 2 and 3 (Apache-2.0).
// The plugin's script follows this prelude and uses the global ewiki:
//   ewiki.render(tree)          draw a tree of building blocks (ewiki.ui.v1);
//                               the wiki checks it on its server first
//   ewiki.call(action, body)    call an action of the own plugin through the
//                               wiki, with the rights of the person;
//                               a promise of the answer
//   ewiki.on(handler)           events: {type: "start", context} once;
//                               {type: "click", name} for a button and
//                               {type: "submit", name, values} for a form of
//                               the tree. Their action is either an action
//                               of the plugin (the wiki calls it first; name
//                               is its id) or "ewiki.event:<name>" (only the
//                               event, name without the prefix).
// Way 3 (a view with a canvas) also has:
//   ewiki.canvas                the OffscreenCanvas to draw on (null in way 2);
//                               the wiki sizes it to the frame, at most
//                               ewiki.maxPixels a side
//   ewiki.size                  {width, height, dpr}: its size in CSS pixels
//   ewiki.setHeight(px)         asks the page for another height of the frame
//   ewiki.image(ref)            a picture to draw (drawImage): a promise of
//                               an ImageBitmap. ref is "plugin:<name>" (a
//                               picture of the package the manifest names
//                               for the view, ui: images) or "media:<id>" (a
//                               file of the media library: only with the
//                               grant media.read, as the person may
//                               download it). The wiki fetches it; the
//                               worker has no network. Close bitmaps no
//                               longer needed (bitmap.close()).
//   events {type: "resize", size} and {type: "pointer", kind ("down", "up",
//   "move", "leave"), x, y (CSS pixels), buttons}.
// Everything one can do on the canvas must also be a button or a form of
// the tree (accessibility): the canvas is a picture for the eyes and a
// comfort for the mouse.
var ewiki = (function () {
  'use strict';
  var handlers = [];
  var calls = {};
  var images = {};
  var next = 1;
  var api;
  var emit = function (e) {
    for (var i = 0; i < handlers.length; i++) {
      try { handlers[i](e); } catch (err) { /* the plugin's own error */ }
    }
  };
  self.onmessage = function (ev) {
    var m = ev.data || {};
    if (m.type === 'canvas' && !api.canvas && m.canvas) {
      api.canvas = m.canvas;
      api.maxPixels = m.max;
      return;
    }
    if (m.type === 'resize' && api.canvas) {
      var dpr = Math.min(Math.max(Number(m.dpr) || 1, 1), 4);
      api.size = { width: Number(m.width) || 0, height: Number(m.height) || 0, dpr: dpr };
      api.canvas.width = Math.max(1, Math.min(api.maxPixels, Math.round(api.size.width * dpr)));
      api.canvas.height = Math.max(1, Math.min(api.maxPixels, Math.round(api.size.height * dpr)));
      emit({ type: 'resize', size: api.size });
      return;
    }
    if (m.type === 'pointer' && api.canvas) {
      emit({ type: 'pointer', kind: m.kind, x: m.x, y: m.y, buttons: m.buttons });
      return;
    }
    if (m.type === 'image' && images[m.id]) {
      var p = images[m.id];
      delete images[m.id];
      if (m.ok && m.bitmap) p.resolve(m.bitmap); else p.reject(new Error(String(m.data || 'the picture cannot be loaded')));
      return;
    }
    if (m.type === 'result' && calls[m.id]) {
      var c = calls[m.id];
      delete calls[m.id];
      if (m.ok) c.resolve(m.data); else c.reject(new Error(String(m.data || 'the action failed')));
      return;
    }
    if (m.type === 'start' || m.type === 'click' || m.type === 'submit') {
      emit({ type: m.type, name: m.name, values: m.values, context: m.context });
    }
  };
  api = {
    canvas: null,
    maxPixels: 0,
    size: { width: 0, height: 0, dpr: 1 },
    setHeight: function (px) { self.postMessage({ type: 'height', height: Number(px) || 0 }); },
    render: function (tree) { self.postMessage({ type: 'render', tree: tree }); },
    call: function (action, body) {
      var id = next++;
      return new Promise(function (resolve, reject) {
        calls[id] = { resolve: resolve, reject: reject };
        self.postMessage({ type: 'call', id: id, action: String(action), body: body || {} });
      });
    },
    image: function (ref) {
      var id = next++;
      return new Promise(function (resolve, reject) {
        if (!api.canvas) { reject(new Error('pictures only on a canvas')); return; }
        images[id] = { resolve: resolve, reject: reject };
        self.postMessage({ type: 'image', id: id, ref: String(ref) });
      });
    },
    on: function (handler) { if (typeof handler === 'function') handlers.push(handler); },
  };
  return api;
})();
