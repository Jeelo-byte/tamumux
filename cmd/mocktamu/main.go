// Command mocktamu runs an offline TAMU-compatible server for synthetic keys.
package main

import (
	"flag"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/jeelo-byte/tamumux/internal/mocktamu"
)

func main() {
	addr := flag.String("listen", "127.0.0.1:18080", "loopback listen address")
	faults := flag.String("faults", "", "comma-separated modes: invalid, invalid403, rate, rate-date, rate-bare, quota-commercial, quota-hosted, policy400, policy403, validation, 500, tools, split-utf8, fragment, multiline, no-usage, drop")
	delay := flag.Duration("chunk-delay", 30*time.Millisecond, "delay between SSE events")
	flag.Parse()
	host, _, err := net.SplitHostPort(*addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("use a loopback address such as 127.0.0.1:18080")
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	h := mocktamu.NewHandler(mocktamu.Options{Faults: *faults, ChunkDelay: *delay})
	srv := http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	log.Printf("Mock TAMU at http://%s/openai (synthetic keys only)", ln.Addr())
	log.Fatal(srv.Serve(ln))
}
