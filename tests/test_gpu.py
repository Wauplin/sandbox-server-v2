from common import *

BENCH = "import torch,time; x=torch.randn(4096,4096,device='cuda'); [x@x for _ in range(5)]; torch.cuda.synchronize(); t=time.time(); [x@x for _ in range(50)]; torch.cuda.synchronize(); print(torch.cuda.get_device_name(), round(50*2*4096**3/(time.time()-t)/1e12,1),'TFLOPS')"
with Host.launch("debian:12-slim", flavor="t4-small", **OPTS) as h:
    print(h.job_id, h.timings)
    s = h.create()
    r = s.run("nvidia-smi -L", check=False)
    check("nvidia-smi, Job image", "GPU 0" in r.stdout, r.stdout + r.stderr[-300:])
    t = timed("create pytorch image", lambda: h.create("pytorch/pytorch:2.4.1-cuda12.4-cudnn9-runtime"))
    r = t.run(["python", "-c", BENCH], check=False)
    check("CUDA in a pulled image", "TFLOPS" in r.stdout, r.stdout + r.stderr[-500:])
    c = h.create(gpu=False)
    check("gpu=False hides it", not c.run("ls /dev/nvidia0", check=False).ok)
end()
