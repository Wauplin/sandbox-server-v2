#!/bin/bash
# Networking of a sandbox, on a real Job. Needs runsc, gvisor-bin and gwrun
# (experiments/net/gwrun) under /dev2/$STAGE:
#   hf jobs run --flavor cpu-basic --timeout 5m -v hf://buckets/Wauplin/sbx2-dev:/dev2:ro python:3.12 bash -c "$(cat experiments/net/job.sh)"
exec 2>&1
mkdir -p /opt/gv /run/r /b /etc/sbx; cp -r /dev2/${STAGE:-net3}/* /opt/gv/; chmod -R +x /opt/gv
R="/opt/gv/runsc --root=/run/r --nested --allow-suid --nested-hide=/opt/gv,/run/r,/b --ignore-cgroups --overlay2=root:memory --net-raw --tx-checksum-offload"
NET="--network=sandbox --network-proxy-path=/run/s1.sock"
python3 - <<'P'
import json
# What must survive a checkpoint descends from the first process: gVisor kills on
# restore what came from "runsc exec".
INIT='''(cd /etc && exec python3 -m http.server 8000 >/dev/null 2>&1) &
python3 -c "
import socket,time
while 1:
    try:
        s=socket.create_connection((\'github.com\',22),3); s.settimeout(1); print(time.time(),\'connected\',flush=True)
        while 1:
            s.send(b\'x\')
            try:
                if not s.recv(99): raise OSError(\'closed\')
            except TimeoutError: pass
    except OSError as e: print(time.time(),e,flush=True); time.sleep(1)
" >/tmp/held 2>&1 &
exec sleep 1000'''
caps=["CAP_"+c for c in "CHOWN DAC_OVERRIDE FOWNER FSETID KILL SETGID SETUID SETPCAP NET_BIND_SERVICE NET_ADMIN NET_RAW SYS_CHROOT MKNOD AUDIT_WRITE SETFCAP".split()]
json.dump({"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["sh","-c",INIT],"env":["PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin","HOME=/root"],"cwd":"/","capabilities":{k:caps for k in("bounding","effective","permitted")}},"root":{"path":"/"},"hostname":"sbx","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"},{"destination":"/sys","type":"sysfs"},{"destination":"/tmp","type":"tmpfs"},{"destination":"/etc/resolv.conf","type":"bind","source":"/etc/sbx/resolv.conf","options":["rbind","ro"]}],"linux":{"namespaces":[{"type":t} for t in("pid","network","mount","ipc","uts")]}},open("/b/config.json","w"))
P
x() { timeout 40 $R exec s1 sh -c "$1"; }
ok=0; bad=0
yes() { o=$(x "$2" 2>&1) && { ok=$((ok+1)); echo "ok   $1"; } || { bad=$((bad+1)); echo "FAIL $1: $(echo "$o" | tail -4)"; }; }
no()  { s=$(date +%s%N); o=$(x "$2" 2>&1) && { bad=$((bad+1)); echo "FAIL $1 passed: $(echo "$o" | tail -4)"; } || { ok=$((ok+1)); echo "ok   $1 blocked in $((($(date +%s%N)-s)/1000000))ms: $(echo "$o" | tail -1 | cut -c1-110)"; }; }
policy() { curl -sX PUT 127.0.0.1:7777/policy -d "$1"; }
C="curl -sSfo /dev/null -m 8"

/opt/gv/gwrun /run/s1.sock '{"mode":"all"}' & sleep .3
curl -s 127.0.0.1:7777/resolv.conf | tee /etc/sbx/resolv.conf
s=$(date +%s%N); $R $NET run -detach -bundle /b s1 </dev/null >/tmp/o 2>&1 || { tail -5 /tmp/o; exit 1; }; echo "run: $((($(date +%s%N)-s)/1000000))ms"
x 'ip addr 2>/dev/null || cat /proc/net/dev; cat /proc/net/route'

echo "## all"
yes "curl https" "$C https://pypi.org"
yes "the Hub" "$C https://huggingface.co/api/models/gpt2"
yes "a Hub file" "$C -L https://huggingface.co/gpt2/resolve/main/tokenizer.json"
yes "git clone" "git clone -q --depth 1 https://github.com/octocat/Hello-World /tmp/hw"
yes "pip install" "pip install -q --root-user-action ignore --no-cache-dir six==1.17.0 --target /tmp/six"
yes "apt" "apt-get update -qq && apt-get install -qqy iptables iproute2 iputils-ping dnsutils ncat"
yes "ssh banner (server speaks first)" "sleep 2 | ncat github.com 22 | grep -a SSH-"
yes "UDP DNS elsewhere" "dig +time=3 +tries=1 @1.1.1.1 example.com | grep -q ANSWER:.[1-9]"
yes "DNS over TCP" "dig +tcp +time=3 huggingface.co | grep -q ANSWER:.[1-9]"
yes "bob" "useradd bob; su bob -c '$C https://pypi.org'"
JOBIP=$(hostname -i | awk '{print $1}')
for t in "metadata 169.254.169.254:80" "loopback of the Job, by 0.0.0.0 0.0.0.0:7777" "daemon $JOBIP:7777" "kubernetes 172.20.0.1:443" "cluster DNS over 443 172.20.0.10:443"; do
  no "${t% *}" "curl -sS -m 4 http://${t##* }/"; done
no "cluster names" "getent hosts kubernetes.default.svc.cluster.local"
no "rebinding" "curl -sS -m 4 http://169.254.169.254.nip.io/"

echo "## allow pypi.org, *.pythonhosted.org"
policy '{"mode":"allow","allow":["pypi.org","*.pythonhosted.org"]}'
yes "pip" "pip install -q --root-user-action ignore --no-cache-dir idna==3.10 --target /tmp/idna"
yes "http" "$C http://pypi.org"
no "other host" "$C https://github.com"
no "other host by IP" "$C -k https://1.1.1.1"
no "fronting: same CDN address, other SNI" "$C --connect-to www.python.org:443:pypi.org:443 https://www.python.org"
no "fronting: plain HTTP" "$C --connect-to www.python.org:80:pypi.org:80 http://www.python.org"
no "no SNI" "$C -k https://\$(getent ahostsv4 pypi.org | head -1 | cut -d' ' -f1)"
no "DNS of another name" "dig +short github.com | grep ."
no "DNS elsewhere" "dig +time=2 +tries=1 @1.1.1.1 pypi.org"
echo "iptables: $(x 'iptables-legacy -t nat -F && iptables-legacy -A OUTPUT -j ACCEPT && ip route replace default dev eth0 && echo root changed the rules and routes' 2>&1 | tail -1)"
no "then another host by IP" "$C -k https://1.1.1.1"
no "from an added address" "ip addr add 10.9.9.9/24 dev eth0; $C -k -m 3 --interface 10.9.9.9 https://1.1.1.1; r=\$?; ip addr del 10.9.9.9/24 dev eth0; exit \$r"
yes "still the allowed host" "$C https://pypi.org"
no "allowed name, address chosen by the client" "$C -k --resolve pypi.org:443:1.1.1.1 https://pypi.org"
no "su bob, other host" "su bob -c '$C https://github.com'"
yes "su bob, allowed host" "su bob -c '$C https://pypi.org'"

echo "## live switch"
policy '{"mode":"all"}'
# A connection that is always busy: DNS queries on one TCP connection to 1.1.1.1.
cat > /busy.py <<'P'
import socket,time
q=b"\0\x1c\0\7\1\0\0\1\0\0\0\0\0\0\7example\3com\0\0\1\0\1"; q=(len(q)-2).to_bytes(2,"big")+q[2:]
s=socket.create_connection(("1.1.1.1",53),5); n=0
try:
    while 1:
        s.sendall(q)
        if not s.recv(999): raise OSError("closed")
        n+=1; last=time.time(); time.sleep(.01)
except OSError as e: print(f"{n} answers, the last at {last:.3f}, then at {time.time():.3f}: {e}")
P
$R exec s1 python3 -c "$(cat /busy.py)" & D=$!
sleep 2; echo "switch at $(date +%s.%N | cut -c1-14)"; policy '{"mode":"none"}'; wait $D

echo "## none"
no "https" "$C https://pypi.org"
no "by IP" "$C -k https://1.1.1.1"
no "DNS" "getent hosts pypi.org"
no "DNS at 1.1.1.1" "dig +time=2 +tries=1 @1.1.1.1 pypi.org"
no "DNS over TCP" "dig +tcp +time=2 +tries=1 pypi.org | grep -q ANSWER:.[1-9]"
no "ping" "ping -c1 -W2 1.1.1.1"
cat > /raw.py <<'P'
import socket
for proto,data in((1,b"\x08\x00\xf7\xff\0\0\0\0"),(99,b"x"*8),(17,b"\x9c\x40\x00\x35\x00\x08\x00\x00")):
    try:
        s=socket.socket(socket.AF_INET,socket.SOCK_RAW,proto); s.settimeout(1); s.sendto(data,("1.1.1.1",0))
        print("proto",proto,"answer",(lambda b:(socket.inet_ntoa(b[12:16]),b[20:28].hex()))(s.recv(100)),end="; ")
    except OSError as e: print("proto",proto,e,end="; ")
P
echo "raw sockets: $($R exec s1 python3 -c "$(cat /raw.py)")"
yes "loopback, port 80 as root" "python3 -m http.server 80 >/dev/null 2>&1 & sleep 1; curl -sf http://127.0.0.1/etc/debian_version"
yes "ping loopback" "ping -c1 127.0.0.1"

echo "## Dial, in mode none"
$R exec -detach s1 python3 -m http.server --bind 127.0.0.1 8001; sleep 1
echo "8000: $(curl -s 127.0.0.1:7777/dial/8000/debian_version)"
echo "8001, bound to 127.0.0.1: $(curl -s 127.0.0.1:7777/dial/8001/)"

echo "## checkpoint, then two forks, each with its own gateway"
policy '{"mode":"all"}'; sleep 3
s=$(date +%s%N); $R checkpoint -leave-running -image-path /tmp/ck s1 >/tmp/o 2>&1; echo "checkpoint rc=$? $((($(date +%s%N)-s)/1000000))ms, $(du -sm /tmp/ck | cut -f1)MB"; tail -3 /tmp/o
yes "the original still has its network" "$C https://pypi.org"; x 'tail -n3 /tmp/held'
pkill gwrun; sleep .3
for f in f1 f2; do
  /opt/gv/gwrun /run/$f.sock '{"mode":"all"}' 2>/dev/null & G=$!; sleep .3
  s=$(date +%s%N); $R --network=sandbox --network-proxy-path=/run/$f.sock restore -detach -bundle /b -image-path /tmp/ck $f </dev/null >/tmp/o 2>&1; echo "restore $f rc=$? $((($(date +%s%N)-s)/1000000))ms, at $(date +%s.%N)"; tail -3 /tmp/o
  echo "dial: $(curl -s 127.0.0.1:7777/dial/8000/debian_version)"; sleep 3
  $R exec $f sh -c "$C https://pypi.org && echo network ok; tail -n3 /tmp/held"; kill $G
done
echo "== $ok ok, $bad failed"
