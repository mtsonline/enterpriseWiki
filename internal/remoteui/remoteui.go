// Package remoteui builds the sandboxed frame of a view of way 2 of an SDK
// plugin (plan-sdk-oberflaeche-ui.md): a page that holds only the wiki's
// go-between (frame.js) and, as JSON text that is never run in the page,
// the prelude of the worker (worker.js) and the plugin's script. The
// go-between starts both in a Web Worker from a blob. The page is served
// with a CSP that lets only the go-between run (by its nonce) and workers
// from blobs, and nothing else: no network, no frames, no forms. The
// worker inherits that CSP, so the plugin's code has no fetch, no
// WebSocket and no importScripts; the frame is sandboxed without
// allow-same-origin, so nothing of it shares the wiki's origin.
package remoteui

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"html"
)

//go:embed frame.js
var frameJS string

//go:embed worker.js
var workerJS string

// EventPrefix marks an action of a tree of way 2 that is only an event for
// the plugin's script ("ewiki.event:<name>"), not an action of the plugin.
const EventPrefix = "ewiki.event:"

// CSP is the policy of the frame page for the nonce.
func CSP(nonce string) string {
	// sandbox: even opened on its own (not in the page's sandboxed frame)
	// the page has an opaque origin and may only run scripts
	return "default-src 'none'; script-src 'nonce-" + nonce + "'; worker-src blob:; base-uri 'none'; form-action 'none'; frame-ancestors 'self'; sandbox allow-scripts"
}

// Page builds the frame page: script is the plugin's code, origin the
// wiki's origin (the only one the go-between talks to), lang the language;
// canvas > 0 for way 3: the frame shows a canvas of at most canvas pixels
// a side, which the go-between hands to the worker (OffscreenCanvas).
func Page(nonce string, script []byte, origin, lang string, canvas int) ([]byte, error) {
	// json.Marshal escapes <, > and & in strings: no text can end the
	// script elements below
	src, err := json.Marshal(string(script))
	if err != nil {
		return nil, err
	}
	prelude, err := json.Marshal(workerJS)
	if err != nil {
		return nil, err
	}
	cfg, err := json.Marshal(map[string]any{"origin": origin, "canvas": canvas})
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(`<!DOCTYPE html><html lang="` + html.EscapeString(lang) + `"><head><meta charset="utf-8"><title>view</title></head><body>`)
	b.WriteString(`<script type="application/json" id="ewiki-config">`)
	b.Write(cfg)
	b.WriteString(`</script><script type="application/json" id="ewiki-worker">`)
	b.Write(prelude)
	b.WriteString(`</script><script type="application/json" id="ewiki-plugin">`)
	b.Write(src)
	b.WriteString(`</script><script nonce="` + html.EscapeString(nonce) + `">`)
	b.WriteString(frameJS)
	b.WriteString(`</script></body></html>`)
	return b.Bytes(), nil
}
