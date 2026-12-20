# atualiza

Finds the software you run that has a newer stable release upstream, and tells the people who
update it by direct message on Mastodon.

Every hour, one round:

1. **Lists what runs.** Kubernetes apps from the manifests in a GitLab repository; containers on
   hosts through a read-only SSH probe (a Proxmox node also reports what runs inside its LXC
   containers and VMs); and software that isn't a container, from a short watch file.
2. **Asks upstream.** Docker Hub tags, GitHub, Gitea/Forgejo and GitLab releases. Pre-releases
   are skipped; a tag is only compared with tags of the same shape (`34-apache` with
   `34.0.2-apache`, never with `34.0.2`).
3. **Says what is new.** One direct message (a thread when it is long) with the versions that
   appeared since the last message: jump size (major, minor, patch), whether the app is stateful (database or persistent volume),
   and every place the image runs. Nothing new, no message.
4. **Once a day, a report**: everything still behind, with the versions announced since the
   previous report marked 🆕.

```
@you

3 new versions to update to:

• n8nio/n8n 2.45.7 → 3.1.0 (major, stateful)
  k8s:n8n

• mattermost/mattermost-team-edition 12.0.1 → 12.1.0 (minor, stateful)
  k8s:mattermost, k8s:mattermost-gcn

• postgres 17 → 18.1 (major, moving tag, pin 17.6)
  pve1/db
```

Each round also writes `report.json` with everything it saw, and `atualiza serve` shows it as a
table, behind a sign-in on the Mastodon instance that only some roles pass. When a message would
be longer than 1200 characters it carries the first lines and a link to that page.

## Contents

- [Screenshots](#screenshots)
- [Adding and removing what is watched](#adding-and-removing-what-is-watched)
- [Install](#install)
- [API](#api)
- [Central platform](#central-platform)
- [Architecture](#architecture)
- [Testing and security](#testing-and-security)
- [Bot account](#bot-account)
- [License](#license)

## Screenshots

Sample data, from a local instance.

| | |
|---|---|
| [![Report](docs/screenshots/main.png)](docs/screenshots/main.png)<br>**Report**: what is behind, jump size, stateful apps and where each image runs | [![Monitors](docs/screenshots/monitors.png)](docs/screenshots/monitors.png)<br>**Monitors**: software you run outside containers, and comparison rules, added on the page |
| [![Schedule](docs/screenshots/settings.png)](docs/screenshots/settings.png)<br>**Settings → Schedule**: how often, the daily report, holding alerts, run now | [![Notifications](docs/screenshots/notifications.png)](docs/screenshots/notifications.png)<br>**Settings → Notifications**: Mastodon, Mattermost and e-mail channels |
| [![Sources](docs/screenshots/sources.png)](docs/screenshots/sources.png)<br>**Settings → Sources**: where the rounds look | [![Credentials](docs/screenshots/credentials.png)](docs/screenshots/credentials.png)<br>**Settings → Credentials**: optional upstream tokens, sealed for the worker |

### Dark mode

The pages follow the system's light or dark setting.

| | |
|---|---|
| [![Report, dark](docs/screenshots/main-dark.png)](docs/screenshots/main-dark.png)<br>**Report** | [![Monitors, dark](docs/screenshots/monitors-dark.png)](docs/screenshots/monitors-dark.png)<br>**Monitors** |
| [![Schedule, dark](docs/screenshots/settings-dark.png)](docs/screenshots/settings-dark.png)<br>**Settings → Schedule** | [![Notifications, dark](docs/screenshots/notifications-dark.png)](docs/screenshots/notifications-dark.png)<br>**Settings → Notifications** |
| [![Sources, dark](docs/screenshots/sources-dark.png)](docs/screenshots/sources-dark.png)<br>**Settings → Sources** | [![Credentials, dark](docs/screenshots/credentials-dark.png)](docs/screenshots/credentials-dark.png)<br>**Settings → Credentials** |

## Adding and removing what is watched

Most of it needs nothing: a new app in the Kubernetes repository or a new container on a host shows
up in the next round. The rest is one line of text:

| You want to | Do this |
|---|---|
| watch a new host | add `name address[:port]` to the targets file and install the probe there |
| watch software that isn't a container (a package, an appliance, an omnibus) | add a line to the watch file |
| stop watching an image | `pattern ignore` in the rules file |
| leave out containers that aren't yours (CI job containers on a runner) | `skip target/guest [container-glob ...]` in the targets file, see [below](#ci-runners-leaving-out-job-containers) |
| point an image at its real releases | `pattern github owner/repo` (or `hub`, `gitea`, `gitlab`) in the rules file |
| compare your own build of someone else's app | `pattern build github owner/repo` in the rules file |
| watch a chart installed by a HelmChart (RKE2/k3s) | `helm/<chart> helm https://charts.example.org\|<chart>` in the rules file (or a GitHub repo whose tags are the chart's versions) |

See [`examples/`](examples/) for the three files, and [`examples/atualiza.yaml`](examples/atualiza.yaml)
for the same lists in one YAML file (`ATUALIZA_CONFIG`, from 0.12; decision 0003). Patterns
ending in `*` match a prefix; the first matching rule wins.

The YAML holds four lists, `targets`, `skip`, `rules` and `watch`, whose entries mean exactly
what the lines of the text files mean (each may carry a `note`). Turn existing files into one
and check it with:

```sh
atualiza config import -rules rules -watch watch -targets targets > atualiza.yaml
atualiza config check atualiza.yaml
```

The worker reads the file again when it changes and takes it only if it loads; replace it
atomically (write a temporary file, then `mv`). Secrets never go in it.

The watch file takes the current version either written down (update the line when you upgrade)
or read on every round from a JSON endpoint, like `json:https://tube.example.org/api/v1/config#serverVersion`.

### CI runners: leaving out job containers

A CI runner starts containers for other people's pipelines, with whatever image their job asks
for. The probe sees them like any other container, so without help they show up in the report
and the messages as if they were your apps. A `skip` line in the targets file leaves them out of
every round, before anything is compared, reported, remembered or sent:

```
skip <target>/<guest> [container-glob ...]
```

- `<target>` is a name defined in the same file (above or below the line); `<guest>` is the LXC
  or VM name the Proxmox node shows (what the report shows after the `/`), or `-` for the host
  itself.
- With no glob, every container there is left out. With globs, only the containers whose name
  matches one of them ([`path.Match`](https://pkg.go.dev/path#Match): `*`, `?`, `[a-z]`).
- An unknown target, a bad glob or two lines for the same guest stop the round with the line
  number. `skip` is no longer usable as a target name.
- Each round logs how many containers were left out on each guest; Settings → Sources lists
  the skip lines.

Prefer globs to skipping the whole guest: the runner's own container (`gitlab/gitlab-runner`,
`code.forgejo.org/forgejo/runner`) and anything else you run there stay watched. The names the
runners give their job containers:

| Runner | Job container names | Glob |
|---|---|---|
| GitLab Runner, Docker executor | `runner-<token>-project-<id>-concurrent-<n>-<random>-<suffix>`, the suffix telling the container's role (e.g. `...-predefined`, or a service such as `...-postgres-0`) | `runner-*-project-*-concurrent-*` |
| Forgejo Runner | `FORGEJO-ACTIONS-TASK-<task>_WORKFLOW-<hash>_JOB-<job>`; service containers start with the same prefix | `FORGEJO-ACTIONS-TASK-*` |
| Gitea act_runner | `GITEA-ACTIONS-TASK-<task>_WORKFLOW-<hash>_JOB-<job>` | `GITEA-ACTIONS-TASK-*` |

(From the runners' sources: `ProjectUniqueName` and `makeContainerName` in gitlab-runner,
`ContainerNamePrefix` in forgejo/runner and gitea/act_runner.) Neither glob matches the runner's
own container, named `gitlab-runner` or `forgejo-runner` in the usual setups. For example:

```
pve1   pve1.example.org:44400   atualiza
skip pve1/gitlab-runner   runner-*-project-*-concurrent-*
skip pve1/forgejo-runner  FORGEJO-ACTIONS-TASK-* GITEA-ACTIONS-TASK-*
skip pve1/-               runner-*-project-*-concurrent-*    # a runner on the node itself
```

A runner that keeps its jobs inside its own Docker-in-Docker container needs no line: the probe
only sees the `docker:dind` container, which is yours.

## Install

### Docker image

Public: pulling needs no account. The image is
[`registry.gutocarvalho.net/images/atualiza`](https://gitlab.gutocarvalho.net/images/atualiza/container_registry).
Each build is tagged `X.Y.Z-BUILD` (immutable: pin this one), `X.Y.Z` and `latest`; the
versions are in the [CHANGELOG](CHANGELOG.md).

```sh
docker pull registry.gutocarvalho.net/images/atualiza:latest
```

### 1. The bot account

A Mastodon account marked as a bot, with a token of scope `write:statuses` only: it posts and
nothing else (the post length limit comes from the public `/api/v2/instance`).

### 2. The SSH probe on each host

The probe is how atualiza sees what runs on a host that is not in Kubernetes: Docker
containers on the host and, on a Proxmox VE node, inside its running LXC containers and VMs
(with the guest agent). It is a short read-only script, not a service: nothing runs on the
host until atualiza connects during a round, runs it, and reads its output.

**What the host needs:** `bash`, `sudo`, `flock` and `sshd`, and the host reachable from where
atualiza runs (its SSH port open to that machine only). One Proxmox node covers its guests:
there is no need for SSH into each VM or container.

**1. Make the bot's key** (once, on the machine atualiza runs on):

```sh
ssh-keygen -t ed25519 -N "" -C atualiza -f /etc/atualiza/id_ed25519
cat /etc/atualiza/id_ed25519.pub     # the public key, for step 2
```

**2. Install the probe on each host** (as root, from a copy of this repository's `probe/`):

```sh
curl -fsSLO https://gitlab.gutocarvalho.net/open/bolha/atualiza/-/raw/main/probe/install.sh
curl -fsSLO https://gitlab.gutocarvalho.net/open/bolha/atualiza/-/raw/main/probe/atualiza-probe
less install.sh atualiza-probe       # read them: they run as root
sudo sh install.sh 'ssh-ed25519 AAAA... atualiza'
```

It creates the user `atualiza` (no password), installs `/usr/local/sbin/atualiza-probe`, lets
that user run that one script with sudo (`/etc/sudoers.d/atualiza`), and puts the key in its
`authorized_keys` as `command="sudo -n /usr/local/sbin/atualiza-probe",restrict`: whatever the
client asks, the host runs the probe and nothing else (no shell, no tunnels, no forwarding).
It runs the probe once and prints two lines:

```
sierra   sierra.example.org:22   atualiza                     ← for the targets file
[sierra.example.org]:22 ssh-ed25519 AAAA...                   ← for atualiza's known_hosts
```

**3. Tell atualiza:** add the first line to the targets file (`ATUALIZA_SSH_TARGETS`; change the
address if atualiza reaches the host by another name) and the second to its known_hosts
(`ATUALIZA_SSH_KNOWN_HOSTS`). Compare that key with the host's own (`ssh-keygen -lf
/etc/ssh/ssh_host_ed25519_key.pub`), never take one from the network blindly: atualiza refuses
hosts it doesn't know and keys that changed.

**Check it** from the machine atualiza runs on:

```sh
ssh -i /etc/atualiza/id_ed25519 -p 22 atualiza@sierra.example.org     # prints the containers
```

Settings → Sources on the page lists the targets with how the last round went ("no access",
"busy"...). To remove the probe from a host: `sudo sh install.sh --uninstall`, then take the
host out of the targets file and known_hosts.

If a host is not reachable from where atualiza runs (another network, behind NAT), run
atualiza where it can reach it; a probe that sends its list to atualiza instead may come later.

The probe skips the guests when `/etc/pve` doesn't answer, and holds a lock so a probe stuck on
a hung cluster filesystem can't pile up.

### 3. Run it

The worker runs the rounds and the report on a schedule kept in the database, changed on the
page (Settings → Schedule). Nothing goes in cron:

```sh
docker run -d --restart unless-stopped --stop-timeout 600 --name atualiza-worker \
  -v atualiza-data:/data -v /etc/atualiza:/config:ro \
  --env-file /etc/atualiza/env --no-healthcheck \
  registry.gutocarvalho.net/images/atualiza:0.5.0-BUILD worker
```

Its first schedule is cron's old one: a round every hour at :47 and the report at
`ATUALIZA_REPORT`'s hour (daily; a weekday there is not kept). A slot the last round already
covered is not run again, so moving from cron to the worker never repeats a round. Alerts can
be held for maintenance: new versions are then neither sent nor marked, and go out after.

Credentials and notification channels are set on the page (Settings → Credentials,
Notifications). The page seals secrets with the worker's public key; give the worker its
private key, and only the worker:

```sh
( umask 077; printf 'ATUALIZA_WORKER_KEY=%s\n' "$(openssl rand -hex 32)" > /etc/atualiza/worker.env )
# ... --env-file /etc/atualiza/worker.env on the worker's docker run
```

Keep that file: a new key leaves every sealed secret unreadable (type them again). Until a
channel exists, messages go through `ATUALIZA_MASTODON_*` as before; "Import the environment's
account" on the Notifications page makes a channel of it.

One round from the command line still works (`atualiza`, no command): `-dry-run` prints the
messages without sending them or writing anything; `-report` sends the report now; `-table`
prints every image, not only the ones behind. On the command line the report goes with the
first round at or after `ATUALIZA_REPORT`'s hour, as before.

Upstream tags are kept for `ATUALIZA_UPSTREAM_TTL` (6 hours) between rounds, so hourly rounds stay
well under Docker Hub's anonymous limit; a new release shows up within that time.

### 4. The page (optional)

An application on the instance (Preferences → Development, scope `profile` only, redirect URI
`https://<your host>/auth/callback`), then:

```sh
docker run -d --restart unless-stopped --name atualiza-web -p 127.0.0.1:8096:8080 \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  -v atualiza-data:/data -v atualiza-web:/audit -e ATUALIZA_AUDIT_DIR=/audit \
  --env-file /etc/atualiza/web.env \
  --health-cmd "/atualiza serve -healthcheck" \
  registry.gutocarvalho.net/images/atualiza:0.2.0-BUILD serve
```

behind your TLS proxy. It shares the database with the worker: it reads the last round and writes
the web monitors, the schedule and the jobs people ask for ("run a round now"); `access.jsonl`
(who signed in, who changed what) goes in its own directory. It never runs a round or holds the
bot's secrets. Only the username and role are read from the instance, and the
token is revoked right after. Set `ATUALIZA_REPORT_URL` on the rounds to link to it.

| Variable (serve) | Default | |
|---|---|---|
| `ATUALIZA_BASE_URL` | | public URL of the page |
| `ATUALIZA_INSTANCE` | `ATUALIZA_MASTODON_URL` | where people sign in |
| `ATUALIZA_CLIENT_ID`, `ATUALIZA_CLIENT_SECRET` | | the application |
| `ATUALIZA_SECRET` | | 32+ random characters, signs the cookies |
| `ATUALIZA_ROLES` | | roles let in, `Admin, Engineers` (case does not matter) |
| `ATUALIZA_SESSION_TTL` | `4h` | |
| `ATUALIZA_LISTEN` | `:8080` | |
| `ATUALIZA_AUDIT_DIR` | `ATUALIZA_DATA` | where `access.jsonl` (and `users.json`, for local accounts) goes; keep the data read-only |
| `ATUALIZA_AUTH` | `mastodon` | `mastodon`, `oidc` (any OpenID Connect provider) or `local` (accounts kept here) |
| `ATUALIZA_FAMILY` | `bolha` | page colours: `bolha` (yellow) or `gcn` (red) |
| `ATUALIZA_SITE`, `ATUALIZA_SITE_URL` | `bolha.io`, `https://bolha.io` | who runs the page (kicker and footer) |
| `ATUALIZA_MONITORS` | `<audit dir>/monitors.json` | 0.4's web monitors file: imported into the database once, then no longer used |
| `ATUALIZA_RULES`, `ATUALIZA_WATCH` | | optional on the page: listed read-only on Monitors (with `ATUALIZA_CONFIG` the page shows what the worker publishes instead) |

Sign-in comes from [open/gcn/goweb](https://gitlab.gutocarvalho.net/open/gcn/goweb) (`auth`),
which documents every `ATUALIZA_*` sign-in variable (OIDC issuer, `ATUALIZA_AUTH_KEY` and
`ATUALIZA_TRUSTED_PROXIES` for local accounts, `ATUALIZA_ROLES` with levels). Everyone it
lets in sees the page. With `ATUALIZA_AUTH=local`, accounts are managed in the container:
`atualiza user add ana viewer`, `atualiza user list`, `atualiza user disable ana`...; admins
set up TOTP at the first sign-in, unless `ATUALIZA_TOTP_LEVEL=off` makes it optional for everyone.

### All variables

| Variable | Default | |
|---|---|---|
| `ATUALIZA_SOURCES` | | `k8s`, `ssh`, `watch`, separated by spaces |
| `ATUALIZA_K8S_GITLAB` | | GitLab base URL of the manifests repository |
| `ATUALIZA_K8S_PROJECT` | | its path, `group/k8s-config` |
| `ATUALIZA_K8S_REF` | `main` | branch or tag |
| `ATUALIZA_K8S_PATH` | `apps` | directory with one subdirectory per app (`<app>/deployment.yaml`) |
| `ATUALIZA_K8S_TOKEN` | | only for a private repository (`read_repository`) |
| `ATUALIZA_CONFIG` | | `atualiza.yaml`: targets, skips, rules and watch in one file (instead of the three below) |
| `ATUALIZA_SSH_TARGETS` | | targets file |
| `ATUALIZA_SSH_KEY` | | the bot's private key |
| `ATUALIZA_SSH_KNOWN_HOSTS` | | known_hosts with every target |
| `ATUALIZA_WATCH` | | watch file |
| `ATUALIZA_RULES` | | rules file |
| `ATUALIZA_INFRA` | `no` | `yes` to include databases, caches and base images |
| `ATUALIZA_GITHUB_TOKEN` | | any token without scopes; avoids GitHub's anonymous rate limit |
| `ATUALIZA_WORKER_KEY` | | the worker's key (64 hex characters): opens credentials and channel secrets saved on the page; give it to the worker only |
| `ATUALIZA_MASTODON_URL` | | the bot's instance |
| `ATUALIZA_MASTODON_TOKEN` | | the bot's token |
| `ATUALIZA_NOTIFY_TO` | | accounts to message, `alice, bob@other.example` |
| `ATUALIZA_LANG` | `en` | `en` or `pt` |
| `ATUALIZA_TIMEZONE` | `UTC` | for the report hour |
| `ATUALIZA_REPORT` | `daily 9` | `daily HOUR`, `WEEKDAY HOUR` (`monday 9`) or `off`: the worker's first schedule (daily), and on the command line the first round at or after that hour sends it |
| `ATUALIZA_UPSTREAM_TTL` | `6h` | how long upstream tags are reused; `0` asks every round |
| `ATUALIZA_PUSH_URL` | | Uptime Kuma push monitor: up after a round, down when it fails |
| `ATUALIZA_MAX_CHARS` | `1200` | longest message; past it, the first lines and a link (with `ATUALIZA_REPORT_URL`) |
| `ATUALIZA_REPORT_URL` | `ATUALIZA_BASE_URL` | the page, for that link |
| `ATUALIZA_DATA` | `/data` | the database and `upstream.json` (the tag cache); `state.json` and `report.json` are still written as copies for pages before 0.5 |
| `ATUALIZA_VIGIA_CENTRAL_URL` | | a central platform (vigia.one) to send each round to: https, or http to a loopback address ([decision 0005](docs/decisions/0005-report-to-central.md)) |
| `ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV` | | with the URL: the *name* of the variable that holds the platform's token, `VIGIA_CENTRAL_*` (the worker reads it) |
| `ATUALIZA_INSTANCE_NAME` | host name | how the platform names this installation |
| `ATUALIZA_DB` | `<data>/atualiza.db` | the database: a `postgres://` DSN or a SQLite file. Web monitors, what was announced, the last round, the schedule and jobs. From SQLite to PostgreSQL: `ATUALIZA_DB=postgres://... atualiza db import <atualiza.db>`, once, into an empty database, with the worker stopped |

## API

A JSON API in the same style as rastreia and registra (open/gcn/goweb's `api` package).
**The contract is [`openapi.yaml`](openapi.yaml)** (OpenAPI 3.1), also served at
`GET /api/v1/openapi.json`; a test fails when a route and the document differ
([decision 0001](docs/decisions/0001-read-only-api.md)). Web monitors and "run now" can be
written ([decision 0004](docs/decisions/0004-write-api.md)): that is what a CLI or an MCP
server uses.

| Route | Returns |
|---|---|
| `GET /api/v1/items?status=&level=&source=&where=&image=&actionable=1&new=1&limit=&offset=` | every image of the last round, one per place it runs, with `total` |
| `GET /api/v1/updates` | what the report page shows: one line per image:tag that needs action, with where it runs |
| `GET /api/v1/monitors`, `GET /api/v1/monitors/{id}` | the rules and projects added on the page or through the API |
| `GET /api/v1/config` | the config file as the worker last read it: path, when, refused or not, its lines |
| `GET /api/v1/runs?limit=` | the worker's latest jobs |
| `GET /api/v1/health` | `app`, `version`, `status` (ok/degraded/down), `checks` (`worker`, `last_round`, `config`) |
| `POST /api/v1/monitors`, `PUT` and `DELETE /api/v1/monitors/{id}` | a web monitor added, replaced (paused included), removed: scope `monitors:write` |
| `POST /api/v1/runs` `{"kind": "round"}` or `"report"` | queued now (202); one of each kind at a time: scope `runs:write` |

Every route needs a token or a signed-in session: the report says what runs where. Writes need
a Bearer token holding the route's scope; a browser session never writes. What the config file
sets is read-only: a monitor with one of its project names or image patterns answers 409
`managed_by_file`. A JSON version address may carry a token: only a token holding
`monitors:write` (or an editor on the page) sees it whole.

Signed in, **API** in the menu (`/api-docs`) documents every route for everyone and makes your
own read token (1, 7 or 30 days, shown once; listed and revoked there; goweb decision 0014).
For a write scope or a longer lifetime, the command line. Tokens live in `tokens.json` next to
the local accounts (`ATUALIZA_AUDIT_DIR`):

```sh
atualiza token add rastreia --days 365   # reads only; prints the token once: straight into the vault
atualiza token add mcp --days 90 --scope read --scope monitors:write --scope runs:write
atualiza token list
atualiza token revoke <id>
curl -sS -H "Authorization: Bearer $ATUALIZA_TOKEN" 'https://atualiza.example/api/v1/items?actionable=1'
curl -sS -H "Authorization: Bearer $ATUALIZA_TOKEN" -H 'Content-Type: application/json' \
  -d '{"type":"image","pattern":"ghcr.io/acme/app","kind":"github","target":"acme/app"}' \
  https://atualiza.example/api/v1/monitors
```

Repeated bad tokens from one address get 429; `ATUALIZA_TRUSTED_PROXIES` says whose
`X-Forwarded-For` to believe. Errors are `{"error": "<code>", "message": "..."}`; times are
RFC 3339 UTC.

## Central platform

atualiza can send each round to a central platform that shows several apps per organization
(vigia.one; open/gcn/goweb's `report` package, [decision 0005](docs/decisions/0005-report-to-central.md)).
It sends what the report page shows: the lines to update, with where each one runs, and the
counts. Each round replaces the one before. The worker sends, from inside out; nothing on the
platform reaches atualiza.

```sh
ATUALIZA_VIGIA_CENTRAL_URL=https://app.vigia.one
ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV=VIGIA_CENTRAL_TOKEN
VIGIA_CENTRAL_TOKEN=...            # the installation's token, from the platform; the worker only
atualiza report-all                # once: queue the last round now (the worker sends it)
```

## Architecture

One Go binary: `atualiza worker` runs the rounds and the report from a schedule in the database
(open/gcn/goweb `jobs`: a queue with leases and unique keys, so a slot never runs twice),
`atualiza serve` is the page, and `atualiza` alone runs one round. The database (PostgreSQL
through goweb `pgkit`, or SQLite through `sqlitekit` with WAL; decision 0002) keeps the web monitors, the last
round, and, per image and tag, the newest upstream version already announced (and a week of what
was announced when, for the report), so a message only carries news and a version is never
announced twice. Images that stop running are dropped from it. 0.4's `state.json`,
`report.json` and `monitors.json` are imported once.

```
k8s manifests (GitLab archive) ─┐
SSH probe on each host ─────────┼─> items ─> upstream (Hub, GitHub, Gitea, GitLab) ─> verdicts
watch file ─────────────────────┘                                                      │
                                                   report.json <─┬─ state.json ─> DM thread
```

The Kubernetes source downloads the manifests directory as one archive from the GitLab API: no
cluster credentials, only read access to the repository. Upstream lookups happen once per
image and tag per round, eight at a time.

## Testing and security

```sh
gofmt -l .     # must print nothing
go vet ./...
go test ./...  # no network needed: fake GitLab, Docker Hub, GitHub, Mastodon and SSH servers
```

The tests check the version comparison against the cases of the script it replaces, the whole
round end to end (dry run, news, silence when there is nothing new, the daily report), the tag
cache, the page (sign-in with a fake instance, a refused role, a forged cookie, escaping), message
splitting at the instance's limit, and that the SSH client refuses an unknown host key.

CI runs the shared security jobs (Semgrep, gosec, govulncheck, Trivy, gitleaks, hadolint,
yamllint, poutine) before the build.

What the bot can reach, if it is taken over: its key runs only the read-only probe on each host,
its Mastodon token only posts, and the Kubernetes source needs no credentials. The image is
distroless and runs as a non-root user.

## Bot account

![avatar](docs/bot-avatar.png)

## License

AGPL-3.0-or-later. See [LICENSE](LICENSE).
