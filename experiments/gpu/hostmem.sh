# Does the sandbox's memory limit (1 GB) see host memory that CUDA allocates?
mem(){ echo $(( $(cat /sys/fs/cgroup/memory.current)/1048576 )); }
R="$R --nested-show=/usr/lib64,/usr/bin,/usr/lib/firmware --oom-log=/oom/%ID%.json --nested-hide=/opt/gv,/run/r,/b,/oom"; mkdir -p /oom
LIM='{"memory":{"limit":1073741824},"cpu":{"quota":200000,"period":100000}}'
for k in pinned wc managed; do for mb in 768 3072; do
  start $k$mb "" "$LIM" "[$devs]"; m0=$(mem)
  timeout 40 $R exec -env PATH="$PATH" $k$mb python3 /usr/local/hostmem.py $k $mb & sleep 6
  echo "$k $mb MB: Job cgroup +$(( $(mem)-m0 )) MB, free inside: $($R exec $k$mb free -m | awk 'NR==2{print $3+$6}') MB used"; wait; cat /oom/$k$mb.json; $R delete -force $k$mb
done; done
echo "## native"; for k in pinned wc managed; do m0=$(mem); python3 /usr/local/hostmem.py $k 3072 & sleep 6; echo "$k: cgroup +$(( $(mem)-m0 )) MB"; wait; done
