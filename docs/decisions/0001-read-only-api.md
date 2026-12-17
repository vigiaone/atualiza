# 0001. A read-only API under /api/v1, with an OpenAPI contract

- Status: Accepted (amended by [0004](0004-write-api.md): web monitors and "run now" can be written)
- Date: 2026-12-16

## Context

atualiza only had pages. cve-watch and updates, the other apps of the family, need to read what
runs behind its upstream (to match a CVE to what runs, to list what was updated), and agents
reading the report scraped HTML.

## Decision

- The API follows open/gcn/goweb's `api` package (its decision 0009): routes under `/api/v1`,
  one error body, `total/limit/offset` lists, RFC 3339 UTC times, the common health answer.
- It only reads: the last round's items and updates, the web monitors, the worker's jobs and the
  health. Nothing writes, queues a job or reads a secret.
- Every route needs a token or a session (`RequireToken`, viewer): the report says what runs
  where, which is not public. Tokens are made on the command line, in their own file.
- `openapi.yaml` is the contract, embedded and served at `/api/v1/openapi.json`;
  `TestAPIContract` fails when a route and the document differ.

## Consequences

Other apps integrate from the document alone. A new route needs the document changed in the
same commit. Writing through the API (adding a monitor, "run now") would need a scope and its
own decision.
