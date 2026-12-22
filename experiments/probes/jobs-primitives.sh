exec 2>&1
echo "## id"; id; uname -a; grep -E 'Cap|Seccomp|NoNew' /proc/self/status
echo "## cpu"; nproc; grep -m1 'model name' /proc/cpuinfo; grep -om1 -E 'vmx|svm' /proc/cpuinfo; ls -l /dev/kvm /dev/net/tun /dev/fuse /dev/userfaultfd /dev/nvidia* 
echo "## sysctl"; for f in kernel/yama/ptrace_scope user/max_user_namespaces kernel/unprivileged_userns_clone vm/unprivileged_userfaultfd vm/overcommit_memory net/ipv4/ip_unprivileged_port_start kernel/io_uring_disabled vm/max_map_count; do echo "$f=$(cat /proc/sys/$f 2>&1)"; done
echo "## mounts"; head -40 /proc/mounts; cat /proc/self/cgroup; ls -ld /sys/fs/cgroup; free -m; df -h / /dev/shm /tmp; cat /sys/kernel/security/lsm
python3 - <<'P'
import ctypes,os,struct
l=ctypes.CDLL(None,use_errno=True)
def t(n,f):
    r,w=os.pipe(); p=os.fork()
    if p==0:
        ctypes.set_errno(0)
        try: v=f(); m=f"ret={v} errno={os.strerror(ctypes.get_errno()) if v==-1 else 0}"
        except BaseException as e: m=repr(e)
        os.write(w,m.encode()); os._exit(0)
    os.close(w); print(n, os.read(r,500).decode()); os.waitpid(p,0)
for n,f in dict(user=0x10000000,mnt=0x20000,pid=0x20000000,net=0x40000000,uts=0x4000000,ipc=0x8000000,cgroup=0x2000000).items(): t("unshare "+n,lambda f=f:l.unshare(f))
t("mount tmpfs",lambda:l.mount(b"x",b"/mnt",b"tmpfs",0,None))
t("mount bind",lambda:l.mount(b"/tmp",b"/mnt",None,4096,None))
t("chroot",lambda:l.chroot(b"/tmp"))
def pt():
    c=os.fork()
    if c==0:
        l.ptrace(0,0,0,0); os.kill(os.getpid(),19); os._exit(0)
    _,s=os.waitpid(c,0); return f"stopped={os.WIFSTOPPED(s)}"
t("ptrace traceme",pt)
def pa():
    c=os.fork()
    if c==0:
        import time; time.sleep(2); os._exit(0)
    return l.ptrace(16,c,0,0)
t("ptrace attach child",pa)
t("ptrace sysemu", lambda: "see gvisor")
t("landlock abi",lambda:l.syscall(444,None,0,1))
def nl():
    l.prctl(38,1,0,0,0)
    ins=struct.pack("HBBI",6,0,0,0x7fff0000); b=ctypes.create_string_buffer(ins)
    class F(ctypes.Structure): _fields_=[("n",ctypes.c_ushort),("p",ctypes.c_void_p)]
    x=F(1,ctypes.cast(b,ctypes.c_void_p)); return l.syscall(317,1,8,ctypes.byref(x))
t("seccomp user_notif listener",nl)
t("seccomp nested filter ok",lambda:nl())
t("userfaultfd",lambda:l.syscall(323,0)); t("userfaultfd user-only",lambda:l.syscall(323,1))
t("io_uring_setup",lambda:l.syscall(425,1,ctypes.create_string_buffer(120)))
t("memfd",lambda:l.syscall(319,b"x",0)); t("bpf",lambda:l.syscall(321,0,None,0)); t("pidfd_open",lambda:l.syscall(434,os.getpid(),0))
t("keyctl",lambda:l.syscall(250,0,-3,0)); t("personality",lambda:l.personality(0xffffffff))
t("mknod null",lambda:l.mknod(b"/tmp/nn",0o20666,0x103)); t("setns",lambda:l.setns(os.open("/proc/self/ns/net",0),0)); t("mmap addr0",lambda:l.syscall(9,0,4096,3,0x32,-1,0)); t("modify_ldt",lambda:l.syscall(154,0,ctypes.create_string_buffer(8),8))
P
echo "## runsc"; cd /tmp
U=https://storage.googleapis.com/gvisor/releases/release/latest/x86_64
python3 -c "
import urllib.request as u,time;s=time.time();u.urlretrieve('$U/runsc','/tmp/runsc');print('dl',time.time()-s)"
chmod +x runsc; ./runsc --version; ls -l runsc
try(){ echo "--- $*"; s=$(date +%s%N); timeout 25 "$@" </dev/null 2>&1 | tail -12; echo "ms=$(( ($(date +%s%N)-s)/1000000 ))"; }
for p in systrap ptrace; do
try ./runsc --platform=$p --network=none do id
try ./runsc --rootless --platform=$p --network=none do id
try ./runsc --TESTONLY-unsafe-nonroot --rootless --platform=$p --network=none --ignore-cgroups do id
try ./runsc --TESTONLY-unsafe-nonroot --platform=$p --network=host --ignore-cgroups do sh -c 'id; dmesg | head -3'
done
