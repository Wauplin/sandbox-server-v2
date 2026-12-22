# GPU in a pooled sandbox (rootfs of its own: driver files as bind mounts), two sandboxes on one GPU,
# with limits, checkpoint and restore.
mkdir -p /images/u; cp -a --one-file-system /bin /etc /lib /lib64 /sbin /usr /var /root /tmp /images/u/ 2>/dev/null; mkdir -p /images/u/{proc,sys,dev,run,opt}
find /images/u/usr -name '*nvidia*' -delete 2>/dev/null; find /images/u/usr -name 'libcuda.so*' -delete; ls /images/u/usr/lib64 | wc -l
m=",{\"destination\":\"/opt/conda\",\"type\":\"bind\",\"source\":\"/opt/conda\",\"options\":[\"ro\"]},{\"destination\":\"/bench.py\",\"type\":\"bind\",\"source\":\"/usr/local/bench.py\",\"options\":[\"ro\"]}"
while read -r _ p _; do case $p in /usr/*nvidia*|/usr/*libcuda*) m="$m,{\"destination\":\"$p\",\"type\":\"bind\",\"source\":\"$p\",\"options\":[\"ro\"]}";; esac; done < /proc/mounts
LIM='{"memory":{"limit":6442450944},"cpu":{"quota":200000,"period":100000},"pids":{"limit":500}}'
ROOTFS=/images/u; for i in p1 p2; do t start $i "$m" "$LIM" "[$devs]" || exit 1; done
B="$R exec -env PATH=/opt/conda/bin:/usr/bin:/bin"
for i in p1 p2; do t $R exec $i ldconfig /usr/lib64; done; $R exec p1 nvidia-smi -L; $R exec p1 sh -c 'nproc; free -m | sed -n 2p; cat /etc/hostname /run/r/x 2>&1 | head -3'
$B p1 python3 /bench.py pooled-alone
$B p1 python3 /bench.py pooled-1of2 & $B p2 python3 /bench.py pooled-2of2 & wait %1 %2 2>/dev/null; wait $(jobs -p) 2>/dev/null
echo "## one sandbox takes the GPU memory"; $B p1 python3 -c 'import torch,time
x=[torch.empty(1<<30,dtype=torch.uint8,device="cuda") for _ in range(13)]; print("p1 holds 13 GB",flush=True); time.sleep(12)' & sleep 8
$B p2 python3 -c 'import torch
try: x=[torch.empty(1<<30,dtype=torch.uint8,device="cuda") for _ in range(4)]; print("p2 got 4 GB")
except Exception as e: print("p2:",str(e)[:110])'; $R exec p2 nvidia-smi --query-gpu=memory.used,memory.total --format=csv,noheader; wait
echo "## checkpoint: GPU unused, then restored and used"; t start c1 "$m" "$LIM" "[$devs]"; $R exec c1 ldconfig /usr/lib64; t $R checkpoint -image-path /tmp/ck c1 2>&1 | tail -3; t $R restore -detach -bundle /b/c1 -image-path /tmp/ck c2 </dev/null >/tmp/re.out 2>&1; tail -3 /tmp/re.out; $B c2 python3 -c 'import torch; print("after restore:", torch.ones(3,device="cuda").sum().item())'
echo "## checkpoint while CUDA is in use"; $B c2 python3 -c 'import torch,time; x=torch.ones(3,device="cuda"); print("in use",flush=True); time.sleep(20)' & sleep 6; t $R checkpoint -image-path /tmp/ck2 c2 2>&1 | grep -iE 'panic|error|fail|nvproxy|save' | head -4 | cut -c1-300; $R state c2 | grep status
echo "## memory limit against a CUDA process"; $B p1 python3 -c 'import torch
x=torch.ones(3,device="cuda"); b=[]
while True: b.append(bytearray(b"x")*(64<<20))'; echo rc=$?; $B p1 python3 -c 'import torch; print("p1 alive", torch.ones(3,device="cuda").sum().item())'
echo "## driver files copied to one directory, one mount instead of $(echo "$m" | grep -o nvidia-*[a-z]*.so | wc -l)+"
mkdir -p /gpu; t cp $(awk '$2 ~ "^/usr/(lib64|bin)/.*(nvidia-(ml|smi|ptxjit|nvvm|gpucomp)|libcuda)" {print $2}' /proc/mounts) /gpu; ldconfig -n /gpu; du -sh /gpu
m2=",{\"destination\":\"/opt/conda\",\"type\":\"bind\",\"source\":\"/opt/conda\",\"options\":[\"ro\"]},{\"destination\":\"/bench.py\",\"type\":\"bind\",\"source\":\"/usr/local/bench.py\",\"options\":[\"ro\"]},{\"destination\":\"/usr/lib/nvidia-job\",\"type\":\"bind\",\"source\":\"/gpu\",\"options\":[\"ro\"]}"
for i in d1 d2 d3; do t start $i "$m2" "$LIM" "[$devs]"; done; t start nogpu "" "$LIM"
$R exec -env LD_LIBRARY_PATH=/usr/lib/nvidia-job d1 /usr/lib/nvidia-job/nvidia-smi -L
$R exec -env PATH=/opt/conda/bin:/bin:/usr/bin -env LD_LIBRARY_PATH=/usr/lib/nvidia-job d1 python3 -c 'import torch; print("one mount:", torch.ones(3,device="cuda").sum().item())'
