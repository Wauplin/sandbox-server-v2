# nestedprobe against a live daemon stand-in and sandbox; then the sandbox itself, root with every
# capability inside, against the host's /proc and hidden paths.
cp /dev2/hard/probe/nestedprobe /tmp/; chmod +x /tmp/nestedprobe
echo secret > /run/r/token; chmod 600 /run/r/token
SECRET=envsecret sleep 1000 & D=$!
apt-get install -y python3-minimal >/dev/null 2>&1 || { apt-get update >/dev/null 2>&1; apt-get install -y python3-minimal >/dev/null 2>&1; }
python3 -c 'import socket,time
s=socket.socket(socket.AF_UNIX);s.bind("\0nestedprobe");s.listen();time.sleep(1000)' & sleep .3
CAPS="$CAPS,\"CAP_SYS_ADMIN\",\"CAP_SYS_PTRACE\",\"CAP_NET_ADMIN\",\"CAP_DAC_READ_SEARCH\""
start a1; S=$(pgrep -f '^runsc-sandbox'); G=$(pgrep -f '^runsc-gofer'); echo "daemon $D sandbox $S gofer $G"
echo "## as the sentry"; /tmp/nestedprobe $D $S /run/r/token
echo "## as the gofer"; /tmp/nestedprobe -gofer $D $S /run/r/token
echo "## Landlock alone (still root, all capabilities, no chroot)"; /tmp/nestedprobe -landlock-only $D $S /run/r/token
cat /run/r/token
echo "## a directory descriptor leaked by the daemon"; mkdir -p /b/fd; spec > /b/fd/config.json; $R run -detach -bundle /b/fd fd 100</etc </dev/null >/tmp/fd.out 2>&1; echo rc=$?; tail -2 /tmp/fd.out | cut -c1-300; P=$($R state fd 2>/dev/null | grep '"pid"' | tr -dc 0-9); [ -n "$P" ] && ls -l /proc/$P/fd | grep -E ' (/etc|/)$'
echo "## root inside, every capability"
x a1 'umount /proc && echo umounted proc; ls -A /proc | head -3; echo "proc: $(ls -A /proc | wc -l)"; umount /sys && ls -A /sys | wc -l; umount /dev/pts; umount /dev && ls -A /dev | wc -l
for p in /opt/gv/runsc /run/r/token /b /dev2/hard /etc/hostname /proc/1/environ /proc/self/root/run/r/token; do cat $p 2>&1; ls $p 2>&1; done
mkdir -p /run/r && ls -A /run/r; echo mine > /run/r/token; cat /run/r/token; ls -la /run /opt
mkdir /m; mount -t tmpfs t /m && echo tmpfs ok; mount --bind / /m && ls /m/run/r; mknod /tmp/sda b 259 1 && cat /tmp/sda | head -c 10'
cat /run/r/token
