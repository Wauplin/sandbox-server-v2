# Pooled rootfs, a writable Hub volume (FUSE, mounted by the platform), parallel start, checkpoint/restore.
mkdir -p /images/u; cp -a /bin /etc /lib /lib64 /sbin /usr /var /root /tmp /images/u/ 2>/dev/null; mkdir -p /images/u/{proc,sys,dev,run}; ln -s /run/r /images/u/escape
echo host > /etc/marker; rm -f /images/u/etc/marker; ls -ld /rw /rw/hard; D=/rw/hard/voltest; mkdir -p $D
ROOTFS=/images/u
t start p1 ",{\"destination\":\"/vol\",\"type\":\"bind\",\"source\":\"$D\",\"options\":[\"rw\"]}"
x p1 'cat /etc/marker; ls /escape; ls /images; echo hello-$$ > /vol/f; cat /vol/f; mkdir -p /vol/d && echo x > /vol/d/y && ls -la /vol; ls /vol/../; head -c 20000000 /dev/zero > /vol/big && sha1sum /vol/big; rm /vol/big; df -h / /vol'
ls -laR $D
echo "## parallel"; s=$(ms); for i in $(seq 20); do start q$i >/dev/null & done; wait; echo "20 pooled sandboxes in $(( $(ms)-s )) ms; uids: $(ps -eo uid,args | grep -E 'runsc-(gofer|sandbox)' | grep -v grep | awk '{print $1}' | sort | uniq -c | awk '$1>1' | wc -l) shared"
echo "## checkpoint"; x p1 'echo state > /state'; $R delete -force p1; start k1; x k1 'echo state > /state; (sleep 5000 &)'; t $R checkpoint -image-path /tmp/ck k1
for i in 1 2 3; do t $R restore -detach -bundle /b/k1 -image-path /tmp/ck f$i </dev/null; done; x f2 'cat /state; ps aux | wc -l'
ps -eo uid,args | grep 'runsc-sandbox' | grep -v grep | tail -3 | cut -c1-40
