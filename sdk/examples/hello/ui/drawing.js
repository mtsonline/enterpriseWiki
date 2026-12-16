// A view of the example plugin with a canvas (way 3): bars drawn on the
// canvas, one more for each click on it. The tree beside it is the same
// view for everyone, also without a mouse or without sight: the number of
// bars and a button that adds one (everything the canvas does is there).
'use strict';
var bars = 3;

function txt(en, de) { return { en: en, de: de }; }

function paint() {
  var c = ewiki.canvas;
  if (!c || !ewiki.size.width) return;
  var g = c.getContext('2d');
  var d = ewiki.size.dpr;
  g.setTransform(d, 0, 0, d, 0, 0);
  g.clearRect(0, 0, ewiki.size.width, ewiki.size.height);
  var w = ewiki.size.width / Math.max(bars, 1);
  for (var i = 0; i < bars; i++) {
    var h = (ewiki.size.height - 16) * ((i % 5) + 1) / 5;
    g.fillStyle = i % 2 ? '#1d4ed8' : '#0f766e';
    g.fillRect(i * w + 4, ewiki.size.height - h, Math.max(w - 8, 1), h);
  }
}

function draw() {
  ewiki.render({
    kind: 'stack', children: [
      { kind: 'text', text: txt('Bars: ' + bars, 'Balken: ' + bars) },
      { kind: 'button', label: txt('Add a bar', 'Einen Balken hinzufügen'), action: 'ewiki.event:add' },
    ],
  });
  paint();
}

ewiki.on(function (ev) {
  if (ev.type === 'start') {
    ewiki.setHeight(200);
    draw();
  } else if (ev.type === 'resize') {
    paint();
  } else if ((ev.type === 'pointer' && ev.kind === 'up') || (ev.type === 'click' && ev.name === 'add')) {
    bars = Math.min(bars + 1, 40);
    draw();
  }
});
