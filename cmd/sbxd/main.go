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

	"github.com/Wauplin/sandbox-server-v2/internal/server"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	state := env("SBX_STATE", "/.sbx")
	gv := env("SBX_GVISOR", filepath.Join(filepath.Dir(os.Args[0]), "gvisor"))
	token := os.Getenv("SBX_TOKEN")
	if token == "" {
		log.Fatal("SBX_TOKEN is required")
	}
	guestPath := env("SBX_GUEST", "/.sbx-guest/guest")
	idle, _ := strconv.Atoi(env("SBX_IDLE_TIMEOUT", "0"))
	max, _ := strconv.Atoi(env("SBX_CAPACITY", "64"))
	s, err := server.New(server.Config{
		Runsc: gv + "/runsc", Guest: guestPath, StateDir: state, Token: token, MaxBoxes: max,
		Flags:     strings.Fields(env("SBX_RUNSC_FLAGS", "--TESTONLY-unsafe-nonroot --ignore-cgroups --network=host --overlay2=root:memory")),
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
