"""Run a UML command with vec0 on a socketpair whose other end is a process we control (here QEMU's slirp as a stand-in for our gateway)."""
import os, socket, subprocess, sys
a, b = socket.socketpair(socket.AF_UNIX, socket.SOCK_DGRAM)
for s in (a, b): s.setsockopt(socket.SOL_SOCKET, socket.SO_SNDBUF, 4 << 20); os.set_inheritable(s.fileno(), True)
q = subprocess.Popen(["qemu-system-x86_64", "-M", "none", "-nographic", "-monitor", "none", "-serial", "none", "-netdev", "user,id=u", "-netdev", "hubport,id=h1,hubid=0,netdev=u",
    "-netdev", f"dgram,id=d,local.type=fd,local.str={b.fileno()}", "-netdev", "hubport,id=h2,hubid=0,netdev=d"], pass_fds=[b.fileno()], stdin=subprocess.DEVNULL)
b.close()
try: sys.exit(subprocess.run([sys.argv[1], f"vec0:transport=fd,fd={a.fileno()},depth=128", *sys.argv[2:]], pass_fds=[a.fileno()]).returncode)
finally: q.kill()
