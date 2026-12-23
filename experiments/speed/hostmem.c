// What the Job's kernel charges for memory: ways to back 4 KB pages of a shared memory file, per page.
#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <errno.h>
#include <fcntl.h>
#include <time.h>
#include <unistd.h>
#include <sys/mman.h>
#include <sys/wait.h>
#ifndef MADV_COLLAPSE
#define MADV_COLLAPSE 25
#endif
#ifndef MADV_POPULATE_WRITE
#define MADV_POPULATE_WRITE 23
#endif
#define SZ (64UL<<20)
#define H (2UL<<20)
static double now(){struct timespec t;clock_gettime(CLOCK_MONOTONIC,&t);return t.tv_sec*1e6+t.tv_nsec/1e3;}
static void touch(volatile char*p,size_t n){for(size_t i=0;i<n;i+=4096)p[i]=1;}
static volatile char sink;
static void rd(volatile char*p,size_t n){for(size_t i=0;i<n;i+=4096)sink=p[i];}
static int mf(){int f=memfd_create("m",0);if(ftruncate(f,SZ))exit(1);return f;}
static char*al(int fd,int fl){ // 2 MB aligned mapping
  char*r=mmap(0,SZ+H,PROT_NONE,MAP_PRIVATE|MAP_ANONYMOUS,-1,0);char*a=(char*)(((unsigned long)r+H-1)&~(H-1));
  return mmap(a,SZ,PROT_READ|PROT_WRITE,fl|MAP_FIXED,fd,0);}
#define R(name,t) printf("%-44s %7.2f us/page\n",name,(t)/(SZ/4096))
int main(){
  double t;char*p,*q;int f;
  p=al(-1,MAP_PRIVATE|MAP_ANONYMOUS);madvise(p,SZ,MADV_NOHUGEPAGE);t=now();touch(p,SZ);R("anonymous 4K first touch",now()-t);t=now();touch(p,SZ);R(" again (TLB only)",now()-t);munmap(p,SZ);
  p=al(-1,MAP_PRIVATE|MAP_ANONYMOUS);madvise(p,SZ,MADV_HUGEPAGE);t=now();touch(p,SZ);R("anonymous MADV_HUGEPAGE",now()-t);munmap(p,SZ);
  f=mf();p=al(f,MAP_SHARED);t=now();touch(p,SZ);R("memfd first touch",now()-t);
  q=al(f,MAP_SHARED);t=now();touch(q,SZ);R(" second mapping, pages there, write",now()-t);munmap(q,SZ);
  q=al(f,MAP_SHARED);t=now();rd(q,SZ);R(" second mapping, read (fault-around)",now()-t);munmap(q,SZ);
  t=now();memset(p,0,SZ);R(" memset 0",now()-t);
  t=now();fallocate(f,FALLOC_FL_PUNCH_HOLE|FALLOC_FL_KEEP_SIZE,0,SZ);R(" punch hole",now()-t);munmap(p,SZ);close(f);
  f=mf();t=now();fallocate(f,0,0,SZ);R("memfd fallocate",now()-t);p=al(f,MAP_SHARED);t=now();touch(p,SZ);R(" then touch",now()-t);munmap(p,SZ);close(f);
  size_t u[]={16384,65536,262144,H};
  for(int i=0;i<4;i++){char n[80];
    f=mf();p=al(f,MAP_SHARED);t=now();for(size_t o=0;o<SZ;o+=u[i])if(madvise(p+o,u[i],MADV_POPULATE_WRITE)){perror("populate");break;}
    sprintf(n,"memfd POPULATE_WRITE by %zuK",u[i]>>10);R(n,now()-t);
    q=al(f,MAP_SHARED);t=now();for(size_t o=0;o<SZ;o+=u[i])madvise(q+o,u[i],MADV_POPULATE_WRITE);sprintf(n," same, pages there, by %zuK",u[i]>>10);R(n,now()-t);
    munmap(q,SZ);munmap(p,SZ);close(f);
    f=mf();t=now();for(size_t o=0;o<SZ;o+=u[i]){q=mmap(0,u[i],PROT_READ|PROT_WRITE,MAP_SHARED|MAP_POPULATE,f,o);}sprintf(n,"memfd mmap MAP_POPULATE by %zuK",u[i]>>10);R(n,now()-t);close(f);}
  // MADV_COLLAPSE: one page present per 2 MB, the rest holes
  f=mf();p=al(f,MAP_SHARED);t=now();int e=0;for(size_t o=0;o<SZ;o+=H){p[o]=1;if(madvise(p+o,H,MADV_COLLAPSE)&&!e)e=errno;}
  printf("collapse: %s\n",e?strerror(e):"ok");R("memfd touch 1 + MADV_COLLAPSE by 2M",now()-t);t=now();touch(p,SZ);R(" then touch, same mapping",now()-t);
  q=al(f,MAP_SHARED);t=now();touch(q,SZ);R(" then touch, second aligned mapping",now()-t);munmap(q,SZ);
  q=mmap(0,SZ+H,PROT_NONE,MAP_PRIVATE|MAP_ANONYMOUS,-1,0);q=(char*)((((unsigned long)q+H-1)&~(H-1))+4096*16);
  if(mmap(q,SZ-H,PROT_READ|PROT_WRITE,MAP_SHARED|MAP_FIXED,f,0)==MAP_FAILED)perror("m");t=now();touch(q,SZ-H);R(" then touch, unaligned mapping",now()-t);munmap(q,SZ-H);
  t=now();memset(p,0,SZ);R(" memset 0",now()-t);
  t=now();fallocate(f,FALLOC_FL_PUNCH_HOLE|FALLOC_FL_KEEP_SIZE,0,SZ);R(" punch hole",now()-t);munmap(p,SZ);close(f);
  f=mf();p=al(f,MAP_SHARED);e=madvise(p,SZ,MADV_HUGEPAGE)?errno:0;t=now();touch(p,SZ);R("memfd MADV_HUGEPAGE",now()-t);
  f=memfd_create("h",MFD_HUGETLB);if(f<0||ftruncate(f,SZ))perror("hugetlb");else{p=mmap(0,SZ,PROT_READ|PROT_WRITE,MAP_SHARED|MAP_POPULATE,f,0);printf("hugetlb map: %s\n",p==MAP_FAILED?strerror(errno):"ok");}
  // one mmap+munmap, fork+exec, a context switch
  t=now();for(int i=0;i<20000;i++){q=mmap(0,16384,3,MAP_PRIVATE|MAP_ANONYMOUS,-1,0);munmap(q,16384);}printf("mmap+munmap %.2f us\n",(now()-t)/20000);
  int a[2],b[2];char c;if(pipe(a)||pipe(b))return 1;if(!fork()){while(read(a[0],&c,1)==1&&c)if(write(b[1],&c,1)<0)break;_exit(0);}
  c=1;t=now();for(int i=0;i<20000;i++){if(write(a[1],&c,1)<0||read(b[0],&c,1)<0)break;}printf("pipe round trip %.2f us\n",(now()-t)/20000);c=0;if(write(a[1],&c,1)<0)return 1;wait(0);
}
