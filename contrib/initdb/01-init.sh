#!/bin/sh
# Runs once, as the PostgreSQL superuser, on an empty data dir (docker-entrypoint-initdb.d).
#   atualiza  owns the database atualiza: the worker and the page run their own migrations at
#             start (decision 0002), so the role needs nothing else.
set -e
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" <<SQL
CREATE ROLE atualiza LOGIN PASSWORD '${ATUALIZA_DB_PASSWORD}';
CREATE DATABASE atualiza OWNER atualiza;
SQL
