// Command teloro-api serves the Teloro Console and its API. With
// TELORO_DEMO=1 (default in dev) it runs a simulated fleet.
//
// Environment:
//
//	TELORO_ADDR         listen address (default :8090)
//	TELORO_CONSOLE_DIR  path to the built console (console/dist); optional
//	TELORO_DEMO_DEVICES number of simulated devices (default 120)
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/rzkhan8691/teloro/backend/internal/api"
	"github.com/rzkhan8691/teloro/backend/internal/fleet"
	"github.com/rzkhan8691/teloro/backend/internal/sim"
)

func main() {
	addr := os.Getenv("TELORO_ADDR")
	if addr == "" {
		addr = ":8090"
	}
	n, err := strconv.Atoi(os.Getenv("TELORO_DEMO_DEVICES"))
	if err != nil || n <= 0 {
		n = 120
	}
	st := fleet.NewStore()
	sm := sim.New(st, n, time.Now().UnixNano())
	go sm.Run(context.Background(), 5*time.Second)

	srv := &api.Server{Store: st}
	if dir := os.Getenv("TELORO_CONSOLE_DIR"); dir != "" {
		srv.Console = os.DirFS(dir)
	}
	log.Printf("Teloro Console API on %s (%d demo devices)", addr, n)
	hs := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(hs.ListenAndServe())
}
