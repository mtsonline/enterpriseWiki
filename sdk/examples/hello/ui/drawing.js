// A view of the example plugin with a canvas (way 3): bars drawn on the
// canvas, one more for each click on it. The tree beside it is the same
// view for everyone, also without a mouse or without sight: the number of
// bars and a button that adds one (everything the canvas does is there).
// A picture of the package (ui/images/marker.png, named in the manifest)
// stands in the corner; a picture of the media library, chosen by its
// number in the form, in the other (grant media.read). The plugin's own
// picture from its file area (grants files.read and files.write) stands
// beside the first, through a link the plugin makes for the person. The
// wiki fetches all of them; the worker has no network.
'use strict';
var bars = 3;
var marker = null; // ImageBitmap once loaded
var markerState = txt('Picture: loading', 'Bild: wird geladen');
// a picture of the media library, by its number (grant media.read)
var library = null;
var libraryState = null;
// the plugin's own picture from its file area
var own = null;
var ownState = txt('Own picture: loading', 'Eigenes Bild: wird geladen');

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
  if (own) g.drawImage(own, 32, 4, 24, 24);
  if (library) {
    var side = Math.min(96, ewiki.size.height - 8);
    var scale = Math.min(side / library.width, side / library.height);
    g.drawImage(library, ewiki.size.width - library.width * scale - 4, 4, library.width * scale, library.height * scale);
  }
}

function draw() {
  ewiki.render({
    kind: 'stack', children: [
      { kind: 'text', text: txt('Bars: ' + bars, 'Balken: ' + bars) },
      { kind: 'text', text: markerState },
      { kind: 'text', text: ownState },
      { kind: 'form', label: txt('A picture of the media library', 'Ein Bild der Medienbibliothek'), action: 'ewiki.event:library',
        submit: txt('Draw', 'Zeichnen'), fields: [
          { name: 'medium', label: txt('Number of the file', 'Nummer der Datei'), type: 'number', required: true }] },
      libraryState ? { kind: 'text', text: libraryState } : null,
      { kind: 'button', label: txt('Add a bar', 'Einen Balken hinzufügen'), action: 'ewiki.event:add' },
    ].filter(Boolean),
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
    ewiki.call('example.hello.files.picture', {}).then(function (r) {
      return ewiki.image('file:' + r.token);
    }).then(function (bmp) {
      own = bmp;
      ownState = txt('Own picture: ' + bmp.width + ' × ' + bmp.height, 'Eigenes Bild: ' + bmp.width + ' × ' + bmp.height);
      draw();
    }, function () {
      ownState = txt('Own picture: not available', 'Eigenes Bild: nicht verfügbar');
      draw();
    });
  } else if (ev.type === 'resize') {
    paint();
  } else if (ev.type === 'submit' && ev.name === 'library') {
    var n = Math.floor(Number(ev.values && ev.values.medium));
    if (!(n > 0)) return;
    ewiki.image('media:' + n).then(function (bmp) {
      if (library) library.close();
      library = bmp;
      libraryState = txt('Picture of the library: ' + bmp.width + ' × ' + bmp.height, 'Bild der Bibliothek: ' + bmp.width + ' × ' + bmp.height);
      draw();
    }, function () {
      libraryState = txt('The picture of the library cannot be drawn', 'Das Bild der Bibliothek lässt sich nicht zeichnen');
      draw();
    });
  } else if ((ev.type === 'pointer' && ev.kind === 'up') || (ev.type === 'click' && ev.name === 'add')) {
    bars = Math.min(bars + 1, 40);
    draw();
  }
});
