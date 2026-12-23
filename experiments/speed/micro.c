// Costs that builds and interpreters pay, best of 3, in microseconds. Static.
#define _GNU_SOURCE
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <fcntl.h>
#include <time.h>
#include <unistd.h>
#include <sys/mman.h>
#include <sys/wait.h>
static double now(){struct timespec t;clock_gettime(CLOCK_MONOTONIC,&t);return t.tv_sec*1e6+t.tv_nsec/1e3;}
#define T(name,div,code) do{double b=1e18;for(int k=0;k<3;k++){double t=now();code;t=now()-t;if(t<b)b=t;}printf("%s: %.2f\n",name,b/(div));}while(0)
#define A(n) mmap(0,n,3,MAP_PRIVATE|MAP_ANONYMOUS,-1,0)
static void touch(volatile char*p,size_t n){for(size_t i=0;i<n;i+=4096)p[i]=1;}
#define M (1UL<<20)
int main(int c,char**v){
  if(c>1)return 0;
  setvbuf(stdout,0,_IOLBF,0);
  T("touch 256M, per page",65536,char*p=A(256*M);touch(p,256*M);munmap(p,256*M));
  T("touch 1M maps, per page",256*64,char*q[64];for(int i=0;i<64;i++){q[i]=A(M);touch(q[i],M);}for(int i=0;i<64;i++)munmap(q[i],M));
  T("touch 256K map+unmap, per page",64*100,for(int i=0;i<100;i++){char*p=A(M/4);touch(p,M/4);munmap(p,M/4);});
  T("brk growth 32M, per page",8192,char*s=sbrk(0);for(int i=0;i<248;i++)touch(sbrk(132*1024),132*1024);if(brk(s))return 1);
  T("16K map+4 pages+unmap",500,for(int i=0;i<500;i++){char*p=A(16384);touch(p,16384);munmap(p,16384);});
  T("16K map+unmap",500,for(int i=0;i<500;i++){char*p=A(16384);munmap(p,16384);});
  T("fork+wait, small",100,for(int i=0;i<100;i++){int p=fork();if(!p)_exit(0);waitpid(p,0,0);});
  T("fork+exec+wait",50,for(int i=0;i<50;i++){int p=fork();if(!p){execl("/proc/self/exe","x","1",(char*)0);_exit(1);}waitpid(p,0,0);});
  char*h=A(64*M);touch(h,64*M);
  T("fork+wait, 64M resident",20,for(int i=0;i<20;i++){int p=fork();if(!p)_exit(0);waitpid(p,0,0);});
  T("fork, child writes 64M, per page",16384,int p=fork();if(!p){touch(h,64*M);_exit(0);}waitpid(p,0,0));
  int f=open("/tmp/mf",O_RDWR|O_CREAT,0600);if(ftruncate(f,16*M))return 1;char*w=malloc(16*M);memset(w,1,16*M);if(write(f,w,1)!=1||pwrite(f,w,16*M,0)<0)return 1;
  T("file map 16M read+unmap, per page",4096,char*p=mmap(0,16*M,1,MAP_PRIVATE,f,0);volatile char s;for(size_t i=0;i<16*M;i+=4096)s=p[i];(void)s;munmap(p,16*M));
  T("file private map 1M written, per page",256*16,for(int i=0;i<16;i++){char*p=mmap(0,M,3,MAP_PRIVATE,f,i*M);touch(p,M);munmap(p,M);});
  T("pread 4K",20000,for(int i=0;i<20000;i++)if(pread(f,w,4096,(i*7919L%4096)*4096)<0)return 1);
  T("pread 64K",2000,for(int i=0;i<2000;i++)if(pread(f,w,65536,(i*79L%256)*65536)<0)return 1);
  T("getppid",50000,for(int i=0;i<50000;i++)getppid());
  T("open+close",5000,for(int i=0;i<5000;i++)close(open("/tmp/mf",0)));
  int u[2],w2[2];char x=1;if(pipe(u)||pipe(w2))return 1;int p=fork();if(!p){close(u[1]);while(read(u[0],&x,1)==1)if(write(w2[1],&x,1)<0)break;_exit(0);}
  T("pipe round trip",2000,for(int i=0;i<2000;i++)if(write(u[1],&x,1)<0||read(w2[0],&x,1)<0)return 1);close(u[1]);waitpid(p,0,0);
  unlink("/tmp/mf");
}
