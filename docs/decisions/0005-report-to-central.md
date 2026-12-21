# 0005. Report each round to a central platform

- Status: Accepted
- Date: 2026-12-19

## Context

The vigia stack keeps its four apps (atualiza, rastreia, registra, the monitor) independent and
open, each with its own page, and adds a central platform (vigia.one) that shows them per
organization. Each app sends from inside out: the platform never reaches into the network the
app watches. open/gcn/goweb's `report` package holds the queue (in the app's database), the
sender (backoff, a batch that shrinks on 413, items the platform refuses are dropped and
counted) and the data of each kind (decision 0013 there). rastreia (its decision 0012) and
registra already send.

## Decision

- What is sent is the round as the panel shows it: the "to update" lines (grouped and folded as
  on the page, marked new as on the page) and the tiles' counts, as `report.AtualizaRound`,
  kind `round`, one key (`last`). A pending update leaves the platform when it leaves the list:
  each round replaces the one before, so nothing is left behind when an image is updated or no
  longer runs. One function (`panelUpdates`) builds both the page's table and what is sent.
- The worker queues the round at the end of a real round, after the state is saved; a dry run
  queues nothing. Queueing never fails a round (the messages went out already): an error is
  logged. The worker is the only sender.
- Settings by environment, as every setting that is not a list: `ATUALIZA_VIGIA_CENTRAL_URL`
  (https, or plain http to a loopback address) and `ATUALIZA_VIGIA_CENTRAL_TOKEN_ENV`, the
  *name* of the variable with the token (`VIGIA_CENTRAL_*`). The token is read by the worker
  only, and never written in a log or an error. Without the URL nothing is queued or sent.
- The lines are fitted to the platform's limits (300 lines, 30 places each, texts cut on a rune
  boundary, control characters dropped, the whole item within `report.MaxItemData`), so a big
  fleet is cut, not refused. The platform checks the same limits again.
- `atualiza report-all` queues the last round now, for the first time an installation reports
  or after the platform lost its data.

## Consequences

- The platform learns where each image runs (`where`: app, host, host/guest): that is the point
  of seeing it per organization, and it is the organization's own platform.
- Everything the "show all" table lists (images up to date) is not sent yet: the round's item
  would pass the size of one item on big fleets. A later kind can carry it in parts.
- A headless mode (worker only, no page) is left for later: the page is how a self-hosted
  atualiza is used today.

## Note (2026-12-21, 0.16.3)

The code moved from `vigia.go` to `report.go`, in the go-app-template's shape (its rule 12):
the file plugs in from its own `init` (the queue table after the store's migrations, a start in
the worker that hooks the end of each round, the `report-all` command) and nothing else calls
it, so an installation that never reports deletes the file and its variables. What is sent,
the settings and the migration order (decision 0006) did not change.
