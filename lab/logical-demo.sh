#!/usr/bin/env bash
# Logical replication demo (week 5): an INSERT, UPDATE and DELETE on the primary
# arrive on pg-logical through a publication/subscription.
#
#   cd ~/minigres/lab && bash ./logical-demo.sh
#
# Needs the lab running (make lab-up), including pg-logical. Runs psql inside the
# containers over the local socket, so no password is typed; the subscription's
# connection uses POSTGRES_PASSWORD from pg-logical's own environment.
# Uses its own names (demo_logical_*), so it does not touch anything else, and
# always cleans up: dropping the subscription also drops its slot on the primary
# (a forgotten slot keeps WAL on the primary forever).
# Exits 0 only if every change arrived; prints FAIL and exits 1 otherwise.
set -euo pipefail

TABLE=demo_items
PUB=demo_logical_pub
SUB=demo_logical_sub
TIMEOUT_S=10

P() { docker exec -i pg-primary psql -U postgres -d postgres -v ON_ERROR_STOP=1 -qAt "$@"; }
L() { docker exec -i pg-logical psql -U postgres -d postgres -v ON_ERROR_STOP=1 -qAt "$@"; }

# Milliseconds since boot: a MONOTONIC clock, so durations can never go negative.
# (date +%s%3N reads the wall clock, which NTP can step backwards mid-measurement;
# a first version of this script printed "-388 ms" that way.) Resolution: 10 ms.
now_ms() { awk '{ printf "%d", $1 * 1000 }' /proc/uptime; }

# The subscriber's table as one comparable string, e.g. "1:apple,2:banana".
# ORDER BY matters: after an UPDATE the row moves (MVCC writes a new row version).
STATE_SQL="SELECT coalesce(string_agg(id || ':' || name, ',' ORDER BY id), '') FROM $TABLE"

cleanup() {
  # Subscription first (on L): it also drops its replication slot on the primary.
  L -c "DROP SUBSCRIPTION IF EXISTS $SUB" >/dev/null 2>&1 || true
  L -c "DROP TABLE IF EXISTS $TABLE" >/dev/null 2>&1 || true
  P -c "DROP PUBLICATION IF EXISTS $PUB" >/dev/null 2>&1 || true
  P -c "DROP TABLE IF EXISTS $TABLE" >/dev/null 2>&1 || true
}

# wait_for LABEL EXPECTED: poll the subscriber until its table equals EXPECTED.
wait_for() {
  local label=$1 expected=$2 start got
  start=$(now_ms)
  while :; do
    got=$(L -c "$STATE_SQL")
    if [[ $got == "$expected" ]]; then
      echo "ok:   $label arrived after $(( $(now_ms) - start )) ms  [$got]"
      return 0
    fi
    if (( $(now_ms) - start > TIMEOUT_S * 1000 )); then
      echo "FAIL: $label did not arrive within ${TIMEOUT_S}s"
      echo "      expected [$expected]"
      echo "      got      [$got]"
      echo "      last pg-logical log lines:"
      docker logs --tail 5 pg-logical 2>&1 | sed 's/^/        /'
      return 1
    fi
    sleep 0.2
  done
}

trap cleanup EXIT
cleanup   # leftovers from an interrupted earlier run

# --- publisher (primary) ---------------------------------------------------
P <<SQL
CREATE TABLE $TABLE (id int PRIMARY KEY, name text);
INSERT INTO $TABLE VALUES (1, 'apple');
CREATE PUBLICATION $PUB FOR TABLE $TABLE;
SQL

# --- subscriber (pg-logical) -------------------------------------------------
# DDL is not replicated, so the table must be created here too.
L -c "CREATE TABLE $TABLE (id int PRIMARY KEY, name text)"
# Build the connection string inside the container, so the password never
# appears on this host's command line. %L quotes it as an SQL literal.
docker exec -i pg-logical sh -c \
  'psql -U postgres -d postgres -v ON_ERROR_STOP=1 -q -v pw="$POSTGRES_PASSWORD"' <<SQL
SELECT format('CREATE SUBSCRIPTION $SUB CONNECTION %L PUBLICATION $PUB',
              'host=pg-primary port=5432 dbname=postgres user=postgres password=' || :'pw')
\gexec
SQL
echo "slot on primary: $(P -c "SELECT slot_name || ' (' || slot_type || ', ' || plugin || ')' FROM pg_replication_slots WHERE slot_name = '$SUB'")"

# --- the demo ----------------------------------------------------------------
wait_for "initial copy (row present before the subscription)" "1:apple"

P -c "INSERT INTO $TABLE VALUES (2, 'banana')"
wait_for "INSERT id=2"                                          "1:apple,2:banana"

P -c "UPDATE $TABLE SET name = 'blueberry' WHERE id = 2"
wait_for "UPDATE id=2"                                          "1:apple,2:blueberry"

P -c "DELETE FROM $TABLE WHERE id = 1"
wait_for "DELETE id=1"                                          "2:blueberry"

cleanup
trap - EXIT
left=$(P -c "SELECT count(*) FROM pg_replication_slots WHERE slot_name = '$SUB'")
if [[ $left != 0 ]]; then
  echo "FAIL: slot $SUB still exists on the primary after cleanup"
  exit 1
fi
echo "ok:   cleaned up (subscription, slot, publication, tables)"
echo PASS
