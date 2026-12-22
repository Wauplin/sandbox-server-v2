nvidia-smi -L; head -1 /proc/driver/nvidia/version; nproc
devs=; for d in /dev/nvidiactl /dev/nvidia-uvm /dev/nvidia-uvm-tools /dev/nvidia[0-9]*; do devs="$devs${devs:+,}{\"path\":\"$d\",\"type\":\"c\",\"major\":$((0x$(stat -c %t $d))),\"minor\":$((0x$(stat -c %T $d))),\"fileMode\":438,\"uid\":0,\"gid\":0}"; done
R="$R --nvproxy"
