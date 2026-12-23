# Counters of a build with the throwaway package dbgstat. CMD, PRE as in profile.sh
eval "$PRE"; echo "$CMD" >/c; for b in $BUILDS; do EXTRA="--debug-log=/prof/$b/" one $b /c;  grep -h DBGSTAT -r /prof/$b | tail -1 | sed 's/.*DBGSTAT//; s/; /\n/g'; done; one native /c
