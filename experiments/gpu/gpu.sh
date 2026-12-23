# nvidia-smi and PyTorch in a --nested sandbox on the Job's own image, against the same in the Job.
R="$R --nested-show=/usr/lib64,/usr/bin,/usr/lib/firmware"
t start g1 "" "" "[$devs]" || exit 1
x g1 'export PATH='"$PATH"'; ls -la /dev/nvidia*; ls /dev /usr/lib64 | grep -c nvidia; nvidia-smi'
t $R exec g1 nvidia-smi -L; t nvidia-smi -L
for i in 1 2; do python3 /usr/local/bench.py native; $R exec -env PATH="$PATH" -env LD_LIBRARY_PATH="$LD_LIBRARY_PATH" g1 python3 /usr/local/bench.py gvisor; done
ps -eo uid,args | grep -E 'runsc-(gofer|sandbox)' | grep -v grep | cut -c1-60; P=$(pgrep -f '^runsc-sandbox' | head -1); grep -E 'Cap(Eff|Bnd)|NoNew|Seccomp:' /proc/$P/status
