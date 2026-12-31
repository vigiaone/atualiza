# atualiza

Finds the software you run that has a newer stable release upstream, and tells the people who
update it, by direct message on Mastodon or on the channels set on its page. It runs at
[atualiza.gutocarvalho.net](https://atualiza.gutocarvalho.net) and is part of the vigia stack,
with rastreia (CVEs), registra (changelogs) and monitora (uptime), each of which can report to
one central platform.

## Made for agents

> **The goal of atualiza is to be used by an agent, through the API.** The web panel is
> information for people. The API is for automation and, above all, for the agent that does the
> work with you.

1. **The agent reads** what is behind and where it runs (`GET /api/v1/updates`).
2. **It plans:** writes the update plan, security first.
3. **You approve** the plan, or change it.
4. **It carries out** the approved plan on your machines, with its own access, and checks the
   result.

A first request: *"What is behind? Write the plan for this week, security first."*

The setup is ready to use in [open/vigia/agente](https://gitlab.gutocarvalho.net/open/vigia/agente): SSH keys, vault, work rules, a skill
and the [guide](https://gitlab.gutocarvalho.net/open/vigia/agente/-/blob/main/docs/guide.md) ([português](https://gitlab.gutocarvalho.net/open/vigia/agente/-/blob/main/docs/guide.pt.md)).

## Contents

- [Made for agents](#made-for-agents)
- [How it works](#how-it-works)
- [Adding and removing what is watched](#adding-and-removing-what-is-watched)
- [Install](#install)
- [API](#api)
- [The SSH probe](#the-ssh-probe)
- [CI runners: leaving out job containers](#ci-runners-leaving-out-job-containers)
- [Central platform](#central-platform)
- [Architecture](#architecture)
- [Testing and security](#testing-and-security)
- [Development](#development)
- [Versions](#versions)
- [Bot account](#bot-account)
- [Metrics and logs](#metrics-and-logs)
- [License](#license)

## How it works

Every hour, one round:

1. **Lists what runs.** Kubernetes apps from the manifests in a GitLab repository; containers on
   hosts through a read-only SSH probe (a Proxmox node also reports what runs inside its LXC
   containers and VMs); and software that isn't a container, from a short watch list.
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
  k8s:mattermost, k8s:mattermost-staging

• postgres 17 → 18.1 (major, moving tag, pin 17.6)
  pve1/db
```

The page shows the last round as a table, behind a sign-in. When a message would be longer
than 1200 characters it carries the first lines and a link to that page.

Sample data, from a local instance:

| | |
|---|---|
| [![Report](docs/screenshots/main.png)](docs/screenshots/main.png)<br>**Report**: what is behind, jump size, stateful apps and where each image runs | [![Monitors](docs/screenshots/monitors.png)](docs/screenshots/monitors.png)<br>**Monitors**: software you run outside containers, and comparison rules, added on the page |
| [![Schedule](docs/screenshots/settings.png)](docs/screenshots/settings.png)<br>**Settings → Schedule**: how often, the daily report, holding alerts, run now | [![Notifications](docs/screenshots/notifications.png)](docs/screenshots/notifications.png)<br>**Settings → Notifications**: Mastodon, Mattermost and e-mail channels |
| [![Sources](docs/screenshots/sources.png)](docs/screenshots/sources.png)<br>**Settings → Sources**: where the rounds look | [![Credentials](docs/screenshots/credentials.png)](docs/screenshots/credentials.png)<br>**Settings → Credentials**: optional upstream tokens, sealed for the worker |

The pages follow the system's light or dark setting:

| | |
|---|---|
| [![Report, dark](docs/screenshots/main-dark.png)](docs/screenshots/main-dark.png)<br>**Report** | [![Monitors, dark](docs/screenshots/monitors-dark.png)](docs/screenshots/monitors-dark.png)<br>**Monitors** |
| [![Schedule, dark](docs/screenshots/settings-dark.png)](docs/screenshots/settings-dark.png)<br>**Settings → Schedule** | [![Notifications, dark](docs/screenshots/notifications-dark.png)](docs/screenshots/notifications-dark.png)<br>**Settings → Notifications** |
| [![Sources, dark](docs/screenshots/sources-dark.png)](docs/screenshots/sources-dark.png)<br>**Settings → Sources** | [![Credentials, dark](docs/screenshots/credentials-dark.png)](docs/screenshots/credentials-dark.png)<br>**Settings → Credentials** |

## Adding and removing what is watched

Most of it needs nothing: a new app in the Kubernetes repository or a new container on a host shows
up in the next round. The rest is one entry in [`atualiza.yaml`](config.example.yaml):

| You want to | Do this |
|---|---|
| watch a new host | add it to `targets` and install the probe there ([The SSH probe](#the-ssh-probe)) |
| watch software that isn't a container (a package, an appliance, an omnibus) | add it to `watch` (or on the page: Monitors) |
| stop watching an image | a rule with `kind: ignore` |
| leave out containers that aren't yours (CI job containers on a runner) | a `skip` entry, see [below](#ci-runners-leaving-out-job-containers) |
| point an image at its real releases | a rule with `kind: github` and `target: owner/repo` (or `hub`, `gitea`, `gitlab`) |
| compare your own build of someone else's app | a rule with `kind: build`, `build: github`, `target: owner/repo` |
| watch a chart installed by a HelmChart (RKE2/k3s) | `pattern: helm/<chart>`, `kind: helm`, `target: https://charts.example.org\|<chart>` (or a GitHub repo whose tags are the chart's versions) |

The YAML holds the settings ([Settings](#settings)) and four lists, `targets`, `skip`, `rules` and
`watch` (each entry may carry a `note`). Patterns ending in `*` match a prefix; the first matching
rule wins. Before 0.12 the lists were three text files ([`examples/`](examples/): `rules`, `watch`,
`targets`); turn them into the YAML's lists and check the file with:

```sh
atualiza config import -rules rules -watch watch -targets targets > atualiza.yaml
atualiza config check atualiza.yaml
```

The worker reads the file again when it changes and takes it only if it loads; replace it
atomically (write a temporary file, then `mv`). Secrets never go in it: they stay in the
environment ([Settings](#settings)).

The watch list takes the current version either written down (update it when you upgrade) or
read on every round from a JSON endpoint, like `json:https://tube.example.org/api/v1/config#serverVersion`.

## Install

> **Want the whole stack?** [instala](https://gitlab.gutocarvalho.net/open/vigia/instala) puts the central panel, the sign-in and the modules you
> choose on one machine with a few commands; this section installs atualiza on its own.

atualiza is made and tested for containers: Docker Compose, described here, or
[Kubernetes](#other-ways-to-run). Running it outside one is not recommended. It runs on any host with Docker. [`docker-compose.yml`](docker-compose.yml) brings
everything it needs: the page (`atualiza`), the worker that runs the
rounds (`atualiza-worker`), and PostgreSQL. Set aside half an hour. Step 2 happens in your sign-in provider's web interface.

### 1. What you need

- **A way for the team to sign in.** A Mastodon instance where you are an admin (the default:
  the team's roles there decide who gets in), any OpenID Connect provider, or accounts kept by
  atualiza itself.
- **Somewhere to send the messages** (optional to start): a Mastodon bot account, or a
  Mattermost or Slack webhook, an SMTP account or an ntfy topic.
- **One address behind HTTPS** for the page (e.g. `atualiza.example.org`): the sign-in cookie
  needs HTTPS.
- **Outbound access** from the host to the upstreams (Docker Hub, GitHub, the GitLabs and
  Forgejos your rules name) and to whatever it watches. Nothing paid is needed; a GitHub token
  is recommended (step 3).

```sh
git clone https://gitlab.gutocarvalho.net/open/vigia/atualiza.git && cd atualiza
cp .env.example .env                  # compose's own: database passwords, port, image
cp panel.env.example panel.env        # the page's secrets
cp worker.env.example worker.env      # the worker's secrets
mkdir -p config ssh && cp config.example.yaml config/atualiza.yaml   # every setting and what to watch
```

Since 1.0 every setting is a key of `config/atualiza.yaml` (both containers read it, mounted at
`/config`), and the env files hold only secrets, each read by its own container: `panel.env` by
the page (`atualiza`), `worker.env` by the worker (`atualiza-worker`); `.env` is compose's own.
A setting left in the environment stops the start ([Settings](#settings)). Fill them as you go. Make each password with `openssl rand -hex 24`, and the worker's key with
`openssl rand -hex 32`. The compose pulls the `latest` image; in production, pin the immutable
`X.Y.Z-BUILD` tag with `ATUALIZA_IMAGE` in `.env` ([Versions](#versions)).

### 2. The sign-in provider

Everyone the provider lets in sees the page. The sign-in is `panel.sign_in` in the file. Each
role (or group) listed in `panel.sign_in.roles` gets a level:

| Level | Can |
|---|---|
| `viewer` (a bare name) | see the report, the monitors, the settings and the API page; make their own read token |
| `editor` | also add, pause and remove monitors on the page, and run a round now |
| `admin` | also change the schedule, sources, credentials and notification channels |

`roles: [Owner=admin, Admin=admin, Moderator=editor]` lets in those three roles, spelled exactly
as the provider spells them (case does not matter). Set `panel.base_url` to the page's public
address.

**Mastodon** (`type: mastodon`, the default). All of this happens on the instance, signed in as
an admin:
1. In *Administration → Roles*, find or create the roles of the people who update the
   software, and put them in `roles`. They need no permission: atualiza only reads who signs in
   and their role.
2. Register the sign-in app once (the answer has `client_id` and `client_secret`):

```sh
curl -F client_name=atualiza -F scopes=profile \
  -F redirect_uris=https://atualiza.example.org/auth/callback \
  https://example.social/api/v1/apps
```

3. Put the id in `panel.sign_in.client_id` and the instance in `panel.sign_in.mastodon.instance`,
   and the secret in `panel.env` as `ATUALIZA_CLIENT_SECRET`. The token of each sign-in is revoked
   right after its username and role are read.

**OpenID Connect** (`type: oidc`). Make a confidential client with the redirect URI
`https://atualiza.example.org/auth/callback`; its id goes in `client_id`, its secret in `panel.env`
(`ATUALIZA_CLIENT_SECRET`), the issuer in `oidc.issuer`, and have the provider send the user's
groups in a claim (`oidc.roles_claim`, default `groups`). `roles` then names groups.

**Local accounts** (`type: local`, as in the example). Set `ATUALIZA_AUTH_KEY` in `panel.env` (32+
characters, different from `ATUALIZA_SECRET`); `roles` is not used. After step 5:

```sh
docker compose exec atualiza /atualiza user add ana admin   # prints a random password once
docker compose exec atualiza /atualiza user list
docker compose exec atualiza /atualiza user disable ana
```

Admins set up TOTP at their first sign-in (`local.totp_level` says who must; `off` for nobody).

**Several providers** (local accounts and an OIDC provider, say): goweb's providers file, named
by `panel.sign_in.providers_file` instead of `type`
([goweb auth](https://gitlab.gutocarvalho.net/open/base/goweb)): copy
[`auth.example.yaml`](auth.example.yaml) to `config/auth.yaml` and set
`providers_file: /config/auth.yaml`. Each provider's `client_id_env`/`client_secret_env` name
its variables in `panel.env`. A provider's `id` is kept in
sessions and in the owner of the web tokens: never rename it.

`atualiza user` reads the panel's sign-in from the same file (`type: local`, or the local
provider of the providers file with its id, `users_file` and `totp_level`), so run it in the
`atualiza` container; without a local provider it refuses (those accounts live at the provider).

### 3. Messages and upstream tokens

All optional: without them atualiza works, with lower upstream limits and nothing sent.
**Channels** (Mastodon, Mattermost, e-mail, Slack, ntfy) and **credentials** (GitHub, Docker Hub,
GitLab, Forgejo) are best set on the page after step 5, by an admin (*Settings → Notifications*,
*Settings → Credentials*): the page seals them with the worker's key, so only the worker can
read them. The tokens below can also go in `worker.env`, for the worker only.

**The bot account**, for Mastodon messages:
1. Create the account (e.g. @atualiza) and mark it as a bot in *Preferences → Profile*. It needs
   no role.
2. Signed in as the bot, make an application in *Preferences → Development → New application*
   with the scope `write:statuses` only, and copy "Your access token".
3. Use it in a Mastodon channel on the page, or in the file's `worker.mastodon` (`url`,
   `notify_to`: who gets the DMs) with the token in `worker.env` as `ATUALIZA_MASTODON_TOKEN`.
   "Import the environment's account" on the Notifications page turns that into a channel.

| Token (variable in `worker.env`) | Scopes | Account | For | Required |
|---|---|---|---|---|
| Mastodon bot (`ATUALIZA_MASTODON_TOKEN` or a channel) | `write:statuses` | the bot account | the DMs | for Mastodon messages |
| GitHub (`ATUALIZA_GITHUB_TOKEN` or Credentials) | none (a classic token with no scope, or a fine-grained one with public read) | any GitHub account | GitHub releases and ghcr.io images: 5000 requests an hour instead of 60 | no, recommended |
| Docker Hub (Credentials: username + token) | Public Repo Read-only | any Docker Hub account | higher limits than anonymous on Docker Hub tags | no |
| GitLab (Credentials, per host) | `read_api` | an account that sees the projects | releases on that GitLab, private projects too; sent to that host only | no |
| Forgejo / Gitea (Credentials, per host) | read-only (`read:repository`) | an account that sees the repositories | releases on that Forgejo or Gitea; sent to that host only | no |
| Kubernetes repository (`ATUALIZA_K8S_TOKEN`, or the GitLab credential for its host) | `read_repository` | an account that reads the manifests repository | the `k8s` source, private repository only | no |

A token's variable can have another name: the file's `*_env` key names it
(`worker.mastodon.token_env: MY_BOT_TOKEN`), never another `ATUALIZA_*` or `VIGIA_CENTRAL_*`
variable.

**Test a token** before going on:

```sh
# Mastodon bot: 200 and the application's name (any scope may call it)
curl -s -H "Authorization: Bearer $TOKEN" https://example.social/api/v1/apps/verify_credentials
# GitHub: "limit": 5000 under "core" (60 means the token was not taken)
curl -s -H "Authorization: Bearer $TOKEN" https://api.github.com/rate_limit
# Docker Hub: a JSON with "token" (401: wrong username or token)
curl -s -H 'Content-Type: application/json' -d '{"username":"you","password":"'"$TOKEN"'"}' \
  https://hub.docker.com/v2/users/login
# GitLab: 200 and the token's user
curl -s -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $TOKEN" https://gitlab.example.org/api/v4/user
# Forgejo / Gitea: 200 and the token's user
curl -s -o /dev/null -w '%{http_code}\n' -H "Authorization: token $TOKEN" https://forgejo.example.org/api/v1/user
# Kubernetes repository: 200 (404: the project path or the file; 401: the token)
curl -s -o /dev/null -w '%{http_code}\n' -H "Authorization: Bearer $TOKEN" \
  "https://gitlab.example.org/api/v4/projects/infra%2Fk8s-config/repository/files/README.md?ref=main"
```

The page's *Test* button does the same for each credential and channel, from the worker.

### 4. What to watch

`worker.sources` says where the rounds look; start with `[watch]` and add the others when the
first rounds work:

- **`watch`**: the `watch` list of `config/atualiza.yaml`, plus what is added on the page
  (Monitors). Replace the example entries with what you run; the example's JSON addresses point
  at `example.org` and only show up as notes.
- **`ssh`**: containers on your hosts, through a read-only probe. Install it on each host
  ([The SSH probe](#the-ssh-probe)), put the key and `known_hosts` in `./ssh` (mounted at `/ssh`
  in the worker only), readable by uid 65532 (`sudo chown 65532 ssh/id_ed25519`), and set
  `worker.ssh.key_file: /ssh/id_ed25519` and `known_hosts_file: /ssh/known_hosts`. The hosts go
  in `targets`.
- **`k8s`**: one directory per app (`<app>/deployment.yaml`) in a GitLab repository:
  `worker.k8s.gitlab` and `project`, and `ATUALIZA_K8S_TOKEN` in `worker.env` if it is private. No
  cluster credentials: the manifests are read from the repository.

`rules` and `skip` apply to every source ([Adding and removing what is watched](#adding-and-removing-what-is-watched)).

### 5. Start

```sh
docker compose up -d
docker compose logs atualiza          # "config: /config/atualiza.yaml (...), sets ...", "atualiza X serving on :8080"
docker compose logs atualiza-worker   # "atualiza X worker started", then "queued round for ..." and the round's
                              # summary: "N images, N behind, N new"
curl -s http://127.0.0.1:8080/healthz    # ok
curl -s http://127.0.0.1:8080/readyz     # "not ready" while the database is down
```

The worker runs its first round at once, then every hour at :47, and the report at
`worker.report`'s hour; change both on the page (*Settings → Schedule*). If its log says
`ATUALIZA_WORKER_KEY is not set`, nothing can be saved on the Credentials and Notifications pages.

Point your HTTPS reverse proxy at `127.0.0.1:8080` (`ATUALIZA_PORT` changes the host port) for
`panel.base_url`, and set `panel.trusted_proxies` to the address the proxy reaches the container
from (with the published port, the compose network's gateway, e.g. `172.16.0.0/12`). Then:
1. Sign in, and check the report and *Settings → Sources*.
2. As an admin, add a notification channel and credentials (step 3), and press *Test*.
3. Make your first API token on **API** in the menu (`/api-docs`), or one for a service:
   `docker compose exec atualiza /atualiza token add <name>` ([API](#api)).

### Upgrading

The compose pulls `registry.gutocarvalho.net/images/atualiza:latest` unless `ATUALIZA_IMAGE` in
`.env` says otherwise; in production pin the immutable `X.Y.Z-BUILD` tag there. To upgrade,
change `ATUALIZA_IMAGE` to the new release
(`registry.gutocarvalho.net/images/atualiza:X.Y.Z-BUILD`; see [CHANGELOG](CHANGELOG.md)) and run
`docker compose up -d`. The page and the worker migrate the database at start (whichever starts
first; a lock keeps them from both doing it). A release that changes the config format is a major
version and says so in the CHANGELOG; `atualiza config check` the file before upgrading. **From
0.x to 1.0** the settings move from the environment into the file: CHANGELOG 1.0.0, *Adopting
the file*.

### Settings

Every setting is a key of [`atualiza.yaml`](config.example.yaml) (the example sets or shows
each one, commented), named by `ATUALIZA_CONFIG` and read by both containers: top-level keys are
for both, `worker:` for the worker, `panel:` for the page ([decision 0007](docs/decisions/0007-settings-in-yaml.md)).
Unknown keys are refused, and an error names the key, never the value. Each key stands for the
variable 0.x read; a 0.x setting variable still in the environment stops the start and says
which key to set. The file is read again every 30 s: the lists (worker) and `lang` (page) change
at once, the rest when the process restarts (the log says "restart to apply ..."). A file that
does not load is refused and the one in force stays; each process keeps the last good one in the
database, so a restart on a broken file starts on it.

| Key | 0.x variable | Default | |
|---|---|---|---|
| `lang` | `ATUALIZA_LANG` | `en` | `en` or `pt`: the bot's messages and the page's default |
| `timezone` | `ATUALIZA_TIMEZONE` | `UTC` | the report hour and the times on the page |
| `worker.sources` | `ATUALIZA_SOURCES` | | `[k8s, ssh, watch]`, any of them; required |
| `worker.infra` | `ATUALIZA_INFRA` | `false` | `true` to include databases, caches and base images |
| `worker.infra_api` | | `false` | `true` to check those images for the API alone: `/api/v1/items` lists them with `quiet: true` (`?quiet=1` for them alone), never as `actionable`, and no message, page, count or central report mentions them. `worker.infra: true` wins |
| `worker.report` | `ATUALIZA_REPORT` | `daily 9` | `daily HOUR`, `WEEKDAY HOUR` (`monday 9`) or `off`: the worker's first schedule (daily), and on the command line the first round at or after that hour sends it |
| `worker.report_url` | `ATUALIZA_REPORT_URL` | | the page, for the link in long messages |
| `worker.max_chars` | `ATUALIZA_MAX_CHARS` | `1200` | longest message; past it, the first lines and that link |
| `worker.upstream_ttl` | `ATUALIZA_UPSTREAM_TTL` | `6h` | how long upstream tags are reused; `0` asks every round |
| `worker.monitors_file` | `ATUALIZA_MONITORS` | | 0.4's web monitors file: imported into the database once |
| `worker.k8s.gitlab`, `.project` | `ATUALIZA_K8S_GITLAB`, `_PROJECT` | | GitLab base URL and path (`group/k8s-config`) of the manifests repository |
| `worker.k8s.ref`, `.path` | `ATUALIZA_K8S_REF`, `_PATH` | `main`, `apps` | branch or tag; directory with one subdirectory per app |
| `worker.ssh.key_file`, `.known_hosts_file` | `ATUALIZA_SSH_KEY`, `_KNOWN_HOSTS` | | the probe's private key and a known_hosts with every target |
| `worker.mastodon.url`, `.notify_to` | `ATUALIZA_MASTODON_URL`, `ATUALIZA_NOTIFY_TO` | | the bot's instance; accounts to message (`[alice, bob@other.example]`) |
| `worker.vigia_central.url`, `.token_env`, `.instance_name` | `ATUALIZA_VIGIA_CENTRAL_URL`, `_TOKEN_ENV`, `ATUALIZA_INSTANCE_NAME` | off; host name | [Central platform](#central-platform) |
| `panel.base_url` | `ATUALIZA_BASE_URL` | | public URL of the page; required |
| `panel.family` | `ATUALIZA_FAMILY` | `gcn` | page colours: `gcn` (red) or `bolha` (yellow) |
| `panel.site`, `.site_url` | `ATUALIZA_SITE`, `_SITE_URL` | `gutocarvalho.net`, `https://gutocarvalho.net` | the site named in the footer |
| `panel.monitors_file` | `ATUALIZA_MONITORS` | `<audit dir>/monitors.json` | 0.4's web monitors file, as the page sees it |
| `panel.trusted_proxies` | `ATUALIZA_TRUSTED_PROXIES` | | whose `X-Forwarded-For` to believe (sign-in limits, API's bad-token limit) |
| `panel.sign_in.type` | `ATUALIZA_AUTH` | `mastodon` | `mastodon`, `oidc` or `local`; or `providers_file` |
| `panel.sign_in.providers_file` | `ATUALIZA_AUTH_CONFIG` | | goweb's providers file, for several providers |
| `panel.sign_in.roles`, `.global_admins` | `ATUALIZA_ROLES`, `_GLOBAL_ADMINS` | | roles or groups let in, with levels |
| `panel.sign_in.client_id` | `ATUALIZA_CLIENT_ID` | | the sign-in application |
| `panel.sign_in.session_ttl`, `.sessions_file` | `ATUALIZA_SESSION_TTL`, `_SESSIONS_FILE` | `4h`, `<audit dir>/sessions.json` | |
| `panel.sign_in.mastodon.instance` | `ATUALIZA_INSTANCE` | | where people sign in (Mastodon) |
| `panel.sign_in.oidc.*` | `ATUALIZA_OIDC_*` | | `issuer`, `scopes`, `roles_claim`, `org_roles_claim`, `roles_org`, `end_session`, `prompt` |
| `panel.sign_in.local.users_file`, `.totp_level` | `ATUALIZA_USERS_FILE`, `_TOTP_LEVEL` | `<audit dir>/users.json`, `admin` | local accounts |

In the environment, besides `ATUALIZA_CONFIG`:

| Variable | Default | |
|---|---|---|
| `ATUALIZA_LISTEN` | `:8080` | the page's address (the healthcheck follows it) |
| `ATUALIZA_DATA` | `/data` | the SQLite database and `upstream.json` (the tag cache); `state.json` and `report.json` are still written as copies for pages before 0.5 |
| `ATUALIZA_AUDIT_DIR` | `ATUALIZA_DATA` | the page's own files: `access.jsonl` (who signed in, who changed what), `tokens.json` (API tokens), `users.json` and `sessions.json` |
| `ATUALIZA_DB` | `<data>/atualiza.db` | the database, for both: a `postgres://` DSN or a SQLite file. From SQLite to PostgreSQL: `ATUALIZA_DB=postgres://... atualiza db import <atualiza.db>`, once, into an empty database, with the worker stopped |
| `ATUALIZA_AUTH_DB` | | the page only: accounts, API tokens and ended sessions in a database instead of `ATUALIZA_AUDIT_DIR`, for [several replicas](#several-replicas) |
| `ATUALIZA_SECRET` | | the page: 32+ random characters, signs the cookies |
| `ATUALIZA_AUTH_KEY` | | the page, local accounts: seals TOTP secrets (not `ATUALIZA_SECRET`) |
| `ATUALIZA_CLIENT_SECRET` | | the page: the sign-in application's secret (`panel.sign_in.client_secret_env` names another variable) |
| `ATUALIZA_WORKER_KEY` | | the worker's key (64 hex characters): opens credentials and channel secrets saved on the page; the worker only |
| `ATUALIZA_MASTODON_TOKEN`, `ATUALIZA_GITHUB_TOKEN`, `ATUALIZA_K8S_TOKEN` | | the worker's tokens (step 3); `worker.mastodon.token_env`, `worker.github_token_env`, `worker.k8s.token_env` name other variables |
| `ATUALIZA_PUSH_URL` | | the worker: an Uptime Kuma push monitor (its URL holds a token), up after a round, down when it fails (`worker.push_url_env`) |
| `VIGIA_CENTRAL_TOKEN` | | the worker: the central platform's token, by the name in `worker.vigia_central.token_env` |

Upstream tags are kept for `worker.upstream_ttl` between rounds, so hourly rounds stay well under
Docker Hub's anonymous limit; a new release shows up within that time. Alerts can be held for
maintenance (*Settings → Schedule*): new versions are then neither sent nor marked, and go out
after.

### Other ways to run

**Without compose.** The same image twice, sharing the database and the file's directory
(mounted read-only in both, a directory so a file replaced with `mv` is seen). With decision 0004
of go-app-template's names: `/etc/atualiza/config` (`atualiza.yaml`, `auth.yaml`) at `/config`
in both, `ATUALIZA_CONFIG=/config/atualiza.yaml`; the secrets in `/etc/atualiza/panel.env` and
`/etc/atualiza/worker.env`; the probe's key and `known_hosts` in `/etc/atualiza/ssh`, at `/ssh`
read-only in the worker only. Containers `atualiza-worker` `worker` (with
`--stop-timeout 600`, the secrets and the SSH key) and `atualiza` `serve` (read-only, `--cap-drop ALL`,
`--health-cmd "/atualiza serve -healthcheck"`, a volume for `ATUALIZA_AUDIT_DIR`). Without
`ATUALIZA_DB` both use a SQLite file in `/data`, which they must then share; SQLite stays
supported for a small install (decision 0002).

**Kubernetes.** [`deploy/k8s.yaml`](deploy/k8s.yaml) has the panel in two replicas and one worker, with
their probes (`/livez`, `/readyz`), limits and a `PodDisruptionBudget`. Its first lines list the ConfigMap and the
Secrets it expects; you provide PostgreSQL and the route. The accounts and sessions are in the
database ([Several replicas](#several-replicas)), so no volume is needed.

#### Several replicas

The page can run more than once when nothing it needs is in its folder. Give it a PostgreSQL role
of its own, so the worker cannot touch the accounts, and set `ATUALIZA_AUTH_DB` in the page's
environment only:

```sql
CREATE ROLE atualiza_auth LOGIN PASSWORD '...';
GRANT CONNECT ON DATABASE atualiza TO atualiza_auth;
\c atualiza
CREATE SCHEMA auth AUTHORIZATION atualiza_auth;
ALTER ROLE atualiza_auth SET search_path = auth;
```

`ATUALIZA_AUTH_DB=postgres://atualiza_auth:...@postgres:5432/atualiza?sslmode=disable`. Start one
page first, with `ATUALIZA_AUDIT_DIR` still mounted and the old one stopped: it takes in the
accounts, tokens and ended sessions it finds there, and from then on uses only the database. The
files stay as they were: going back to them brings back an account disabled or a token revoked
since. Who signed in and who changed what goes to the process log too (`"msg":"access"`), and to
`access.jsonl` only when the folder is there. The worker stays at one.

**Outside a container: not recommended.** atualiza is made and tested for containers, with Docker
Compose or Kubernetes. `go build -o atualiza .` gives a binary for development; as an installation
it is not tested, and the container's isolation (read-only, no privileges) is lost.

To develop:

```sh
go build -o atualiza .
ATUALIZA_CONFIG=config.example.yaml ATUALIZA_DATA=./data ./atualiza -dry-run -table
```

One round from the command line still works (`atualiza`, no command): `-dry-run` prints the
messages without sending them or writing anything; `-report` sends the report now; `-table`
prints every image, not only the ones behind. On the command line the report goes with the
first round at or after `worker.report`'s hour.

## API

Everything the report page shows, the web monitors and "run now" are in the JSON API, under
`/api/v1` on the page's own address, on goweb's API standard (open/gcn/goweb's `api` package,
the same as rastreia and registra). **The contract is [`openapi.yaml`](openapi.yaml)** (OpenAPI
3.1); a test fails when a route and the document differ
([decision 0001](docs/decisions/0001-read-only-api.md),
[decision 0004](docs/decisions/0004-write-api.md) for the writes).

### Getting a token

Open **API** in the menu (`/api-docs`). The page documents every route from the contract,
signed in or not. Signed in, the same page makes your own read token (`atualiza_...`, with a
name you pick, for 1, 7 or 30 days), shows it once, and lists and revokes your tokens. Send it as
`Authorization: Bearer atualiza_...`.

There are two kinds of token:
- **Personal**: made on `/api-docs`. It reads only, and acts as you.
- **Service**: made on the server, one per consumer (a CLI, an MCP server, a dashboard), with
  any lifetime and the write scopes. It shows in the log as `token:<name>`:

```sh
docker compose exec atualiza /atualiza token add dashboard --days 365          # reads only
docker compose exec atualiza /atualiza token add mcp --days 90 --scope read --scope monitors:write --scope runs:write
docker compose exec atualiza /atualiza token list
docker compose exec atualiza /atualiza token revoke <id>
```

`token add` prints the token once: put it straight into your vault. Tokens live in
`tokens.json` in `ATUALIZA_AUDIT_DIR`, or in the database of `ATUALIZA_AUTH_DB`.

| Scope | Lets the token |
|---|---|
| `read` (every token made without `--scope`) | read every route: the last round, monitors, config, runs, health |
| `monitors:write` | add, replace (pause included) and remove web monitors; also see JSON version addresses whole |
| `runs:write` | queue a round or the report now |

A token with a write scope needs `--scope read` too if it also reads. Reads also accept a
signed-in session; writes take a Bearer token only, never a session.

### Endpoints

| | |
|---|---|
| `GET /api/v1/openapi.json` | The contract (OpenAPI 3.1), public; `/api-docs` shows it for people |
| `GET /api/v1/health` | Health in goweb's standard format: `status` (ok/degraded/down), `checks` `worker`, `last_round`, `config` |
| `GET /api/v1/items?status=&level=&source=&where=&image=&actionable=1&new=1&limit=&offset=` | Every image of the last round, one per place it runs, with `total` |
| `GET /api/v1/updates` | What the report page shows: one line per image:tag that needs action, with where it runs |
| `GET /api/v1/monitors`, `GET /api/v1/monitors/{id}` | The rules and projects added on the page or through the API |
| `POST /api/v1/monitors` | Add a web monitor, as the page's form does (`monitors:write`) |
| `PUT /api/v1/monitors/{id}`, `DELETE /api/v1/monitors/{id}` | Replace (paused included) or remove one (`monitors:write`) |
| `GET /api/v1/config` | The config file as the worker last read it: path, when, refused or not, its lines |
| `GET /api/v1/runs?limit=` | The worker's latest jobs, newest first |
| `POST /api/v1/runs` | `{"kind": "round"}` or `"report"`: queued now (202), the worker runs it; one of each kind at a time (`runs:write`) |

What the config file sets is read-only: a monitor with one of its project names or image
patterns answers 409 `managed_by_file`; change it in the file. Channels, credentials and the
schedule are never written through the API. A JSON version address may carry a token: only a
token holding `monitors:write` (or an editor on the page) sees it whole.

### Errors

Errors come as `{"error": "code", "message": "..."}` (goweb's standard body; programs read
`error`, the message is for people; `fields` may say which field). Every answer carries
`version`; times are RFC 3339 UTC. With a valid token, an unknown path under `/api/` answers a
JSON 404 (405 for a wrong method); without one, 401 comes first.

| Status | Code | |
|---|---|---|
| 400 | `bad_parameter` | A query parameter out of range, or a body that is not one JSON object with known fields only |
| 401 | `unauthorized` | No token, or it ended or was revoked |
| 403 | `forbidden` | The token lacks the route's scope, or a browser session tried to write |
| 404 | `not_found` | No such monitor, or no such API route |
| 405 | `method_not_allowed` | The route exists with another method |
| 409 | `managed_by_file` | The config file has this project name or image pattern |
| 409 | `name_taken` | A web monitor already has this name or pattern |
| 409 | `too_many` | 500 web monitors at most |
| 409 | `already_queued` | A round or report asked for by hand is waiting or running |
| 422 | `invalid` | The monitor did not pass the page's checks, or its type changed |
| 429 | `too_many_attempts` | Too many bad tokens from one address |
| 503 | `unavailable` | No round has run yet; `/health` answers 503 when the database is down |

### Examples

```sh
TOKEN=atualiza_...          # from /api-docs, kept in your vault
API=https://atualiza.example.org/api/v1

curl -s -H "Authorization: Bearer $TOKEN" $API/updates
curl -s -H "Authorization: Bearer $TOKEN" "$API/items?actionable=1&source=ssh"
curl -s -H "Authorization: Bearer $TOKEN" $API/health

# a service token with monitors:write: watch an image's GitHub releases
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"type":"image","pattern":"ghcr.io/acme/app","kind":"github","target":"acme/app"}' $API/monitors

# a service token with runs:write: run a round now, then see how it went
curl -s -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
  -d '{"kind": "round"}' $API/runs
curl -s -H "Authorization: Bearer $TOKEN" "$API/runs?limit=1"
```

## The SSH probe

The probe is how atualiza sees what runs on a host that is not in Kubernetes: Docker
containers on the host and, on a Proxmox VE node, inside its running LXC containers and VMs
(with the guest agent). It is a short read-only script, not a service: nothing runs on the
host until atualiza connects during a round, runs it, and reads its output.

**What the host needs:** `bash`, `sudo`, `flock` and `sshd`, and the host reachable from where
atualiza runs (its SSH port open to that machine only). One Proxmox node covers its guests:
there is no need for SSH into each VM or container.

**1. Make the bot's key** (once, in the `ssh` directory next to `docker-compose.yml`):

```sh
ssh-keygen -t ed25519 -N "" -C atualiza -f ssh/id_ed25519
sudo chown 65532 ssh/id_ed25519         # the user the image runs as
cat ssh/id_ed25519.pub                  # the public key, for step 2
```

**2. Install the probe on each host** (as root, from a copy of this repository's `probe/`):

```sh
curl -fsSLO https://gitlab.gutocarvalho.net/open/vigia/atualiza/-/raw/main/probe/install.sh
curl -fsSLO https://gitlab.gutocarvalho.net/open/vigia/atualiza/-/raw/main/probe/atualiza-probe
less install.sh atualiza-probe       # read them: they run as root
sudo sh install.sh 'ssh-ed25519 AAAA... atualiza'
```

It creates the user `atualiza` (no password), installs `/usr/local/sbin/atualiza-probe`, lets
that user run that one script with sudo (`/etc/sudoers.d/atualiza`), and puts the key in its
`authorized_keys` as `command="sudo -n /usr/local/sbin/atualiza-probe",restrict`: whatever the
client asks, the host runs the probe and nothing else (no shell, no tunnels, no forwarding).
It runs the probe once and prints two lines:

```
pve1   pve1.example.org:22   atualiza                     ← for the targets
[pve1.example.org]:22 ssh-ed25519 AAAA...                 ← for atualiza's known_hosts
```

**3. Tell atualiza:** add the host to `targets` in `config/atualiza.yaml` (`name`, `address`,
and `user: atualiza`; change the address if atualiza reaches the host by another name) and the
second line to `ssh/known_hosts`. Compare that key with the host's own (`ssh-keygen -lf
/etc/ssh/ssh_host_ed25519_key.pub`), never take one from the network blindly: atualiza refuses
hosts it doesn't know and keys that changed.

**Check it** from the machine atualiza runs on:

```sh
ssh -i ssh/id_ed25519 -p 22 atualiza@pve1.example.org     # prints the containers
```

*Settings → Sources* on the page lists the targets with how the last round went ("no access",
"busy"...). To remove the probe from a host: `sudo sh install.sh --uninstall`, then take the
host out of the targets and known_hosts.

If a host is not reachable from where atualiza runs (another network, behind NAT), run
atualiza where it can reach it; a probe that sends its list to atualiza instead may come later.

The probe skips the guests when `/etc/pve` doesn't answer, and holds a lock so a probe stuck on
a hung cluster filesystem can't pile up.

## CI runners: leaving out job containers

A CI runner starts containers for other people's pipelines, with whatever image their job asks
for. The probe sees them like any other container, so without help they show up in the report
and the messages as if they were your apps. A `skip` entry leaves them out of every round, before
anything is compared, reported, remembered or sent (in the text targets file, the same as a line
`skip <target>/<guest> [container-glob ...]`):

```yaml
skip:
  - where: pve1/ci-runner            # <target>/<guest>
    containers: [runner-*-project-*-concurrent-*]
```

- `<target>` is a name defined in `targets`; `<guest>` is the LXC or VM name the Proxmox node
  shows (what the report shows after the `/`), or `-` for the host itself.
- With no glob, every container there is left out. With globs, only the containers whose name
  matches one of them ([`path.Match`](https://pkg.go.dev/path#Match): `*`, `?`, `[a-z]`).
- An unknown target, a bad glob or two entries for the same guest stop the round with the line
  number. `skip` is no longer usable as a target name.
- Each round logs how many containers were left out on each guest; *Settings → Sources* lists
  them.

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
own container, named `gitlab-runner` or `forgejo-runner` in the usual setups. The same in the
text targets file:

```
pve1   pve1.example.org:44400   atualiza
skip pve1/gitlab-runner   runner-*-project-*-concurrent-*
skip pve1/forgejo-runner  FORGEJO-ACTIONS-TASK-* GITEA-ACTIONS-TASK-*
skip pve1/-               runner-*-project-*-concurrent-*    # a runner on the node itself
```

A runner that keeps its jobs inside its own Docker-in-Docker container needs no entry: the probe
only sees the `docker:dind` container, which is yours.

## Central platform

atualiza can send each round to a central platform that shows several apps per organization
(vigia; open/gcn/goweb's `report` package, [decision 0005](docs/decisions/0005-report-to-central.md)).
It sends what the report page shows: the lines to update, with where each one runs, and the
counts. Each round replaces the one before. The worker sends, from inside out; nothing on the
platform reaches atualiza. It is off until the URL is set; in `atualiza.yaml`:

```yaml
worker:
  vigia_central:
    url: https://central.example.org
    token_env: VIGIA_CENTRAL_TOKEN     # the variable with the token: must start with VIGIA_CENTRAL_
    instance_name: atualiza (main)     # how the platform names it (default: the container's host name)
```

and the installation's token, from the platform, in `worker.env` as `VIGIA_CENTRAL_TOKEN`
(`docker-compose.yml` gives it to the worker only). Run `docker compose up -d`; the worker logs
`reporting to <URL>`. Then
`docker compose exec atualiza-worker /atualiza report-all` queues the last round now.

## Architecture

One Go binary: `atualiza worker` runs the rounds and the report from a schedule in the database
(open/gcn/goweb `jobs`: a queue with leases and unique keys, so a slot never runs twice),
`atualiza serve` is the page and the API, and `atualiza` alone runs one round. The database
(PostgreSQL through goweb `pgkit`, or SQLite through `sqlitekit` with WAL; decision 0002) keeps
the web monitors, the last round, the schedule, the sealed credentials and channels, and, per
image and tag, the newest upstream version already announced (and a week of what was announced
when, for the report), so a message only carries news and a version is never announced twice.
Images that stop running are dropped from it. 0.4's `state.json`, `report.json` and
`monitors.json` are imported once.

```
k8s manifests (GitLab archive) ─┐
SSH probe on each host ─────────┼─> items ─> upstream (Hub, GitHub, Gitea, GitLab) ─> verdicts
watch list ─────────────────────┘                                                      │
                                         page + API <── database ──> messages (DM thread, channels)
```

The page writes the schedule, the web monitors and "run now" to the database and seals what is
typed on the Credentials and Notifications pages with the worker's public key; it never runs a
round and holds no secret. The Kubernetes source downloads the manifests directory as one archive
from the GitLab API: no cluster credentials, only read access to the repository. Upstream
lookups happen once per image and tag per round, eight at a time.

## Testing and security

The tests need no network: fake GitLab, Docker Hub, GitHub, Mastodon and SSH servers. They check
the version comparison against the cases of the script it replaces, the whole round end to end
(dry run, news, silence when there is nothing new, the daily report), the tag cache, the page
(sign-in with a fake instance, a refused role, a forged cookie, escaping), the API against its
contract, message splitting at the instance's limit, and that the SSH client refuses an unknown
host key. Every store test runs on SQLite and on PostgreSQL.

CI runs the shared security jobs (betterleaks, govulncheck and Trivy block; gosec, Semgrep,
yamllint, shellcheck and poutine inform) before the tests and the build.

What the bot can reach, if it is taken over: its key runs only the read-only probe on each host,
its Mastodon token only posts, and the Kubernetes source needs no cluster credentials. The image
is distroless, runs as a non-root user (65532) with a read-only filesystem, and the page holds
none of the worker's secrets.

**What is inside: the SBOM.** Each image carries the list of the packages and Go modules in it (SPDX), one per
platform, attached in the registry. To read it without pulling the image:

```sh
docker buildx imagetools inspect registry.gutocarvalho.net/images/atualiza:latest \
  --format '{{json (index .SBOM "linux/amd64").SPDX}}' > atualiza.spdx.json
```

`trivy sbom atualiza.spdx.json` lists the vulnerabilities known today in the Go modules. For the packages of the base
image too, scan the image itself: `trivy image registry.gutocarvalho.net/images/atualiza:latest`.

Please report vulnerabilities to contato@gutocarvalho.net, not in a public issue.

## Development

```sh
gofmt -l .                # must print nothing
go vet ./...
go test -p 1 ./...        # SQLite
GOWEB_TEST_BACKEND=postgres GOWEB_TEST_POSTGRES='postgres://postgres@127.0.0.1:5432/postgres?sslmode=disable' \
  go test -p 1 ./...      # the same tests on a throwaway PostgreSQL
```

[`AGENTS.md`](AGENTS.md) is the guide for changing atualiza, by hand or with a coding agent: the
commands, a map of the code and the rules a change must keep (the version comparison, the
read-only probe, a version announced once, secrets sealed for the worker, the API contract), with
the tests that guard each one.

Before opening a merge request, run `scripts/pre-pr.sh`: it runs every check of the pipeline
locally, with only Docker and git. [CONTRIBUTING.md](CONTRIBUTING.md) has the rest.

## Versions

`X.Y.Z-BUILD`: `X.Y.Z` in `VERSION`, `BUILD` the pipeline number. The image is
`registry.gutocarvalho.net/images/atualiza:X.Y.Z-BUILD` (public, linux/amd64); pin that tag in
production (`ATUALIZA_IMAGE` in `.env`). `X.Y.Z` and `latest` follow the newest build; the
example compose uses `latest`. What changed in each one:
[CHANGELOG](CHANGELOG.md).

The panel shows the running version at the top and, in the footer, where it runs. Once a day it looks
up the latest one in the public repository and registry and tells the administrators, on the page,
when there is a new version. Nothing about the installation is sent; `panel.updates.check: false` in
`atualiza.yaml` turns it off.

## Bot account

![avatar](docs/bot-avatar.png)

## Metrics and logs

The pages link to [Relata](https://relata.gutocarvalho.net), to report a problem or ask for a feature: plain links with
the app's name and version, and nothing is sent until a click. `panel.feedback.show: false` takes them off, `panel.feedback.url` names
another Relata.

With `panel.metrics.listen` set in `atualiza.yaml` (`127.0.0.1:9090`; in a container `":9090"`), the panel answers `GET /metrics` on that port, in the Prometheus text
format: `http_requests_total` and `http_request_duration_seconds` by route pattern,
`app_health_status` (each check of `/api/v1/health`: 0 ok, 1 degraded, 2 down),
`app_health_last_ok_timestamp_seconds`, `app_info`. It asks for no token: publish the port on
127.0.0.1 only and never forward it from the reverse proxy.

The log is one JSON object per line on stderr, plain text on a terminal.

## License

MIT. See [LICENSE](LICENSE).
