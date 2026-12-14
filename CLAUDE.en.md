# Rules for working on Enterprise Wiki

> Translation of [CLAUDE.md](CLAUDE.md). If the two differ, the German version applies.

This file applies to everyone working on the repository: humans and AI agents. `AGENTS.md` points here; there is only this one source. Changes to this file need the approval of the project owner.

Enterprise Wiki is a secure and flexible alternative to traditional enterprise wikis and CMS systems: a single Go program (`ewiki`), PostgreSQL, frontend in TypeScript. Overview: `README.md`, structure: `docs/en/developer/architecture.md`, where is what: `docs/en/developer/code-guide.md`.

## 1. Principles

In every conflict this order applies: security, no data loss, stability, accessibility, speed, comfort.

- **Security first. Vulnerabilities are taboo.** Every input is hostile until it has been checked. Permissions are checked in the server, never only in the interface. Viewing as another person (`--as`) never shows more than the permissions of the signed-in user allow.
- **No data loss.** Nothing someone has entered gets lost, not even on overload, abort or crash.
- **Consequences in the same transaction.** What follows from a change (notification, e-mail, queue entry) is stored with it in the same transaction (`Notify.SendQ`, `Mail.Enqueue`, `Content.OnChangeDurable`, `Content.TouchTx`). Follow-up work must tolerate repetition.
- **Every feature on all paths:** API, CLI and interface. **All** CLI commands go through the API path (`serveInProcess`), so permissions, checks and audit are the same. Exceptions only with documented approval of the project owner; the approved ones are listed in `internal/cli/direct_test.go`.
- **Accessibility** according to the current WCAG version, level AA (as of 13 Nov 2026: WCAG 2.2), in every view; checked with axe in the browser tests.
- **Fast:** no queries in loops, limits for everything that can grow. Limits belong in the expert settings (`limits`); plugins register theirs in the manifest.
- **Modular:** features outside the core are plugins. **Core plugins** are compiled in, run in the wiki process and may use internal packages (`internal/coreplugin`, `@ewiki/coreplugin`); this interface has no stability promise. **SDK plugins** run as their own isolated process and only use the stable SDK (`sdk/`, own Go module under Apache-2.0, under construction).
- **Pro** (decision of the project owner of 13.12.2026): Pro plugins live in `pro/`, each in `pro/plugins/<id>/` with its own Go module. They are SDK plugins and use only `sdk/`, never the core; the core never uses anything from `pro/` and never compiles it in. The CI checks both (`go run ./tools/procheck`). `pro/` is source-available, not open source, and has its own license (`pro/LICENSE`). The same CLA applies to contributions there.
- **Honest:** what the interface shows or the documentation describes exists and works as one expects. No simulations, no dummies, no announcements presented as features.
- **Foreign product names:** names of competing products only appear in import functions for the respective system, their tests and coverage comparisons, nowhere else. Names of systems the wiki connects to (for example office servers, sign-in providers, directory services, chat services) are allowed.
- **Namespaces:** everything a plugin registers (routes, permissions, settings, events, actions) carries its plugin ID; instances are called `plugin-id/instance-id`; `core.` is reserved for the core.
- **Secrets:** default `plain`. Encryption is always selectable, never mandatory.
- **Configuration** (decision of the project owner of 05.12.2026, replaces the one of 13.11.2026): everything that can be changed in the interface lives in the database, on a single node as in a cluster. `config.yaml` always counts and holds the start (database, addresses, paths, vault), the switches an administrator account alone must not turn on (e.g. `plugins.macros`), and optional fixed values; these are locked in the interface (“set in config.yaml”). The interface, the API and plugins never write `config.yaml`. Export and import use a settings file of their own (`kind: settings`), with secrets only as placeholders.

## 2. Dependencies and licenses

- Always the newest stable version. Renovate updates; the CI fails if an update is open for longer than 7 days.
- Everything delivered, except the code in `pro/` itself, is under a permissive license (the dependencies of the Pro plugins as well): MIT, MIT-0, BSD, 0BSD, Apache-2.0, ISC, Zlib, Unlicense, CC0, BlueOak-1.0.0, Python-2.0, BSL-1.0 (0BSD, MIT-0, BlueOak-1.0.0, Python-2.0 and BSL-1.0: approved by the project owner on 11.12.2026), for data, images and icons also CC-BY-4.0 with attribution in the notices (approved on 11.12.2026), for data also Unicode-3.0 (approved by the project owner on 22.11.2026, e.g. names of emoji from Unicode CLDR), for the PKCS#11 header of the helper program `ewiki-pkcs11` also the permissive license of the p11-kit header (the notice is kept; approved by the project owner on 06.12.2026), for `pg_dump` in the Docker images (backups) also the PostgreSQL License (approved by the project owner on 09.12.2026). This also applies to fonts, images and icons; fonts are under OFL-1.1 or one of the licenses named. Fonts are delivered by the wiki itself, never loaded from other servers. For OFL fonts with a reserved name, check before subsetting or converting whether they must be renamed. Tools that only run when building or testing and are not delivered are exempt. `go run ./tools/notices -check` checks the Go modules.
- New libraries only with a reason in the pull request and the plan; check the state of maintenance beforehand. Permissive, well maintained libraries may be added this way without asking first (decision of the project owner of 11.12.2026). Prefer the Go standard library.
- **Patents are not infringed.** Only use methods and libraries with a known patent situation, preferably standards with royalty-free commitments (e.g. NIST algorithms, IETF standards without restrictive IPR disclosures; check the IETF IPR database). When in doubt, report first instead of building it in. Before the first release a patent attorney reviews the core areas.

## 3. Working in the repository

- `main` is protected and always runs. Work happens on a branch; every change comes through a pull request.
- **Merging only with a green precheck and a green CI.** A pull request with approved tasks is merged as soon as both are green, without waiting for a further approval (decision of the project owner of 11.12.2026). Dependency updates by Renovate are merged automatically when all required checks are green.
- Exactly one branch and one session per task. Fetch `main` before starting. Do not bring forward anything from later steps that have not been approved yet.
- **Only one open pull request at a time** (decision of the project owner of 26.11.2026): `main` requires an up-to-date branch. Otherwise every merge forces all other open pull requests to be brought up to date with `main` and to run the whole CI again. Further finished branches wait as branches on GitHub, without a pull request: every branch is pushed right after each commit, so nothing is lost when a working environment goes away (decision of the project owner of 01.12.2026). Merged branches are deleted. Once the open pull request is merged, `main` goes into the next branch, the precheck runs, and only then its pull request is opened. Exception: dependency updates by Renovate.
- **Batch pull request** (decision of the project owner of 10.12.2026, saves time: one precheck and one CI instead of one per branch): several finished branches may be merged into a batch branch, checked together and merged as one pull request, with a merge commit instead of a squash, so every task stays visible and revertible on its own in `main`. Every task keeps its branch; a problem found is fixed in the branch it comes from and merged in again, a problem that only comes from the combination is fixed in the batch branch with a clear commit message. The pull request names every branch it contains with its description. A branch waiting for a decision does not go in.
- Report contradictions between code, documentation and plans immediately instead of deciding silently. Ideas for improvement likewise.
- **No standstill** (decision of the project owner of 11.12.2026): when a task waits for an answer, the work goes on with the next approved item of the roadmap and the open items. The order may be changed when another one makes more sense; this is noted in the progress.
- Contributions by AI agents are marked openly (co-author line in the commit, note in the pull request).
- Commit messages in English, short, in the imperative or as a summary of the feature.
- Pull requests use the template (`.github/pull_request_template.md`) including the CLA.

## 4. A feature is only done with

1. API, CLI and interface.
2. Tests: Go tests (unit and API integration), browser test for the flow in the interface.
3. Translations German and English (`TestLocaleParity` checks that none is missing), also the error messages of the server (`internal/apperr/locales`, checked by `go test ./internal/apperr`).
4. Documentation in German and English: API reference for routes, user guide, admin documentation for operations and security, roadmap.
5. Demo content where the feature shows something.
6. Every route carries an action ID following the namespace rule as a comment (preparation for the action registry); existing routes are brought up to date.

### Database

- **Until the first release:** new columns and tables directly in the `0001` files (`internal/db/migrations/…/0001_*.sql`); no migrations for old states.
- **Build tables so that as few changes as possible are needed later:** fixed columns for what needs indexes or check constraints; additional data (e.g. from plugins) as JSON. Plugins have their own tables and their own migrations.
- **From the first release:** necessary migrations run automatically on start, forward only, with a backup beforehand. The CI tests the upgrade from every released version. What is replaced is deleted at the earliest in the following version, because in a cluster old and new nodes run at the same time for a short while. No going back to older versions; that is what the backup is for.

## 5. Tests

- **Every feature is tested in real operation.** Replicated counterparts for other systems only exist in tests, and in addition to runs against real test systems. Tests check whole flows, for example: a workflow is started, decided and completed; sign-in also works with a passkey. These are examples, not an exhaustive list.
- Tests run with the newest stable versions of Go, Node.js and PostgreSQL, locally as in the CI.
- Tests are independent and deterministic: no fixed waiting times, no reliance on order or time of day where it can be avoided. The CI runs with the race detector.
- Every API route is used by the interface or a documented script (`checkRouteCoverage` in `internal/server/integration_test.go`). Exceptions there only for calls from outside (sign-in providers, SCIM, office servers).
- A fixed bug gets a test that would find it again.
- No control is covered by another element (overlap check in the browser tests); images reserve their size before they load (`imgsize.test.ts`).

## 6. Commands

Before every pull request: `scripts/precheck.sh` (quick checks first, then the Go and browser tests as in the CI, side by side and each with its own database). Parts: `fast`, `go`, `e2e`, `a11y`, `security`, `docker`, `all`. At the end, look at every failed part. The single commands:

```bash
scripts/precheck.sh                     # fast + go + e2e; logs per part in /tmp/ewiki-precheck.*
./scripts/build.sh                      # build frontend and program (bin/ewiki)
gofmt -l .                              # must be empty
go vet ./...
go run ./tools/genplugins               # after new or removed plugins; commit the result
go run ./tools/notices -check           # licenses of the Go modules
go run ./tools/docscheck                # docs complete in German and English, links valid, named identifiers exist
go run ./tools/traps                    # trap tests: deliberately built-in bugs must make the tests fail
(cd sdk && go run ./tools/protocheck)   # plugin contract compiles; action register and manifests match it

# Go tests; with a database also the API integration tests
EWIKI_TEST_DATABASE_URL=postgres://USER:PASS@localhost:5432/DB?sslmode=disable go test -race ./...

# Security
scripts/govulncheck.sh
GOTOOLCHAIN="$(go env GOVERSION)" go run github.com/securego/gosec/v2/cmd/gosec@latest -quiet -exclude-generated -exclude-dir=web -conf .gosec.json ./...   # with the Go version of the repository
(cd web && npm audit --audit-level=low)

# Frontend
cd web && npm run typecheck && npm run test:unit
(cd web && EWIKI_E2E_URL=http://localhost:8080 npm run test:a11y)   # quick accessibility check (axe, overlap, 3 widths, light/dark, wide font; a few minutes), after every change to layout, CSS or theme
EWIKI_E2E_URL=http://localhost:8080 EWIKI_E2E_REQUIRE_AXE=1 npm run test:e2e   # against a freshly set-up wiki

# Complete check from outside (function, load, pentest), always both variants
tests/qa/local.sh
EWIKI_QA_PROXY=caddy EWIKI_QA_WORK=/tmp/ewiki-qa-caddy tests/qa/local.sh
```

The browser tests build on each other and only run completely. Before a release, the test routine `tests/qa`, all security checks, the trap tests (`tools/traps`) and the independent review by an agent without the development context run in addition.

## 7. Clean code, without warnings

Build, `go vet`, gosec, type check and tests run without warnings. An exception only stands with a reason directly at the place (`// #nosec G… -- reason`). An overview of all exceptions is generated automatically; the CI checks that it is up to date (introduced with phase 1).

The code is tidy, state of the art and written for people (decision of the project owner of 26.11.2026). Whoever reads it for the first time should understand it and find it exemplary:

- **Clear names and structure:** files, types and functions are named after what they do, never after milestones or order (not `api_m6.go`, `part2.go`). A function has one task. No dead leftovers, no duplicates, no commented-out code.
- **Comments in English, simple and easy to follow:** every package has a package comment, every exported function and every flow that is not obvious has a comment. Comments explain why something is so and which rule applies (security, limit, transaction), not line by line what the code says anyway.
- **Developer guide** (`docs/de/developer/code-guide.md`, `docs/en/developer/code-guide.md`): for every function, area and flow it says in which file it is and what happens there. Whoever is new or looks for a bug finds the right place quickly. Whoever adds, moves or renames code updates the guide in the same pull request. `go run ./tools/docscheck` checks that every file linked there exists and that every package and every plugin appears.

## 8. What never belongs in the repository

- Reports or `pentest.json` with open vulnerabilities (see `SECURITY.md`).
- The tool for generating license keys and its key.
- Personal data: real e-mail addresses, passwords, tokens, keys. Examples use `example.com`.
- Environment-specific things: local paths, private start scripts.

Docker images are only published privately for now.

## 9. Language

- Interface, documentation and guides always exist **in German and English**, complete and equivalent. German with "Sie". Short, clear sentences, plain language. Completeness is checked automatically (`TestLocaleParity`, `go run ./tools/docscheck`).
- Storage: `docs/de/…` and `docs/en/…` with the same file names. In the root directory the file without a language suffix is English, the one with `.de` German (for example `README.md` and `README.de.md`). Exception: `CLAUDE.md` is German, the translation is called `CLAUDE.en.md`. For legal texts (license, CLA) the German version is binding.
- Code, identifiers, comments, commit messages: English.

## 10. Planning

The project owner keeps the decisions and plans of the project outside the repository. Whoever works on behalf of the project owner reads the current decisions and the plan of the respective task before starting and records progress and new decisions there. This file summarises the permanently valid rules from them.
