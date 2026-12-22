# Does a sandbox still behave like a machine with root? Packages are downloaded outside (no network inside).
(apt-get update && apt-get install -y --download-only openssh-server sudo) >/tmp/apt.log 2>&1 || tail -3 /tmp/apt.log
mkdir -p /vol; echo fromhost > /vol/f; echo "nameserver 1.2.3.4" > /tmp/resolv
EXTRA="--nested-show=/etc/hosts"
start c1 ',{"destination":"/data/deep","type":"bind","source":"/vol","options":["rw"]},{"destination":"/etc/resolv.conf","type":"bind","source":"/tmp/resolv","options":["ro"]}'
cat > /tmp/in.sh <<'IN'
c(){ if o=$(sh -c "$2" 2>&1); then echo "ok   $1"; else echo "FAIL $1: $(echo "$o" | tail -3)"; fi; }
c apt-install 'DEBIAN_FRONTEND=noninteractive apt-get install -y --no-download openssh-server sudo'
c useradd 'useradd -m -s /bin/bash bob && echo "bob ALL=(ALL) NOPASSWD:ALL" > /etc/sudoers.d/bob'
c su 'test "$(su bob -c id\ -un)" = bob'
c sudo 'test "$(sudo -u bob sudo id -u)" = 0'
c chown 'touch /tmp/a && chown bob:bob /tmp/a && test $(stat -c %U /tmp/a) = bob'
c private 'touch /tmp/p && chmod 600 /tmp/p && ! su bob -c "cat /tmp/p"'
c sshd 'mkdir -p /run/sshd /root/.ssh && ssh-keygen -q -t ed25519 -N "" -f /root/.ssh/id_ed25519 && cp /root/.ssh/id_ed25519.pub /root/.ssh/authorized_keys && /usr/sbin/sshd && ssh -o StrictHostKeyChecking=no root@127.0.0.1 id'
c vol-read 'grep fromhost /data/deep/f'
c vol-write 'echo in > /data/deep/g && mkdir /data/deep/d && ln -s ../f /data/deep/d/l && touch -h -d 2001-01-01 /data/deep/d/l && ln /data/deep/d/l /data/deep/d/l2 && mv /data/deep/g /data/deep/d/h && chown -R bob /data/deep/d'
c resolv 'grep 1.2.3.4 /etc/resolv.conf'
c hosts 'grep localhost /etc/hosts'
c rm-host-file 'rm /usr/bin/perl && ! test -e /usr/bin/perl'
IN
$R exec c1 sh -c "$(cat /tmp/in.sh)"
echo "## host after"; ls -la --time-style=+%F /vol /vol/d; ls -la /usr/bin/perl; getent passwd bob; ls /usr/sbin/sshd
