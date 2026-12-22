# 0007. Every setting in atualiza.yaml; the environment keeps secrets (1.0)

- Status: Accepted
- Date: 2026-12-21
- Supersedes: [0003](0003-yaml-config.md) (its lists part is kept, restated below)

## Context

The template's rule 2 (goweb 0011) is YAML first: the settings in one file the pipeline writes,
decoded strictly and read again while the app runs, the environment holding only where the app
runs and its secrets. 0003 put atualiza's lists in `atualiza.yaml` and kept every scalar
(sources, schedule defaults, the sign-in, the look...) in `ATUALIZA_*` variables. ajuda (0010),
centraliza (0009) and rastreia (0014) moved their scalars into their file with the variables
kept as a fallback until the next major. atualiza's owner chose to skip the fallback: one
release, 1.0.0, after which a setting has exactly one place. Production (infra-config
`atualiza/setup.sh` for the worker, `web-gcn-setup.sh` for the panel) already writes
`/etc/atualiza/conf/atualiza.yaml` for the worker and moves in the same step.

## Decision

- **The lists stay as 0003 had them:** `targets`, `skip`, `rules`, `watch`; each entry written as
  the line the old text file held and read by the same parser (same checks, same order, the
  first matching rule wins, web monitors after the file's rules); `note` on any entry;
  `atualiza config import` converts the three text files and refuses a YAML that does not read
  back to the same lists; `config check` reads a file as the worker would.
- **Every setting that is not a secret is a key of the same file.** Top-level keys are for both
  processes (`lang`, `timezone`), `worker:` for the worker, `panel:` for the panel. Each key
  stands for one `ATUALIZA_*` variable of 0.x and goes through the checks that variable did: the
  loaders (`loadConfigFrom`, `loadWebConfigFrom`, goweb's `auth.FromEnv`) read a view of the file
  in place of `getenv`. `ATUALIZA_MONITORS` is the one variable with two keys
  (`worker.monitors_file`, `panel.monitors_file`): the two containers mount the file at
  different paths. Unknown keys are refused; errors name the key and never show a value.
- **No fallback.** `ATUALIZA_CONFIG` is required; a key the file leaves out takes its default.
  A former setting variable found in the environment (non-empty) stops the start of the worker,
  the panel, a round on the command line, `user` and `report-all`, naming the variable and its
  key; so do `ATUALIZA_RULES`, `ATUALIZA_WATCH` and `ATUALIZA_SSH_TARGETS` (the text files are
  read only by `config import`). The 0.x fallbacks between variables are gone with them:
  `ATUALIZA_REPORT_URL` no longer falls back to `ATUALIZA_BASE_URL`, nor `ATUALIZA_INSTANCE` to
  `ATUALIZA_MASTODON_URL`.
- **What stays in the environment:** where a process runs and its data (`ATUALIZA_LISTEN`, which
  the healthcheck reads; `ATUALIZA_DATA`, `ATUALIZA_AUDIT_DIR`, `ATUALIZA_DB`, where the last good
  copies live; `ATUALIZA_CONFIG`), the fixed secrets (`ATUALIZA_SECRET`, `ATUALIZA_AUTH_KEY`,
  `ATUALIZA_WORKER_KEY`), and the variables a configuration names. The other secrets (Mastodon,
  GitHub and Kubernetes tokens, the Kuma push URL, the sign-in client secret) keep their
  variable, and a `*_env` key may name another: its own default or one outside `ATUALIZA_*`,
  never `VIGIA_CENTRAL_*` (the platform's token) and never a variable another key names, so no
  key can send the DSN, a cookie secret, the worker's key or another key's token where its own
  goes. `worker.vigia_central.token_env` is the one that must name `VIGIA_CENTRAL_*` (goweb
  `report`). An unset variable means no token, as before.
- **goweb's providers file stays a file of its own:** `panel.sign_in.providers_file` is its path
  (0.x's `ATUALIZA_AUTH_CONFIG`), not inlined; its `client_id_env`/`client_secret_env` are read as
  written. Provider ids are never renamed by the move (sessions, local accounts' tokens and
  `atualiza user` depend on them).
- **One file, one acceptance.** Both processes decode the whole file strictly and run the
  worker's checks; the panel runs its own as well. So a mistyped key in either section is
  refused by both, and the panel never takes a file the worker refuses.
- **Reload.** The worker reads the file each tick (confkit `Reloader`), the panel every 30 s.
  The worker takes the lists at once (as in 0003), the panel `lang`; everything else is built at
  start and waits for a restart, which the log names ("restart to apply worker.report"). The
  schedule defaults are written on the first tick only, so they could not be live anyway.
- **Last good copies.** The worker keeps its copy in confkit's table (`confkit` migration, after
  `atualiza-1`, as released: decision 0006); the panel keeps its own in the `meta` table
  (`panel_config_last_good`, no migration), because its acceptance also depends on its own
  environment. A restart on a broken file starts on the copy and says so. The command line, a dry
  run and `atualiza user` read the file directly: they show what it says now.

## Consequences

- 1.0.0 is a breaking release: an installation moves its settings into the file and removes the
  variables in the same deploy, or neither process starts. CHANGELOG's "Adopting the file" lists
  the moves, production's included. A 0.16 worker refuses a file with the new sections (strict
  decode), so the file and the image change together; rolling back means restoring the 0.16
  environment and the lists-only file.
- A setting changes with a commit to the file, not an edit of an env file and a redeploy.
- The panel now mounts the file's directory (read-only, a directory so a file replaced by rename
  is seen); never `/etc/atualiza` itself, which holds the secret env files.
- A new setting: a `fileKeys` entry and a field in `config_settings.go`, read by its loader, in
  `examples/atualiza.yaml` (`TestExampleSetsEveryKey`); `TestEveryVariableIsAKeyOrEnvOnly` fails
  on an `ATUALIZA_*` name that is neither a key nor in `envOnly`.
- `config_v016_test.go` keeps 0.16.3's readers verbatim; the production tests compare against
  them. Delete them only with a decision that changes what a key means.
