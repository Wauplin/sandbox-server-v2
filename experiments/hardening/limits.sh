# Limits without cgroups: memory (OOM kill + log), pids, CPU, disk; what free, nproc and df show; after restore too.
lim(){ echo "{\"memory\":{\"limit\":$(( $1*1048576 ))},\"cpu\":{\"quota\":$(( $2*1000 )),\"period\":100000},\"pids\":{\"limit\":$3}}"; }
mkdir -p /disk; chmod 700 /disk; BASE="$R --nested-hide=/opt/gv,/run/r,/b,/disk,/oom --oom-log=/oom/%ID%.json"; mkdir -p /oom
R="$BASE --overlay2=root:dir=/disk,size=300m"
HOG='import sys,time
b=[]
for i in range(int(sys.argv[1])): b.append(bytearray(b"x")*(1<<20))
print("allocated",len(b),"MB",flush=True); time.sleep(0.2)'
echo "$HOG" > /usr/local/hog.py; which python3 >/dev/null || { apt-get -qq update; apt-get -qq install -y python3 >/dev/null 2>&1; }
t start m "" "$(lim 512 100 100)"
echo "## inside"; x m 'free -m; echo nproc $(nproc); cat /proc/cpuinfo | grep -c ^processor; df -h / /dev/shm /tmp; ulimit -u'
echo "## memory: under, then over the limit"; x m 'python3 /usr/local/hog.py 300; echo rc=$?'
t $R exec m python3 /usr/local/hog.py 2000; x m 'echo still alive; free -m | sed -n 2p'
echo "## tmpfs hog (no process owns the memory)"; start tm ',{"destination":"/big","type":"tmpfs","options":["size=2g"]}' "$(lim 256 100 100)"; t $R exec tm sh -c 'df -h /big | tail -1; head -c 700M /dev/zero > /big/f; echo rc=$?'; sleep 3; cat /oom/tm.json; $R state tm | grep status; $R delete -force tm
echo "## log"; cat /oom/m.json
echo "## init is the hog"; start i "" "$(lim 256 100 100)" "" '["python3","/usr/local/hog.py","3000"]'; timeout 20 $R wait i; cat /oom/i.json; $R state i | grep status
echo "## pids"; start p "" "$(lim 512 100 100)" "" '["sh","-c","while :; do sleep 1000; done"]'; x p 'python3 -c "
import os,time
n=0
try:
  while True:
    if os.fork()==0: time.sleep(3); os._exit(0)
    n+=1
except OSError as e: print(\"forks:\",n,e,flush=True)
time.sleep(1)" & sleep 0.7; true' & sleep 1; t $R exec p sh -c 'exec echo exec-works-during-fork-bomb'; wait; sleep 3; x p 'echo fork works again: $(ls | wc -l)'; $R delete -force p
echo "## disk"; x m 'head -c 1G /dev/zero > /big; ls -la /big; df -h /; rm /big; df -h / | tail -1'; du -sh /disk; ls -la /disk | head -3
echo "## cpu: 4 busy loops in a 1-CPU sandbox, 5 s"; P=$(pgrep -f 'runsc-sandbox.* m$' | head -1); [ -z "$P" ] && P=$($R state m | grep '"pid"' | tr -dc 0-9)
cg(){ awk '/usage_usec/{print $2}' /sys/fs/cgroup/cpu.stat; }
c0=$(cg); s0=$(ms); x m 'for i in 1 2 3 4; do timeout 5 sh -c "while :; do :; done" & done; wait'; c1=$(cg); s1=$(ms); echo "used $(( (c1-c0)/1000 )) ms of CPU in $(( s1-s0 )) ms; affinity $(taskset -pc $P)"
echo "## idle cost of the limit"; $R delete -force i m >/dev/null; idle(){ sleep 1; c0=$(cg); sleep 5; c1=$(cg); echo "$1: $(( (c1-c0)/1000 )) ms CPU in 5 s"; }
idle "no sandbox"; for i in $(seq 10); do start n$i; done; idle "10 without limits"; for i in $(seq 10); do $R delete -force n$i; start l$i "" "$(lim 512 100 100)"; done; idle "10 with limits"; for i in $(seq 10); do $R delete -force l$i; done; start m "" "$(lim 512 100 100)"
echo "## restore keeps limits"; t $R checkpoint -image-path /tmp/ck m; t $R restore -detach -bundle /b/m -image-path /tmp/ck m2 </dev/null; x m2 'nproc; free -m | sed -n 2p; python3 /usr/local/hog.py 2000; echo rc=$?'; cat /oom/m2.json
echo "## start and exec time, limits on"; for i in 1 2 3; do t start z$i "" "$(lim 512 200 100)"; done; for i in 1 2 3; do t $R exec z1 true; done
