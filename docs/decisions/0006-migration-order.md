# 0006. The PostgreSQL migrations keep their released order

- Status: Accepted
- Date: 2026-12-21

## Context

The go-app-template (open/base/go-app-template, `store.go`) applies the app's own migrations
first, then goweb's (jobs, confkit) and then the optional parts'. atualiza is older than that
rule: when it moved to PostgreSQL (decision 0002) the goweb tables it needed came first, so
`Migrations()` in `store.go` runs `jobs`, `creds` and `notify` before `atualiza-1`, and
`confkit` and `report` after it. That order is released: every installation on PostgreSQL has
applied it.

## Decision

Keep the order. A new migration is appended at the end (`atualiza-2`, or a goweb package's
next one, after everything that is there today), never inserted before a released one.

## Why

pgkit records each migration by name in `schema_migrations` and applies, in the listed order,
the ones not recorded yet. The tables of `atualiza-1` don't refer to goweb's, nor goweb's to
them, so the order changes nothing in the schema. Reordering would gain only likeness with the
template: existing databases would skip every step anyway, and new ones would be built in an
order no installed database was, so a later migration could be tested against one history and
run against another. The template's own rule ("released migrations are never edited or
reordered") wins over its default order here.

## Consequences

- atualiza differs from the template in this one place; `store.go` says so next to the list.
- Revisit only if the store is rebuilt from scratch (a new database, with a one-way import of
  the old one, like the SQLite import of 0.10), where a new order costs nothing.
