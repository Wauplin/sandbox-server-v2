#!/bin/bash
# In a Job (python:3.12), kernels in $K: tries each approach in turn.  alt.sh <K> <checks|bench|boot> <approach>...
# Approaches: native landroot qemu uml-ptrace uml-seccomp uml-smp proot proot-nobody
exec 2>&1; HERE=$(cd "$(dirname "$0")" && pwd); K=$1; WHAT=$2; shift 2
export DEBIAN_FRONTEND=noninteractive; mkdir -p /alt/tmp /work
apt-get update -qq; apt-get install -y -qq qemu-system-x86 busybox-static cpio proot sudo openssh-server openssh-client iputils-ping >/dev/null 2>&1
cp /bin/busybox /alt/busybox; cp "$HERE"/* /alt/; cp "$K"/bzImage "$K"/linux.uml /alt/; chmod +x /alt/*; gcc -O2 -static -o /alt/landroot /alt/landroot.c
export BENCH_NCPU=${NCPU:-2} BENCH_REPS=${REPS:-3}
echo "HOST nproc=$(nproc) $(grep -m1 'model name' /proc/cpuinfo) shm: $(df -h /dev/shm | tail -1) qemu $(qemu-system-x86_64 --version | head -1)"
[ $WHAT = bench ] && { python3 $K/bench/suite.py prepare /data; cp $K/bench/suite.py /data/; }
( mkdir -p /ird && cd /ird && mkdir -p alt proc sys low up mnt dev && cp /alt/busybox alt/ && { echo '#!/alt/busybox sh'; echo 'export NINEP=1; exec /alt/busybox sh /alt/init.sh'; } > init && cp /alt/init.sh alt/ && chmod +x init && find . | cpio -o -H newc 2>/dev/null > /alt/initrd )
SMP=$BENCH_NCPU
slirp(){ python3 /alt/slirp.py "$@"; }
for a in "$@"; do
  case $WHAT in
    checks) echo 'sh /alt/checks.sh' > /alt/cmd;;
    boot) echo 'echo hi' > /alt/cmd;;
    bench) echo "cd /; export HOME=/root PATH=$PATH BENCH_NCPU=$BENCH_NCPU BENCH_REPS=$BENCH_REPS BENCH_ONLY=$BENCH_ONLY; python3 /data/suite.py run /data /work $a" > /alt/cmd;;
  esac
  echo "=== $a"; s=$(date +%s%N)
  case $a in
    native) sh /alt/cmd;;
    landroot) /alt/landroot -s sh /alt/cmd;;
    qemu) timeout ${TLIM:-600} qemu-system-x86_64 -M microvm,rtc=on -accel tcg,thread=multi,tb-size=512 -cpu max -smp $SMP -m ${MEM:-6G} -nodefaults -no-user-config -nographic -no-reboot -serial stdio -kernel /alt/bzImage -initrd /alt/initrd -append "console=ttyS0 loglevel=4 panic=-1 reboot=t" -fsdev local,id=r,path=/,security_model=passthrough,readonly=on,multidevs=remap -device virtio-9p-device,fsdev=r,mount_tag=root -netdev user,id=n -device virtio-net-device,netdev=n </dev/null;;
    uml-*) case $a in uml-ptrace) o="seccomp=off";; uml-seccomp) o="seccomp=on";; uml-smp) o="seccomp=on ncpus=$SMP";; esac
      TMPDIR=${UMLTMP:-/alt/tmp} timeout ${TLIM:-600} python3 /alt/slirp.py /alt/linux.uml mem=${MEM:-6G} $o quiet con=null con0=fd:0,fd:1 root=/dev/root rootfstype=hostfs rootflags=/ ro init=/alt/init.sh </dev/null;;
    proot) timeout ${TLIM:-600} proot -0 -r / sh /alt/cmd;;
    proot-nobody) [ -d /px ] || { mkdir /px; for d in bin sbin lib lib64 usr etc root home var alt srv; do cp -a /$d /px/ 2>/dev/null; done; mkdir -p /px/{tmp,proc,dev,sys,work,data,mnt,run,opt}; chown -R 65534:65534 /px; }; s=$(date +%s%N)
      cp /alt/cmd /px/alt/cmd; timeout ${TLIM:-600} setpriv --reuid 65534 --regid 65534 --clear-groups proot -0 -r /px -b /proc -b /dev -b /sys -b /data sh /alt/cmd;;
  esac
  echo "WALL $a rc=$? $(( ($(date +%s%N)-s)/1000000 ))ms"
done
