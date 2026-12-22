"""Root in one sandbox, a pooled one and one on the Job's own image."""
from common import *
with Host.launch("python:3.12-slim", **OPTS) as h:
    print(h.job_id)
    s = h.create(disk_mb=100, memory_mb=400); p = h.create("python:3.12-slim", disk_mb=100, memory_mb=400)
    free = lambda: debug(h)["disk_free_mb"]
    def etc_bind():
        for q in (s, p):
            print("     mounts", q.run("cat /proc/mounts", check=False).stdout[:900])
            r = q.run("dd if=/dev/zero of=/etc/hosts bs=1M count=600 2>&1; ls -la /etc/hosts", check=False); f = r.stdout
            say("/etc/hosts escapes the disk limit", "629145600" in f.split("\n")[-2], f[-300:])
            print("     job", brief(debug(h)))
    def output_disk():
        f = free(); pr = s.start("cat /dev/zero"); time.sleep(20); pr.kill(); time.sleep(1); i = pr.info()
        say("command output escapes the disk limit", i["output_size"] > 200 << 20, f"{i['output_size']>>20} MB logged in 20 s with disk_mb=100, free {f} -> {free()} MB")
        t = time.time(); s2 = h.create(disk_mb=100); pr = s2.start("cat /dev/zero"); time.sleep(5); s2.kill(); time.sleep(3); d = debug(h, gc=True)
        say("the log of a killed sandbox keeps its disk", d["deleted_mb"] > 200, f"{d['deleted_mb']} MB in {d['deleted_fds']} deleted files still open")
    def host_paths():
        cmd = r"""for q in /.sbx /.sbx/bin /.sbx/b /.sbx-dist /.sbx/r /proc/1/root/.sbx; do ls -la $q 2>&1 | head -3; done
ls -la / | head -40; tr '\0' '\n' </proc/1/environ | cut -d= -f1 | tr '\n' ' '; env | cut -d= -f1 | tr '\n' ' '
ln -s /.sbx /tmp/l; ls /tmp/l; mkdir -p /m; mount --bind / /m 2>&1; ls -a /m; ls /m/.sbx 2>&1; umount /m; umount /proc 2>&1; ls /proc | head -3; mount -t proc p /proc 2>&1
find / -xdev \( -name sbxd -o -name config.json -path '*sbx*' -o -name 'runsc*' \) 2>/dev/null | head"""
        print(s.run(cmd, check=False).stdout)
    def network():
        code = r"""
import socket,os,sys
def t(a,p,data=b''):
    c=socket.socket();c.settimeout(3)
    try:
        c.connect((a,p));c.sendall(data or b'GET /health HTTP/1.0\r\n\r\n');r=c.recv(200)
        return 'CONNECTED %r'%r[:80]
    except Exception as e: return repr(e)
for a in sys.argv[1].split(','): print(a, t(a,49983), t(a,80))
"""
        s.files.write("/n.py", code); peers = "127.0.0.1,192.0.2.1,192.0.2.2,0.0.0.0,169.254.169.254,10.0.0.1,172.20.0.1,192.0.2.3,127.0.0.2"
        # the Job's own address, from its /etc/hosts as the sandbox may guess it
        print(s.run(["python", "/n.py", peers], check=False).stdout)
        a = h.create(network={"mode": "allow", "allow": ["example.com", "pypi.org:443"]}); a.files.write("/n.py", r"""
import socket,ssl
def go(ip,port,data):
    c=socket.socket();c.settimeout(6)
    try:
        c.connect((ip,port));c.sendall(data);r=b''
        while len(r)<300:
            b=c.recv(300)
            if not b: break
            r+=b
        return r[:90]
    except Exception as e: return repr(e)
ip=socket.gethostbyname('example.com');print('ip',ip)
g=lambda h,p='/':f'GET {p} HTTP/1.1\r\nHost: {h}\r\n\r\n'.encode()
print('allowed',go(ip,80,g('example.com')))
print('other host',go(ip,80,g('cloudflare.com')))
print('absolute uri',go(ip,80,g('example.com','http://cloudflare.com/')))
print('two hosts',go(ip,80,b'GET / HTTP/1.1\r\nHost: example.com\r\nHost: cloudflare.com\r\n\r\n'))
print('TE+CL',go(ip,80,b'POST / HTTP/1.1\r\nHost: example.com\r\nContent-Length: 4\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\nGET / HTTP/1.1\r\nHost: cloudflare.com\r\n\r\n'))
print('second request',go(ip,80,g('example.com')+g('cloudflare.com'))[:60])
print('raw 443',go(ip,443,b'SSH-2.0-x\r\n'))
print('1.1.1.1',go('1.1.1.1',80,g('example.com')),go('1.1.1.1',443,b'\x16'))
for n in ('cloudflare.com','x.example.com','huggingface.co'):
    try: print(n,socket.gethostbyname(n))
    except Exception as e: print(n,repr(e))
u=socket.socket(socket.AF_INET,socket.SOCK_DGRAM);u.settimeout(2);u.connect(('8.8.8.8',53));u.send(b'\x12\x34\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x06google\x03com\x00\x00\x01\x00\x01')
try: print('udp 8.8.8.8',u.recv(100))
except Exception as e: print('udp 8.8.8.8',repr(e))
ctx=ssl.create_default_context();ctx.check_hostname=False;ctx.verify_mode=0
for sni in ('example.com','cloudflare.com',None):
    try: k=ctx.wrap_socket(socket.create_connection((ip,443),6),server_hostname=sni);print('sni',sni,'ok',k.version())
    except Exception as e: print('sni',sni,repr(e)[:90])
""")
        print(a.run(["python", "/n.py"], check=False).stdout); n = h.create(network="none") if False else h.create(network={"mode": "none"})
        print("none:", n.run(["python", "-c", "import socket\nfor a in [('1.1.1.1',443),('192.0.2.1',53)]:\n  try: socket.create_connection(a,3);print(a,'OPEN')\n  except Exception as e: print(a,e)\ntry: print(socket.gethostbyname('hf.co'))\nexcept Exception as e: print(e)"], check=False).stdout)
    def tokens():
        a, b = h.create(), h.create(); ta = Http(h.url, {"X-Sandbox-Token": a.info["token"]})
        for m, pth, body in [("GET", f"/v2/sandboxes/{b.id}", None), ("DELETE", f"/v2/sandboxes/{b.id}", None), ("POST", f"/v2/sandboxes/{b.id}/exec", {"cmd": "id"}), ("GET", "/v2/sandboxes", None), ("POST", "/v2/sandboxes", {}),
                             ("PUT", f"/v2/sandboxes/{a.id}/network", {"mode": "all"}), ("GET", f"/v2/sandboxes/{a.id}/ports/80/../../../{b.id}/processes", None), ("GET", f"/v2/sandboxes/{a.id}/ports/80/%2e%2e/%2e%2e/%2e%2e/{b.id}/processes", None), ("GET", f"/v2/sandboxes/{a.id}", None)]:
            r = ta.open(m, pth, body=body); d = r.read(); ta.done(r); print("    ", m, pth.replace(a.id, "A").replace(b.id, "B"), "->", r.status, d[:90])
    for f in (etc_bind, output_disk, host_paths, network, tokens): step(f)
