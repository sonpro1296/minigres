// Package echo is a TCP echo server: the Week 2 exercise for minigres.
// Design notes: docs/notes/go-network.md. (Qn) tags refer to the Session A questions.
package echo

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ErrServerClosed is returned by Serve after Shutdown has been called.
var ErrServerClosed = errors.New("echo: server closed")

// Server echoes every byte it reads back to the client.
type Server struct {
	IdleTimeout  time.Duration // client silent this long -> disconnect (Q3)
	WriteTimeout time.Duration // client not draining our writes -> give up (Q3)

	shuttingDown atomic.Bool // set under mu; read without mu in the Accept loop (Q1)

	mu    sync.Mutex            // guards ln, conns, and admission into wg (Q5, Q7, Q8)
	ln    net.Listener          // set by Serve, closed by Shutdown (Q7)
	conns map[net.Conn]struct{} // set of open connections (Q5)
	wg    sync.WaitGroup        // running handle goroutines (Q4)
}

// New returns a Server with the given timeouts.
func New(idle, write time.Duration) *Server {
	// TODO: remember a nil map panics on write.
	return &Server{
		IdleTimeout:  idle,
		WriteTimeout: write,
		conns:        make(map[net.Conn]struct{}),
	}
}

// Serve accepts connections on ln until Shutdown is called or Accept fails.
// It returns ErrServerClosed after Shutdown, otherwise the Accept error.
func (s *Server) Serve(ln net.Listener) error {
	// TODO (Q7): under mu: if already shutting down, close ln and return
	//            ErrServerClosed; otherwise store ln. Check and store in ONE lock.
	// TODO (Q1): loop on the LOCAL ln.Accept(). On error, the flag decides
	//            ErrServerClosed vs the real error.
	// TODO (Q8): admit via track(conn, true); if refused, close conn and continue.
	//            Then start handle in a new goroutine.
	s.mu.Lock()
	if s.shuttingDown.Load() {
		ln.Close()
		s.mu.Unlock()
		return ErrServerClosed
	}
	s.ln = ln
	s.mu.Unlock()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if s.shuttingDown.Load() {
				return ErrServerClosed
			}
			return err
		}

		if !s.track(conn, true) {
			conn.Close()
			continue
		}
		go s.handle(conn)
	}

}

// handle serves one client until it leaves, goes idle, or is force-closed.
func (s *Server) handle(conn net.Conn) {
	// TODO (Q4, Q8): defers, and think about the order they run in:
	//                wg.Done, track(conn, false), conn.Close.
	// TODO (Q3): loop: read deadline -> Read -> write deadline -> Write.
	//            Return on any error, including from Write.
	defer s.wg.Done()
	defer s.track(conn, false)
	defer conn.Close()

	buf := make([]byte, 1024)
	for {
		conn.SetReadDeadline(deadline(s.IdleTimeout))
		n, err := conn.Read(buf)
		if err != nil {
			return
		}

		conn.SetWriteDeadline(deadline(s.WriteTimeout))
		_, err = conn.Write(buf[:n])
		if err != nil {
			return
		}
	}
}

// deadline turns a timeout into an absolute deadline. A timeout of 0 (or less)
// means "no timeout", as in net/http: the zero time.Time disables the deadline.
func deadline(d time.Duration) time.Time {
	if d <= 0 {
		return time.Time{}
	}
	return time.Now().Add(d)
}

// track adds conn to the open set (and counts it in wg), or removes it.
// Adding returns false once shutdown has started.
func (s *Server) track(conn net.Conn, add bool) bool {
	// TODO (Q5, Q8): all under mu. On add: check the flag, add to conns,
	//                wg.Add(1), in the same critical section.
	s.mu.Lock()
	defer s.mu.Unlock()
	if add {
		if s.shuttingDown.Load() {
			return false
		}
		s.conns[conn] = struct{}{}
		s.wg.Add(1)
		return true
	} else {
		delete(s.conns, conn)
		return true
	}
}

// ConnCount reports how many connections are open right now.
func (s *Server) ConnCount() int {
	// TODO (Q5): reads need the lock too.
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

// Shutdown stops accepting, waits for open connections to finish, and
// force-closes whatever is left when ctx expires (returning ctx.Err()).
// Safe to call more than once, and before Serve.
func (s *Server) Shutdown(ctx context.Context) error {
	// TODO (Q1, Q7): under mu: set the flag FIRST, then close s.ln if it is non-nil.
	// TODO (Q4): turn wg.Wait() into a channel you can select on (close, don't send).
	// TODO (Q4, Q5): select on that channel and ctx.Done(). On ctx: lock, close every
	//                conn, unlock, return ctx.Err(). Never wait while holding mu.
	s.mu.Lock()
	s.shuttingDown.Store(true)
	if s.ln != nil {
		s.ln.Close()
	}
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		for conn := range s.conns {
			conn.Close()
		}
		s.mu.Unlock()
		return ctx.Err()
	}
}
