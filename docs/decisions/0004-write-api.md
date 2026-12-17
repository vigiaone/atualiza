# 0004. A write API for web monitors and "run now", locked where the file rules

- Status: Accepted
- Date: 2026-12-17
- Amends: [0001](0001-read-only-api.md) (the API only read)

## Context

The security apps' standard ends in a CLI and an MCP server over each app's API (decision 0002,
0003). atualiza's API only read. What the operator's config file sets is read-only; what is
made on the page lives in the database and is editable. The page could already add, pause,
resume and remove web monitors and queue a round or the report; nothing else could. goweb gives
the pieces: token scopes and `RequireScope` (Bearer only, an `api-write` event per request, its
decision 0009) and `api.ManagedByFile` (its decision 0011). rastreia made the same step in its
decision 0011.

## Decision

- Writes, behind `RequireScope`, never a browser session (the API has no CSRF):
  - `monitors:write`: `POST /monitors`, `PUT /monitors/{id}`, `DELETE /monitors/{id}`.
  - `runs:write`: `POST /runs {"kind": "round"|"report"}` queues it, as the page's button; the
    worker runs it, one of each kind at a time (409 `already_queued`).
  - Reads that go with them, under the usual read guard: `GET /monitors/{id}` and `GET /config`
    (the file as the worker last read it; the page reads no file).
- A monitor made through the API is a web monitor like the page's: the same checks
  (`Monitor.validate`, through the line it would be in the file), the same 500 cap, the same
  anonymous lookups in a round (web rules never use a saved credential), author
  `token:<name>`. One write path: the change happens inside `Store.UpdateMonitors`, so the
  checks see what is written.
- A project's name and an image's pattern are each unique among the web monitors, without
  regard to case, so a client finds a monitor by them and then writes by id. The page follows
  the same rule (`conflict`, shared). A name or pattern the config file has answers 409
  `managed_by_file` (the file comes first in a round: the web one would never be used); the
  page says so too.
- `PUT` replaces every setting, `paused` included; the id, the type, the author and the
  creation time stay. It covers the page's pause, resume and "I updated" (set `current`).
- A JSON version address (`json:https://...#field`) may carry a token in its path or query.
  The page shows it whole to editors only; the API shows it whole to a token holding
  `monitors:write` (or an editor's session) and the scheme and host to any other reader. A
  `PUT` whose `current` is that shortened form keeps the stored address, so a client that
  writes what it read changes nothing. Logs and the audit log get the shortened form.
- `GET /config` gives the file's state and lines; the refusal's text (which may quote a line)
  only to the same readers as the whole addresses.

## Not in this decision

- Notification channels, credentials and the schedule stay on the page: secrets are sealed
  for the worker in the browser's form, which an API would have to do as well.
- No Terraform provider for now (paused by the owner on 2026-12-17); the CLI and the MCP server
  come first.

## Consequences

- A token for the MCP server holds `read`, `monitors:write` and, to queue rounds,
  `runs:write`. A token made without scopes reads only, as before.
- The edge (nginx, Anubis, the WAF) must pass `PUT` and `DELETE` with JSON bodies holding
  URLs (`https://host|owner/repo`, `json:https://...#field`).
- The page refuses two web monitors with the same pattern and different kinds, which it
  accepted before (the second one was never used).
