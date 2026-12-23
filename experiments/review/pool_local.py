"""Pool accounting and the Harbor threads, with a fake Host."""
from common import *
import asyncio
import sbx.pool as P
alive = {}
class FakeHost:
    n = 0
    def __init__(self): FakeHost.n += 1; self.name = FakeHost.n; self.up = True
    @classmethod
    def launch(cls, **k): return cls()
    def create(self, image=None, **k):
        if not self.up: raise SandboxError("host is gone")
        class Box: host = self
        def kill():
            if not self.up: raise SandboxError("host is gone")
        b = Box(); b.kill = kill; return b
    def close(self): pass
P.Host = FakeHost
pool = Pool(per_host=2, max_hosts=3)
a, b, c = pool.create(), pool.create(), pool.create()
a.host.up = False  # this Job dies
for x in (a, b):
    try: x.kill()
    except SandboxError: pass
bad = 0
for i in range(20):
    try: pool.create()
    except SandboxError: bad += 1
say("pool after one of its hosts died", bad == 20, f"{bad} of 20 creates failed; hosts {FakeHost.n} of 3; a healthy host has a free place")

# harbor: every call goes through asyncio.to_thread, whose threads the waiting creates take
async def trial(pool):
    box = await asyncio.to_thread(pool.create)
    await asyncio.sleep(.2)
    await asyncio.to_thread(box.kill)
async def main():
    asyncio.get_running_loop().set_default_executor(ThreadPoolExecutor(8))  # what a 4-core machine has: min(32, cores + 4)
    pool = Pool(per_host=4, max_hosts=2)
    ts = [asyncio.create_task(trial(pool)) for _ in range(24)]
    done, pending = await asyncio.wait(ts, timeout=8)
    say("harbor with more trials than places", bool(pending), f"{len(done)} done, {len(pending)} stuck after 8 s")
    sys.stdout.flush(); os._exit(0)
asyncio.run(main())
