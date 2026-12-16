// The API of the wiki inside the worker of a view of way 2 (Apache-2.0).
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
var ewiki = (function () {
  'use strict';
  var handlers = [];
  var calls = {};
  var next = 1;
  self.onmessage = function (ev) {
    var m = ev.data || {};
    if (m.type === 'result' && calls[m.id]) {
      var c = calls[m.id];
      delete calls[m.id];
      if (m.ok) c.resolve(m.data); else c.reject(new Error(String(m.data || 'the action failed')));
      return;
    }
    if (m.type === 'start' || m.type === 'click' || m.type === 'submit') {
      for (var i = 0; i < handlers.length; i++) {
        try { handlers[i]({ type: m.type, name: m.name, values: m.values, context: m.context }); } catch (e) { /* the plugin's own error */ }
      }
    }
  };
  return {
    render: function (tree) { self.postMessage({ type: 'render', tree: tree }); },
    call: function (action, body) {
      var id = next++;
      return new Promise(function (resolve, reject) {
        calls[id] = { resolve: resolve, reject: reject };
        self.postMessage({ type: 'call', id: id, action: String(action), body: body || {} });
      });
    },
    on: function (handler) { if (typeof handler === 'function') handlers.push(handler); },
  };
})();
