package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Job limits: the container's cgroup is readable, not writable.
const cgroup = "/sys/fs/cgroup/"

func readInt(path, key string) int64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(raw), "\n") {
		f := strings.Fields(l)
		if key == "" && len(f) > 0 {
			n, _ := strconv.ParseInt(f[0], 10, 64)
			return n
		}
		if len(f) == 2 && f[0] == key {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			return n
		}
	}
	return 0
}

func jobMemory() int64 { return readInt(cgroup+"memory.max", "") }

// unreclaimable is what the platform kills the Job for, without the page cache.
func unreclaimable() int64 {
	return readInt(cgroup+"memory.stat", "anon") + readInt(cgroup+"memory.stat", "shmem") + readInt(cgroup+"memory.stat", "sock")
}

// reserve is kept for sbxd and the kernels of the sandboxes.
func reserve(job int64) int64 { return max(job/20, 512<<20) }

func (s *Server) resources(r *CreateRequest) map[string]any {
	res := map[string]any{}
	if job := jobMemory(); r.MemoryMB == 0 && job > 0 {
		r.MemoryMB = int((job - reserve(job)) >> 20)
	}
	if r.MemoryMB > 0 {
		res["memory"] = map[string]any{"limit": int64(r.MemoryMB) << 20}
	}
	if r.CPUs > 0 {
		res["cpu"] = map[string]any{"quota": r.CPUs * 100000, "period": 100000}
	}
	if r.MaxPids <= 0 {
		r.MaxPids = 16384
	}
	res["pids"] = map[string]any{"limit": r.MaxPids}
	return res
}

func (s *Server) freeDisk() int64 {
	var fs syscall.Statfs_t
	if syscall.Statfs(s.cfg.StateDir, &fs) != nil {
		return math.MaxInt64
	}
	return int64(fs.Bavail) * fs.Bsize
}

func (s *Server) overlayFlag(r *CreateRequest) string {
	if r.DiskMB <= 0 {
		r.DiskMB = int(min(20<<10, s.freeDisk()>>20*8/10))
	}
	return fmt.Sprintf("--overlay2=root:dir=%s,size=%dm", filepath.Join(s.cfg.StateDir, "o"), r.DiskMB)
}

type oomEvent struct {
	Time    string `json:"time"`
	Process string `json:"process"`
	RSS     uint64 `json:"rss"`
	Init    bool   `json:"init"`
	Limit   uint64 `json:"limit"`
}

func (s *Server) oomEvents(b *Sandbox) (out []oomEvent) {
	f, err := os.Open(filepath.Join(s.cfg.StateDir, "oom", b.ID+".json"))
	if err != nil {
		return nil
	}
	defer f.Close()
	for sc := bufio.NewScanner(f); sc.Scan(); {
		var e oomEvent
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// guardMemory: when all sandboxes together get close to the Job's limit, end the
// largest one with a reason. Otherwise the platform kills the Job, and all of them.
func (s *Server) guardMemory() {
	job := jobMemory()
	if job <= 0 {
		return
	}
	for range time.Tick(200 * time.Millisecond) {
		used := unreclaimable()
		if used < job-reserve(job)/2 {
			continue
		}
		s.mu.Lock()
		boxes := make([]*Sandbox, 0, len(s.boxes))
		for _, b := range s.boxes {
			boxes = append(boxes, b)
		}
		s.mu.Unlock()
		sizes := make([]int64, len(boxes))
		var wg sync.WaitGroup
		slots := make(chan struct{}, 8)
		for i, b := range boxes {
			wg.Add(1)
			slots <- struct{}{}
			go func() {
				sizes[i] = s.usage(b)
				<-slots
				wg.Done()
			}()
		}
		wg.Wait()
		var worst *Sandbox
		var most int64
		for i, b := range boxes {
			if sizes[i] > most {
				worst, most = b, sizes[i]
			}
		}
		if worst == nil {
			continue
		}
		worst.mu.Lock()
		worst.State = "dead"
		worst.Reason = fmt.Sprintf("out of memory: the Job used %d MB of its %d MB, and this sandbox was the largest (%d MB)", used>>20, job>>20, most>>20)
		worst.mu.Unlock()
		log.Printf("sandbox %s: %s", worst.ID, worst.Reason)
		s.runsc("kill", worst.ID, "KILL").Run()
		time.Sleep(time.Second)
	}
}

// usage is the memory of a sandbox in bytes, as its kernel counts it.
func (s *Server) usage(b *Sandbox) int64 {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := s.runscCtx(ctx, "events", "-stats", b.ID).Output()
	if err != nil {
		return 0
	}
	var v struct {
		Data struct {
			Memory struct {
				Usage struct {
					Usage int64 `json:"usage"`
				} `json:"usage"`
			} `json:"memory"`
		} `json:"data"`
	}
	json.Unmarshal(out, &v)
	return v.Data.Memory.Usage.Usage
}

// The driver of the Job's GPU: device nodes, and libraries that the platform
// mounts one by one. Images other than the Job's get a copy in one directory.
const gpuDir = "/usr/lib/nvidia-job"

func gpuDevices() []string {
	devs, _ := filepath.Glob("/dev/nvidia[0-9]*")
	if len(devs) == 0 {
		return nil
	}
	return append(devs, "/dev/nvidiactl", "/dev/nvidia-uvm", "/dev/nvidia-uvm-tools")
}

func (s *Server) gpuLibs() (string, error) {
	dir := filepath.Join(s.cfg.StateDir, "gpu")
	s.gpuOnce.Do(func() {
		if s.gpuErr = os.MkdirAll(dir, 0o755); s.gpuErr != nil {
			return
		}
		raw, err := os.ReadFile("/proc/mounts")
		if err != nil {
			s.gpuErr = err
			return
		}
		args := []string{}
		for _, l := range strings.Split(string(raw), "\n") {
			f := strings.Fields(l)
			if len(f) < 2 || !(strings.HasPrefix(f[1], "/usr/lib") || strings.HasPrefix(f[1], "/usr/bin/")) {
				continue
			}
			for _, k := range []string{"nvidia-ml", "nvidia-smi", "nvidia-ptxjit", "nvidia-nvvm", "nvidia-gpucomp", "libcuda"} {
				if strings.Contains(filepath.Base(f[1]), k) {
					args = append(args, f[1])
				}
			}
		}
		if out, err := exec.Command("cp", append(args, dir)...).CombinedOutput(); err != nil {
			s.gpuErr = fmt.Errorf("copying the GPU driver: %v: %s", err, tail(out, 300))
			return
		}
		// The names programs ask for, such as libcuda.so.1.
		s.gpuErr = exec.Command("sh", "-c", "PATH=$PATH:/sbin:/usr/sbin ldconfig -n "+dir).Run()
	})
	return dir, s.gpuErr
}
