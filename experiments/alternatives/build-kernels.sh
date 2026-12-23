# Runs in a gcc-equipped image (python:3.12), 16+ cores: Linux as a QEMU guest and as User-Mode Linux.
# Usage: build-kernels.sh <out dir>. /out/vmlinux, /out/bzImage, /out/linux.uml
set -eu; OUT=${1:-/out}; V=7.3.10; N=$(nproc)
apt-get update -qq; apt-get install -y -qq flex bison bc libelf-dev kmod cpio >/dev/null
mkdir -p /src "$OUT"; cd /src
curl -fsS https://cdn.kernel.org/pub/linux/kernel/v7.x/linux-$V.tar.xz | tar xJ; mv linux-$V vm; cp -r vm um
FS="BLK_DEV_INITRD DEVTMPFS DEVTMPFS_MOUNT TMPFS TMPFS_XATTR OVERLAY_FS EXT4_FS UNIX INET UNIX98_PTYS POSIX_MQUEUE BINFMT_SCRIPT SECCOMP SECCOMP_FILTER NAMESPACES USER_NS PID_NS NET_NS CGROUPS PACKET"
( cd vm; make -s x86_64_defconfig
  for c in $FS HYPERVISOR_GUEST PARAVIRT VIRTIO VIRTIO_MENU VIRTIO_MMIO VIRTIO_MMIO_CMDLINE_DEVICES VIRTIO_PCI VIRTIO_BLK VIRTIO_NET VIRTIO_CONSOLE HW_RANDOM_VIRTIO NET_9P NET_9P_VIRTIO 9P_FS 9P_FS_POSIX_ACL SERIAL_8250_CONSOLE; do ./scripts/config -e $c; done
  for c in MODULES CPU_MITIGATIONS DRM SOUND USB WLAN WIRELESS DEBUG_KERNEL NETFILTER ATA SCSI INPUT_MOUSE NFS_FS HIBERNATION SUSPEND AUDIT; do ./scripts/config -d $c; done
  make -s olddefconfig; make -s -j$((N/2)) bzImage; cp arch/x86/boot/bzImage "$OUT/"; cp .config "$OUT/config.vm" ) >/src/vm.log 2>&1 & a=$!
( cd um; make -s ARCH=um defconfig
  for c in $FS HOSTFS UML_NET_VECTOR BLK_DEV_UBD STATIC_LINK SMP; do ./scripts/config -e $c; done
  for c in MODULES DEBUG_KERNEL DEBUG_INFO; do ./scripts/config -d $c; done
  ./scripts/config --set-val NR_CPUS 8
  make -s ARCH=um olddefconfig; make -s ARCH=um -j$((N/2)) linux; strip -o "$OUT/linux.uml" linux; cp .config "$OUT/config.um" ) >/src/um.log 2>&1 & b=$!
wait $a || { echo VM FAILED; tail -30 /src/vm.log; }
wait $b || { echo UM FAILED; tail -30 /src/um.log; }
grep -E 'SMP|STATIC_LINK|VECTOR|HOSTFS' "$OUT/config.um" 2>/dev/null || true; ls -l "$OUT"
