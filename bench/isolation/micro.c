// Syscall-level loops for suite.py. micro <test> <n> [dir]: prints the elapsed nanoseconds of n operations.
#define _GNU_SOURCE
#include <fcntl.h>
#include <linux/futex.h>
#include <spawn.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/syscall.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>
static long now(void) { struct timespec t; clock_gettime(CLOCK_MONOTONIC, &t); return t.tv_sec * 1000000000L + t.tv_nsec; }
#define CHK(x) do { if ((long)(x) < 0) { perror(#x); exit(1); } } while (0)
extern char **environ;
int main(int c, char **v) {
  const char *t = v[1]; long n = atol(v[2]), s; char b[65536], p[512];
  if (c > 3) CHK(chdir(v[3]));
  s = now();
  if (!strcmp(t, "getppid")) for (long i = 0; i < n; i++) syscall(SYS_getppid);
  else if (!strcmp(t, "read1")) { int f = open("/dev/zero", O_RDONLY); CHK(f); s = now(); for (long i = 0; i < n; i++) CHK(read(f, b, 1)); }
  else if (!strcmp(t, "pread4k")) {  // page-cached regular file
    int f = open("pread.bin", O_RDWR | O_CREAT, 0600); CHK(f); memset(b, 1, sizeof b);
    for (int i = 0; i < 256; i++) CHK(write(f, b, sizeof b));
    s = now(); for (long i = 0; i < n; i++) CHK(pread(f, b, 4096, (i * 7919 % 4096) * 4096L)); }
  else if (!strcmp(t, "openclose")) for (long i = 0; i < n; i++) { int f = open("/etc/passwd", O_RDONLY); CHK(f); close(f); }
  else if (!strcmp(t, "statmany")) { struct stat st; for (long i = 0; i < n; i++) CHK(stat("/usr/bin/env", &st)); }
  else if (!strcmp(t, "pipe")) {  // round trips between two processes: context switches
    int x[2], y[2]; CHK(pipe(x)); CHK(pipe(y)); pid_t q = fork(); CHK(q);
    if (!q) { for (long i = 0; i < n; i++) if (read(x[0], b, 1) != 1 || write(y[1], b, 1) != 1) _exit(1); _exit(0); }
    s = now(); for (long i = 0; i < n; i++) { CHK(write(x[1], b, 1)); CHK(read(y[0], b, 1)); } long e = now() - s; waitpid(q, 0, 0); printf("%ld\n", e); return 0; }
  else if (!strcmp(t, "fault")) for (long i = 0; i < n; i += 16384) {  // n pages, 64 MB at a time
      char *m = mmap(0, 16384 * 4096L, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0); if (m == MAP_FAILED) { perror("mmap"); return 1; }
      madvise(m, 16384 * 4096L, MADV_NOHUGEPAGE);
      for (long k = 0; k < 16384; k++) m[k * 4096L] = 1; munmap(m, 16384 * 4096L); }
  else if (!strcmp(t, "fork")) for (long i = 0; i < n; i++) { pid_t q = fork(); CHK(q); if (!q) _exit(0); waitpid(q, 0, 0); }
  else if (!strcmp(t, "exec")) for (long i = 0; i < n; i++) { pid_t q; char *a[] = {"/bin/true", 0}; if (posix_spawn(&q, a[0], 0, 0, a, environ)) return 1; waitpid(q, 0, 0); }
  else if (!strcmp(t, "create")) for (long i = 0; i < n; i++) { snprintf(p, sizeof p, "d%ld/f%ld", i % 32, i); if (i < 32) { char d[32]; snprintf(d, 32, "d%ld", i); mkdir(d, 0755); } int f = open(p, O_WRONLY | O_CREAT, 0644); CHK(f); CHK(write(f, b, 4096)); close(f); }
  else if (!strcmp(t, "stat")) for (long i = 0; i < n; i++) { struct stat st; snprintf(p, sizeof p, "d%ld/f%ld", i % 32, i); CHK(stat(p, &st)); }
  else if (!strcmp(t, "readf")) for (long i = 0; i < n; i++) { snprintf(p, sizeof p, "d%ld/f%ld", i % 32, i); int f = open(p, O_RDONLY); CHK(f); CHK(read(f, b, sizeof b)); close(f); }
  else if (!strcmp(t, "unlink")) for (long i = 0; i < n; i++) { snprintf(p, sizeof p, "d%ld/f%ld", i % 32, i); CHK(unlink(p)); }
  else return 2;
  printf("%ld\n", now() - s); return 0;
}
