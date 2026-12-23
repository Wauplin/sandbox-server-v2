# Run in a Job whose image is $REF: our rootfs of that image against the Job's own / (made by its container runtime).
exec 2>&1; echo START; cp /dev2/images/sbx-image /sbx-image; chmod +x /sbx-image; mkdir /cmp
R=$(/sbx-image -q -cache /cmp/c $REF); [ -d "$R" ] || { echo "no rootfs: $R"; exit 1; }
l(){ cd $1; find . \( -path ./proc -o -path ./sys -o -path ./dev -o -path ./cmp -o -path ./dev2 -o -path ./sbx-image -o -path ./run \) -prune -o \( -type d -printf '%p %m %U:%G %Ts\n' \) -o -printf '%p %m %U:%G %s %Ts %l %n\n' | sort > /cmp/$2.l
  find . \( -path ./proc -o -path ./sys -o -path ./dev -o -path ./cmp -o -path ./dev2 -o -path ./sbx-image -o -path ./run \) -prune -o -type f -print0 | sort -z | xargs -0 md5sum > /cmp/$2.s; }
l / job; l $R ours; wc -l < /cmp/job.l
# Files of ours have one link more, the layer's.
awk '{if (NF>=6 && $NF>1) $NF=$NF-1; print}' /cmp/ours.l > /cmp/o2; awk '{$1=$1; print}' /cmp/job.l > /cmp/j2
echo "## metadata (< Job, > ours)"; diff /cmp/j2 /cmp/o2 | grep '^[<>]' | head -20
echo "## content"; diff /cmp/job.s /cmp/ours.s | grep '^[<>]' | head
if command -v python3 >/dev/null; then for d in / $R/; do (cd $d; python3 -c "
import os,itertools
for r in ('usr','bin','sbin','opt','etc','home','root'):
  for d,_,f in os.walk(r):
    for n in f:
      try:
        x=os.listxattr(os.path.join(d,n),follow_symlinks=False)
      except OSError: continue
      for k in x:
        if k!='security.selinux': print(os.path.join(d,n),k,os.getxattr(os.path.join(d,n),k,follow_symlinks=False).hex())") | sort | md5sum; done; fi
