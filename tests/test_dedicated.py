from common import *

with Host.launch("ubuntu:24.04", **OPTS) as h:
    print(h.job_id, h.timings)
    s = timed("create", h.create)
    timed("exec", lambda: s.run("true"))
    out = lambda c, **k: (lambda r: r.stdout.strip() + (r.stderr[-300:] if r.exit_code else ""))(s.run(c, check=False, **k))
    check("root", out("id -u") == "0")
    r = timed("apt", lambda: s.run("apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq sudo openssh-server curl python3 >/dev/null", check=False, timeout=80))
    check("apt-get install", r.ok, r.stderr[-300:] + r.detail)
    check("useradd + su", out("useradd -m bob && su bob -c whoami") == "bob")
    check("sudo", out("echo 'bob ALL=(ALL) NOPASSWD:ALL' >/etc/sudoers.d/b; sudo -u bob sudo id -u") == "0")
    check("exec as user", out("whoami; echo $HOME", user="bob") == "bob\n/home/bob")
    check("chown", out("touch /x; chown bob /x; stat -c %U /x") == "bob")
    check("low port + sshd", out("mkdir -p /run/sshd /root/.ssh; ssh-keygen -qN '' -f /root/.ssh/id_ed25519 -t ed25519; cp /root/.ssh/id_ed25519.pub /root/.ssh/authorized_keys; /usr/sbin/sshd; ssh -o StrictHostKeyChecking=no localhost whoami 2>/dev/null") == "root")
    check("server hidden", out("ls -a / | grep -x .sbx; ls /.sbx /.sbx-dist/lead 2>/dev/null; env | grep SBX_; ps ax | grep -c '[s]bxd'") == "0")
    s.run("kill -9 -1; true", check=False)
    check("survives kill -9 -1", out("echo alive") == "alive")
    s.start("mkdir -p /w; cd /w; echo page > index.html; python3 -m http.server 8080")
    import urllib.request
    for _ in range(20):
        try:
            page = h.http.call("GET", f"{s._path}/ports/8080/index.html"); break
        except SandboxError as e:
            page = str(e); time.sleep(0.3)
    check("port access", page == b"page\n", page)
    a, b = timed("fork x2", lambda: s.fork(2))
    a.run("echo a > /only-a")
    check("forks are independent", b.run("test -e /only-a", check=False).exit_code == 1 and a.run("id bob", check=False).ok)
    check("fork network", b.run("curl -sI https://huggingface.co | head -1", check=False).stdout.startswith("HTTP"))
end()
