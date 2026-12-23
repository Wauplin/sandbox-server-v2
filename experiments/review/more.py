from common import *
with Host.launch("python:3.12-slim", **OPTS) as h:
    print(h.job_id)
    def fork_hosts():
        q = h.create(memory_mb=300); q.run("echo 1.1.1.1 fromsource >> /etc/hosts"); sn = q.snapshot(); a = sn.create(); q.run("echo 2.2.2.2 later >> /etc/hosts"); a.run("echo 3.3.3.3 fromfork >> /etc/hosts")
        so, fo = q.run("cat /etc/hosts").stdout, a.run("cat /etc/hosts").stdout
        say("source and fork share /etc/hosts on the Job", "later" in fo or "fromfork" in so, f"\n source: {so.split(chr(10))[2:]}\n fork: {fo.split(chr(10))[2:]}")
        q.kill()
        try: b = sn.create(); print("     create from a snapshot whose source is gone:", b.run("tail -2 /etc/hosts; echo alive").stdout.split("\n")); b.kill()
        except SandboxError as e: say("create from a snapshot whose source is gone", True, str(e)[:300])
        a.kill()
    def snapshots_by_box_token():
        q = h.create(memory_mb=900, disk_mb=100); q.start("python3 -c 'import os,time; b=os.urandom(600<<20); time.sleep(200)'"); time.sleep(4)
        t = Http(h.url, {"X-Sandbox-Token": q.info["token"]}); f = debug(h)["disk_free_mb"]
        for _ in range(4): t.call("POST", f"/v2/sandboxes/{q.id}/snapshot")
        q.kill(); d = debug(h); say("a sandbox token fills the Job's disk with snapshots that nothing removes", True, f"{f - d['disk_free_mb']} MB for 4 snapshots with disk_mb=100; {d['dirs']}")
    def fork_bomb():
        q, v = h.create(memory_mb=2000), h.create(); t = time.time(); v.run("true"); base = time.time() - t
        q.start(["python", "-c", "import os,time\nwhile True:\n  try: os.fork()\n  except OSError: time.sleep(.01)"]); lat = []
        for _ in range(12):
            t = time.time()
            try: v.run("true", timeout=30); lat.append(round(time.time() - t, 2))
            except BaseException as e: lat.append(str(e)[:100])
            time.sleep(1)
        d = debug(h); print("     neighbour exec", round(base, 2), "->", lat, brief(d), "job pids", d["pids"]); t = time.time(); q.kill(); time.sleep(1); print("     kill", round(time.time() - t, 1), "s", brief(debug(h)))
        say("neighbour survives", v.run("echo ok", check=False).stdout != "ok\n", v.refresh()["state"])
    def hostile_port():
        q = h.create(); q.start(["python", "-c", "import socket,threading\ns=socket.create_server(('0.0.0.0',8000))\ndef go(c):\n  c.recv(9999)\n  try:\n    c.sendall(b'HTTP/1.1 200 OK\\r\\n')\n    while 1: c.sendall(b'X-A: '+b'a'*60000+b'\\r\\n')\n  except OSError: pass\nwhile 1: threading.Thread(target=go,args=(s.accept()[0],)).start()"]); time.sleep(1.5); b = debug(h)["rss_mb"]
        def one(_):
            r = h.http.open("GET", f"{q._path}/ports/8000/", retry=False); r.read(); return r.status
        with ThreadPoolExecutor(16) as ex: st = list(ex.map(one, range(32)))
        d = debug(h); say("endless response headers of a sandbox's server", d["rss_mb"] - b > 500, f"status {set(st)}, daemon {b} -> {d['rss_mb']} MB"); q.kill()
    def silent_helper():
        """No client at all afterwards: a port request to a helper that never answers."""
        q = h.create(); q.files.write("/.sbx-guest/g2", "#!/bin/sh\nexec sleep 1000\n", mode="755"); q.run("mv /.sbx-guest/g2 /.sbx-guest/guest")
        h.http._timeout = 3
        def one(_):
            c = h.http._connect(); c.request("GET", f"{q._path}/files/stat?path=/x", headers=h.http._headers)
            try: c.getresponse()
            except OSError as e: return repr(e)
        with ThreadPoolExecutor(8) as ex: list(ex.map(one, range(8)))
        h.http._timeout = 60; time.sleep(3); d = debug(h); say("a silent helper holds requests for ever", d["conns"] > 4, brief(d)); q.kill(); time.sleep(2); print("     after kill", debug(h)["conns"])
    for f in (fork_hosts, snapshots_by_box_token, fork_bomb, hostile_port, silent_helper): step(f)
