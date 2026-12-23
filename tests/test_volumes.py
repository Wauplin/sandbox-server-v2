"""A writable and a read-only volume, in sandboxes on the Job's image, on others, and in forks.

Creates a private bucket, and deletes it at the end.
"""
import secrets
from common import *
from sbx.api import ENDPOINT, Http, hf_token

hub = Http(ENDPOINT, {"Authorization": f"Bearer {hf_token()}"})
name = f"{hub.call('GET', '/api/whoami-v2')['name']}/sbx-test-{secrets.token_hex(4)}"
hub.call("POST", f"/api/buckets/{name}", body={"private": True})
source = {"type": "bucket", "source": name}
try:
    volumes = [{**source, "mountPath": "/data", "readOnly": False}, {**source, "mountPath": "/ro/data", "readOnly": True}]
    with Host.launch("python:3.12-slim", volumes=volumes, **OPTS) as h:
        a = h.create()
        a.run("echo one > /data/f; mkdir /data/d; echo two > /data/d/g")
        check("another sandbox sees a write", h.create().run("cat /data/f /data/d/g").stdout == "one\ntwo\n")
        p = h.create("python:3.12-alpine")
        check("a pooled image has the volume", p.run("cat /data/f; echo three >> /data/f", check=False).stdout == "one\n")
        check("and writes to it", a.run("cat /data/f").stdout == "one\nthree\n")
        r = a.run("ls /ro/data && echo x > /ro/data/h", check=False)
        check("a read-only volume stays so", not r.ok, r.stderr)
        n = h.create(volumes=False)
        check("volumes=False hides them", n.run("ls -A /data; ls -A /ro/data", check=False).stdout == "")
        n.run("mkdir -p /data; echo no > /data/hidden")
        check("and its writes stay in the sandbox", "hidden" not in a.run("ls /data").stdout)
        r = a.run("ln -s /../../.sbx-dist /data/l; ls /data/l/; ls /.sbx-dist /.sbx/r", check=False)
        check("no way to the Job's other mounts", r.stdout == "", r.stdout)
        a.run("rm /data/l; echo local > /own")
        f = a.fork()[0]
        r = f.run("cat /own; echo four >> /data/f; cat /data/f", check=False)
        check("a fork has the volume", r.stdout == "local\none\nthree\nfour\n", r)
        a.run("rm -r /data/d; mv /data/f /data/g; sync")
        time.sleep(15)  # the mount uploads in the background
    files = hub.call("GET", f"/api/buckets/{name}/tree")
    check("the bucket has the result", [x["path"] for x in files] == ["g"], files)
finally:
    hub.call("DELETE", f"/api/buckets/{name}")
end()
