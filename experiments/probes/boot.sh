n(){ date +%s%N; }; T0=$(n); l(){ echo "$(( ($(n)-T0)/1000000 ))ms $*"; }
l start; ls -lR /d/lead | grep -v '^d' | awk '{s+=$5}END{print s/1e6"MB"}'; l listed
mkdir -p /t; cp -r /d/lead/. /t/; l "cp -r"
cat /d/lead/gvisor/gvisor-bin/gvisor_sentry >/dev/null; l "reread sentry"
