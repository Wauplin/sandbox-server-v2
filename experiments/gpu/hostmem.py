# hostmem.py <pinned|wc|managed> <MB>: take host memory through CUDA in 256 MB steps, touch it, hold it.
import ctypes as C, sys, time
cu = C.CDLL("libcuda.so.1"); kind, mb = sys.argv[1], int(sys.argv[2])
def ck(r):
    if r: print(kind, "CUDA error", r, "after", got, "MB", flush=True); time.sleep(9); sys.exit(1)
got = 0; d = C.c_int(); ctx = C.c_void_p()
ck(cu.cuInit(0)); ck(cu.cuDeviceGet(C.byref(d), 0)); ck(cu.cuCtxCreate_v2(C.byref(ctx), 0, d))
while got < mb:
    p = C.c_void_p(); n = C.c_size_t(256 << 20)
    if kind == "managed": ck(cu.cuMemAllocManaged(C.byref(p), n, 1))
    else: ck(cu.cuMemHostAlloc(C.byref(p), n, 4 if kind == "wc" else 0))
    C.memset(p, 1, n.value); got += 256
print(kind, "holds", got, "MB", flush=True); time.sleep(9)
