# AGENTS.md — atualiza

atualiza (this repository, `open/vigia/atualiza`; atualiza.gutocarvalho.net) finds the software
that runs with a newer stable release upstream and tells the people who update it. One Go binary
on [goweb](https://gitlab.gutocarvalho.net/open/base/goweb), two processes from one image: the
**worker** (goweb `jobs`) runs a round every hour: it lists what runs (Kubernetes manifests in a
GitLab repository, hosts through a read-only SSH probe, a watch list), asks each upstream for its
latest stable release, and tells the people who update it by direct message on Mastodon (and the
channels set on the page). The **serve** process serves the panel (goweb sign-in, Mastodon roles
by default) and the API under `/api/v1`. State, schedule, queue and settings live in PostgreSQL
or SQLite (decision 0002). The README says what it does and how to install it; this file says how
to change it without breaking what the README promises. The standard it follows is
[open/base/go-app-template](https://gitlab.gutocarvalho.net/open/base/go-app-template); where
atualiza differs, the rule below says so and names the decision.

Before a merge request, run `scripts/pre-pr.sh` (the pipeline's gates, locally, in Docker) and follow
[CONTRIBUTING.md](CONTRIBUTING.md).

## Commands

```sh
gofmt -l .                  # must print nothing
go vet ./...
go test -p 1 ./...          # SQLite, offline: every server is faked
CGO_ENABLED=1 go test -p 1 -race -shuffle=on ./...   # what CI's go:race job runs (ci-templates go-test.yml)
# the same on PostgreSQL (CI runs both); locally, a throwaway server:
#   docker run -d --rm --name pg -e POSTGRES_HOST_AUTH_METHOD=trust -p 127.0.0.1:55432:5432 postgres:17-alpine
GOWEB_TEST_BACKEND=postgres GOWEB_TEST_POSTGRES='postgres://postgres@127.0.0.1:55432/postgres?sslmode=disable' go test -p 1 ./...
bash -n probe/atualiza-probe                 # CI checks the probe's syntax
shellcheck -s sh probe/install.sh            # the installer runs as root on other people's hosts
go install golang.org/x/vuln/cmd/govulncheck@v1.11.0 && "$(go env GOPATH)/bin/govulncheck" ./...
scripts/pre-pr.sh           # every CI gate, locally (Docker only); --quick while iterating
docker build --build-arg BUILD=local -t atualiza:local .
```

Run it: `go run . -dry-run` for one round that touches nothing, `go run . serve` for the panel
(http://127.0.0.1:8080), `go run . worker` for the rounds, each with
`ATUALIZA_CONFIG=config.example.yaml`: every setting and the lists are in that file, the
environment holds only secrets and where the process runs (`panel.env.example`,
`worker.env.example`, the README's Settings).

## Map

| Path | What it holds |
|---|---|
| `main.go` | the CLI: a round (`-dry-run`), `worker`, `serve`, `report-all`, `config`, `db`, `user`, `token`; flags; the worker's settings (`loadConfigFrom`); `-healthcheck` (`healthURL`) |
| `worker.go`, `watch.go` | the schedule and the queue (goweb `jobs`, `workerLease`); a round from start to end |
| `sources.go`, `sources_web.go`, `sshprobe.go`, `probe/` | what runs: Kubernetes manifests, the SSH probe (read-only forced command) and its installer, sources set on the page |
| `upstream.go`, `classify.go` | where each image's releases live; the version comparison (port of `versions.py`) |
| `state.go`, `store.go`, `importdb.go` | announced versions, the database (both engines, `Migrations()`), the SQLite import (`db import`) |
| `testdb_test.go` | `testDir`: each test's data directory and database, SQLite or (with `GOWEB_TEST_BACKEND=postgres`) PostgreSQL |
| `config_file.go`, `config_import.go`, `config_status.go` | `atualiza.yaml`'s lists (decision 0003, kept by 0007), `config import` from the old text files, what the worker last read |
| `config_settings.go` | `atualiza.yaml`'s settings (decision 0007): `fileKeys` (one key per 0.x variable), the file's view the loaders read, `*_env` rules, `refuseFormerEnv`, the panel's reload and last good copy |
| `config_v016_test.go`, `config_settings_test.go`, `testdata/production-settings.yaml` | 0.16.3's env readers verbatim, and the tests that production's file builds what they built |
| `monitors.go`, `web_monitors.go` | web monitors: `validate`, `conflict`, the Monitors page |
| `notify.go`, `channels_worker.go`, `credentials_worker.go` | message text, channels and sealed credentials on the worker's side |
| `web.go`, `settings*.go`, `webtexts.go`, `templates/`, `assets/` | the panel: its settings (`loadWebConfigFrom`), routes, security headers, panic recovery (`recoverPanics`), `renderError`, pages, settings, every page text in pt and en |
| `auth.go` | sign-in from goweb `auth` (Mastodon roles by default, OIDC or local accounts by `panel.sign_in`) |
| `api.go`, `api_write.go`, `openapi.yaml` | the API: reads, writes (`monitors:write`, `runs:write`), its contract |
| `metrics_test.go` | `/metrics` (goweb `metrics`, its decision 0018): only on the `panel.metrics.listen` listener, never on the app's port; labels are route patterns and check names, never a path. `newMetrics` and `health` are beside the health route; `logkit.Init` in the server and worker modes makes the log JSON |
| `apidocs_test.go`, `templates/apidocs.html` | `/api-docs`, the menu's API page: goweb `apidocs` (`handleAPIDocs` in `web.go`), people's own read tokens (goweb 0014) |
| `report.go` | reporting each round to a central platform (goweb `report`, decision 0005): what is sent, its limits, `report-all`; plugs in from its `init` |
| `version.go` | version `X.Y.Z-BUILD` from `VERSION` + CI build number; releases from `CHANGELOG.md` |
| `internal/relnotes` | copy of open/gcn/relnotes (its `sync.sh`, never by hand): `/release-notes` |
| `config.example.yaml`, `auth.example.yaml` | the settings file with every key (`TestExampleSetsEveryKey`), copied to `config/atualiza.yaml`; goweb's providers file, copied to `config/auth.yaml` (`TestAuthExampleLoads`) |
| `examples/` | `rules`, `watch`, `targets`: the old text files for `config import` (`TestExamplesParse`) |
| `docker-compose.yml`, `Dockerfile`, `.env.example`, `panel.env.example`, `worker.env.example`, `contrib/initdb/` | the README's install, with go-app-template's decision 0004 names: containers `atualiza` (the page) and `atualiza-worker`, and PostgreSQL; `./config` (atualiza.yaml, auth.yaml) at `/config` read-only in both, `./ssh` at `/ssh` read-only in the worker only; each container's secrets in its own env file (`panel.env`, `worker.env`: the page gets none of the worker's), `.env` only compose's own (database passwords, port, image); the database and role made on first boot. A new secret goes in its process's `*.env.example`; a new setting goes in the file |
| `deploy/k8s.yaml` | the example for Kubernetes, to copy into the repository that deploys; change it with the README |
| `testdata/` | goldens: the bot's posts, upstream answers |
| `standard_test.go` | the family's web rules: security headers, nothing inline, panics, body limits, healthcheck, both families, the bot's texts in pt and en |
| `VISUAL.md` | the visual standard (copy from open/base/ui) |
| `.gitlab-ci.yml` | shared security stage + tests on both databases + image build on `main` |
| `docs/decisions/` | decisions that are expensive to change (0001–0007); read them before undoing something that looks odd |

## Rules a change must keep

Rules 1–19 are the template's, in its order: what each means here, and where atualiza differs,
the decision that says why. Rules 20–30 are atualiza's own.

1. **Shared code comes from goweb, never copied** (goweb 0002, 0006). Schedule, queue, database
   opening, sealed secrets, credentials, notification transports, sign-in, API shape, tokens,
   config reload and the report types are open/base/goweb packages: fix them there, release
   goweb, `go get gitlab.gutocarvalho.net/open/base/goweb@vX` here. What the messages say stays
   here (`notify.go`, `channels_worker.go`). The look is the exception: copied from open/base/ui
   (rule 17).
2. **Config is YAML first** (decision 0007, superseding 0003; goweb 0011). `ATUALIZA_CONFIG`
   names `atualiza.yaml`: every setting that is not a secret (top-level keys for both processes,
   `worker:`, `panel:`) and the operator's lists (`targets`, `skip`, `rules`, `watch`), decoded
   strictly by both processes. Each key stands for one `ATUALIZA_*` variable of 0.x (`fileKeys`)
   and goes through that variable's checks: the loaders read the file's view (`view`), never
   `os.Getenv`. **No fallback since 1.0:** a former setting variable in the environment stops the
   start, naming the variable and the key, never the value (`TestFormerVariablesRefused`); a key
   the file leaves out takes its default (`TestFileIsTheOnlySource`). The environment keeps
   `envOnly` (where the process runs, the database, the fixed secrets) and the variables a
   configuration names; `TestEveryVariableIsAKeyOrEnvOnly` fails on any other `ATUALIZA_*` in the
   code. Other secrets keep their variable; a `*_env` key may name another, never another
   `ATUALIZA_*`, a `VIGIA_CENTRAL_*` one or one a second key names (`TestSecretEnvRules`). Errors
   name the key and never a value (`TestErrorsNeverShowValues`). Production's file must build
   what 0.16.3 built from its variables (`TestProductionWorkerSame016`,
   `TestProductionPanelSame016`, against `config_v016_test.go`): don't edit those readers.
   Reload: the worker takes lists at once, the panel `lang`; the rest is named as waiting for a
   restart (`TestWorkerSettingsWaitForRestart`, `TestPanelConfigReload`). A new setting: a
   `fileKeys` entry and a field in `config_settings.go`, its loader, `config.example.yaml`.
   Nothing instance-specific in the code (rule 21). How the lists are read and reloaded is rule 26.
3. **Both databases** (goweb 0010; decision 0002). `ATUALIZA_DB` is a postgres:// DSN or a SQLite
   path. SQL is written once: `?` placeholders through the store's `rdb`/`rtx` (rebound on
   PostgreSQL). A new PostgreSQL table or column is a new migration in
   `pgSchema`; migrations only append, a released one is never edited or reordered. **Differs in
   the order:** `Migrations()` runs goweb's `jobs`, `creds` and `notify` before `atualiza-1`, and
   `confkit` and `report` after it; that order is released and stays (decision 0006), so a new
   migration goes at the end. Every store test runs on both (`testDir` in `testdb_test.go`;
   `GOWEB_TEST_BACKEND=postgres` with `GOWEB_TEST_POSTGRES`); CI runs both.
4. **Sign-in is goweb's** (goweb 0003, 0004, 0007). Here: Mastodon roles by default, any OIDC
   provider, or local accounts (`panel.sign_in`, one key per variable `auth.FromEnv` reads; goweb's
   providers file stays its own file, `panel.sign_in.providers_file`, and its provider ids are
   never renamed); everyone let in sees the panel (viewer and up,
   `TestWebLoginAndTable`, `TestWebRoleDenied`, `TestWebLocalAccounts`). A form that changes
   something goes through `limitBody` and goweb's `CSRF` (`s.form`). Never write sign-in code here.
5. **Accounts end with their tokens** (goweb 0015). `atualiza user` runs goweb's local `CLI()`
   with `Tokens` set to the API's token file (`apiTokens`), so deleting an account revokes the
   tokens it made on the web (`TestUserDeleteRevokesTokens`). The CLI's accounts come from the
   panel's own sign-in config (`authConfig` in `web.go`, its local provider by `localProvider`),
   so the provider's id, `users_file` and `totp_level` are the panel's, and it refuses without a
   local provider (`TestUserCLI`, provider id `team`): run it with the panel's file and
   environment.
   Revoked sessions persist in `sessions.json` in `ATUALIZA_AUDIT_DIR`
   (`TestLogoutEndsTheSession`).
6. **The API follows goweb's standard** (goweb 0008, 0009,
   [api-standard.md](https://gitlab.gutocarvalho.net/open/base/goweb/-/blob/main/docs/api-standard.md);
   decisions 0001, 0004). `/api/v1` on `api.Router`; reads behind `RequireToken` (viewer), writes
   only behind `RequireScope` with a named scope; lists with `total/limit/offset`
   (`api.ParsePage`, `api.Window`), errors from `api.Error`, the common health answer.
   `openapi.yaml` is the contract, embedded and checked against the routes: change both in the
   same commit (`TestAPIContract`; `TestAPIReads`, `TestAPIWrites`). What may be written is rule 28.
7. **People make their own read tokens on `/api-docs`** (goweb 0014). goweb's `apidocs` page with
   `auth.WebTokens` (`handleAPIDocs`, `TestAPIDocsPage`): owned, read only. Write scopes only from
   `atualiza token add --scope`.
8. **Background work is in the worker, scheduled in the database** (goweb 0006). `atualiza
   worker`, same image, own container (`worker.go`, goweb `jobs`): it queues and runs rounds and
   the report, each inside `workerLease`. The page writes the schedule and queues "run now", and
   never runs a round itself (it holds no secret). Nothing in cron (`TestWorkerFirstTick`,
   `TestReportDue`).
9. **Notifications — differs: they are here.** atualiza's job is to tell people, so it uses goweb's
   `notify` (channels set on the page, the worker sends, atualiza formats its own text), the way
   rastreia does; no decision of its own. Kinds and formats are rule 29.
10. **Security headers on every response**, errors, assets, sign-in and the API included: strict
    CSP allowing only `'self'` (and the bar), without `unsafe-inline`, `nosniff`,
    `Referrer-Policy`, frame denial (`TestSecurityHeadersEverywhere`, `TestCSPAllowsOnlyTheBar`);
    no inline script, style or handler in any page (`TestPagesHaveNothingInline`). Loosen one
    directive only, with the reason beside it.
11. **No internal detail on a page or in an API answer.** Errors are logged; the visitor gets the
    translated status (`renderError`), the API `internal` (`apiFail`). Panics cost one request a
    500 (`TestPanicIsContained`).
12. **Reporting to vigia stays in `report.go`** (goweb 0013; decision 0005). It plugs in from
    its `init`: its queue table (`optionalSQLite`/`optionalPG`, after the store's), its start in
    the worker (`workerStarts`, which hooks `Store.afterRound`), `report-all` (`commands`) and its
    keys in atualiza.yaml (`fileKeys`, `fileHooks`: `worker.vigia_central.*`); nothing else calls
    it (`TestReportingPlugsIn`). **To remove it:** delete `report.go` and `report_test.go`, the
    `VigiaCentral` line in `workerYAML`, `worker.vigia_central` in `config.example.yaml` and
    `VIGIA_CENTRAL_TOKEN` in `worker.env.example` and `docker-compose.yml`.
    Off without `worker.vigia_central.url` (https, or http to loopback); `token_env` names the
    variable with the token (`VIGIA_CENTRAL_*`), read by the worker only, never in a log or an
    error. The worker queues the round (kind `round`,
    one key `last`) after the state is saved; a dry run queues nothing and a failed queue never
    fails a round. One function (`panelUpdates`, in `state.go`) builds the page's table and what
    is sent, fitted to the platform's limits (`TestRoundReportsToCentral`, `TestCentralRoundFits`,
    `TestNewReporterSettings`). No headless mode yet (decision 0005: the page is how a
    self-hosted atualiza is used).
13. **The healthcheck follows `ATUALIZA_LISTEN`** in every form (`healthURL`, `TestHealthURL`);
    never hardcode the port elsewhere.
14. **Timeouts and limits.** Server read/write/idle timeouts and a header limit (`web.go`); every
    handler inside `WriteTimeout`; every body limited (`limitBody` on forms, `MaxBytesReader` on
    the API and the settings forms; `TestFormBodiesLimited`); outbound clients with a timeout.
15. **Both languages** for every text: the panel's in `webtexts.go` (`TestWebLanguages`), the
    bot's messages too (`TestBotTextsInBothLanguages`).
16. **Container**: static binary, distroless nonroot (65532), read-only root, no capabilities,
    `no-new-privileges`, a memory limit for web and worker (docker-compose.yml).
17. **The look is [VISUAL.md](VISUAL.md)**, from open/base/ui: `assets/style.css`, `assets/fonts/`
    and `VISUAL.md` are ui's copies (its `sync.sh`, never edited here) and its `check.sh` must
    pass; app rules go in `assets/atualiza.css` (`TestWebAssets`, `TestFontsServed`).
    `panel.family` (`bolha` yellow, `gcn` red; rule 2) sets the accent
    (`TestFamily`).
18. **Tests run in CI for real**, offline (every upstream, GitLab, Mastodon and SSH host faked),
    on both databases. A test skipped in CI is a gap. A behaviour change comes with its test.
19. **Expensive decisions are written down** in `docs/decisions/`, in the same commit as the
    change. Read them before undoing something that looks odd.
20. **The version comparison is a port of `versions.py`** (the upgrade skills' triage script).
    The first cases in `TestClassify` come from running that script: don't change them to make a
    new rule pass. New behaviour gets new cases, marked as not in versions.py.
21. **Nothing instance-specific in the code.** Hosts, repositories, accounts, upstream exceptions:
    all in the config file (`config.example.yaml`). A rule that only makes sense for one deployment belongs in that deployment's
    config.
22. **The probe stays read-only and self-limiting.** It runs as root through a forced command, so
    it never takes arguments, never writes outside its lock file, and must give up (not wait)
    when `/etc/pve` doesn't answer.
23. **The SSH client never trusts a host it doesn't know** (`knownhosts`, no accept-new).
24. **A version is announced once.** The state is only saved after the messages went out; held
    alerts are not marked (`TestHeldAlerts`); `-dry-run` touches nothing (the database opens
    read-only, or in memory before the first real round).
25. **Secrets are sealed for the worker.** The page stores only sealed text and never shows a
    secret back; secrets never go in job payloads, results, logs or pages
    (`TestCredentialsPage`, `TestNotificationsPage`). The worker re-checks every value the page
    wrote before using it.
26. **The YAML's lists mean what the old text files meant** (decisions 0003, 0007): a YAML entry
    becomes the line the text file would hold and goes through the same parser
    (`config_file.go`); never add a check to one form only. `config import` refuses a YAML that does not read back to the
    same lists (`TestConfigImportMatchesTextFiles`). The worker takes a changed file only if it
    loads (goweb `confkit.Reloader`, last good copy in the database) and merges web monitors
    into a copy of the file's lists (`TestWorkerConfigReload`).
27. **Credentials never serve web monitors.** Lookups for monitors added on the page are
    anonymous on every upstream and never share the tag cache with a lookup made with a
    credential; a host token goes to its exact host only (`TestWebMonitorsAnonymousEverywhere`,
    `TestHostTokensStayOnTheirHost`).
28. **The API reads, and writes only web monitors and "run now"** (decision 0004). Writes
    (`api_write.go`) behind `RequireScope` (`monitors:write`, `runs:write`): Bearer only, never a
    session (`TestAPIWritesRefuseSessions`). A monitor written through the API goes through the
    page's checks and one write path (`validate`, `conflict` inside `UpdateMonitors`); the file's
    names and patterns answer 409 `managed_by_file`. A `json:` version address is whole only for
    a `monitors:write` token or an editor, shortened everywhere else, logs and audit included
    (`TestAPIWrites`). Channels, credentials and the schedule are never written through the API.
29. **Notification kinds are declared in goweb `notify`.** A kind needs its format in `sendTo`
    and `sendText` (`channels_worker.go`) and a test; without one it fails with "no format".
30. **The bot's posts don't change by accident.** `testdata/mastodon-posts.golden` pins them,
    through the environment's account and through an imported channel (`TestMastodonGolden`,
    `TestChannelPostsMatchLegacy`).
31. **The page can run several replicas** (decision 0008). Accounts, tokens and ended sessions are
    files in `ATUALIZA_AUDIT_DIR` or, with `ATUALIZA_AUTH_DB`, tables only the page's role
    reaches: the server and the `user` and `token` commands all go through `signInDB`, the worker
    refuses the variable. Nothing two replicas would disagree on stays in memory (`TestReplicas`):
    a change that reads before it writes compares again inside the transaction, as
    `UpdateMonitors` does (`TestMonitorsFromTwoReplicas`).

## Releasing

- `VERSION` holds `X.Y.Z`; CI adds the build number (`X.Y.Z-BUILD`, in the footer and in
  `/release-notes.json`). A fix is a patch, a new option or page a minor, a changed config format
  a major; docs, tests or CI alone need no bump.
- Every version needs its `## X.Y.Z — YYYY-MM-DD` entry in `CHANGELOG.md`
  (`TestChangelogHasVersion`). It is also the public `/release-notes` page: write it for the
  people who use the app. Unreleased work can sit under `## Unreleased`.
- Images go to `registry.gutocarvalho.net/images/atualiza` (never the project's own registry). Pin
  the immutable `X.Y.Z-BUILD` tag in deployments.
- Upgrading goweb: read its CHANGELOG, `go get ...@vX.Y.Z`, run both test rounds.
- Code, comments, commits and the README in English; the pages in pt and en. Small commits whose
  message says why.

## Security checks

CI runs the shared security stage from open/base/ci-templates (betterleaks 2, govulncheck and
trivy block; gosec, semgrep, hadolint, yamllint, shellcheck and poutine inform), then gofmt, the
probe's syntax, vet, the tests on both databases and govulncheck in the test job. There is no
`.betterleaks.toml` here, so betterleaks runs its default rules plus the stage's house rules.
`scripts/pre-pr.sh` runs the same gates locally, in Docker. Fix findings at the root; for a
false positive use a narrow `#nosec G### -- reason`, never a broader exception. Before a release
that touches sign-in, permissions, outbound requests, the probe or user content, also review it
by hand (`bolha-sec` modes 1+2): scanners don't see authorization.
