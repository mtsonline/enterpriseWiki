# Test routine: function, load, security

**English** · [Deutsch](README.de.md)

`tests/qa` checks a **running** instance from the outside, through the same HTTP API and the same WebSocket as the browser. It complements the Go tests (`go test ./...`) and the browser tests (`web/tests`): there every feature is checked on its own, here everything at the same time, under load and from the view of an attacker.

> **Never start it against a productive wiki.** The tests create and delete content and accounts, lock accounts, send very large requests and load the server until it no longer answers in time. Targets outside your own computer or private networks require `-force`.

> **Treat results as confidential.** `report.md` and `pentest.json` describe open vulnerabilities. They do not belong in the repository or in public tickets (see `SECURITY.md`).

## Quick start

```bash
tests/qa/local.sh              # everything, on a fresh throw-away instance (about 25 minutes)
tests/qa/local.sh functional   # only one part: functional | load | pentest
EWIKI_QA_PROXY=caddy tests/qa/local.sh   # the same behind the reverse proxy of the Docker setup
```

**Always run both variants** – without proxy (the wiki alone) and with `EWIKI_QA_PROXY=caddy` (TLS, HTTP/2, compression, forwarded addresses as in operation) – and choose a separate working directory for the second (`EWIKI_QA_WORK`). The proxy runs with the same handler as `docker/caddy/Caddyfile`; only two things differ that a test on one computer needs: certificates of its own certificate authority instead of ACME, and the proxy trusts the addresses of the virtual users from the test computer. `caddy` must be in the `PATH` (or `EWIKI_QA_CADDY=/path/caddy`; without a package: `go install github.com/caddyserver/caddy/v2/cmd/caddy@latest`).

`local.sh` creates its own PostgreSQL instance and database, builds the wiki from the checkout, starts it, runs the tests and cleans up again. Results: `$EWIKI_QA_WORK/results` (default `/tmp/ewiki-qa/results`): `report.md` and the raw data as JSON. Requirements: Go, Node.js (for the build), PostgreSQL (`initdb`), for the static checks `govulncheck` and `gosec`.

Against an existing test instance:

```bash
cd tests/qa && go build -o qa .
export EWIKI_QA_ADMIN_PASSWORD=…          # password of the administrator
./qa all -base http://127.0.0.1:8080 -spoof-ips -server-pid "$(pgrep -f 'ewiki serve')"
```

## What is checked

| Command | Content | Result |
|---|---|---|
| `seed` | QA area with a copy of the demo (all element types), private and public area, groups `qa-editors`/`qa-readers`, 100 accounts (4 of 5 may edit) | `world.json` |
| `functional` | All accounts sign in at the same moment and go through every feature: sign-in, navigation, all element types, search, pages (versions, translation, moving, trash), drafts, templates, files, media, blog, FAQ, events, processes, properties, comments, reactions, favourites, watching, API keys, live editing, permissions. Steps with a race start for everyone at the same time: saving the same page (exactly one wins), event with limited places, a case with many approvers | `functional.json` |
| `load` | Stages with an increasing number of simultaneous users (guests, readers, editors, live editors), response times per feature (p50/p95/p99), error rate, CPU and memory of the wiki; afterwards a spike test (N requests at the same moment) | `load.json` |
| `pentest` | About 100 checks according to OWASP WSTG v4.2, ASVS 4.0.3 and API Security Top 10 2023, each with severity and CVSS 3.1 vector: configuration, sessions, sign-in, access control (all routes from `docs/en/developer/api.md` as guest, reader and editor with the IDs of private objects), XSS, injection, uploads, SSRF, CSRF/CORS, WebSocket, business logic, resource consumption | `pentest.json` |
| `static` | `govulncheck`, `gosec`, `npm audit`, `go vet` (as in the CI) | `static.json` |
| `report` | report from all result files | `report.md` |
| `cleanup` | removes QA area, accounts and groups | |
| `scale-seed`, `scale` | the scale test of a very large wiki, only through `local.sh scale` (see below) | `scale-seed.json`, `scale.json` |
| `live` | live collaboration of many working groups: editors and whiteboards in pages, on many pages at once (`local.sh live`, see below) | `live.json` |

`all` runs `functional`, `load`, `pentest`, `static` and `report`, each after a fresh `seed`. The penetration test comes last because it leaves locked accounts and large log entries behind.

## A very large wiki (`local.sh scale`)

```bash
tests/qa/local.sh scale                       # 100 000 categories, 500 000 pages, 2 million revisions
EWIKI_QA_SCALE=0.1 tests/qa/local.sh scale    # a tenth of it (needs about a tenth of the space)
```

How the wiki answers when it is very large. `qa scale-seed` creates an area, a template page with properties and the rules through the API. `scale.sql` multiplies these rows directly in the database: categories in up to 10 levels, pages with 4 revisions each and a German translation of every second page, the search index, 5000 people in 200 groups, 20 000 rules (a fifth for the QA readers) and rules of single pages, properties. Then the wiki starts again, and `qa scale` measures as a guest, as a person with few rights and as an administrator: page, category, its pages, latest pages of the whole area, search, recently changed, dashboard, properties report, navigation tree, creating and saving a page, moving a large subtree, and how long a new or removed rule takes until it applies.

`scale.sql` writes directly into the tables with triggers switched off and refuses a second run: only for the throw-away database of `local.sh`, never for a real wiki. With its own PostgreSQL instance, `local.sh` also writes `scale-queries.txt` (the 20 most expensive statements, `pg_stat_statements`) and `scale-plans.txt` (plans of statements over 250 ms, `auto_explain`). The report gets the section "Large wiki".

## Live collaboration under load (`local.sh live`)

```bash
tests/qa/local.sh live
EWIKI_QA_LIVE_STAGES=1x50x6,200x10x6 EWIKI_QA_LIVE_HOLD=10m tests/qa/local.sh live
EWIKI_QA_LIVE_OFFICE=50x4,200x4 tests/qa/local.sh live
```

As in a large company, many working groups work live at the same time, each in its own instance of a page: the editor of the page and the whiteboards (drawings) shown in it, and on many pages at once. A stage is *pages* x *instances per page* x *persons per instance* (`-live-stages`, default `1x1x5,1x20x6,10x10x6,50x10x6`). Every person keeps a connection to the room of their instance and writes without pause for `-live-hold` (default 60 s): changes (`-live-rate`, 3 a second in the editor) and the cursor or pointer. Measured per stage: the time from a change to each other person of the group (p50, p95, p99, maximum), changes that never arrived (each sender numbers them), gaps of more than a second in the stream of a person, connections that failed or broke off, CPU and memory of the wiki. A stage passes with p95 ≤ 100 ms, p99 ≤ 250 ms, maximum ≤ 1 s and nothing lost, no gap and no broken connection. The report gets the section "Live collaboration".

Office documents (`-live-office`, default `10x4,50x4`: *documents* x *persons per document*): the routine starts a small office server of its own (discovery and proof key) and sets it up in the wiki for the time of the test. Each person opens the document; the office server then talks to the wiki as a real one does over WOPI: CheckFileInfo for each person, Lock, GetFile, a save every 2 seconds (PutFile), RefreshLock, Unlock. At the end the wiki must hand out exactly the last saved version. A stage passes without a failed request and without a lost save.

## Live collaboration in a cluster (`local.sh cluster`)

```bash
tests/qa/local.sh cluster
EWIKI_QA_LIVE_STAGES=10x10x6 EWIKI_QA_LIVE_HOLD=5m tests/qa/local.sh cluster
```

The routine starts three nodes of one cluster on this computer: the same database and files, each node with its own port (`18080`–`18082`) and its own port of the cluster network. Each node joins with a token, as an administrator does it (`ewiki cluster token`, `ewiki cluster join`). The persons of a group are spread over the nodes (`-live-nodes`), so every change goes from node to node. The stages and thresholds are those of `local.sh live`.

A last stage (1 page x 10 instances x 6 persons) stops the third node after a third of the time (`-live-fail-node`, `-live-fail-pid`). Every person whose connection broke connects to another node. The stage passes when no connection failed at the start, at least one broke off, every broken one came back and the slowest within 10 seconds. This stage measures the switch; it does not count changes lost during the switch.

## Important switches

| Switch | Meaning |
|---|---|
| `-users N` | number of QA accounts (default 100) |
| `-spoof-ips` | every virtual user gets its own address (`X-Forwarded-For`). The instance must trust the test computer (`server.trusted_proxies`), otherwise the limit of 30 sign-ins per address in 5 minutes applies |
| `-ca FILE` | certificate authority of the test instance behind a proxy with its own certificates (also `EWIKI_QA_CA`); the connections then use HTTP/2, live editing WebSocket over HTTP/1.1 |
| `-server-pid PID` | process of the wiki on the same computer: CPU and memory in the report, memory checks in the penetration test |
| `-stages 100,500,…` | simultaneous users per load stage |
| `-hold 40s`, `-think 5s` | measuring time per stage, average think time between two requests |
| `-collab 0.1`, `-guests 0.3` | share of live editors and guests |
| `-spike 10000` | requests at the same moment (0: off) |
| `-notify-ops` | include comments and case starts in the load mix (they notify many people; default off) |
| `-routes FILE` | route list for the access-control run (default `docs/en/developer/api.md`) |

## Rate limiting and the tests

The wiki limits requests per account and per address (expert settings, `core.rate.*`). The routine works **with** these limits, not around them:

- **Functional and penetration test** run with the defaults of the wiki. If it answers with `429`, the checks wait the stated time and repeat the request – like a well-behaved client. The checks of the limits themselves (`API4-RATELIMIT`, `ATHN-RATE`, `BUSL-ACCESSREQ`) do not wait.
- **Load test:** the virtual users share the QA accounts (10 000 users on 100 accounts: every account stands for 100 people). For the duration of the load test the routine therefore raises the limits **per account** by this factor and restores them afterwards (`PUT /api/v1/admin/limits`). The limits per address stay unchanged: every virtual guest has its own address. The report shows rejected requests (`429`) separately from errors.
- Whoever wants to switch the limits off completely (pure throughput test) sets `server.rate_limit.disabled: true` in the test instance.

## Target values of the load test

A stage passes if reading p95 ≤ 500 ms, writing p95 ≤ 1000 ms, live editing p95 ≤ 250 ms and the error rate ≤ 0.1 % (`targets` in `load.go`). These are assumptions of this routine; adapt them there for a project with its own requirements.

For reliable capacity figures start the load generator on a **second computer** (`-base http://testserver:8080 -force`): on one computer, wiki, database and generator share the CPU.

## Adding new features

- **Functional test:** add a step in `journey()` or `editor()` (`functional.go`), with `v.want(area, name, response, expected status…)`.
- **Access control:** new routes are automatically in `docs/en/developer/api.md` and therefore run in the pass. For new kinds of private objects add an entry in `seedPrivate()` (`pentest.go`) with a marker text and add the ID to `priv.IDs`.
- **Security check:** write a check with `check{id, area, title, refs, sev, vector, fix}` and `p.verdict(…)`. Severity and CVSS vector apply to the case that it fails.
- **Load:** add the feature to the mix of `user()` (`load.go`); start names with `read:` or `write:`.

## Limits

- The proxy variant checks the interaction with the reverse proxy (addresses, compression, WebSocket, HTTP/2), not its certificate retrieval (ACME) and not HTTP/3. With HTTP/2 the load generator bundles many users onto few connections; real browsers open one per user.
- An HTTP test does not see script in the browser (DOM-based XSS): browser tests and a browser scanner (e.g. OWASP ZAP) complement this.
- Sign-in is checked by the Go tests with replicated providers and additionally against real Keycloak (OIDC, SAML) and OpenLDAP (`tests/auth/start.sh`, CI job "auth"); office servers run for real in the CI job "office". SCIM clients are only replicated so far.
- An automatic test does not replace a penetration test by an independent body, as certifications require.
