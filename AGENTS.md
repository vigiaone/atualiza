# AGENTS.md

Notes for coding agents (and people) changing atualiza. The README says what it does and how to
install it; this file says how to change it without breaking what the README promises.

## Commands

```sh
gofmt -l .            # must print nothing
go vet ./...
go test -race ./...   # offline: every server is faked in the tests
bash -n probe/atualiza-probe
shellcheck -s sh probe/install.sh   # the installer runs as root on other people's hosts
```

## Rules

- **The version comparison is a port of `versions.py`** (the upgrade skills' triage script). The
  first cases in `TestClassify` come from running that script: don't change them to make a new
  rule pass. New behaviour gets new cases, marked as not in versions.py.
- **Nothing instance-specific in the code.** Hosts, repositories, accounts, upstream exceptions:
  all in environment variables and the config file (`examples/`: `atualiza.yaml`, or the three
  text files). A rule that only makes sense for one deployment belongs in that deployment's
  config.
- **The probe stays read-only and self-limiting.** It runs as root through a forced command, so
  it never takes arguments, never writes outside its lock file, and must give up (not wait) when
  `/etc/pve` doesn't answer.
- **The SSH client never trusts a host it doesn't know** (`knownhosts`, no accept-new).
- **A version is announced once.** The state is only saved after the messages went out; held
  alerts are not marked; `-dry-run` touches nothing (the database opens read-only, or in memory
  before the first real round).
- **SQL is written once for both databases** (decision 0002): `?` placeholders through the
  store's `rdb`/`rtx` (rebound on PostgreSQL), a new PostgreSQL table or column is a new
  migration in `pgSchema` (never edit a released one), and every store test runs on both
  (`testDir` in `testdb_test.go`; `GOWEB_TEST_BACKEND=postgres` with `GOWEB_TEST_POSTGRES`).
- **The YAML and the three files mean the same thing** (decision 0003): a YAML entry becomes the
  line the text file would hold and goes through the same parser (`config_file.go`); never add a
  check to one form only. `config import` refuses a YAML that does not read back to the same
  lists (`TestConfigImportMatchesTextFiles`). The worker takes a changed file only if it loads
  and merges web monitors into a copy of the file's lists (`TestWorkerConfigReload`).
- **Scheduling lives in the database, never in cron.** The worker (`worker.go`, goweb `jobs`)
  queues and runs rounds and the report; the page writes the schedule and queues "run now", and
  never runs a round itself (it holds no secret).
- **Shared code is imported, not copied.** Schedule, queue, database opening, sealed secrets,
  credentials and notification transports are open/gcn/goweb packages: fix them there, release
  goweb, `go get` it here. What the messages say stays here (`notify.go`, `channels_worker.go`).
- **Secrets are sealed for the worker.** The page stores only sealed text and never shows a
  secret back; secrets never go in job payloads, results, logs or pages (`TestCredentialsPage`,
  `TestNotificationsPage`). The worker re-checks every value the page wrote before using it.
- **Credentials never serve web monitors.** Lookups for monitors added on the page are
  anonymous on every upstream and never share the tag cache with a lookup made with a
  credential; a host token goes to its exact host only (`TestWebMonitorsAnonymousEverywhere`,
  `TestHostTokensStayOnTheirHost`).
- **The bot's posts don't change by accident.** `testdata/mastodon-posts.golden` pins them, through
  the environment's account and through an imported channel.
- **The API reads, and writes only web monitors and "run now"** (decision 0004). `api.go`
  serves `/api/v1` on goweb's `api.Router`; reads behind `RequireToken` (viewer), writes
  (`api_write.go`) behind `RequireScope` (`monitors:write`, `runs:write`): Bearer only, never a
  session. A monitor written through the API goes through the page's checks and one write path
  (`validate`, `conflict` inside `UpdateMonitors`); the file's names and patterns answer 409
  `managed_by_file`. A `json:` version address is whole only for a `monitors:write` token or an
  editor, shortened everywhere else, logs and audit included (`TestAPIWrites`). Channels,
  credentials and the schedule are never written through the API. `openapi.yaml` is the
  contract, embedded and checked against the routes: change both in the same commit
  (`TestAPIContract`).
- **Notification kinds are declared in goweb `notify`.** A kind needs its format in `sendTo`
  and `sendText` (`channels_worker.go`) and a test; without one it fails with "no format".
- Every `VERSION` bump needs its `CHANGELOG.md` entry (`TestChangelogHasVersion`).
