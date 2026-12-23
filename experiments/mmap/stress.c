// Invariants of mmap, munmap and fork. stress <seconds> <threads> <processes>: prints OK or the first violation.
// - fresh anonymous memory reads as zero (pages carry a pattern when freed, so a recycled page that was not zeroed shows);
// - after munmap returned, every thread faults on the range, and never sees the data of a later mapping;
// - after fork, parent and child each see only their own writes.
#define _GNU_SOURCE
#include <pthread.h>
#include <setjmp.h>
#include <signal.h>
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/wait.h>
#include <time.h>
#include <unistd.h>
#define DIE(...) do { char m_[200]; int n_ = snprintf(m_, 200, __VA_ARGS__); if (write(1, m_, n_)) {} _exit(1); } while (0)
static __thread sigjmp_buf jb; static __thread volatile int armed;
static double end; static int nthreads;
static double now(void) { struct timespec t; clock_gettime(CLOCK_MONOTONIC, &t); return t.tv_sec + t.tv_nsec / 1e9; }
static void segv(int s, siginfo_t *i, void *c) { if (!armed) DIE("unexpected fault at %p\n", i->si_addr); siglongjmp(jb, 1); }
static int faults(volatile char *p, int wr) { armed = 1; if (sigsetjmp(jb, 1)) { armed = 0; return 1; } if (wr) *p = 7; else (void)*p; armed = 0; return 0; }
static char *map(size_t n) { char *p = mmap(0, n, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS, -1, 0); if (p == MAP_FAILED) DIE("mmap failed\n"); return p; }
static void zero(char *p, size_t n, const char *w) { for (size_t i = 0; i < n; i += 8) if (*(long *)(p + i)) DIE("VIOLATION %s: %lx at offset %zu of %zu\n", w, *(long *)(p + i), i, n); }

// One thread maps and unmaps a range at a fixed place; the others watch it. gen % 4: 0 mapped, 2 unmapped, odd in between.
static char *shared; static atomic_long gen, seen_ok, seen_fault, loops;
static void *watcher(void *a) {
  while (now() < end) {
    long g = atomic_load(&gen); if (g & 1) continue;
    int f = faults(shared + 4096 * ((g >> 2) % 4), (g >> 4) & 1);
    if (atomic_load(&gen) != g) continue;  // changed meanwhile: says nothing
    if (g % 4 == 2 && !f) DIE("VIOLATION: access after munmap did not fault\n");
    if (g % 4 == 0 && f) DIE("VIOLATION: fault in a mapped range\n");
    atomic_fetch_add(f ? &seen_fault : &seen_ok, 1); }
  return 0; }
static void *flipper(void *a) {
  while (now() < end) {
    memset(shared, 0xAA, 16384); atomic_fetch_add(&gen, 1);
    if (munmap(shared, 16384)) DIE("munmap\n");
    char *o = 0;
    if (loops % 2) { o = map(16384); if (o == shared) { munmap(o, 16384); o = 0; } else zero(o, 16384, "after munmap"); }  // often gets the freed pages
    atomic_fetch_add(&gen, 1);  // the watchers must fault from here on
    for (volatile int i = 0; i < (loops % 4 ? 1000 : 500000); i++);
    atomic_fetch_add(&gen, 1);
    if (mmap(shared, 16384, PROT_READ | PROT_WRITE, MAP_PRIVATE | MAP_ANONYMOUS | MAP_FIXED, -1, 0) != shared) DIE("mmap fixed\n");
    for (int i = 0; i < 16384; i += 8) if (*(long *)(shared + i) & ~7L) DIE("VIOLATION remapped: %lx\n", *(long *)(shared + i));  // a late watcher may write 7
    if (o) { zero(o, 16384, "written through an unmapped range"); munmap(o, 16384); }
    atomic_fetch_add(&gen, 1); atomic_fetch_add(&loops, 1);
    for (volatile int i = 0; i < (int)(gen % 30000); i++); }
  return 0; }
static void *churn(void *a) {
  unsigned r = (unsigned)(long)a * 7919 + getpid(); char *keep[16] = {0}; size_t len[16];
  while (now() < end) {
    int k = rand_r(&r) % 16;
    if (keep[k]) { char *p = keep[k]; size_t n = len[k];
      for (size_t i = 0; i < n; i += 4096) if (*(long *)(p + i) != (long)(p + i) && *(long *)(p + i)) DIE("VIOLATION: page changed under us: %lx\n", *(long *)(p + i));
      size_t cut = rand_r(&r) % 3 == 0 && n > 4096 ? n / 8192 * 4096 : 0;  // sometimes in two parts, or by mprotect first
      if (rand_r(&r) % 5 == 0) mprotect(p, n, PROT_NONE);
      if (cut) munmap(p + cut, n - cut), n = cut;
      if (munmap(p, n)) DIE("munmap\n"); }
    static const int S[] = {1, 1, 2, 4, 4, 4, 8, 16, 17, 64, 200, 600};
    size_t n = 4096L * S[rand_r(&r) % 12]; char *p = map(n); zero(p, n, "fresh mapping not zero");
    if (rand_r(&r) % 3) for (size_t i = 0; i < n; i += 4096) { memset(p + i, 0x5A, 4096); *(long *)(p + i) = (long)(p + i); }
    keep[k] = p; len[k] = n; }
  for (int k = 0; k < 16; k++) if (keep[k]) munmap(keep[k], len[k]);
  return 0; }
static void cow(void) {
  int n = 0; char *p = map(65536), *q = map(16384);
  for (; now() < end; n++) {
    memset(p, 1 + n % 100, 65536); memset(q, 9, 16384);
    int z[2]; if (pipe(z)) DIE("pipe\n");
    pid_t c = fork(); if (c < 0) DIE("fork\n");
    if (!c) { char b; close(z[1]); if (read(z[0], &b, 1) < 0) _exit(1);  // the parent wrote and unmapped meanwhile
      for (int i = 0; i < 65536; i += 512) if (p[i] != 1 + n % 100) DIE("VIOLATION: child sees a write of the parent\n");
      for (int i = 0; i < 16384; i += 512) if (q[i] != 9) DIE("VIOLATION: child lost memory that the parent unmapped\n");
      memset(p, 120, 65536); munmap(q, 16384); if (!faults(q, 0)) DIE("VIOLATION: no fault in child\n");
      char *f = map(16384); zero(f, 16384, "child"); memset(f, 121, 16384); _exit(0); }
    close(z[0]); memset(p, 110, 32768); munmap(q, 16384);
    char *f = map(16384); zero(f, 16384, "parent"); memset(f, 111, 16384); close(z[1]);
    int st; waitpid(c, &st, 0); if (st) DIE("child failed: %x\n", st);
    for (int i = 0; i < 65536; i += 512) if (p[i] != (i < 32768 ? 110 : 1 + n % 100)) DIE("VIOLATION: parent sees a write of the child\n");
    munmap(f, 16384); q = map(16384); zero(q, 16384, "parent 2"); }
  printf("cow: %d forks\n", n); }
int main(int c, char **v) {
  setvbuf(stdout, 0, _IONBF, 0);
  end = now() + atof(v[1]); nthreads = atoi(v[2]); int procs = atoi(v[3]);
  struct sigaction s = {.sa_sigaction = segv, .sa_flags = SA_SIGINFO | SA_NODEFER}; sigaction(SIGSEGV, &s, 0); sigaction(SIGBUS, &s, 0);
  for (int i = 0; i < 3 * procs; i++) if (!fork()) {
    if (i % 3 == 0) { cow(); exit(0); }
    pthread_t t[64]; int n = 0;
    if (i % 3 == 1) { for (; n < nthreads; n++) pthread_create(&t[n], 0, churn, (void *)(long)(n + 1)); }
    else { shared = map(16384); pthread_create(&t[n++], 0, flipper, 0); for (; n < nthreads; n++) pthread_create(&t[n], 0, watcher, 0); }
    while (n) pthread_join(t[--n], 0);
    if (i % 3 == 2) printf("watch: %ld unmaps, %ld faults and %ld accesses as expected\n", loops, seen_fault, seen_ok);
    exit(0); }
  int bad = 0, st; while (wait(&st) > 0) bad |= st;
  puts(bad ? "FAILED" : "OK"); return bad != 0; }
