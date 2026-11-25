package echo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/goleak"
)

// Every test in this package fails if it leaves goroutines running.
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// testServer is a Server running on a random local port.
type testServer struct {
	srv      *Server
	addr     string
	served   chan struct{} // closed when Serve returns
	serveErr error         // Serve's return value; read only after <-served
}

// startServer starts a Server and registers a cleanup that shuts it down and
// checks that Serve really returned, so no test can leak the Accept loop.
func startServer(t *testing.T, idle, write time.Duration) *testServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ts := &testServer{
		srv:    New(idle, write),
		addr:   ln.Addr().String(),
		served: make(chan struct{}),
	}
	go func() {
		ts.serveErr = ts.srv.Serve(ln)
		close(ts.served)
	}()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = ts.srv.Shutdown(ctx) // Shutdown is safe to call twice
		ts.waitServe(t)
	})
	return ts
}

// waitServe waits for Serve to return and gives back its error.
func (ts *testServer) waitServe(t *testing.T) error {
	t.Helper()
	select {
	case <-ts.served:
		return ts.serveErr
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return within 2s")
		return nil
	}
}

// dial connects to the server and closes the connection at the end of the test.
func dial(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// echoOnce sends payload and checks the same bytes come back. The write runs in
// its own goroutine: for big payloads the server echoes while we are still
// sending, and if we didn't read at the same time both sides would block.
func echoOnce(c net.Conn, payload []byte, timeout time.Duration) error {
	c.SetDeadline(time.Now().Add(timeout))
	defer c.SetDeadline(time.Time{})

	writeErr := make(chan error, 1)
	go func() {
		_, err := c.Write(payload)
		writeErr <- err
	}()

	got := make([]byte, len(payload))
	_, readErr := io.ReadFull(c, got) // TCP is a stream: Read may return less
	if err := <-writeErr; err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if readErr != nil {
		return fmt.Errorf("read: %w", readErr)
	}
	if !bytes.Equal(got, payload) {
		return errors.New("echo mismatch")
	}
	return nil
}

// waitClosed reads until the server closes the connection, and returns how long
// that took. It fails the test if the connection is still open after limit.
func waitClosed(t *testing.T, c net.Conn, limit time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	c.SetReadDeadline(start.Add(limit))
	_, err := c.Read(make([]byte, 1))
	elapsed := time.Since(start)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("connection still open after %v", limit)
	}
	if err == nil {
		t.Fatal("got data, expected the server to close the connection")
	}
	return elapsed
}

// eventually polls cond until it is true or limit passes.
func eventually(t *testing.T, limit time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v: %s", limit, msg)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ---------------------------------------------------------------------------
// Behaviour
// ---------------------------------------------------------------------------

func TestEcho(t *testing.T) {
	ts := startServer(t, time.Second, time.Second)

	cases := []struct {
		name    string
		payload []byte
	}{
		{"1 byte", []byte("x")},
		{"hello", []byte("hello")},
		{"64 KiB", bytes.Repeat([]byte("a"), 64<<10)},
		{"1 MiB", bytes.Repeat([]byte("b"), 1<<20)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := dial(t, ts.addr)
			if err := echoOnce(c, tc.payload, 5*time.Second); err != nil {
				t.Fatal(err)
			}
		})
	}

	// An empty write sends nothing, so nothing should come back, and the
	// connection must still work afterwards.
	t.Run("empty write", func(t *testing.T) {
		c := dial(t, ts.addr)
		if _, err := c.Write(nil); err != nil {
			t.Fatalf("empty write: %v", err)
		}
		c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		if n, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("expected nothing back, got n=%d err=%v", n, err)
		}
		if err := echoOnce(c, []byte("still alive"), time.Second); err != nil {
			t.Fatalf("connection unusable after empty write: %v", err)
		}
	})
}

func TestConcurrentClients(t *testing.T) {
	const n = 1000
	ts := startServer(t, 5*time.Second, 5*time.Second)

	var wg sync.WaitGroup
	var failed atomic.Int64
	firstErr := make(chan error, 1)

	start := time.Now()
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := func() error {
				c, err := net.DialTimeout("tcp", ts.addr, 5*time.Second)
				if err != nil {
					return fmt.Errorf("dial: %w", err)
				}
				defer c.Close()
				// unique payload: proves each client gets ITS OWN data back
				return echoOnce(c, []byte(fmt.Sprintf("client-%d", i)), 10*time.Second)
			}()
			if err != nil {
				failed.Add(1)
				select {
				case firstErr <- fmt.Errorf("client %d: %w", i, err):
				default:
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)

	if f := failed.Load(); f > 0 {
		t.Fatalf("%d/%d clients failed; first: %v", f, n, <-firstErr)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("took %v, want under 10s", elapsed)
	}
	t.Logf("%d clients in %v", n, elapsed)
}

func TestIdleTimeout(t *testing.T) {
	const idle = 100 * time.Millisecond
	ts := startServer(t, idle, time.Second)

	// Start the clock BEFORE dialing. The server starts its idle timer when it
	// accepts, which can happen before our Dial returns, so a clock started
	// after Dial can read slightly under 100ms (seen: 98.6ms in 1 of 20 runs).
	start := time.Now()
	c := dial(t, ts.addr)
	// say nothing, and wait for the server to hang up
	waitClosed(t, c, 2*time.Second)
	elapsed := time.Since(start)

	// Too early is a bug too (for example, a deadline that ignores IdleTimeout).
	if elapsed < idle {
		t.Fatalf("closed after %v, before the %v idle timeout", elapsed, idle)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("closed after %v, want within 500ms", elapsed)
	}
}

func TestActiveClientNotTimedOut(t *testing.T) {
	const idle = 100 * time.Millisecond
	ts := startServer(t, idle, time.Second)
	c := dial(t, ts.addr)

	// Keep talking every 30 ms for 4x the idle timeout. If the deadline were
	// set once instead of reset on every read, this would be cut off at ~100 ms.
	end := time.Now().Add(4 * idle)
	for i := 0; time.Now().Before(end); i++ {
		if err := echoOnce(c, []byte(fmt.Sprintf("ping-%d", i)), time.Second); err != nil {
			t.Fatalf("active client dropped after %d pings: %v", i, err)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func TestConnCount(t *testing.T) {
	ts := startServer(t, 5*time.Second, time.Second)

	conns := make([]net.Conn, 3)
	for i := range conns {
		conns[i] = dial(t, ts.addr)
		// A finished dial doesn't mean the server has accepted the conn yet.
		// One echo round trip proves the server is handling it.
		if err := echoOnce(conns[i], []byte("hi"), time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if got := ts.srv.ConnCount(); got != 3 {
		t.Fatalf("ConnCount = %d with 3 open, want 3", got)
	}

	for _, c := range conns {
		c.Close()
	}
	// The server notices closes asynchronously, so poll.
	eventually(t, 2*time.Second, func() bool { return ts.srv.ConnCount() == 0 },
		"ConnCount did not return to 0 after all clients closed")
}

// Zero timeouts should mean "no timeout", as in net/http.
// NOTE: this fails with the current server.go. See the review: time.Now().Add(0)
// is a deadline of "right now". Fix the server; don't delete this test.
func TestZeroTimeoutsMeanNoTimeout(t *testing.T) {
	ts := startServer(t, 0, 0)
	c := dial(t, ts.addr)

	if err := echoOnce(c, []byte("hello"), time.Second); err != nil {
		t.Fatalf("echo with zero timeouts: %v", err)
	}
	// stay silent a while; the server must not hang up
	c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("server closed an idle conn despite IdleTimeout=0: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Shutdown
// ---------------------------------------------------------------------------

func TestShutdownNoClients(t *testing.T) {
	ts := startServer(t, time.Second, time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	if err := ts.srv.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown = %v, want nil", err)
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("Shutdown took %v with no clients, want it prompt", d)
	}
	if err := ts.waitServe(t); !errors.Is(err, ErrServerClosed) {
		t.Fatalf("Serve = %v, want ErrServerClosed", err)
	}
}

func TestShutdownRefusesNewConns(t *testing.T) {
	ts := startServer(t, time.Second, time.Second)

	if err := ts.srv.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	// If Shutdown ran before the Serve goroutine started, Shutdown saw s.ln == nil
	// and it is Serve that closes the listener, a moment later (Q7). So wait for
	// Serve to return; only then is the listener guaranteed to be closed.
	// (Without this the test failed about 1 in 20 runs under -race.)
	if err := ts.waitServe(t); !errors.Is(err, ErrServerClosed) {
		t.Fatalf("Serve = %v, want ErrServerClosed", err)
	}
	// The listener is closed, so the OS itself refuses the connection.
	c, err := net.DialTimeout("tcp", ts.addr, time.Second)
	if err == nil {
		c.Close()
		t.Fatal("dial after Shutdown succeeded, want an error")
	}
}

func TestShutdownBeforeServe(t *testing.T) {
	srv := New(time.Second, time.Second)
	if err := srv.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown before Serve = %v, want nil", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// Serve must refuse to start, not run forever (Q7). Run it in a goroutine
	// so a broken server fails this test instead of hanging the whole suite.
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	select {
	case err := <-serveErr:
		if !errors.Is(err, ErrServerClosed) {
			t.Fatalf("Serve after Shutdown = %v, want ErrServerClosed", err)
		}
	case <-time.After(time.Second):
		ln.Close() // unblock the stray Serve so goleak reports this test, not a hang
		<-serveErr
		t.Fatal("Serve after Shutdown kept running")
	}
}

func TestShutdownDrains(t *testing.T) {
	ts := startServer(t, 5*time.Second, time.Second)
	c := dial(t, ts.addr)
	if err := echoOnce(c, []byte("before"), time.Second); err != nil {
		t.Fatal(err)
	}

	shutdownErr := make(chan error, 1)
	go func() { shutdownErr <- ts.srv.Shutdown(context.Background()) }()

	// Shutdown has started, but the existing client must still be served.
	time.Sleep(50 * time.Millisecond)
	if err := echoOnce(c, []byte("during shutdown"), time.Second); err != nil {
		t.Fatalf("in-flight client not served during drain: %v", err)
	}
	select {
	case err := <-shutdownErr:
		t.Fatalf("Shutdown returned (%v) while a client was still connected", err)
	default:
	}

	// Once the client leaves, Shutdown must finish cleanly.
	c.Close()
	select {
	case err := <-shutdownErr:
		if err != nil {
			t.Fatalf("Shutdown = %v, want nil after drain", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown did not return after the last client left")
	}
}

func TestShutdownForce(t *testing.T) {
	// long idle timeout, so only Shutdown can end this connection
	ts := startServer(t, 10*time.Second, time.Second)
	c := dial(t, ts.addr)
	if err := echoOnce(c, []byte("hi"), time.Second); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := ts.srv.Shutdown(ctx)
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v, want context.DeadlineExceeded", err)
	}
	if elapsed < 200*time.Millisecond || elapsed > time.Second {
		t.Fatalf("Shutdown took %v, want about 200ms", elapsed)
	}
	waitClosed(t, c, time.Second) // the server force-closed our connection
	eventually(t, 2*time.Second, func() bool { return ts.srv.ConnCount() == 0 },
		"ConnCount did not return to 0 after a forced shutdown")
}

func TestShutdownTwice(t *testing.T) {
	ts := startServer(t, time.Second, time.Second)

	done := make(chan error, 2)
	go func() {
		done <- ts.srv.Shutdown(context.Background())
		done <- ts.srv.Shutdown(context.Background())
	}()
	for i := 1; i <= 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("Shutdown call %d = %v, want nil", i, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("Shutdown call %d hung", i)
		}
	}
}
