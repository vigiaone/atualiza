# Changelog

All notable changes to atualiza. Versions follow [SemVer](https://semver.org/); images are
published as `registry.gutocarvalho.net/images/atualiza:<version>-<build>`.



## 1.9.1 — 2026-12-31

### Changed
- "Report a problem" is quieter: a line of text with two links above the footer, no longer a box, and a plain button at
  the top. ui 0.9.0.

## 1.9.0 — 2026-12-30

### Added
- "Report a problem" in the header, and a block above the footer to report a problem or ask for a feature on
  [Relata](https://relata.gutocarvalho.net), where an e-mail address is enough. The sign-in page has them too.
  They are links with the app's name and version, and nothing is sent until a click. `panel.feedback.show: false` takes them
  off and `panel.feedback.url` names another Relata.

### Changed
- The menu is in two lines, as in the central panel: API, release notes, account and language at the top; the sections
  on a line of their own below, which stays in sight while the page scrolls. "Report a problem" is at its end.
- goweb 0.56.0 and the family's ui 0.8.0.

## 1.8.1 — 2026-12-29

### Fixed
- A GitHub project whose list of releases is very large (OpenBao: 20 MB) was never compared, and showed
  "?" without a reason. atualiza now asks for fewer releases when the answer is too large, and the log says
  why an upstream could not be read.
- The dated releases of MinIO and Silo (`RELEASE.2026-12-07T07-00-00Z`) are compared.

## 1.8.0 — 2026-12-29

### Added
- `worker.infra_api: true` checks the databases, caches and base images for the API alone:
  `/api/v1/items` lists them with `quiet: true` (`?quiet=1` for them alone), never as `actionable`. No message, page, count or report to the central
  platform mentions them. Off by default; `worker.infra: true` still treats them as any other image.

### Fixed
- RKE2 and K3s releases (`v1.37.4+rke2r1`) are compared with their revision, so a second build of the
  same version (`+rke2r2`) is seen as newer.

## 1.7.0 — 2026-12-27

### Changed
- The small label above the titles reads "vigia · atualiza", as in every module of the family; it named the
  site that runs atualiza for its authors. The texts speak of your servers, not of ours.
- Left out of the file, `panel.family` is now `gcn` (red, the look of the family) and the footer's site is
  gutocarvalho.net; they were `bolha` and bolha.io. A file that sets them sees no change.

## 1.6.1 — 2026-12-27

### Changed
- The running version sits under the name at the top, aligned to its right end (open/base/ui 0.6.2).

## 1.6.0 — 2026-12-27

### Added
- The running version beside the name at the top of every page, and in the footer where atualiza runs
  (Kubernetes, Docker, Podman or directly on the machine).
- Administrators see a notice at the top when a new version is out. The panel looks it up once a day
  in the public repository and registry, and sends nothing about the installation;
  `panel.updates.check: false` turns it off (goweb 0.41, its decision 0022).

## 1.5.0 — 2026-12-27

### Added
- With `vigia_central`, each report says where atualiza runs (Kubernetes, Docker, Podman or directly on
  the machine), which it finds out by itself (goweb 0.40).

### Changed
- The README says it: atualiza is made and tested for containers, and running the binary directly on a
  machine is not recommended.

## 1.4.1 — 2026-12-25

### Added
- The page says what the module uses to do its work, with links: OpenSSH, Docker Hub, GitHub,
  GitLab and Forgejo.

## 1.4.0 — 2026-12-23

### Added
- The page can run more than one replica: with `ATUALIZA_AUTH_DB` the accounts, API tokens, ended
  sessions and failed sign-ins are in a database instead of files. What the files hold is taken in
  at the first start, and the access log goes to the process log too. Without the variable nothing
  changes.

### Fixed
- Two changes to the monitors at the same moment, from two copies of the page, no longer undo one
  another.

## 1.3.0 — 2026-12-22

### Added
- `/livez` and `/readyz`, for Kubernetes: the first says the process answers, the second that it
  can take requests (its database answers and it is not stopping). `/healthz` stays as it was.

### Fixed
- Stopping or updating the app no longer cuts the requests it was still answering.

## 1.2.0 — 2026-12-22

### Added
- **`/metrics` for Prometheus**, on a port of its own: `panel.metrics.listen` in `atualiza.yaml` (e.g. `":9090"`), off
  when left out. It has the requests by route and the checks of `/api/v1/health`
  (`app_health_status`: 0 ok, 1 degraded, 2 down). It asks for no token, so publish it on
  127.0.0.1 only; the app's own port never has it. The worker opens none.

### Changed
- The server and the worker log one JSON object per line (`time`, `level`, `msg`, `app`, `version`) when the
  output is not a terminal; a panic and a failed start are level ERROR. The commands keep plain text.
- `atualiza serve` stopped by SIGTERM exits with 0 (it exited with 1).
- goweb 0.32.1 (its decision 0018), Go 1.27.

## 1.1.0 — 2026-12-22

Names and files follow go-app-template's decision 0004 (one name per app). The program reads
what it read in 1.0: only the repository's examples, the compose file and the docs move.

### Changed
- **Examples renamed:** `examples/atualiza.yaml` → `config.example.yaml` (copy it to
  `config/atualiza.yaml`), `.env.example` split into `panel.env.example` (the page's secrets) and
  `worker.env.example` (the worker's key and tokens); `.env.example` keeps only compose's own
  variables (database passwords, port, image). New `auth.example.yaml`: goweb's providers file,
  for `panel.sign_in.providers_file: /config/auth.yaml` (`TestAuthExampleLoads` loads it).
  `examples/` keeps only the old text files for `config import`.
- **docker-compose.yml:** services and containers `atualiza` (the page, was `web`) and
  `atualiza-worker` (was `worker`); each reads its own `env_file` (`panel.env`, `worker.env`)
  instead of variables passed through from `.env`; `./config` at `/config` read-only in both
  (`ATUALIZA_CONFIG=/config/atualiza.yaml`), `./ssh` at `/ssh` read-only in the worker only.
  `panel.env`, `worker.env` and `ssh/` are git- and docker-ignored.
- The start error without `ATUALIZA_CONFIG` names `config.example.yaml`.
- No path in the code changes: the SSH key and `known_hosts` have no default (they come from
  `worker.ssh.key_file` and `known_hosts_file`, read only, by the worker alone) and nothing
  assumes `/config/conf` or `/config/id_ed25519`.

### Upgrading

**With the compose file:** `docker compose down`, then move the secrets out of `.env`:
`ATUALIZA_SECRET`, `ATUALIZA_AUTH_KEY`, `ATUALIZA_CLIENT_SECRET` (and a providers file's
`client_id_env`/`client_secret_env` variables) into `panel.env`; `ATUALIZA_WORKER_KEY` (unchanged:
a new key leaves every sealed credential unreadable), `ATUALIZA_MASTODON_TOKEN`,
`ATUALIZA_GITHUB_TOKEN`, `ATUALIZA_K8S_TOKEN`, `ATUALIZA_PUSH_URL` and `VIGIA_CENTRAL_TOKEN` into
`worker.env`; `.env` keeps `POSTGRES_PASSWORD`, `ATUALIZA_DB_PASSWORD`, `ATUALIZA_PORT` and
`ATUALIZA_IMAGE`. A providers file goes in `config/auth.yaml` with
`providers_file: /config/auth.yaml`. Then `docker compose up -d --remove-orphans` (the old `web`
and `worker` containers go). `docker compose exec web ...` is now `exec atualiza ...`.

**gcn production (infra-config `atualiza/`), kuma**, in one deploy with the image:

1. `/etc/atualiza/config/` (new) holds `atualiza.yaml` (from `/etc/atualiza/conf/`) and
   `auth.yaml` (the providers file web-gcn-setup.sh writes, today mounted at `/auth/auth.yaml`);
   readable by uid 65532. In `atualiza.yaml`: `worker.ssh.key_file: /ssh/id_ed25519`,
   `worker.ssh.known_hosts_file: /ssh/known_hosts`, `panel.sign_in.providers_file:
   /config/auth.yaml`.
2. `/etc/atualiza/ssh/` (new) holds `id_ed25519` and `known_hosts` (moved with `mv` from
   `/etc/atualiza`), owned by 65532. The worker only reads them.
3. Worker (`atualiza-worker`): `-v /etc/atualiza/config:/config:ro -v /etc/atualiza/ssh:/ssh:ro`
   instead of `-v /etc/atualiza:/config:ro`; `ATUALIZA_CONFIG=/config/atualiza.yaml`. Its secrets
   in `/etc/atualiza/worker.env` (keep the file and its `ATUALIZA_WORKER_KEY`; append the token
   lines of `/etc/atualiza/env` and `central.env`, then drop those two); `db.env` stays.
4. Panel (`atualiza-web-gcn` → `atualiza`): `-v /etc/atualiza/config:/config:ro` instead of the
   `/config/conf` and `/auth` mounts; `ATUALIZA_CONFIG=/config/atualiza.yaml`;
   `web-gcn.env` → `/etc/atualiza/panel.env` (`mv`, the keys unchanged). The new container name
   reaches whatever names the old one (reverse proxy upstream, monitors).

## 1.0.0 — 2026-12-21

**Breaking: every setting moves into `atualiza.yaml`.** Read *Adopting the file* before
upgrading: with 0.x's environment, 1.0 does not start.

### Changed
- **Every setting that is not a secret is a key of `atualiza.yaml`**, the file that already held
  the lists (decision 0007, superseding 0003). Top-level keys are for both processes (`lang`,
  `timezone`), `worker:` for the worker, `panel:` for the panel; both read the same file
  (`ATUALIZA_CONFIG`, now required). Each key stands for one `ATUALIZA_*` variable of 0.x and
  is checked as that variable was; `examples/atualiza.yaml` names every key, and the README's
  Settings maps each one to its old variable.
- **The environment keeps only secrets and where a process runs:** `ATUALIZA_CONFIG`,
  `ATUALIZA_LISTEN`, `ATUALIZA_DATA`, `ATUALIZA_AUDIT_DIR`, `ATUALIZA_DB`, `ATUALIZA_SECRET`,
  `ATUALIZA_AUTH_KEY`, `ATUALIZA_WORKER_KEY`, the tokens (`ATUALIZA_MASTODON_TOKEN`,
  `ATUALIZA_GITHUB_TOKEN`, `ATUALIZA_K8S_TOKEN`, `ATUALIZA_PUSH_URL`, `ATUALIZA_CLIENT_SECRET`)
  and the variables a configuration names (`VIGIA_CENTRAL_TOKEN`, a providers file's
  `client_id_env`/`client_secret_env`). A token may live under another name: the file's `*_env`
  key names it (`worker.mastodon.token_env: MY_TOKEN`), never another `ATUALIZA_*` variable, a
  `VIGIA_CENTRAL_*` one or one another key names.
- **A setting left in the environment stops the start**, with a message naming the variable and
  the key to set instead, never the value. An empty variable does not count.
- The file is read again while running: the worker takes new lists at once, the panel a new
  `lang`; other changes are logged as `restart to apply <keys>`. A refused file keeps the one in
  force; the panel keeps its own last good copy in the database (no migration), so a restart on
  a broken file starts on it.
- **Removed:** the three text files as settings (`ATUALIZA_RULES`, `ATUALIZA_WATCH`,
  `ATUALIZA_SSH_TARGETS`; `atualiza config import` still turns them into the YAML's lists), and
  two fallbacks between variables: `worker.report_url` no longer defaults to the panel's address
  and `panel.sign_in.mastodon.instance` no longer to the bot's instance.
- `docker-compose.yml` mounts `./config` in both containers and the SSH key from `./ssh` in the
  worker only; `.env.example` holds only secrets.

### Adopting the file

In one deploy, for each container: move the settings into `atualiza.yaml`, remove their
variables, mount the file's directory, then start 1.0. Mount the directory, not the file (a file
replaced with `mv` is seen only through its directory), read-only, readable by uid 65532, and
never the directory of your secret env files. Each variable becomes the key the README's
Settings table names; lists become YAML lists (`ATUALIZA_SOURCES=k8s ssh watch` →
`sources: [k8s, ssh, watch]`), `ATUALIZA_INFRA=yes` → `infra: true`, and
`ATUALIZA_AUTH_CONFIG` → `panel.sign_in.providers_file` (the providers file itself, its ids and
its `*_env` names stay as they are). `atualiza config check atualiza.yaml` checks the file's
shape before the start. A 0.x worker refuses a file with the new sections, so the image and the
file change together; to roll back, restore the 0.x image, environment and a lists-only file.

**gcn production (infra-config `atualiza/`), kuma:**

1. `atualiza.yaml` (shipped by setup.sh to `/etc/atualiza/conf/atualiza.yaml`): add above the
   lists

   ```yaml
   lang: pt
   timezone: America/Sao_Paulo
   worker:
     sources: [k8s, ssh, watch]
     report: daily 9
     report_url: https://atualiza.gutocarvalho.net
     monitors_file: /web/monitors.json
     k8s: {gitlab: https://gitlab.gutocarvalho.net, project: open/gcn/k8s-config}
     ssh: {key_file: /config/id_ed25519, known_hosts_file: /config/known_hosts}
     mastodon: {url: https://bolha.us, notify_to: [gutocarvalho]}
     vigia_central: {url: https://app.vigia.one, token_env: VIGIA_CENTRAL_TOKEN, instance_name: atualiza (kuma)}
   panel:
     base_url: https://atualiza.gutocarvalho.net
     family: gcn
     site: gutocarvalho.net
     site_url: https://gutocarvalho.net
     monitors_file: /monitors/monitors.json
     trusted_proxies: [172.31.250.0/24]
     sign_in: {providers_file: /auth/auth.yaml}
   ```

   (`testdata/production-settings.yaml` holds the same; the tests build from it what 0.16.3
   built from the scripts' variables, worker and panel.) `notify_to` replaces setup.sh's
   `ATUALIZA_NOTIFY_TO` override: change the file instead.
2. **setup.sh (worker):** `/etc/atualiza/env` keeps only `ATUALIZA_CONFIG=/config/conf/atualiza.yaml`
   and `ATUALIZA_MASTODON_TOKEN`, plus the optional `ATUALIZA_PUSH_URL` and `ATUALIZA_GITHUB_TOKEN`
   lines. Remove `ATUALIZA_SOURCES`, `_K8S_GITLAB`, `_K8S_PROJECT`, `_SSH_KEY`, `_SSH_KNOWN_HOSTS`,
   `_MASTODON_URL`, `_NOTIFY_TO`, `_LANG`, `_TIMEZONE`, `_REPORT`, and the `ATUALIZA_REPORT_URL`
   and `ATUALIZA_MONITORS` lines. `central.env` keeps only `VIGIA_CENTRAL_TOKEN` (its URL,
   `_TOKEN_ENV` and `ATUALIZA_INSTANCE_NAME` lines go: they are in the file). `db.env` and
   `worker.env` stay. Without the token the worker logs `not reporting` and runs as before,
   so the file may always carry `vigia_central`. Mounts stay (`/etc/atualiza:/config:ro` already holds `conf/`), the dry run
   too. Pin the 1.0.0 image.
3. **web-gcn-setup.sh (panel):** `web-gcn.env` keeps only `ATUALIZA_CONFIG=/config/conf/atualiza.yaml`,
   `ATUALIZA_SECRET`, `ATUALIZA_AUTH_KEY`, `ATUALIZA_DATA=/data`, `ATUALIZA_AUDIT_DIR=/audit` and
   step 6's `ATUALIZA_LOGIN_CLIENT_ID` and `ATUALIZA_LOGIN_CLIENT_SECRET`. Remove `ATUALIZA_AUTH`,
   `_TOTP_LEVEL`, `_BASE_URL`, `_TRUSTED_PROXIES`, `_FAMILY`, `_SITE`, `_SITE_URL`, `_LANG`,
   `_TIMEZONE`, `_MONITORS`, and step 6's `ATUALIZA_AUTH_CONFIG` line (now `providers_file`).
   `docker create atualiza-web-gcn` gains `-v /etc/atualiza/conf:/config/conf:ro`. Since the
   file names `/auth/auth.yaml` always, step 6 must always write `auth-gcn.yaml` and mount it:
   without the OIDC client, with the `local` provider alone (same id and settings), instead of
   falling back to `ATUALIZA_AUTH=local`. Provider ids `local` and `vigia` do not change. Pin the
   1.0.0 image.

## 0.16.3 — 2026-12-21

### Fixed
- **`atualiza user` manages the accounts the panel signs in with.** It built its local
  accounts from the `ATUALIZA_*` variables alone, so with `ATUALIZA_AUTH_CONFIG` it ignored the
  file's local provider (its id, `users_file`, `totp_level`): it could manage another accounts
  file, and deleting an account left the web tokens it owned as `<id>:<name>`. It now reads the
  same sign-in config as the panel, and refuses, saying so, when that sign-in has no local
  provider (Mastodon or OIDC only), instead of writing a `users.json` nobody signs in with. Run
  it with the panel's environment (`docker compose exec web /atualiza user ...`); it does not
  need `ATUALIZA_BASE_URL` or `ATUALIZA_SECRET`.

### Changed
- Reporting to the central platform lives in `report.go` and plugs in from its own `init`
  (go-app-template rule 12; decision 0005's note). What is sent, its settings and the database
  migrations are the same.

## 0.16.2 — 2026-12-21

### Fixed
- **The container healthcheck works with any `ATUALIZA_LISTEN`.** With `0.0.0.0:8080` or
  `[::]:8080` it asked a wrong address and the container was marked unhealthy; it now asks
  127.0.0.1 on that port, and gives up after 3 seconds instead of hanging.
- **A failing page no longer takes the answer down with it.** An unexpected error while drawing
  a page shows the usual error page (the API answers `internal`), logs the details, and the
  other requests go on.
- **The page stops cleanly.** On `docker stop` (SIGTERM) it finishes the requests in flight
  (up to 10 seconds) and closes the database, instead of being cut off.

### Security
- Every form has a size limit (64 KiB) before it is read: "Run now" on Settings and the
  pause/resume/remove buttons on Monitors had none. Request headers are capped at 16 KiB.
- The pages send `X-Frame-Options: DENY`, `Cross-Origin-Opener-Policy: same-origin` and a
  `Permissions-Policy` that turns off camera, microphone and location.

### Changed
- goweb 0.28.0 (its module moved to `open/base/goweb`; no change in behaviour).

## 0.16.1 — 2026-12-21

### Changed
- The repository moved to `open/vigia/atualiza` (the vigia family's group); the Go module path
  follows. No change in behaviour. The old address redirects.
## 0.16.0 — 2026-12-21

### Added
- The panel can take its current sign-in and the vigia sign-in together (`<PREFIX>_AUTH_CONFIG`,
  a YAML file with both providers): goweb 0.27.1 reads Zitadel's project roles from one
  organization only (`roles_org`, goweb decision 0017), so a role held in another organization
  opens nothing.
## 0.15.4 — 2026-12-20

### Security
- **A GitLab address set on Settings > Sources reaches public addresses only.** The
  Kubernetes source's archive was fetched with a client that could dial any address, so an
  admin could point it at an internal host and port and read the connection error on the
  Sources page. When the page names another host than `ATUALIZA_K8S_GITLAB`, the fetch now
  goes through the same public-only dial check as web monitors (redirects still stay on the
  same https host). The operator's `ATUALIZA_K8S_GITLAB` is trusted as before, also when the
  page names that same host, so an internal GitLab set in the environment keeps working.
- **A failed Kubernetes fetch shows a short message.** The Sources page, the report and the
  API read by every signed-in user now say "could not reach the GitLab", "the GitLab answered
  with status N", "the GitLab answered with an error" or "the GitLab address is not a public
  address"; the whole error goes only to the worker's log.
- **goweb 0.26.0: notification webhooks no longer follow a redirect to another host; a
  demoted local account's API tokens end.** A Mattermost, Slack, ntfy or other HTTP channel
  that answers with a redirect to another host, or from https to http, now fails the delivery
  at once instead of sending the message there. Demoting a local account, on `/admin/users`
  or with `atualiza user level`, revokes the tokens it made on the API page, and a token stops
  working while its account is below the level it had when it made the token. Tokens made
  before this version don't record that level: a demotion done before the upgrade leaves
  them working until they expire (`atualiza token revoke <id>`, or make them again).

## 0.15.3 — 2026-12-20

### Security
- **Signing out now ends the session on the server.** Before, sign-out only cleared the
  cookie in your browser, and a copy of it kept working until it expired. The ended sessions
  are kept in `sessions.json` in `ATUALIZA_AUDIT_DIR` (`ATUALIZA_SESSIONS_FILE` to move it),
  so they stay ended after a restart.
- **A local account's API tokens end with it.** Deleting or disabling an account, on
  `/admin/users` or with `atualiza user ...`, revokes the tokens it made on the API page, and
  a new account under an old name starts with none.
- goweb 0.25.0: `atualiza token add` without `--days` now warns on stderr that the token never
  ends; the token alone still goes to stdout.

## 0.15.2 — 2026-12-20

### Fixed
- **The Kubernetes source's GitLab token could go out in the clear.** Go keeps the
  `Authorization` header on a redirect to the same host name whatever the scheme or port, so a
  redirect from `https://` to `http://` on the GitLab host sent the token unencrypted. The
  archive download now follows a redirect only over https to the exact host and port it
  started at, and refuses any other hop.
- `contrib/initdb/01-init.sh` no longer pastes `ATUALIZA_DB_PASSWORD` into the SQL: it goes in
  as a psql variable, so a quote in it can't break or change the statement run as superuser.
  `.env.example` says the password must be URL-safe (`openssl rand -hex 24`), since it goes into
  a database URL.

## 0.15.1 — 2026-12-20

### Changed
- The API page's look: the routes legend in its own card (it now explains "public" too),
  scopes and errors in color, and the examples colored like an editor. Copy still copies the
  plain text.

## 0.15.0 — 2026-12-20

### Added
- **API in the menu.** The page documents every route (how to call, the scope each needs,
  scopes and errors, examples you copy, parameters), the same page as the other apps of the
  family, for everyone. Signed in, you make your own read token there (1, 7 or 30 days, shown
  once), see when each was last used and revoke it. Write scopes stay on the command line.

## 0.14.0 — 2026-12-19

### Added
- Reporting to a central platform (vigia.one, [decision 0005](docs/decisions/0005-report-to-central.md)):
  with `ATUALIZA_VIGIA_CENTRAL_URL` and `ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV`, the worker sends each
  round as the report page shows it (the lines to update, where they run, the counts), each round
  replacing the one before. `atualiza report-all` queues the last round now. A dry run sends
  nothing; a queueing error is logged and never fails a round.

### Changed
- open/gcn/goweb 0.11 → 0.17 (its `report` package).

## 0.13.2 — 2026-12-18

### Security
- Watch entries with a JSON version source are read 8 at a time, keeping their order, and the
  web monitors get 5 minutes in all per round: monitors pointing at a slow server no longer hold
  the round (one at a time, 20 s each, 500 monitors could take hours).
- The note of a web monitor whose source can't be read says why (timeout, status, not a public
  address, no answer), never the address it resolved to; file monitors keep the full error.

## 0.13.1 — 2026-12-18

### Changed
- The look is open/gcn/ui 0.3.0 (the Ubuntu font, served by the app; the period tabs).
- The CSP allows the app's own fonts (`font-src 'self'`), checked by a test.
- AGENTS.md in the family's shape: what it is, a map, numbered rules (one more for the panel), releasing and security checks.

## 0.13.0 — 2026-12-17

### Added
- **Write API** (decision 0004), for a CLI or an MCP server: `POST /api/v1/monitors`,
  `PUT` and `DELETE /api/v1/monitors/{id}` (scope `monitors:write`) add, replace (paused
  included) and remove web monitors with the page's checks; `POST /api/v1/runs`
  `{"kind": "round"|"report"}` (scope `runs:write`) queues one now. Writes take a Bearer token
  only, never a browser session. `atualiza token add <name> --scope S` makes such a token.
- `GET /api/v1/monitors/{id}` and `GET /api/v1/config` (the config file as the worker last read
  it: path, when, refused or not, its lines).

### Changed
- A web monitor can't take a project name or an image pattern the config file has (409
  `managed_by_file` on the API, a message on the page), nor one another web monitor has
  (without regard to case): two monitors with the same pattern and different kinds were
  accepted before, and the second one was never used.
- A JSON version address (`json:https://...`, which may carry a token) is shown whole on the
  API only to a token holding `monitors:write`; other readers get its scheme and host, as the
  page's viewers do. Before, `GET /api/v1/monitors` gave it whole to every reader.

### Fixed
- A web monitor's fields take visible ASCII only, and the line they make must parse back to the
  same fields: a no-break space (or another Unicode space) in a field split the line into
  other fields when the round read it, past the checks (`custom`, https only, uniqueness).

## 0.12.1 — 2026-12-17

### Fixed
- An image running in more than one place (same image and tag) could come out of a round with
  no status on some of its rows, at random: the lookup of its first place could finish before
  the round reached the next place, which then wiped the result. Seen with our own builds
  (`custom`, answered at once); such a row was left out of the counts and the messages.

## 0.12.0 — 2026-12-17

### Added
- **One YAML file** (decision 0003): `ATUALIZA_CONFIG` names `atualiza.yaml` with the targets,
  the skips, the rules (in order, the first match wins) and the watch list, each entry with an
  optional `note`. The three text files still work; setting both forms is refused.
- `atualiza config import -rules R -watch W -targets T` writes the YAML of the three files
  (comments kept, checked to read back to the same lists); `atualiza config check <file>`.
- The worker reloads the file when it changes, keeps the one in force when the new one doesn't
  load, and starts on the last good copy (kept in the database) after a restart on a broken file.

- Settings → Sources shows the config file: when it was accepted, its lists, and a warning when
  the worker refused a new version or started on the last good copy. `/api/v1/health` gains a
  `config` check, degraded in those two cases.

### Changed
- The Monitors and Credentials pages take the file's entries from what the worker publishes:
  with `ATUALIZA_CONFIG` the page needs no file mounted. With the text files on the page, a
  broken rules file no longer hides the watch file's entries (each is read on its own).

## 0.11.0 — 2026-12-17

### Added
- **PostgreSQL** (decision 0002): `ATUALIZA_DB` takes a `postgres://` DSN as well as a SQLite
  path; the same code runs on both. `atualiza db import <atualiza.db>` copies a SQLite database
  into a fresh PostgreSQL one, once, checking every table's row count.
- CI runs the tests on SQLite and on PostgreSQL.

### Changed
- goweb 0.9.0 → 0.11.0.
- A dry run on PostgreSQL reads the real database in read-only sessions (before the first real
  round, in memory, as with a missing SQLite file).

## 0.10.1 — 2026-12-16

### Fixed
- Tags with `_` between the numbers of the version (`pgbouncer_1_26_2`, as PgBouncer names
  its GitHub releases) are read as that version (1.26.2), so a watch line like
  `pgbouncer 1.24.1 github pgbouncer/pgbouncer` compares. Before, only the first number was
  seen and such a line never showed an update.

## 0.10.0 — 2026-12-16

### Added
- **A read-only API**, documented in `openapi.yaml` (OpenAPI 3.1, served at
  `/api/v1/openapi.json`), in the same style as cve-watch and updates: `GET /api/v1/items`
  (filters and paging), `/api/v1/updates`, `/api/v1/monitors`, `/api/v1/runs` and
  `/api/v1/health`. Every route needs a token or a signed-in session.
- `atualiza token add|list|revoke`: the API's tokens.
- **Slack and ntfy channels**: the same lines as Mattermost; Slack with its markup escaped,
  ntfy with the header as title.

### Changed
- open/gcn/goweb 0.8.0 → 0.9.0.

## 0.9.1 — 2026-12-15

- `ATUALIZA_TOTP_LEVEL=off`: local accounts sign in without TOTP, admins included; each person
  can still turn it on in their account page. open/gcn/goweb 0.5.1 → 0.8.0, which also brings
  several sign-in providers from a YAML file (`ATUALIZA_AUTH_CONFIG`), read-only API tokens and
  SQLite temporary data kept in memory. The default stays TOTP for admins.

## 0.9.0 — 2026-12-10

- **Helm charts are watched.** A `HelmChart` (the RKE2/k3s helm-controller kind) in an app's
  `deployment.yaml` has no image line, so an app installed from a chart (Envoy Gateway,
  kube-prometheus-stack, Alloy, Falco...) was never checked. Each one now shows up as
  `helm/<chart>` with the pinned `spec.version`, in its `targetNamespace`.
- A new source kind, `helm <repo-url>|<chart>`, for the rules and watch files: every version of
  the chart in the repository's `index.yaml`. GitHub releases of a repository that hosts many
  charts are not enough (the first page can hold none of the chart's releases, and that read as
  "up to date").
- A chart whose source can't be found is reported as unknown (`?`), never hidden as `LOCAL`.
- An `image:` that opens a block (Helm values: `image:` then `tag:` on the next line) is no
  longer read as an image called `tag:`.

## 0.8.0 — 2026-11-20

- **CI job containers can be left out.** A runner starts containers for other people's
  pipelines, and they showed up in the report and the messages as if they were your apps (a
  `devkitpro/devkitppc` from someone's Forgejo Actions job, for one). A new line in the targets
  file, `skip <target>/<guest> [container-glob ...]`, leaves out every container on that guest,
  or only those whose name matches a glob, like `runner-*-project-*-concurrent-*` (GitLab
  Runner) or `FORGEJO-ACTIONS-TASK-*` (Forgejo Runner); `-` as the guest is the host itself.
  They are dropped before anything is compared, so they never reach the report, the state or
  the messages, while the runner's own container stays watched. The README has the globs for
  each runner.
- Each round logs how many containers it left out on each guest, and Settings → Sources lists
  the skip lines.
- A skip line that names an unknown target, has a bad glob or repeats a guest stops the round
  with the line number. Existing targets files work unchanged; `skip` can no longer be the name
  of a target.

## 0.7.4 — 2026-11-11

- Notifications: Microsoft Teams shows among the coming channel kinds (open/gcn/goweb 0.5.1).

## 0.7.3 — 2026-11-11

- Header as in VISUAL.md: everything on the right as pills (tabs, release notes, PT · EN, the
  account, accounts for administrators, sign out); a **release notes page** (`/release-notes`)
  the footer's version links to; the kicker and footer say gutocarvalho.net on gcn.
- Origin tags use the tokens (a soft fill of `--warn`, `--ok`, `--info`...) instead of fixed
  colours, so they follow light and dark like the rest.

## 0.7.2 — 2026-11-11

- Where an item was found reads at a glance: filled tags in colours of their own (Git orange,
  SSH teal, file grey, manual violet, kubeconfig blue), apart from the outlined level tags;
  the Monitors page uses the same for file and web.

## 0.7.1 — 2026-11-11

- **`probe/install.sh`**: installs the SSH probe on a host in one command (user `atualiza`
  without password, the probe, one sudoers line, the key with the probe as its only command),
  runs it once and prints the lines for the targets file and known_hosts; `--uninstall`
  removes it all. Tried on Debian: the key runs only the probe, commands and tunnels are refused.
- README: a section of its own on installing the SSH probe (what the host needs, the three
  steps, how to check it, what to do when atualiza can't reach a host).

## 0.7.0 — 2026-11-11

- **Where each item came from** is shown on the report: Git (Kubernetes manifests in a
  repository), SSH (the probe on a host), file (the watch file), manual (added on the page)
  and, from 0.8, kubeconfig.
- Monitors: **"Software I use"** comes first: name, where its versions come out (GitHub,
  GitLab, Forgejo or now a **Docker Hub** image) and the version in use; **"I updated to X"**
  moves the version in use to the newer one the last round found. The image monitor becomes
  the advanced **comparison rule**.
- New page **Settings → Sources**: the Kubernetes manifests source (GitLab, project, branch,
  directory) can be set here and wins over `ATUALIZA_K8S_*`; a private repository uses the
  gitlab@<host> credential (sent as `Authorization`, also for `ATUALIZA_K8S_TOKEN`). The SSH
  targets are listed with how the last round went (set on the host by its setup, as before).

## 0.6.0 — 2026-11-11

- New page **Settings → Credentials**: tokens for GitHub (without scopes), Docker Hub (username
  and access token) and one slot per GitLab or Forgejo/Gitea host the rules and watch files
  name. The page seals each value with the worker's key (`ATUALIZA_WORKER_KEY`, open/gcn/goweb
  `seal`, bound to its service) and never shows it back; the worker opens them for each round
  and tests them on request (a GitHub token with scopes or a GitLab token that can write is
  flagged). A host token is only sent to its own host, in `Authorization` (dropped if a
  redirect leaves the host). A saved GitHub token wins over `ATUALIZA_GITHUB_TOKEN`.
- **Monitors added on the page are looked up anonymously** on every upstream: no saved
  credential (a fine-grained GitHub token or a GitLab token may see private projects) serves
  them, and their lookups never share the tag cache with one made with a credential. Forgejo
  repository paths are checked (`owner/repo`, no `..`).
- New page **Settings → Notifications**: channels for Mastodon (a thread when it does not fit),
  Mattermost and e-mail (open/gcn/goweb `notify`), each receiving the news, the daily report
  and/or failure notices; a form built from the kind's fields, test, on/off, delete, the latest
  deliveries. **Import the environment's account** turns `ATUALIZA_MASTODON_*` into a channel
  that posts exactly what the bot posted (pinned by a golden test). While no channel exists, the
  environment's account is used as before; when channels exist but none takes the news, new
  versions are held, not lost; when none takes the report, the report job does not run (the
  next round tells the news). The report tells its news through the report channels: a version
  that first shows up in the report round reaches only those. The worker checks every stored
  value again before sending; failure notices go out even when the round ran out of time.

## 0.5.0 — 2026-11-11

- **Own database** (SQLite, `ATUALIZA_DB`): web monitors, what was announced and the last round.
  0.4's `monitors.json`, `state.json` and `report.json` are imported once, by whichever starts
  first (page or worker). `state.json` and `report.json` are still written as copies for pages
  before 0.5.
- **`atualiza worker` replaces cron**: rounds and the daily report run on a schedule kept in the
  database (open/gcn/goweb 0.5 `jobs`). Its first schedule is cron's (every hour at :47, report
  at `ATUALIZA_REPORT`'s hour); a slot the last round covered is not run again. A weekday in
  `ATUALIZA_REPORT` is not kept by the worker (the report is daily).
- New page **Settings → Schedule**: administrators change how often rounds run, the minute, the
  report hour and time zone, and can **hold alerts** for maintenance (new versions are neither
  sent nor marked, and go out after); editors can run a round or send the report now; everyone
  sees the worker's state, the next rounds, the latest jobs and who changed the schedule.
- **Monitors**: a monitor from the rules or watch file opens in the form, read-only; editors
  can **use it as a model** for a web monitor.
- open/gcn/goweb 0.5.0 (QR code on the TOTP setup page).

## 0.4.2 — 2026-11-10

- When a JSON version address can't be read, the note in the report and the DM says why, not
  the address (it may carry a token).

## 0.4.1 — 2026-11-10

- Web monitors and upstream lookups: "public address" is now deny-by-default, also refusing the
  IPv6 prefixes that carry an IPv4 address (NAT64, 6to4, Teredo) and the reserved ranges.
- On the Monitors page, people who can only view see the host of a JSON version address, not
  its path or query (it may carry a token).

## 0.4.0 — 2026-11-10

- New page **Monitors** (`/monitors`), in Portuguese and English: everyone signed in sees what
  is watched; editors and administrators add a Docker image (which upstream it is compared
  with) or a project on GitHub, GitLab or Forgejo (for software that isn't a container image,
  with its running version typed in or read from a JSON address). **Test** asks upstream right
  away and saves nothing; added monitors join the next hourly round, can be paused or removed,
  and every change goes to the access log. The rules and watch files stay in charge: their
  entries are listed read-only and win over a web monitor for the same image or name.
- Web monitors are checked like a line of those files, and every address they choose (a
  Forgejo/GitLab instance, a JSON version URL) must be https to a public host; the round only
  connects to public addresses for upstream lookups.
- `ATUALIZA_MONITORS`: where the web monitors are (the page's default is `monitors.json` in its
  access-log directory; the rounds read it when set).

## 0.3.2 — 2026-11-10

- With local accounts, administrators manage the accounts on a page of their own
  (`/admin/users`, linked from your account page): create, change level, new password, reset
  two-step sign-in, turn off or on. `atualiza user delete` on the command line. From open/gcn/goweb 0.3.1.

## 0.3.1 — 2026-11-10

- Sign-in from open/gcn/goweb 0.2.0, after a security review: stricter limits on wrong
  passwords and authenticator codes, "Sign out everywhere" on the account page, turning
  two-step sign-in on ends your other sessions.

## 0.3.0 — 2026-11-10

- Sign-in now comes from the shared module open/gcn/goweb 0.1.0. Nothing changes for whoever
  signs in with the instance today (sessions stay valid).
- New ways to sign in: any OpenID Connect provider (`ATUALIZA_AUTH=oidc`), or accounts kept by
  atualiza itself (`ATUALIZA_AUTH=local`): password, an authenticator app code for
  administrators, a page to change your password, accounts managed with `atualiza user ...`.
  The sign-in pages are in Portuguese and English.
- Who runs the page is now configuration (`ATUALIZA_SITE`, `ATUALIZA_SITE_URL`), and so are the
  colours (`ATUALIZA_FAMILY=gcn` for the red ones).

## 0.2.7 — 2026-11-10

- The numbers in the four tiles at the top line up again: when a label took two lines ("Novas desde o relatório"), its number sat lower than the others. Comes from `open/gcn/ui` 0.1.6.

## 0.2.6 — 2026-11-08

- The bolha menu (the floating “● bolha” button with the other services) now works on these pages: the security policy allows the menu's script, served from this same site, and nothing else.

## 0.2.5 — 2026-11-08

- The look now comes from `open/gcn/ui` (`assets/style.css`, a synced copy, and `VISUAL.md`); what is atualiza's own is in `assets/atualiza.css`. Labels use the shared pills by meaning (major danger, minor warn, patch ok, stateful info, new accent). Same page, one source for every app.

## 0.2.4 — 2026-11-08

- The page in Portuguese and English: PT · EN at the top; the choice is kept in a cookie, otherwise the browser's language, otherwise `ATUALIZA_LANG`.
- Under the table, what each label means: major, minor, patch, stateful, new and pin.

## 0.2.3 — 2026-11-08

- Apps with a database or a persistent volume are marked "stateful" (was "keeps data" / "guarda dados").

## 0.2.2 — 2026-11-08

- The page follows the bolha.io look (the same tokens as numeros): yellow accent, light and dark, a heading, four counters (images seen, behind, new since the report, major jumps) and the table in a card with the jumps as pills.

## 0.2.1 — 2026-11-08

- The page writes its access log to `ATUALIZA_AUDIT_DIR`, so the rounds' data can be mounted read-only in the web container.

## 0.2.0 — 2026-11-08

- **The page**: `atualiza serve` shows the last round's table, behind a sign-in on the Mastodon instance that only lets in the roles in `ATUALIZA_ROLES`. Only the username and role are read; the token is revoked right after; sessions are a signed cookie; sign-ins and refusals go to `access.jsonl`. What is behind comes first, new since the last report marked; `?all=1` lists every image.
- **Shorter messages**: past `ATUALIZA_MAX_CHARS` (1200), with `ATUALIZA_REPORT_URL` set, the message is one post with the first lines and a link to the page instead of a thread.

## 0.1.3 — 2026-11-08

- When an upstream fails (down, or GitHub's 60 requests an hour without a token), the tags from the cache answer even if they are old, instead of the image dropping out of the round.

## 0.1.2 — 2026-11-08

- Images of one project that run the same version in the same places and move the same way (Jitsi's web, jvb, prosody...) are one line in the message.
- A newer build of the same release (`stable-11248-2` to `stable-11248-3`) is a patch, not a minor.

## 0.1.1 — 2026-11-08

- SSH asks only for the host key types recorded in known_hosts: a server that offers ECDSA first no longer fails as a "key mismatch" against its recorded ed25519 key.

## 0.1.0 — 2026-11-08

- First version: one round lists what runs (Kubernetes manifests from a GitLab repository, and containers on hosts through a read-only SSH probe), compares each image with the newest stable release upstream (Docker Hub, GitHub, Gitea/Forgejo, GitLab) and sends a direct message on Mastodon with the versions that are new since the last message; nothing new, no message. Meant to run every hour, with upstream tags cached for 6 hours. Once a day (or once a week), a report with everything behind, the versions announced since the previous report marked new.
- Adding or removing what is watched is one line of text: containers and Kubernetes apps are found on their own; a rules file says where an image's releases live, marks our own builds of someone else's app, images that only publish `latest`, and images to `ignore`; a watch file covers software that isn't a container we can see (current version written down or read from a JSON endpoint).
- `report.json` in the data directory with the whole round, for the table page that comes next.
