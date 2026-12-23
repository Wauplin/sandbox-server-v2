// Command sbx-image pulls images into a cache directory: a debug tool for
// internal/images.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"time"

	"github.com/Wauplin/sandbox-server-v2/internal/images"
)

func main() {
	cache := flag.String("cache", "/var/cache/sbx-images", "cache directory")
	private := flag.Bool("allow-private", false, "accept registries on private addresses")
	shared := flag.String("shared", "", "directory of a mounted bucket that keeps layers between Jobs")
	sharedRO := flag.Bool("shared-ro", false, "do not write to -shared")
	noMirror := flag.Bool("no-mirror", false, "do not fall back to mirrors")
	quiet := flag.Bool("q", false, "print only the rootfs paths")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: sbx-image [flags] <image>...   (credentials: SBX_REGISTRY_USER, SBX_REGISTRY_PASSWORD, SBX_REGISTRY_HOST)")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	opt := images.Options{AllowPrivate: *private, Shared: *shared, SharedReadOnly: *sharedRO}
	if *noMirror {
		opt.Mirrors = map[string][]string{}
	}
	if !*quiet {
		log.SetFlags(log.Lmicroseconds)
		opt.Log = log.Printf
	}
	if host := os.Getenv("SBX_REGISTRY_HOST"); host != "" {
		opt.Credentials = func(h string) (string, string) {
			if h != host {
				return "", ""
			}
			return os.Getenv("SBX_REGISTRY_USER"), os.Getenv("SBX_REGISTRY_PASSWORD")
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	s, err := images.Open(*cache, opt)
	if err != nil {
		log.Fatal(err)
	}
	failed := false
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, ref := range flag.Args() {
		wg.Go(func() {
			start := time.Now()
			img, err := s.Pull(ctx, ref)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed = true
				log.Print(err)
				return
			}
			if *quiet {
				fmt.Println(img.Rootfs)
				return
			}
			b, _ := json.Marshal(img)
			fmt.Printf("%s %dms %s %s\n", ref, time.Since(start).Milliseconds(), img.Rootfs, b)
		})
	}
	wg.Wait()
	s.Flush()
	s.Close()
	if failed {
		os.Exit(1)
	}
}
