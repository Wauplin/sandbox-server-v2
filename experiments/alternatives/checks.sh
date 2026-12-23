# What "really root" must do. Runs inside a sandbox (Debian/Ubuntu image); one line per check. NET=0 skips apt/sshd install.
exec 2>&1; export DEBIAN_FRONTEND=noninteractive LC_ALL=C PATH=/usr/sbin:/usr/bin:/sbin:/bin:$PATH
c(){ local n=$1; shift; local o; if o=$(timeout 100 sh -c "$*" 2>&1); then echo "ok   $n: $(echo "$o" | tail -1 | cut -c1-110)"; else echo "FAIL $n: $(echo "$o" | grep -v '^$' | tail -3 | tr '\n' ' ' | cut -c1-200)"; fi; }
c kernel 'uname -r'; c id id
c useradd 'useradd -m bob 2>&1; id bob'
c su 'test "$(su bob -c "id -un")" = bob'
c "su isolates" '! su bob -c "cat /etc/shadow"'
c chown 'touch /root/f && chown bob:bob /root/f && test "$(stat -c %U /root/f)" = bob'
c "chown persists for bob" 'mkdir -p /srv/d && chown bob /srv/d && su bob -c "touch /srv/d/x" && test "$(stat -c %U /srv/d/x)" = bob'
if [ "${NET:-1}" = 1 ]; then
  c "apt-get update" 'apt-get update -qq'
  c "apt-get install" 'apt-get install -y -qq sudo openssh-server openssh-client iputils-ping'
fi
c "sudo -u bob" 'test "$(sudo -u bob id -un)" = bob'
c "bob sudo root (setuid)" 'echo "bob ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/bob; test "$(su bob -c "sudo id -un")" = root'
c "sshd login" 'mkdir -p /run/sshd ~bob/.ssh; rm -f /tmp/k; ssh-keygen -q -t ed25519 -N "" -f /tmp/k; cp /tmp/k.pub ~bob/.ssh/authorized_keys; chown -R bob ~bob/.ssh; chmod 700 ~bob/.ssh; ssh-keygen -A >/dev/null; $(command -v sshd) -p 2222; sleep 1; test "$(ssh -p 2222 -i /tmp/k -o StrictHostKeyChecking=no bob@127.0.0.1 id -un)" = bob'
c "mount tmpfs" 'mkdir -p /mnt/t && mount -t tmpfs x /mnt/t'
c "unshare user+net" 'unshare -Urn true'
c "gdb-like ptrace" 'python3 -c "
import ctypes,os,time
l=ctypes.CDLL(None); p=os.fork()
if p==0: time.sleep(5); os._exit(0)
r=l.ptrace(16,p,0,0); os.kill(p,9); assert r==0"'
c "outside network" 'python3 -c "import socket;print(socket.create_connection((\"1.1.1.1\",443),5).getpeername())"'
