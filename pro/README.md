# Enterprise Wiki Pro

The Pro plugins of Enterprise Wiki. Each plugin lives in `pro/plugins/<id>/` with its own Go module, manifest, interface, translations (English and German), documentation, tests and traps.

- **SDK plugins only:** a Pro plugin uses only the SDK of the wiki (`sdk/`), never the packages of the core. The core never uses anything from `pro/` and never compiles it in. `go run ./tools/procheck` checks both, in the precheck and in the CI.
- **Checks:** `tests/pro/test.sh pro` builds every plugin against the SDK of the same commit and runs gofmt, go vet, the race detector, gosec, `ewiki-plugin lint --strict --license LicenseRef-Enterprise-Wiki-Pro` (the Pro licence of the plugin itself; its components stay permissive) and `ewiki-plugin test`. The precheck and the CI job *Pro plugins* run it.
- **In a wiki:** `tests/pro/wiki.sh pro` sets up a fresh wiki, runs every plugin in its development mode with the grants of its manifest and runs the plugin's tests with the build tag `wiki` against it. The precheck (part `go`) and the CI job *Pro plugins* run it.
- **License:** the code in `pro/` is source-available, not open source, and has its own license ([`LICENSE`](LICENSE)); the rest of the repository keeps its licenses. What a Pro plugin depends on and ships is under a permissive license like everything else the wiki ships.
- **Contributions:** the same CLA as for the rest of the repository applies.

German: [README.de.md](README.de.md).
