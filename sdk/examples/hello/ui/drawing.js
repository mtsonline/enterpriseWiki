// A view of the example plugin with a canvas (way 3): bars drawn on the
// canvas, one more for each click on it. The tree beside it is the same
// view for everyone, also without a mouse or without sight: the number of
// bars and a button that adds one (everything the canvas does is there).
// A picture of the package (ui/images/marker.png, named in the manifest)
// stands in the corner; the wiki fetches it, the worker has no network.
'use strict';
var bars = 3;
var marker = null; // ImageBitmap once loaded
var markerState = txt('Picture: loading', 'Bild: wird geladen');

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
  if (marker) g.drawImage(marker, 4, 4, 24, 24);
}

function draw() {
  ewiki.render({
    kind: 'stack', children: [
      { kind: 'text', text: txt('Bars: ' + bars, 'Balken: ' + bars) },
      { kind: 'text', text: markerState },
      { kind: 'button', label: txt('Add a bar', 'Einen Balken hinzufügen'), action: 'ewiki.event:add' },
    ],
  });
  paint();
}

ewiki.on(function (ev) {
  if (ev.type === 'start') {
    ewiki.setHeight(200);
    draw();
    ewiki.image('plugin:marker').then(function (bmp) {
      marker = bmp;
      markerState = txt('Picture: ' + bmp.width + ' × ' + bmp.height, 'Bild: ' + bmp.width + ' × ' + bmp.height);
      draw();
    }, function () {
      markerState = txt('Picture: not loaded', 'Bild: nicht geladen');
      draw();
    });
  } else if (ev.type === 'resize') {
    paint();
  } else if ((ev.type === 'pointer' && ev.kind === 'up') || (ev.type === 'click' && ev.name === 'add')) {
    bars = Math.min(bars + 1, 40);
    draw();
  }
});
