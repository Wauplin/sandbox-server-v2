# facts about the Job's memory; run by job.sh
for f in enabled defrag shmem_enabled; do echo "$f: $(cat /sys/kernel/mm/transparent_hugepage/$f)"; done
grep . /sys/kernel/mm/transparent_hugepage/hugepages-*/shmem_enabled /sys/kernel/mm/transparent_hugepage/hugepages-*/enabled | sed 's/.*hugepages-//'
grep -i huge /proc/meminfo; ulimit -l; cat /sys/fs/cgroup/memory.max
gcc -O1 -o /hostmem /hostmem.c && /hostmem
