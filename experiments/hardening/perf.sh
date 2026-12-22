# Cost of --nested compared with the unconfined spike (build gv1), same Job. Run several times.
N="$R"
mkdir -p /opt/gv1; cp -r /dev2/gv1/* /opt/gv1; chmod -R +x /opt/gv1; export RUNSC_NO_NS=1
O="/opt/gv1/runsc --root=/run/r1 --TESTONLY-unsafe-nonroot --ignore-cgroups --network=none --overlay2=root:memory"
med(){ sort -n | awk '{a[NR]=$1}END{printf "median %s min %s max %s ms\n",a[int((NR+1)/2)],a[1],a[NR]}'; }
one(){ local s=$(ms); "$@" >/dev/null 2>&1 </dev/null; echo $(( $(ms)-s )); }
for v in old nested old nested; do [ $v = old ] && R="$O" || R="$N"
  mkdir -p /b/p; spec > /b/p/config.json; echo "# $v"
  echo "run:  $(for i in $(seq 15); do one $R run -detach -bundle /b/p $v$i; done | med)"
  echo "exec: $(for i in $(seq 30); do one $R exec ${v}1 true; done | med)"
  echo "find /usr | stat (cold): $(one $R exec ${v}2 sh -c 'find /usr -type f | xargs stat -c %s | wc -l') ms, again: $(one $R exec ${v}2 sh -c 'find /usr -type f | xargs stat -c %s | wc -l') ms"
  echo "read all /usr/lib: $(one $R exec ${v}3 sh -c 'find /usr/lib -type f | xargs cat | wc -c') ms, dpkg -l: $(one $R exec ${v}4 dpkg -l) ms"
  for i in $(seq 15); do $R delete -force $v$i; done
done
