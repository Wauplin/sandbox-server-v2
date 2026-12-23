#!/bin/bash
cd /c; ok=1; t(){ echo "== $1"; shift; "$@" && echo ok || { echo FAILED; ok=0; }; }
t "container by name, other image" docker compose exec -T main curl -sf -o /dev/null http://web/
t "postgres sidecar" docker compose exec -T main python -c 'import psycopg; print(psycopg.connect("host=db user=postgres password=x").execute("select 41+1").fetchone())'
t "published port" curl -sf -o /dev/null http://127.0.0.1:8080/
t "https out of a container" docker compose exec -T main curl -sf -o /dev/null https://pypi.org/simple/pip/
t "non-root in a container" docker compose exec -T -u 1000 main id
t "copy in and out" bash -c 'echo hi > a; docker compose cp a main:/tmp/a && docker compose cp main:/tmp/a b && cmp a b'
t "stop a sidecar" docker compose stop web
echo $ok > /logs/verifier/reward.txt
