# What each host process of two sandboxes may do, and what the sandbox sees of the host.
t start s1 ',{"destination":"/data","type":"bind","source":"/dev2","options":["ro"]}'
t start s2
for i in 1 2 3; do t $R exec s1 true; done
echo "## host processes"
for p in $(ls /proc | grep -E '^[0-9]+$'); do n=$(tr '\0' ' ' </proc/$p/cmdline 2>/dev/null | cut -c1-14); case "$n" in runsc*|exe*|"") ;; *) continue;; esac
  echo "$p [$n] $(awk '/^(PPid|Uid|Gid|Groups|CapPrm|CapEff|CapBnd|CapAmb|NoNewPrivs|Seccomp|Seccomp_filters):/{$1=$1;printf "%s ",$0}' /proc/$p/status) root=$(readlink /proc/$p/root)"; done
echo "## inside"; x s1 'ls /; echo; ls /opt /run /b /dev2 /opt/gv /run/r; echo "data:"; ls /data | head; touch /data/x; umount /proc; ls /proc | head -3; umount /sys; ls /sys | head -3; mount -t proc proc /proc; cat /etc/resolv.conf; id; cat /proc/mounts'
