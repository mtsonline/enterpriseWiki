// Package sdkhost is the host of SDK plugins (plugin model, phase P3a): it
// starts the program of a plugin as a process of its own, hands it a
// one-time start secret, answers its handshake, starts it, watches its
// signs of life and restarts it after a crash, with growing waits, until
// it crashes too often and is switched off with the reason.
//
// Security of the connection (concept 5.2, contract section 3):
//
//   - Each plugin gets a directory of its own (0700) with two Unix
//     sockets: the host's (the plugin calls the host) and the plugin's
//     (the host calls the plugin). Both are 0600.
//   - The start secret (32 random bytes) goes only through the standard
//     input of the process, never through the environment or the command
//     line; the handshake compares it in constant time, once.
//   - On both sockets the kernel tells who is at the other end
//     (SO_PEERCRED): the host accepts and dials only the process it
//     started. Another process of the same user cannot pose as the plugin.
//   - After the handshake every call in both directions carries the
//     session in the metadata "ewiki-session".
//   - The process gets an environment of its own (no variables of the
//     wiki, such as passwords of the database) and its own process group.
//   - Limits: open files (rlimit), size of messages, calls at the same
//     time and time per call.
//   - Landlock confines the process (sandbox.go): files only in its own
//     directory and what it needs to run, no TCP, no signals to the wiki.
//     Without Landlock a plugin starts only if the operator allows it.
//
// The host runs on Linux only (it relies on SO_PEERCRED and process
// groups). Installing, granting and managing SDK plugins come in later
// phases (P4, P5); this package is what they build on.
package sdkhost

// SandboxArg is the first argument with which the wiki's program is
// started as the launcher of a plugin's sandbox (see SandboxMain).
const SandboxArg = "__ewiki-sdk-sandbox"
