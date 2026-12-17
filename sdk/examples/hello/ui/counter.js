// A view of the example plugin that draws itself (way 2): a counter, a
// greeting asked of the plugin through the wiki, and a check that the
// script has no network (the wiki's frame forbids it). It runs in a Web
// Worker; the global ewiki is the wiki's API there.
'use strict';
var count = 0;
var greeting = '';
var network = 'checking';

function txt(en, de) { return { en: en, de: de }; }

function draw() {
  ewiki.render({
    kind: 'stack', children: [
      { kind: 'heading', level: 2, text: txt('Counter', 'Zähler') },
      { kind: 'text', text: txt('Count: ' + count, 'Stand: ' + count) },
      { kind: 'button', label: txt('Count up', 'Hochzählen'), action: 'ewiki.event:up' },
      { kind: 'button', label: txt('Ask for a greeting', 'Um einen Gruß bitten'), action: 'ewiki.event:greet', variant: 'secondary' },
      greeting ? { kind: 'notice', tone: 'info', text: greeting } : { kind: 'text', tone: 'muted', text: txt('No greeting yet.', 'Noch kein Gruß.') },
      { kind: 'text', tone: 'muted', text: network === 'blocked' ? txt('Network: blocked', 'Netzwerk: gesperrt') : network === 'open' ? txt('Network: open', 'Netzwerk: offen') : txt('Network: checking', 'Netzwerk: wird geprüft') },
    ],
  });
}

ewiki.on(function (ev) {
  if (ev.type === 'start') {
    draw();
    try {
      fetch('/api/v1/me').then(function () { network = 'open'; draw(); }, function () { network = 'blocked'; draw(); });
    } catch (e) {
      network = 'blocked';
      draw();
    }
    return;
  }
  if (ev.type === 'click' && ev.name === 'up') {
    count++;
    draw();
  }
  if (ev.type === 'click' && ev.name === 'greet') {
    ewiki.call('example.hello.greeting', {}).then(function (r) {
      greeting = String((r && r.hello) || '');
      draw();
    }, function (e) {
      greeting = String(e && e.message);
      draw();
    });
  }
});
