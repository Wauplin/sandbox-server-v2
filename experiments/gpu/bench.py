import os, time, sys
t0 = time.time(); import torch
r = {"import_s": time.time() - t0}
t = time.time(); d = torch.zeros(1, device="cuda"); torch.cuda.synchronize(); r["cuda_init_s"] = time.time() - t
def rate(f, n):
    for _ in range(3): f()
    torch.cuda.synchronize(); t = time.time()
    for _ in range(n): f()
    torch.cuda.synchronize(); return (time.time() - t) / n
a = torch.randn(8192, 8192, device="cuda"); b = torch.randn(8192, 8192, device="cuda")
s = rate(lambda: a @ b, 10); r["matmul_8k_ms"] = s * 1e3; r["TFLOPS"] = 2 * 8192**3 / s / 1e12
c = torch.randn(64, 64, device="cuda"); r["small_matmul_us"] = rate(lambda: c @ c, 20000) * 1e6
h = torch.empty(256 << 20, dtype=torch.uint8); hp = h.pin_memory()
r["pageable_to_gpu_GBps"] = 0.268 / rate(lambda: h.to("cuda"), 10); r["pinned_to_gpu_GBps"] = 0.268 / rate(lambda: hp.to("cuda"), 10)
def alloc(): x = torch.empty(64 << 20, dtype=torch.uint8, device="cuda"); del x; torch.cuda.empty_cache()
r["alloc_free_64MB_us"] = rate(alloc, 200) * 1e6
r["sync_us"] = rate(lambda: c.sum().item(), 3000) * 1e6
m = torch.nn.Sequential(torch.nn.Conv2d(3, 64, 3, padding=1), torch.nn.ReLU(), torch.nn.Conv2d(64, 64, 3, padding=1), torch.nn.AdaptiveAvgPool2d(1), torch.nn.Flatten(), torch.nn.Linear(64, 10)).cuda()
o = torch.optim.SGD(m.parameters(), 0.01); x = torch.randn(32, 3, 128, 128, device="cuda"); y = torch.zeros(32, dtype=torch.long, device="cuda")
def step(): o.zero_grad(); torch.nn.functional.cross_entropy(m(x), y).backward(); o.step()
r["train_step_ms"] = rate(step, 50) * 1e3
print(torch.cuda.get_device_name(0), "check", bool(torch.allclose((a[:64] @ b).cpu(), a[:64].cpu() @ b.cpu(), atol=1e-1)))
print(sys.argv[1], " ".join(f"{k}={v:.4g}" for k, v in r.items()), flush=True)
