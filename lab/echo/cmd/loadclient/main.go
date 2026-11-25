// Command loadclient opens N concurrent connections to an echo server and checks
// that each one gets its own payload back.
//
//	go run ./lab/echo/cmd/loadclient -addr 127.0.0.1:9000 -n 1000
package main

import (
	"flag"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"io"
	"net"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9000", "server address")
	n := flag.Int("n", 1000, "number of concurrent clients")
	timeout := flag.Duration("timeout", 10*time.Second, "per-client deadline")
	flag.Parse()

	var ok, failed atomic.Int64 // Q10: counters, not bools
	var wg sync.WaitGroup
	start := time.Now()

	for i := 0; i < *n; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if err := runClient(*addr, id, *timeout); err != nil {
				failed.Add(1)
				return
			}
			ok.Add(1)
		}(i)
	}

	wg.Wait()
	fmt.Printf("ok=%d failed=%d time=%v\n", ok.Load(), failed.Load(), time.Since(start))
	if failed.Load() > 0 {
		os.Exit(1) // fail loudly, so scripts and make targets notice
	}
}

// runClient dials, sends a unique payload, and checks the echo.
func runClient(addr string, id int, timeout time.Duration) error {
	// TODO: dial, defer close.
	// TODO (Q10): set a deadline so a silent server can't hang wg.Wait().
	// TODO: write a payload unique to this id.
	// TODO (Q10): read it back with io.ReadFull, not Read, and compare.
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer conn.Close()
	
	if timeout > 0 {
		conn.SetDeadline(time.Now().Add(timeout))
	}
	_, err = conn.Write([]byte(fmt.Sprintf("payload-%d", id)))
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}
	buf := make([]byte, len(fmt.Sprintf("payload-%d", id)))
	_, err = io.ReadFull(conn, buf)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}

	if string(buf) != fmt.Sprintf("payload-%d", id) {
		return fmt.Errorf("read: expected %q, got %q", fmt.Sprintf("payload-%d", id), string(buf))
	}

	return nil
}
