# The Go tests of internal/images as root in a Job (owners, setuid, capabilities apply there), then one pull compared
# between the registry and the shared cache, and parallel reads of the bucket mount.
exec 2>&1; echo START; cp /dev2/images/images.test /dev2/images/sbx-image / ; chmod +x /images.test /sbx-image
/images.test -test.v 2>&1 | grep -E '^(---|ok|FAIL|PASS)|got|want|test.go'
l(){ (cd $1/images/*/rootfs && find . \( -type d -printf '%p %m %U:%G %T@\n' \) -o -printf '%p %m %U:%G %s %T@ %l %n\n' | sort | md5sum; find . -type f -print0 | sort -z | xargs -0 md5sum | md5sum; getfattr -Rhd -m- . 2>/dev/null | md5sum); }
/sbx-image -cache /a python:3.12 | tail -1 | cut -c1-60; l /a
/sbx-image -cache /b -shared /dev2/images/shared-cpu-basic -shared-ro python:3.12 | grep -c 'shared cache'; l /b
cd /a/images/*/rootfs; stat -c '%A %u:%g %n' etc/shadow usr/bin/su usr/bin/passwd tmp var/mail usr/bin/chage
f=$(ls -S /dev2/images/shared-cpu-upgrade/layers/* | head -1); s=$(stat -c %s $f); n=6; c=$((s/n/4194304))
t=$(date +%s%N); for i in $(seq 0 $((n-1))); do dd if=$f of=/dev/null bs=4M skip=$((i*c)) count=$c 2>/dev/null & done; wait; echo "6 parallel readers: $((s/1000/(($(date +%s%N)-t)/1000000))) MB/s"
