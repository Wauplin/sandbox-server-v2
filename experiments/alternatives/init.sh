#!/alt/busybox sh
# PID 1 of the QEMU guest (initramfs) and of UML (hostfs root): overlay over the host's /, then /alt/cmd in it.
B=/alt/busybox
$B mount -t proc proc /proc; $B mount -t sysfs sys /sys 2>/dev/null
if [ -n "$NINEP" ]; then $B mkdir -p /low; $B mount -t 9p -o ro,trans=virtio,version=9p2000.L,msize=1048576,cache=loose root /low || $B poweroff -f; L=/low; $B mount -t tmpfs -o mode=755,size=90% t /up; else L=/; $B mount -t tmpfs -o mode=755,size=90% t /mnt; fi
U=$([ -n "$NINEP" ] && echo /up || echo /mnt)
$B mkdir -p $U/u $U/w $U/r; $B mount -t overlay -o lowerdir=$L,upperdir=$U/u,workdir=$U/w o $U/r || { echo overlay failed; $B poweroff -f; }
R=$U/r
$B mount -t proc proc $R/proc; $B mount -t sysfs sys $R/sys; $B mount -t devtmpfs d $R/dev || $B mount -t tmpfs d $R/dev; $B mkdir -p $R/dev/pts $R/dev/shm; $B mount -t devpts d $R/dev/pts; $B mount -t tmpfs t $R/dev/shm; $B mount -t tmpfs t $R/tmp
$B ln -sf /proc/self/fd $R/dev/fd
$B ip link set lo up
for i in eth0 vec0; do $B ip link set $i up 2>/dev/null && $B ip addr add 10.0.2.15/24 dev $i && $B ip route add default via 10.0.2.2; done
$B rm -f $R/etc/resolv.conf; echo nameserver 10.0.2.3 > $R/etc/resolv.conf; $B hostname sbx
echo "BOOTED uptime=$($B cut -d' ' -f1 /proc/uptime)"
$B chroot $R /bin/sh /alt/cmd
$B sync; $B poweroff -f
