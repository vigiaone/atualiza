# 0003. One YAML file for the operator's lists

- Status: Superseded by [0007](0007-settings-in-yaml.md) (its lists part stays: the four lists,
  one parser for both forms, `config import`, the worker's reload and last good copy)
- Date: 2026-12-17

## Context

The security apps' standard (decision 0002) is a YAML file per app, merged with a database: what
the file sets is read-only, what is created on the page or through the API is stored in the
database and editable; secrets never go in the file. atualiza kept its lists in three text
files (rules, watch, targets), read by the worker every round and, for the Monitors page, by the
page too, which needed them mounted. A file edited in place could be read half-written, and a
broken file failed every round until fixed.

## Decision

- `ATUALIZA_CONFIG` names `atualiza.yaml`, with four lists: `targets`, `skip`, `rules` and
  `watch`. Setting it together with `ATUALIZA_RULES`, `ATUALIZA_WATCH` or `ATUALIZA_SSH_TARGETS`
  is refused at start. The three files stay supported, unchanged, for existing installs.
- Each YAML entry is written as the line the text file would hold and read by the same parser:
  same checks, same defaults, same order. Rules stay an ordered list and the first match wins;
  web monitors are appended after the file's rules, as before, so a file rule always decides
  first. Each entry may carry a `note`. Unknown keys are refused (goweb `confkit.Decode`).
- `atualiza config import -rules R -watch W -targets T` writes the YAML of the three files,
  their comments kept (whole-line comments as YAML comments, end-of-line ones as notes), and
  refuses to print a YAML that does not read back to the same lists. `atualiza config check`
  reads a file as the worker would.
- The worker reads the file with goweb's `confkit.Reloader`: it takes a changed file between
  jobs only when it loads, keeps the lists in force otherwise (logged once), and keeps the last
  accepted copy in the database (migration `confkit`, after `atualiza-1`), so a restart on a
  broken file starts on that copy instead of failing.
- The worker publishes the lists it uses and the state of the file (`files_seen`, each tick).
  The page lists the file's entries and offers their credentials from there: it no longer needs
  the files mounted. A page that still has `ATUALIZA_RULES`/`ATUALIZA_WATCH` reads them, as before.
- Scalars (sources, schedule defaults, report language...) and every secret stay in the
  environment. Writing through the API is the next step (3c).

## Consequences

- Deploy: the file goes in its own directory (`/etc/atualiza/conf/`), mounted read-only into the
  worker, and is replaced atomically (write a temporary file, then `mv`). Never in
  `/etc/atualiza`, which holds the secret environment files.
- A dry run reads the file directly (no last-good copy): it shows what the file says now.
- `note` is for people reading the file (it is where `config import` puts a line's comment);
  the page does not show it yet.
- The worker publishes the file's rule and watch lines to the database (`files_seen`) and keeps
  the last accepted file there: a `json:` address in the watch list therefore lands in the
  database and its backups. Keep tokens out of those addresses.
- Rolling back to 0.11 is safe: goweb's migrations skip names they don't know, and the
  `confkit_last_good` table is left unused. A read-only dry run never needs it.
