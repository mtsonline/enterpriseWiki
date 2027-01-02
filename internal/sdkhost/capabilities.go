package sdkhost

import "slices"

// capabilities are the services of the host a plugin can rely on, as the
// manifest names them (requires, optional). Only a service the host
// registers is listed: a plugin that requires anything else does not
// start (concept P2: "if something is missing, the plugin does not start,
// and the administration shows why"). Calls of a listed service that the
// wiki does not answer yet say so plainly (codes.Unimplemented), never
// with a made-up answer; docs/*/developer/sdk-plugins.md names them.
var capabilities = []string{
	"actions@1",     // requests to the plugin's actions (Plugin.HandleRequest)
	"connections@1", // Connections: the plugin's connections to other services; the proxy adds their credentials
	"content@1",     // Content: reading elements and categories as the person of the call may see them
	"events@1",      // Events.Subscribe; consequences go through the outbox of the own database
	"files@1",       // Files: the plugin's own file area, every file checked as an upload
	"host@1",        // Host: handshake, settings, permission checks
	"mandates@1",    // Mandates: acting later for a person, for what the person started in the plugin
	"media@1",       // Media: reading files of the media library as the person of the call may download them
	"people@1",      // People: people and groups as the person of the call may see them
}

// Capabilities returns the services of the host, sorted.
func Capabilities() []string { return slices.Clone(capabilities) }

// Offers reports whether the host offers the capability.
func Offers(capability string) bool { return slices.Contains(capabilities, capability) }
