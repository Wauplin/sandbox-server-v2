// gwrun holds the gateway of one sandbox, for experiments/net/job.sh.
//
//	gwrun <link socket> <policy JSON>
//	PUT 127.0.0.1:7777/policy    replaces the policy
//	GET 127.0.0.1:7777/resolv.conf
//	GET 127.0.0.1:7777/dial/8000/path    GET /path from port 8000 of the sandbox
//	TCP 127.0.0.1:7778    relays to port 5201 of the sandbox
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/Wauplin/sandbox-server-v2/internal/gateway"
)

func main() {
	var p gateway.Policy
	if err := json.Unmarshal([]byte(os.Args[2]), &p); err != nil {
		log.Fatal(err)
	}
	g, err := gateway.New(p, time.Time{}, os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	http.HandleFunc("PUT /policy", func(w http.ResponseWriter, r *http.Request) {
		var p gateway.Policy
		err := json.NewDecoder(r.Body).Decode(&p)
		if err == nil {
			err = g.SetPolicy(p)
		}
		fmt.Fprintln(w, "policy", p, err)
	})
	http.HandleFunc("GET /resolv.conf", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, gateway.ResolvConf) })
	http.HandleFunc("GET /dial/{port}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		port, _ := strconv.Atoi(r.PathValue("port"))
		c := http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return g.Dial(ctx, port)
		}}}
		res, err := c.Get("http://sandbox/" + r.PathValue("path"))
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
		defer res.Body.Close()
		io.Copy(w, res.Body)
	})
	go func() {
		l, err := net.Listen("tcp", "127.0.0.1:7778")
		if err != nil {
			log.Fatal(err)
		}
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				s, err := g.Dial(context.Background(), 5201)
				if err != nil {
					log.Print(err)
					return
				}
				defer s.Close()
				go io.Copy(s, c)
				io.CopyBuffer(struct{ io.Writer }{c}, s, make([]byte, 256<<10))
			}()
		}
	}()
	log.Fatal(http.ListenAndServe("127.0.0.1:7777", nil))
}
