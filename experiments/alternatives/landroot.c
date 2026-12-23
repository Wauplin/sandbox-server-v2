// landroot [-s] <cmd>...: container root kept as root, but boxed by Landlock (ABI 6: file rules, signal and abstract-socket scope)
// and, with -s, a seccomp filter for what Landlock does not cover. Needs no privilege. Costs: no_new_privs (setuid binaries do not elevate).
// HIDE=/path:/path   directories under / that stay out of reach (default /secret:/dev2)
#define _GNU_SOURCE
#include <dirent.h>
#include <errno.h>
#include <fcntl.h>
#include <linux/audit.h>
#include <linux/filter.h>
#include <linux/seccomp.h>
#include <stddef.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/prctl.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <unistd.h>
struct attr { uint64_t fs, net, scoped; };
struct path { uint64_t allowed; int32_t fd; } __attribute__((packed));
#define FS_ALL ((1ULL << 16) - 1)                       /* ABI 5: 16 file rights */
#define FS_READ ((1 << 0) | (1 << 2) | (1 << 3))        /* execute, read file, read dir */
#define DIE(m) do { perror(m); exit(126); } while (0)
static void allow(int rs, const char *p, uint64_t a) {
  int fd = open(p, O_PATH | O_CLOEXEC); struct stat st; if (fd < 0) return;
  if (!fstat(fd, &st) && !S_ISDIR(st.st_mode)) a &= (1 << 0) | (1 << 1) | (1 << 2) | (1 << 14) | (1 << 15);
  struct path r = {a, fd}; if (syscall(SYS_landlock_add_rule, rs, 1, &r, 0)) DIE(p); close(fd);
}
int main(int c, char **v) {
  int sec = c > 1 && !strcmp(v[1], "-s"); v += 1 + sec;
  const char *hide = getenv("HIDE") ?: "/secret:/dev2";
  struct attr a = {FS_ALL, 0, 3}; int rs = syscall(SYS_landlock_create_ruleset, &a, sizeof a, 0); if (rs < 0) DIE("landlock");
  // Landlock is allow-only: give each top-level entry all rights, except /proc (read) and the hidden ones (nothing).
  DIR *d = opendir("/"); struct dirent *e; char p[600];
  while ((e = readdir(d))) {
    if (!strcmp(e->d_name, ".") || !strcmp(e->d_name, "..")) continue;
    snprintf(p, sizeof p, "/%s", e->d_name); const char *h = strstr(hide, p); size_t n = strlen(p);
    if (h && (h == hide || h[-1] == ':') && (h[n] == 0 || h[n] == ':')) continue;
    allow(rs, p, !strcmp(p, "/proc") || !strcmp(p, "/sys") ? FS_READ : FS_ALL);
  }
  if (prctl(PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)) DIE("nnp");
  if (syscall(SYS_landlock_restrict_self, rs, 0)) DIE("restrict");
  if (sec) {
#define NR(n, ...) BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, n, 0, 1), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | EPERM)
#define ARG0(n) /* deny n unless its first argument is 0 (self) */ BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, n, 0, 4), BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, args[0])), \
    BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, 0, 1, 0), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | EPERM), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW)
    struct sock_filter f[] = {
      BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, arch)), BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, AUDIT_ARCH_X86_64, 1, 0), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_KILL_PROCESS),
      BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, nr)),
      BPF_JUMP(BPF_JMP | BPF_JGE | BPF_K, 0x40000000, 0, 1), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | EPERM),
      // packet sockets: container root has CAP_NET_RAW and would sniff the server's traffic
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, SYS_socket, 0, 4), BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, args[0])),
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, 17 /* AF_PACKET */, 0, 1), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | EPERM), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW),
      // setpriority: only (PRIO_PROCESS, 0), which pam_limits needs
      BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, SYS_setpriority, 0, 6), BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, args[0])), BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, 0, 0, 3),
      BPF_STMT(BPF_LD | BPF_W | BPF_ABS, offsetof(struct seccomp_data, args[1])), BPF_JUMP(BPF_JMP | BPF_JEQ | BPF_K, 0, 0, 1), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW), BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ERRNO | EPERM),
      NR(SYS_ioprio_set), NR(SYS_mknod), NR(SYS_mknodat),
      ARG0(SYS_prlimit64), ARG0(SYS_sched_setscheduler), ARG0(SYS_sched_setparam), ARG0(SYS_sched_setattr), ARG0(SYS_sched_setaffinity),
      BPF_STMT(BPF_RET | BPF_K, SECCOMP_RET_ALLOW)};
    struct sock_fprog g = {sizeof f / sizeof *f, f};
    if (prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER, &g)) DIE("seccomp");
  }
  execvp(v[0], v); DIE(v[0]);
}
