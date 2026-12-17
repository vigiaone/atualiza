# 0002. PostgreSQL beside SQLite

- Status: Accepted
- Date: 2026-12-17

## Context

The four security apps (vigia, rastreia, atualiza, registra) are moving to one standard: a YAML
file per app merged with a database, a write API, a CLI and an MCP server on top of it, and a
Terraform provider. The database of that standard is PostgreSQL (goweb 0.11, its decision 0010):
one server per host, real types, concurrent writers, backups through the host's PostgreSQL dump.
atualiza kept everything in a SQLite file shared by the page and the worker.

## Decision

- `ATUALIZA_DB` takes a `postgres://` DSN as well as a SQLite path. The same SQL runs on both:
  queries are written with `?` and rebound for PostgreSQL (goweb `dbkit.Rebind`); goweb's
  `jobs`, `creds` and `notify` bring their own PostgreSQL migrations, atualiza adds
  `atualiza-1` (`meta`, `monitors`). A released migration is never edited.
- `atualiza db import <file.db>` copies a SQLite database into a fresh PostgreSQL one, once, in a
  single transaction, checking the row count of every table (the importer is rastreia's; it
  moves to goweb when a third app needs it).
- A dry run reads PostgreSQL in read-only sessions; on a database never migrated it works like
  a missing SQLite file (in memory, from the 0.4 files).
- The tests run on both databases (CI: a `postgres` service and `GOWEB_TEST_BACKEND=postgres`).
- SQLite stays supported for a laptop or a small install.

## Consequences

- In production the worker runs on the host network and reaches PostgreSQL at 127.0.0.1; the
  page joins the `pg` docker network. Both get the DSN from a root-only env file.
- The upstream tag cache (`upstream.json`) and the copies for old pages stay files in the data
  directory.
