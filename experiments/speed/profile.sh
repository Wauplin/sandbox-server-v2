# CPU profile of the sentry. CMD: shell script to run; PRE: preparation on the host. Decode with prof.py
eval "$PRE"; echo "$CMD" >/c; for b in $BUILDS; do prof $b /c; done
