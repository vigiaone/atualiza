# AGENTS.md

Notes for coding agents (and people) changing atualiza. The README says what it does and how to
install it; this file says how to change it without breaking what the README promises.

## Commands

```sh
gofmt -l .            # must print nothing
go vet ./...
go test -race ./...   # offline: every server is faked in the tests
bash -n probe/atualiza-probe
```

## Rules

- **The version comparison is a port of `versions.py`** (the upgrade skills' triage script). The
  first cases in `TestClassify` come from running that script: don't change them to make a new
  rule pass. New behaviour gets new cases, marked as not in versions.py.
- **Nothing instance-specific in the code.** Hosts, repositories, accounts, upstream exceptions:
  all in environment variables and the three files (`examples/`). A rule that only makes sense
  for one deployment belongs in that deployment's rules file.
- **The probe stays read-only and self-limiting.** It runs as root through a forced command, so
  it never takes arguments, never writes outside its lock file, and must give up (not wait) when
  `/etc/pve` doesn't answer.
- **The SSH client never trusts a host it doesn't know** (`knownhosts`, no accept-new).
- **A version is announced once.** The state is only saved after the messages went out; held
  alerts are not marked; `-dry-run` touches nothing (the database opens read-only, or in memory
  before the first real round).
- **Scheduling lives in the database, never in cron.** The worker (`worker.go`, goweb `jobs`)
  queues and runs rounds and the report; the page writes the schedule and queues "run now", and
  never runs a round itself (it holds no secret).
- **Shared code is imported, not copied.** Schedule, queue, database opening (and, next, sealed
  secrets and notification transports) are open/gcn/goweb packages: fix them there, release
  goweb, `go get` it here.
- Every `VERSION` bump needs its `CHANGELOG.md` entry (`TestChangelogHasVersion`).
