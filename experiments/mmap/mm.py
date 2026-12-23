import mmap,time,sys,os
def b(name,f,n):
    best=1e9
    for _ in range(3):
        t=time.perf_counter()
        for _ in range(n): f()
        best=min(best,(time.perf_counter()-t)/n*1e6)
    print(f"{name} {best:.1f}us",end='  ',flush=True)
def m(sz,touch):
    def f():
        x=mmap.mmap(-1,sz,flags=mmap.MAP_PRIVATE|mmap.MAP_ANONYMOUS)
        for i in range(0,touch,4096): x[i]=1
        x.close()
    return f
b("mmap+munmap",m(16384,0),3000); b("16K touch1",m(16384,4096),3000); b("16K touch4",m(16384,16384),3000); b("256K touch64",m(262144,262144),500)
b("getppid",os.getppid,20000); b("gettime",time.time,20000)
big=mmap.mmap(-1,64<<20,flags=mmap.MAP_PRIVATE|mmap.MAP_ANONYMOUS); t=time.perf_counter()
for i in range(0,64<<20,4096): big[i]=1
print("64M first touch per page %.2fus"%((time.perf_counter()-t)/16384*1e6))
