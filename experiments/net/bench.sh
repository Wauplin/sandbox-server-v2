#!/bin/bash
# Throughput and latency: the Job itself, a sandbox with --network=host, a
# sandbox behind the gateway. The peer is a second Job in the same network group:
#   for role in peer bench; do hf jobs run -d --flavor cpu-upgrade --timeout 5m --network-group netbench --network-alias $role \
#     -e ROLE=$role -v hf://buckets/Wauplin/sbx2-dev:/dev2:ro python:3.12 bash -c "$(cat experiments/net/bench.sh)"; done
exec 2>&1
(apt-get update && apt-get install -y iperf3) >/dev/null 2>&1
cat > /lat.py <<'P'
import socket,statistics,sys,time
def measure(host,port,n=1000):
    ts=[]
    for _ in range(200):
        a=time.perf_counter(); s=socket.create_connection((host,port)); ts.append(time.perf_counter()-a); s.close()
    s=socket.create_connection((host,port)); s.setsockopt(6,1,1); rt=[]
    for _ in range(n):
        a=time.perf_counter(); s.send(b"x"); s.recv(1); rt.append(time.perf_counter()-a)
    f=lambda v:f"p50 {statistics.median(v)*1e6:.0f}us p99 {sorted(v)[int(len(v)*.99)]*1e6:.0f}us"
    print("connect",f(ts),"| round trip",f(rt))
if sys.argv[1]=="serve":
    import threading
    l=socket.create_server(("0.0.0.0",5202),backlog=512)
    def echo(c):
        c.setsockopt(6,1,1)
        while d:=c.recv(9): c.send(d)
    while 1: threading.Thread(target=echo,args=(l.accept()[0],),daemon=True).start()
measure(socket.gethostbyname(sys.argv[1]),5202)
P
if [ "$ROLE" = peer ]; then python3 /lat.py serve & exec timeout 280 iperf3 -s >/dev/null; fi
mkdir -p /opt/gv /run/r /b; cp -r /dev2/${STAGE:-net3}/* /opt/gv/; chmod -R +x /opt/gv
R="/opt/gv/runsc --root=/run/r --ignore-cgroups --overlay2=root:memory $EXTRA"
cat > /b/config.json <<J
{"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["sleep","1000"],"env":["PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"],"cwd":"/"},"root":{"path":"/"},"hostname":"sbx","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"},{"destination":"/sys","type":"sysfs"},{"destination":"/tmp","type":"tmpfs"}],"linux":{"namespaces":[{"type":"pid"},{"type":"network"},{"type":"mount"},{"type":"ipc"},{"type":"uts"}]}}
J
until python3 -c 'import socket;socket.create_connection(("peer",5201),2)' 2>/dev/null; do sleep 1; [ $((++n)) -gt 90 ] && exit 1; done; sleep 2
GW='{"mode":"all","allow":["peer:5201","peer:5202"]}'
/opt/gv/gwrun /run/a.sock "$GW" & sleep .3
mkdir /etc/sbx; curl -s 127.0.0.1:7777/resolv.conf > /etc/sbx/resolv.conf
# --nested refuses host networking: that sandbox uses a build without patch 0003.
cp -r /dev2/net2 /opt/open; chmod -R +x /opt/open; H="/opt/open/runsc --root=/run/r --ignore-cgroups --overlay2=root:memory --TESTONLY-unsafe-nonroot --network=host"
RUNSC_NO_NS=1 $H run -detach -bundle /b host </dev/null >/tmp/o 2>&1 || tail -3 /tmp/o
sed -i 's#{"destination":"/tmp","type":"tmpfs"}#&,{"destination":"/etc/resolv.conf","type":"bind","source":"/etc/sbx/resolv.conf","options":["rbind","ro"]}#' /b/config.json
$R --nested --allow-suid --nested-hide=/opt/gv,/run/r,/b --network=sandbox --network-proxy-path=/run/a.sock --tx-checksum-offload run -detach -bundle /b gate </dev/null >/tmp/o 2>&1 || tail -3 /tmp/o
native() { sh -c "$1"; }; host() { RUNSC_NO_NS=1 $H exec host sh -c "$1"; }; gate() { $R exec gate sh -c "$1"; }
cat > /sum.py <<'P'
import json,sys
d=json.load(sys.stdin); e=d["end"] if not d.get("error") else sys.exit(print(d["error"]))
print(f"{e['sum_received']['bits_per_second']/1e9:.2f} Gbit/s, {e['sum_sent'].get('retransmits',0)} retransmits")
P
F=https://huggingface.co/openai-community/gpt2/resolve/main/model.safetensors
echo "## $(nproc) CPUs ${STAGE} ${GWRUN} ${EXTRA}"
for m in native host gate; do
  echo "$m up:     $($m 'iperf3 -c peer -t 4 -J' | python3 /sum.py)"
  echo "$m down:   $($m 'iperf3 -c peer -t 4 -R -J' | python3 /sum.py)"
  echo "$m up x8:  $($m 'iperf3 -c peer -t 4 -P 8 -J' | python3 /sum.py)"
  echo "$m latency: $($m 'python3 /lat.py peer')"
  echo "$m https 548 MB: $($m "curl -sSLo /dev/null -w '%{speed_download} B/s, first byte %{time_starttransfer}s' $F")"
  echo "$m Hub API x20: $($m "curl -sSo /dev/null -w '%{time_total} ' https://huggingface.co/api/models/gpt2?[1-20]" | tr ' ' '\n' | sort -n | awk 'NF{a[++n]=$1}END{print "median",a[int(n/2)]"s"}')"
done
$R exec -detach gate sh -c 'iperf3 -s >/dev/null'; sleep 1
echo "Dial, into the sandbox:   $(iperf3 -c 127.0.0.1 -p 7778 -t 4 -J | python3 /sum.py)"
echo "Dial, out of the sandbox: $(iperf3 -c 127.0.0.1 -p 7778 -t 4 -R -J | python3 /sum.py)"
ps -eo rss,time,comm | grep gwrun
