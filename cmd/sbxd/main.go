// sbxd runs sandboxes in a Hugging Face Job and serves their HTTP API.
package main

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Wauplin/sandbox-server-v2/internal/images"
	"github.com/Wauplin/sandbox-server-v2/internal/server"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	reapAsInit()
	state := env("SBX_STATE", "/.sbx")
	gv := env("SBX_GVISOR", filepath.Join(filepath.Dir(os.Args[0]), "gvisor"))
	token := os.Getenv("SBX_TOKEN")
	if token == "" {
		log.Fatal("SBX_TOKEN is required")
	}
	guestPath := env("SBX_GUEST", "/.sbx-guest/guest")
	idle, _ := strconv.Atoi(env("SBX_IDLE_TIMEOUT", "0"))
	max, _ := strconv.Atoi(env("SBX_CAPACITY", "64"))
	store, err := images.Open(filepath.Join(state, "i"), images.Options{TagTTL: 5 * time.Minute})
	if err != nil {
		log.Fatal(err)
	}
	flags := append([]string{"--nested", "--allow-suid", "--nested-hide=" + state, "--oom-log=" + state + "/oom/%ID%.json"}, strings.Fields(env("SBX_RUNSC_FLAGS", "--ignore-cgroups --net-raw --tx-checksum-offload"))...)
	if show := os.Getenv("SBX_VOLUMES"); show != "" { // where the user mounted volumes in the Job
		flags = append(flags, "--nested-show="+show)
	}
	s, err := server.New(server.Config{
		Runsc: gv + "/runsc", Guest: guestPath, StateDir: state, Token: token, MaxBoxes: max,
		Flags: flags, Images: store, Show: os.Getenv("SBX_VOLUMES"),
		Idle:      time.Duration(idle) * time.Second,
		HostImage: env("SBX_IMAGE", "host"),
		OnIdle:    func() { log.Print("idle timeout, exiting"); os.Exit(0) },
	})
	if err != nil {
		log.Fatal(err)
	}
	addr := ":" + env("SBX_PORT", "49983")
	log.Printf("sbxd %s listening on %s", server.Version, addr)
	log.Fatal((&http.Server{Addr: addr, Handler: s.Handler(), ReadHeaderTimeout: 30 * time.Second}).ListenAndServe())
}
