# Enterprise Wiki – Plugin SDK

> Deutsche Fassung: [README.de.md](README.de.md)

**Status: under construction (preview).** The contract is a **draft for review**:
[`proto/ewiki/plugin/v1`](proto/ewiki/plugin/v1) (services `Host` and `Plugin`, the manifest and the action register),
with examples in [`proto/examples`](proto/examples). Nothing in it is stable before SDK 1.0.

What exists so far (phase P3a):

- the Go code of the contract, generated with `go run ./tools/protogen` (no protoc needed; `-check` tells whether it is
  current);
- [`plugin`](plugin): `plugin.Serve` runs a plugin written in Go. The host starts the plugin's program and writes one
  line of JSON to its standard input: the one-time start secret and two Unix sockets (the host's and the plugin's).
  The plugin proves the secret in `Host.Hello` and gets a session that every call in both directions carries. When the
  host closes the standard input, the plugin ends;
- `plugin.ServeHTTP` answers the plugin's actions with an ordinary `http.Handler`; `plugin.Call` gives the person and
  the call token of the request, and `plugin.ForCall` makes calls to the host act for that person;
- the basic calls to the host (`Host.CheckPermission(s)`, `GetSettings`, `GetLicense`, `Status`, `Translate`): with a
  call token they act for that person (only within the rights confirmed for the plugin), without one for the plugin's
  own account. A plugin can only ask about the core's permissions (`core.…`) and its own (`<plugin-id>.…`); an
  unknown or expired call token is refused, never treated as the plugin account;
- the sandbox: the host confines every plugin with Linux Landlock. A plugin may read and write only in its own
  directory (its working directory, `HOME` and `TMPDIR`), read and run programs in the system's program directories,
  read the certificates and time zone data in `/etc`, and use `/dev/null` and the random devices. A seccomp filter
  adds, on every kernel: only Unix sockets (no TCP, no UDP), signals only to the plugin itself, no ptrace, no io_uring;
- outgoing connections: `Host.HTTPClient` goes through the host's proxy, which lets through only the targets the
  administrator confirmed (`net:<host>[:<port>]` in the manifest; without a port only 443). HTTPS runs through a
  tunnel, so the host never sees its content; plain HTTP is forwarded. The host resolves names itself and refuses
  internal addresses unless the administrator allowed them;
- `manifest.Load` reads `plugin.yaml` and checks it like the host: no unknown fields, every name in the plugin's
  namespace, action paths only below the plugin's part of the API, known grants, valid schemas;
- [`examples/hello`](examples/hello): the smallest plugin, with its actions: `GET greeting` for everyone signed in and
  `POST echo` with its own permission and a body the host checks against the schema in `plugin.yaml`; a note shows the
  other methods (`PUT`, `PATCH`, `DELETE note`). `GET categories/{category}/summary` and
  `GET elements/{element}/summary` need its permission on that category or element (`category_param` in the
  manifest); the host checks it, and the plugin asks the host about another permission there. `POST forget` is a
  critical action (`safety.recent_sign_in`): the host lets it through only after a fresh sign-in, never with an API
  key. Its settings show `Host.GetSettings`, `ValidateSettings` and
  `SettingsChanged`: the host checks the schema, the plugin its own rule.

To run a plugin in a wiki before packages exist, use the development mode: enter the program and its `plugin.yaml` in
`plugins.sdk_dev` of the wiki's `config.yaml` (see the administrator's guide on plugins). The administration then lists
the plugin and offers a form to try its actions; `ewiki plugin sdk call` does the same on the command line.

A plugin is installed in a wiki as a package (`.ewp`): built and signed with `ewiki-plugin`, installed under
*Administration → Plugins* or with `ewiki plugin sdk install` (see the administrator's guide on plugins).

## A new plugin: `ewiki-plugin`

The tool of the SDK runs without a wiki. The SDK is not published as a module yet: build the tool from a checkout
(`cd sdk && go build -o /usr/local/bin/ewiki-plugin ./cmd/ewiki-plugin`) and point new plugins to the checkout:

```sh
ewiki-plugin new --sdk PATH/TO/sdk acme.timesheet   # builds and passes lint and its tests
cd acme.timesheet && go mod tidy && go test ./...
ewiki-plugin lint .                       # check it like the wiki, and the rules of the project
ewiki-plugin test .                       # run it as the wiki does
mkdir -p dist/bin/linux-amd64 && cp plugin.yaml dist/
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/bin/linux-amd64/acme.timesheet .
ewiki-plugin pack dist acme.timesheet.ewp
ewiki-plugin sign acme.timesheet.ewp YOUR.key   # ewiki-plugin keygen YOUR makes the key
```

- `new` writes `plugin.yaml`, `main.go` with a first action, `main_test.go`, `go.mod` and a `README.md`; it never writes
  into a directory that is not empty. `--sdk DIR` uses a local copy of the SDK.
- `lint` reads `plugin.yaml` exactly as the wiki does and adds the rules of the project: every text in English and
  German (also the titles of the settings), a permissive licence, migrations numbered without a gap and only with a
  database of their own, no key or token in the directory, `gofmt` and `go vet`. Texts and licence are warnings for
  plugins of others; `--strict` makes them errors.
- `test` builds the plugin and starts it as the wiki does: handshake with the SHA-256 of `plugin.yaml`, `Start`,
  `Ping`, every `GET` action without parameters as a signed-in person (status and response schema as the manifest
  says), `Stop`, and the end of the process when its standard input closes. Package `plugintest` does the same in
  the plugin's own Go tests.

The SDK will be the stable interface for plugins that run as their own, isolated process next to Enterprise Wiki:
a versioned contract (`ewiki.plugin.v1`, Protobuf over gRPC on a Unix socket), signed packages, permissions that an
administrator approves at installation, and a long stability promise for each major version.

Until it is ready, plugins are **core plugins**: they are compiled into the wiki and use `internal/coreplugin`, which
changes together with the core (see [docs/en/developer/plugins.md](../docs/en/developer/plugins.md)).

## License

Unlike the rest of the repository, this directory is licensed under the
[Apache License, Version 2.0](LICENSE), so that plugins of other vendors can use their own license.
