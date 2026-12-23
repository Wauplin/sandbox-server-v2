// Invariants for huge-page-backed memory and mapped reads. hugestress <seconds> <processes>: prints OK or the first violation.
// Ranges of 2-10 MB: fresh memory is zero, partial MADV_DONTNEED and munmap give zero or a fault, the rest keeps its data,
// fork copies on write; small reads of a file that existed before the sandbox (argv[3]) always match a large read of it.
#define _GNU_SOURCE
#include <fcntl.h>
#include <setjmp.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>
#define DIE(...) do { printf(__VA_ARGS__); fflush(stdout); _exit(1); } while (0)
#define P 4096UL
#define H (2UL << 20)
static sigjmp_buf jb; static volatile int armed;
static void segv(int s) { if (!armed) DIE("unexpected fault\n"); siglongjmp(jb, 1); }
static int faults(volatile char *p) { armed = 1; if (sigsetjmp(jb, 1)) { armed = 0; return 1; } (void)*p; armed = 0; return 0; }
static void all(char *p, size_t n, long v, const char *w) { for (size_t i = 0; i < n; i += 8) if (*(long *)(p + i) != v) DIE("VIOLATION %s: %lx, not %lx, at %zu of %zu\n", w, *(long *)(p + i), v, i, n); }
static void fill(char *p, size_t n, long v) { for (size_t i = 0; i < n; i += 8) *(long *)(p + i) = v; }
static int work(int secs, int id, const char *file) {
  unsigned r = id * 7919 + 1; time_t end = time(0) + secs; long n = 0, v = 0x5a5a000000000000L + ((long)id << 32);
  int f = open(file, O_RDONLY); struct stat st; if (f < 0 || fstat(f, &st)) DIE("no file\n");
  char *whole = malloc(st.st_size), small[9000]; if (pread(f, whole, st.st_size, 0) != st.st_size) DIE("short read\n");
  for (; time(0) < end; n++) {
    size_t len = (1 + rand_r(&r) % 5) * H, a = rand_r(&r) % (len / P) * P, l = (1 + rand_r(&r) % ((len - a) / P)) * P; long x = v + n + 1;
    char *p = mmap(0, len, 3, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0); if (p == MAP_FAILED) DIE("mmap\n");
    all(p, len, 0, "fresh"); fill(p, len, x);
    if (madvise(p + a, l, MADV_DONTNEED)) DIE("madvise\n");
    all(p + a, l, 0, "after DONTNEED"); all(p, a, x, "before the hole"); all(p + a + l, len - a - l, x, "after the hole"); fill(p + a, l, x);
    int c = fork(); if (!c) { all(p, len, x, "child"); fill(p, len, ~x); all(p, len, ~x, "child after write"); _exit(0); }
    fill(p + a, l, x + 1); int s; waitpid(c, &s, 0); if (s) DIE("child failed\n");
    all(p + a, l, x + 1, "parent after fork"); all(p, a, x, "parent, untouched");
    munmap(p + a, l); if (!faults(p + a) || !faults(p + a + l - P)) DIE("VIOLATION: no fault after munmap\n");
    all(p, a, x, "kept"); munmap(p, len); if (!faults(p)) DIE("VIOLATION: no fault after munmap\n");
    for (int i = 0; i < 200; i++) { off_t o = (off_t)(rand_r(&r) % (st.st_size + 5000)); size_t w = 1 + rand_r(&r) % 9000; ssize_t want = o >= st.st_size ? 0 : (st.st_size - o < (off_t)w ? st.st_size - o : (off_t)w);
      ssize_t g = pread(f, small, w, o); if (g != want || memcmp(small, whole + o, g)) DIE("VIOLATION: read of %zu at %ld gave %zd\n", w, (long)o, g); }
  }
  return n > 0 ? 0 : 1;
}
int main(int c, char **v) {
  struct sigaction s = {.sa_handler = segv, .sa_flags = SA_NODEFER}; sigaction(SIGSEGV, &s, 0); sigaction(SIGBUS, &s, 0);
  int k = atoi(v[2]), bad = 0; for (int i = 0; i < k; i++) if (!fork()) _exit(work(atoi(v[1]), i, v[3]));
  for (int i = 0, t; i < k; i++) { wait(&t); bad |= t; } puts(bad ? "FAILED" : "OK"); return bad != 0;
}
