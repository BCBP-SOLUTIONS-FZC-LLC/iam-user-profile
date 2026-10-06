#!/usr/bin/env bash
# rls-check.sh — prove row-level security is enforced on the LOCAL stack
# (`make docker-up` + migrations applied, e.g. after `make run` once).
#
# Runs inside the postgres container (no local psql needed):
#   1. as user_profile_migrator (BYPASSRLS): seed one user in tenant A and one
#      in tenant B;
#   2. as user_profile_app (the application role):
#      - the role is NOSUPERUSER NOBYPASSRLS;
#      - with no app.tenant_id GUC, neither row is visible (fail closed);
#      - with app.tenant_id = A, only A's row is visible, B's row cannot be
#        updated (0 rows), and inserting a row for B is rejected (WITH CHECK);
#   3. as the migrator: delete the seeded rows.
# Any failed expectation aborts with a non-zero exit.
#
# PG_CONTAINER=<name> targets a plain `docker run` container instead of the
# compose service (used to verify a fresh setup without touching the local
# volume).
set -euo pipefail

cd "$(dirname "$0")/.."

pg_exec() { # args after the container
  if [ -n "${PG_CONTAINER:-}" ]; then
    docker exec -i "$PG_CONTAINER" "$@"
  else
    docker compose exec -T postgres "$@"
  fi
}
psql_as() { # role, then SQL on stdin
  pg_exec psql -X -q -v ON_ERROR_STOP=1 -U "$1" -d user_profile
}

if ! pg_exec pg_isready -U postgres -d user_profile >/dev/null 2>&1; then
  echo "postgres is not running — start it with: make docker-up" >&2
  exit 1
fi
if ! echo "SELECT 1 FROM users LIMIT 1;" | psql_as user_profile_migrator >/dev/null 2>&1; then
  echo "users table missing — apply migrations first (start the service once: make run)" >&2
  exit 1
fi

new_uuid() { echo "SELECT gen_random_uuid();" | pg_exec psql -X -A -t -U postgres -d user_profile | tr -d '[:space:]'; }
TENANT_A=$(new_uuid); TENANT_B=$(new_uuid); USER_A=$(new_uuid); USER_B=$(new_uuid)

cleanup() {
  psql_as user_profile_migrator <<SQL >/dev/null 2>&1 || true
DELETE FROM users WHERE id IN ('$USER_A', '$USER_B');
SQL
}
trap cleanup EXIT

psql_as user_profile_migrator <<SQL
INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at) VALUES
  ('$USER_A', '$TENANT_A', 'rls-check-a+$USER_A@example.invalid', 'active', 1, now(), now()),
  ('$USER_B', '$TENANT_B', 'rls-check-b+$USER_B@example.invalid', 'active', 1, now(), now());
SQL

psql_as user_profile_app <<SQL
DO \$\$
DECLARE
  is_super boolean; bypass boolean; n int;
BEGIN
  SELECT rolsuper, rolbypassrls INTO is_super, bypass FROM pg_roles WHERE rolname = current_user;
  IF is_super OR bypass THEN
    RAISE EXCEPTION 'FAIL: app role % bypasses RLS (superuser=%, bypassrls=%)', current_user, is_super, bypass;
  END IF;
  RAISE NOTICE 'ok: app role % is NOSUPERUSER NOBYPASSRLS', current_user;

  -- No tenant GUC: fail closed.
  PERFORM set_config('app.tenant_id', '', true);
  SELECT count(*) INTO n FROM users WHERE id IN ('$USER_A', '$USER_B');
  IF n <> 0 THEN RAISE EXCEPTION 'FAIL: % row(s) visible without app.tenant_id', n; END IF;
  RAISE NOTICE 'ok: no app.tenant_id -> 0 rows visible';

  -- Tenant A: sees only its own row.
  PERFORM set_config('app.tenant_id', '$TENANT_A', true);
  SELECT count(*) INTO n FROM users WHERE id IN ('$USER_A', '$USER_B');
  IF n <> 1 THEN RAISE EXCEPTION 'FAIL: tenant A sees % row(s), want 1', n; END IF;
  SELECT count(*) INTO n FROM users WHERE id = '$USER_B';
  IF n <> 0 THEN RAISE EXCEPTION 'FAIL: tenant A can read tenant B''s row'; END IF;
  RAISE NOTICE 'ok: tenant A sees only its own row';

  -- Tenant A cannot update tenant B's row.
  UPDATE users SET display_name = 'rls-check' WHERE id = '$USER_B';
  GET DIAGNOSTICS n = ROW_COUNT;
  IF n <> 0 THEN RAISE EXCEPTION 'FAIL: tenant A updated % of tenant B''s row(s)', n; END IF;
  RAISE NOTICE 'ok: tenant A cannot update tenant B''s row';

  -- Tenant A cannot insert a row for tenant B (WITH CHECK).
  BEGIN
    INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
    VALUES (gen_random_uuid(), '$TENANT_B', 'rls-check-x@example.invalid', 'active', 1, now(), now());
    RAISE EXCEPTION 'FAIL: tenant A inserted a row for tenant B';
  EXCEPTION WHEN insufficient_privilege THEN
    RAISE NOTICE 'ok: insert for another tenant rejected (%)', SQLERRM;
  END;
END
\$\$;
SQL

echo "RLS check passed: the application role is subject to row-level security."
