# AGENTS.md — atualiza

Notes for coding agents (and people) changing atualiza. The README says what it does and how to
install it; this file says how to change it without breaking what the README promises.

Before a merge request, run `scripts/pre-pr.sh` (the pipeline's gates, locally, in Docker) and follow
[CONTRIBUTING.md](CONTRIBUTING.md).

## What it is

A Go app with two processes from one image: the **worker** (goweb `jobs`) runs a round every
hour: it lists what runs (Kubernetes manifests in a GitLab repository, hosts through a
read-only SSH probe, a watch list), asks each upstream for its latest stable release, and tells
the people who update it by direct message on Mastodon (and the channels set on the page). The
**serve** process serves the panel (goweb sign-in, Mastodon roles by default) and the API under
`/api/v1`. State, schedule, queue and settings live in PostgreSQL or SQLite (decision 0002).

## Commands

```sh
gofmt -l .            # must print nothing
go vet ./...
go test -p 1 ./...    # offline: every server is faked in the tests (CI: CGO_ENABLED=0, so no -race)
GOWEB_TEST_BACKEND=postgres GOWEB_TEST_POSTGRES='postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable' \
  go test -p 1 ./...  # the same tests on PostgreSQL (docker run postgres:17-alpine)
bash -n probe/atualiza-probe
shellcheck -s sh probe/install.sh   # the installer runs as root on other people's hosts
```

## Map

| Path | What it holds |
|---|---|
| `main.go` | the CLI: a round (`-dry-run`), `worker`, `serve`, `config`, `db`, `user`, `token`; flags and environment |
| `worker.go`, `watch.go` | the schedule and the queue (goweb `jobs`); a round from start to end |
| `sources.go`, `sources_web.go`, `sshprobe.go`, `probe/` | what runs: Kubernetes manifests, the SSH probe (read-only forced command) and its installer, sources set on the page |
| `upstream.go`, `classify.go` | where each image's releases live; the version comparison (port of `versions.py`) |
| `state.go`, `store.go`, `importdb.go` | announced versions, the database (both engines), the SQLite import |
| `config_file.go`, `config_import.go`, `config_status.go` | `atualiza.yaml` or the three text files (decision 0003), `config import`, what the worker last read |
| `notify.go`, `channels_worker.go`, `credentials_worker.go` | message text, channels and sealed credentials on the worker's side |
| `web.go`, `web_monitors.go`, `settings*.go`, `webtexts.go`, `templates/`, `assets/` | the panel: pages, settings, every page text in pt and en |
| `auth.go` | sign-in from goweb `auth` (Mastodon roles by default) |
| `api.go`, `api_write.go`, `openapi.yaml` | the API: reads, writes (`monitors:write`, `runs:write`), its contract |
| `apidocs_test.go`, `templates/apidocs.html` | `/api-docs`, the menu's API page: goweb `apidocs` (`handleAPIDocs` in `web.go`), people's own read tokens (goweb 0014) |
| `vigia.go` | reporting each round to a central platform (goweb `report`, decision 0005): what is sent, its limits, `report-all` |
| `internal/relnotes` | copy of open/gcn/relnotes (its `sync.sh`, never by hand): `/release-notes` |
| `examples/` | `atualiza.yaml`, `rules`, `watch`, `targets` templates |
| `docker-compose.yml`, `.env.example`, `contrib/initdb/` | the README's install: web, worker and PostgreSQL from one `.env`, each container given only its own variables (the page gets none of the worker's secrets); the database and role made on first boot. A new variable goes in `.env.example` and in its service's `environment` |
| `testdata/` | goldens: the bot's posts, upstream answers |
| `standard_test.go` | the family's web rules: security headers, nothing inline, panics, body limits, healthcheck, both families, the bot's texts in pt and en |
| `docs/decisions/` | decisions that are expensive to change |

## Rules a change must keep

1. **The version comparison is a port of `versions.py`** (the upgrade skills' triage script). 
   first cases in `TestClassify` come from running that script: don't change them to make a new
   rule pass. New behaviour gets new cases, marked as not in versions.py.
2. **Nothing instance-specific in the code.** Hosts, repositories, accounts, upstream exceptions:
   all in environment variables and the config file (`examples/`: `atualiza.yaml`, or the three
   text files). A rule that only makes sense for one deployment belongs in that deployment's
   config.
3. **The probe stays read-only and self-limiting.** It runs as root through a forced command, so
   it never takes arguments, never writes outside its lock file, and must give up (not wait) when
   `/etc/pve` doesn't answer.
4. **The SSH client never trusts a host it doesn't know** (`knownhosts`, no accept-new).
5. **A version is announced once.** The state is only saved after the messages went out; held
   alerts are not marked; `-dry-run` touches nothing (the database opens read-only, or in memory
   before the first real round).
6. **SQL is written once for both databases** (decision 0002): `?` placeholders through the
   store's `rdb`/`rtx` (rebound on PostgreSQL), a new PostgreSQL table or column is a new
   migration in `pgSchema` (never edit a released one), and every store test runs on both
   (`testDir` in `testdb_test.go`; `GOWEB_TEST_BACKEND=postgres` with `GOWEB_TEST_POSTGRES`).
7. **The YAML and the three files mean the same thing** (decision 0003): a YAML entry becomes the
   line the text file would hold and goes through the same parser (`config_file.go`); never add a
   check to one form only. `config import` refuses a YAML that does not read back to the same
   lists (`TestConfigImportMatchesTextFiles`). The worker takes a changed file only if it loads
   and merges web monitors into a copy of the file's lists (`TestWorkerConfigReload`).
8. **Scheduling lives in the database, never in cron.** The worker (`worker.go`, goweb `jobs`)
   queues and runs rounds and the report; the page writes the schedule and queues "run now", and
   never runs a round itself (it holds no secret).
9. **Shared code is imported, not copied.** Schedule, queue, database opening, sealed secrets,
   credentials and notification transports are open/gcn/goweb packages: fix them there, release
   goweb, `go get` it here. What the messages say stays here (`notify.go`, `channels_worker.go`).
10. **Secrets are sealed for the worker.** The page stores only sealed text and never shows a
    secret back; secrets never go in job payloads, results, logs or pages (`TestCredentialsPage`,
    `TestNotificationsPage`). The worker re-checks every value the page wrote before using it.
11. **Credentials never serve web monitors.** Lookups for monitors added on the page are
    anonymous on every upstream and never share the tag cache with a lookup made with a
    credential; a host token goes to its exact host only (`TestWebMonitorsAnonymousEverywhere`,
    `TestHostTokensStayOnTheirHost`).
12. **The bot's posts don't change by accident.** `testdata/mastodon-posts.golden` pins them, through
    the environment's account and through an imported channel.
13. **The API reads, and writes only web monitors and "run now"** (decision 0004). `api.go`
    serves `/api/v1` on goweb's `api.Router`; reads behind `RequireToken` (viewer), writes
    (`api_write.go`) behind `RequireScope` (`monitors:write`, `runs:write`): Bearer only, never a
    session. A monitor written through the API goes through the page's checks and one write path
    (`validate`, `conflict` inside `UpdateMonitors`); the file's names and patterns answer 409
    `managed_by_file`. A `json:` version address is whole only for a `monitors:write` token or an
    editor, shortened everywhere else, logs and audit included (`TestAPIWrites`). Channels,
    credentials and the schedule are never written through the API. `openapi.yaml` is the
    contract, embedded and checked against the routes: change both in the same commit
    (`TestAPIContract`).
14. **Notification kinds are declared in goweb `notify`.** A kind needs its format in `sendTo`
    and `sendText` (`channels_worker.go`) and a test; without one it fails with "no format".
15. **The panel is the family's look** (`VISUAL.md`, open/base/ui's `check.sh` passes):
    `assets/style.css`, `assets/fonts/` and `VISUAL.md` are ui's copies (its `sync.sh`, never edited
    here), `assets/atualiza.css` is ours; pt and en for every text (`webtexts.go`,
    `TestWebLanguages`); nothing inline, the CSP allows only `'self'` (`TestCSPAllowsOnlyTheBar`,
    `TestFontsServed`).
16. Code, comments, commits and the README in English.

## Releasing

`VERSION` holds `X.Y.Z`; CI adds the build number (`X.Y.Z-BUILD`). Fix = patch, new option or
page = minor, a changed config format = major. Every bump needs its `## X.Y.Z — YYYY-MM-DD`
entry in `CHANGELOG.md` (`TestChangelogHasVersion`). Docs, CI or tests alone need no bump.

## Security checks

CI runs the shared security stage from `open/base/ci-templates` (betterleaks, govulncheck and
trivy block; gosec, semgrep, yamllint, shellcheck and poutine inform), then vet, gofmt and the
tests. For a gosec false positive use a narrow `#nosec G### -- reason`. Locally:
`scripts/pre-pr.sh` runs the same gates locally, in Docker.
