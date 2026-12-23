# 0008. The page can run several replicas

- Status: Accepted
- Date: 2026-12-23

## Context

The local accounts, the API tokens, the ended sessions and the access log were files in
`ATUALIZA_AUDIT_DIR`, and a change to the monitors was kept whole by a lock in memory. So the page
had to be one container. The rest was already in the database (0002), and the rounds are the
worker's, which stays one.

## Decision

- `ATUALIZA_AUTH_DB` puts accounts, tokens and ended sessions in a database, with a PostgreSQL role
  the worker does not have:
  [decision 0005 of go-app-template](https://gitlab.gutocarvalho.net/open/base/go-app-template/-/blob/main/docs/decisions/0005-panel-state-in-a-database.md),
  as it is. It holds a password, so it is a variable. Without it nothing changes.
- With it the access log also goes to the process log, where the lines of every replica meet;
  `access.jsonl` is written while its folder is there. The log's keeper decides how long it stays.
- `UpdateMonitors` writes only if the list is still the one it read, checked inside the
  transaction behind a row every writer updates; if not, it applies the change to the new list.

## Consequences

- The page can be replaced without a gap.
- After going back to the files, an account disabled or a token revoked meanwhile works again.
