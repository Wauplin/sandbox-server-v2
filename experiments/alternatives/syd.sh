exec 2>&1; echo https://dl-cdn.alpinelinux.org/alpine/edge/testing >> /etc/apk/repositories; apk update -q; apk search -q syd | head; apk add -q sydbox || apk add -q syd; which syd; syd --version | head -5
t(){ echo "--- $*"; s=$(date +%s%N); timeout 30 "$@" 2>&1 </dev/null | tail -8; echo "$(( ($(date +%s%N)-s)/1000000 ))ms"; }
C='id; adduser -D bob; su bob -c id; touch /tmp/f; chown bob /tmp/f; ls -l /tmp/f; kill -0 1 && echo can-signal-pid1; wget -T 3 -qO- http://1.1.1.1 | head -c 50'
t syd -poff sh -c "$C"
t syd -poff -m 'sandbox/all:off' sh -c "$C"
t syd -poff -m 'sandbox/all:off' -m 'trace/allow_unsafe_setuid:1' -m 'trace/allow_unsafe_caps:1' sh -c "$C"
t syd -pcontainer sh -c "$C"
