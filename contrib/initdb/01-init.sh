#!/bin/sh
# Runs once, as the PostgreSQL superuser, on an empty data dir (docker-entrypoint-initdb.d).
#   atualiza  owns the database atualiza: the worker and the page run their own migrations at
#             start (decision 0002), so the role needs nothing else.
# The password goes in as a psql variable (:'pw' quotes it as a literal), never pasted into
# the SQL, so a quote or a dollar sign in it can't change the statement.
set -e
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" \
  -v pw="$ATUALIZA_DB_PASSWORD" <<'SQL'
CREATE ROLE atualiza LOGIN PASSWORD :'pw';
CREATE DATABASE atualiza OWNER atualiza;
SQL
