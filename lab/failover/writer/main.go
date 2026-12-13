// Command writer inserts ids 1, 2, 3, ... into acks(id) and records every id whose
// INSERT was acknowledged (Exec returned nil) in a log file. After a failover,
// lab/failover/check-acks.sql compares the log with the table: logged ids missing
// from the table are acknowledged writes that were lost.
//
// Week 4 of minigres. Design decisions are in PROGRESS.md / docs/runbook-failover.md.
//
//	psql ... -f lab/failover/setup.sql
//	PGPASSWORD=... go run ./lab/failover/writer -dsn "postgres://postgres@127.0.0.1:5432/postgres" -log acks.log
//
// The writer stops at the first error whose outcome is unknown (for example the
// primary was killed mid-INSERT), flushes the log, and prints a summary.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func main() {
	dsn := flag.String("dsn", "postgres://postgres@127.0.0.1:5432/postgres", "connection string (password via PGPASSWORD)")
	logPath := flag.String("log", "acks.log", "file for acknowledged ids; must not exist yet")
	flushEvery := flag.Duration("flush", 50*time.Millisecond, "how often the log is fsynced")
	timeout := flag.Duration("timeout", 2*time.Second, "per-INSERT timeout")
	start := flag.Int64("start", 1, "first id")
	maxAcks := flag.Int64("n", 0, "stop after this many acknowledged writes (0 = until stopped)")
	flag.Parse()

	// Ctrl-C or SIGTERM cancels ctx: the loop stops and the log is flushed.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log, err := openAckLog(*logPath)
	if err != nil {
		fatal("open log: %v", err)
	}

	// flushLoop runs until flushCtx is cancelled. Before closing the log we must
	// cancel it AND wait for it to return, so no Flush can run after Close.
	flushCtx, stopFlush := context.WithCancel(ctx)
	flushDone := make(chan struct{})
	go func() {
		defer close(flushDone)
		log.flushLoop(flushCtx, *flushEvery)
	}()
	closeLog := func() error {
		stopFlush()
		<-flushDone
		return log.Close()
	}

	conn, err := pgx.Connect(ctx, *dsn)
	if err != nil {
		closeLog()
		fatal("connect: %v", err)
	}
	defer conn.Close(context.Background())

	sum := run(ctx, conn, log, *start, *maxAcks, *timeout)

	// The log must be on disk before we report anything: stop the flusher, then
	// do the final flush + fsync + close.
	if err := closeLog(); err != nil {
		fatal("close log: %v (acknowledged ids may be missing from the log!)", err)
	}
	sum.print()
	if sum.stopErr != nil {
		os.Exit(1)
	}
}

// ---------------------------------------------------------------------------
// The write loop
// ---------------------------------------------------------------------------

type summary struct {
	acked     int64         // ids logged as acknowledged
	lastAcked int64         // highest acknowledged id (0 if none)
	unknownID int64         // id whose outcome is unknown when we stopped (0 if none)
	stopErr   error         // why we stopped (nil = Ctrl-C or -n reached)
	elapsed   time.Duration // total time of the loop
}

// run inserts ids from start upward until ctx is cancelled, maxAcks writes are acked,
// or an error makes the outcome unknown.
func run(ctx context.Context, conn *pgx.Conn, log *ackLog, start, maxAcks int64, timeout time.Duration) summary {
	// Every id before the current one was acknowledged and logged (any other
	// outcome stops the loop), so id - start is the acknowledged count.
	startTime := time.Now()

	for id := start; ; id++ {
		if ctx.Err() != nil {
			return summary{
				acked:     id - start,
				lastAcked: id - 1,
				stopErr:   nil,
				elapsed:   time.Since(startTime),
			}
		}
		if maxAcks > 0 && id-start >= maxAcks {
			return summary{
				acked:     maxAcks,
				lastAcked: id - 1,
				stopErr:   nil,
				elapsed:   time.Since(startTime),
			}
		}

		insertCtx, cancel := context.WithTimeout(ctx, timeout)
		_, err := conn.Exec(insertCtx, "INSERT INTO acks(id) VALUES ($1)", id)
		cancel()

		switch classify(err) {
		case acked:
			if err := log.Record(id); err != nil {
				// Postgres acknowledged id, but it is NOT in the log, and earlier
				// unflushed ids may be missing too: the log is no longer evidence.
				return summary{
					acked:     id - start,
					lastAcked: id - 1,
					stopErr:   fmt.Errorf("log broken, results not trustworthy: %w", err),
					elapsed:   time.Since(startTime),
				}
			}
		case rejected:
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) {
				fmt.Fprintf(os.Stderr, "rejected (SQLSTATE %s): %s\n", pgErr.Code, pgErr.Message)
			} else {
				fmt.Fprintf(os.Stderr, "rejected: %v\n", err)
			}
			return summary{
				acked:     id - start,
				lastAcked: id - 1,
				stopErr:   fmt.Errorf("rejected: %w", err),
				elapsed:   time.Since(startTime),
			}
		case notSent:
			if ctx.Err() != nil {
				return summary{
					acked:     id - start,
					lastAcked: id - 1,
					stopErr:   nil,
					elapsed:   time.Since(startTime),
				}
			}
			return summary{
				acked:     id - start,
				lastAcked: id - 1,
				stopErr:   fmt.Errorf("not sent: %w", err),
				elapsed:   time.Since(startTime),
			}
		case unknown:
			if ctx.Err() != nil {
				return summary{
					acked:     id - start,
					lastAcked: id - 1,
					unknownID: id,
					stopErr:   nil,
					elapsed:   time.Since(startTime),
				}
			}
			return summary{
				acked:     id - start,
				lastAcked: id - 1,
				unknownID: id,
				stopErr:   fmt.Errorf("unknown outcome: %w", err),
				elapsed:   time.Since(startTime),
			}
		}
	}
}

// outcome is what an Exec error means for the experiment (Session B design).
type outcome int

const (
	acked    outcome = iota // err == nil: committed and acknowledged -> log it
	rejected                // *pgconn.PgError: the server said no -> not committed
	notSent                 // pgconn.SafeToRetry(err): never reached the server -> not committed
	unknown                 // anything else: may or may not have committed -> never log
)

func classify(err error) outcome {
	// nil -> acked; PgError (ERROR) -> rejected; SafeToRetry -> notSent; else -> unknown.
	// A PgError with severity ERROR means the statement failed: for one auto-committed
	// INSERT, nothing was committed. FATAL/PANIC means the server is dropping the
	// connection (e.g. shutting down), possibly after the commit was written locally,
	// so those fall through to unknown.
	var pgErr *pgconn.PgError
	if err == nil {
		return acked
	}
	if errors.As(err, &pgErr) && pgErr.Severity == "ERROR" {
		return rejected
	}
	if pgconn.SafeToRetry(err) {
		return notSent
	}
	return unknown
}

func (s summary) print() {
	// This output goes into the runbook, so keep it easy to read and paste.
	fmt.Printf("Acknowledged writes: %d\n", s.acked)
	if s.lastAcked > 0 {
		fmt.Printf("Last acknowledged id: %d\n", s.lastAcked)
	} else {
		fmt.Println("No acknowledged writes.")
	}
	if s.unknownID > 0 {
		fmt.Printf("Unknown outcome for id: %d\n", s.unknownID)
	}
	fmt.Printf("Elapsed time: %v\n", s.elapsed)
	if s.elapsed > 0 {
		writesPerSecond := float64(s.acked) / s.elapsed.Seconds()
		fmt.Printf("Writes per second: %.2f\n", writesPerSecond)
	}
	if s.stopErr != nil {
		fmt.Printf("Stopped due to error: %v\n", s.stopErr)
	} else {
		fmt.Println("Stopped normally (Ctrl-C or max acknowledged writes reached).")
	}
}

// ---------------------------------------------------------------------------
// The ack log: one id per line, fsynced in batches (Session B design)
// ---------------------------------------------------------------------------

// ackLog buffers acknowledged ids in memory and fsyncs them every flush interval
// and on Close. A crash of the WRITER loses at most one interval of ids from the
// log, which would UNDER-count lost writes: say so in the runbook.
type ackLog struct {
	mu  sync.Mutex // Record (loop) and Flush (flushLoop) run in different goroutines
	f   *os.File
	w   *bufio.Writer
	err error // first flush/sync failure; once set, the log is broken for good (guarded by mu)
}

// openAckLog creates path, failing if it already exists, so two runs can never
// be mixed in one log by accident.
func openAckLog(path string) (*ackLog, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return nil, err
	}
	writer := bufio.NewWriter(file)

	return &ackLog{
		f: file,
		w: writer,
	}, nil
}

// Record buffers one acknowledged id. It is NOT on disk until the next Flush.
func (l *ackLog) Record(id int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err // the log is broken: refuse, so the writer stops
	}

	_, err := l.w.WriteString(fmt.Sprintf("%d\n", id))
	if err != nil {
		return err
	}
	return nil
}

// Flush writes the buffer to the file and fsyncs it.
func (l *ackLog) Flush() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.err != nil {
		return l.err
	}
	if err := l.w.Flush(); err != nil {
		l.err = err
		return err
	}
	if err := l.f.Sync(); err != nil {
		l.err = err
		return err
	}
	return nil
}

// flushLoop calls Flush every interval until ctx is done.
func (l *ackLog) flushLoop(ctx context.Context, every time.Duration) {
	// On a flush error, Flush has already set the sticky l.err, so Record will
	// refuse and the writer stops; there is nothing left to do here but return.
	ticker := time.NewTicker(every)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			if err := l.Flush(); err != nil {
				fmt.Fprintf(os.Stderr, "flushLoop: flush error: %v\n", err)
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// Close flushes (fsyncs) one last time and closes the file.
func (l *ackLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.err != nil {
		l.f.Close()  // still release the file...
		return l.err // ...but report the original failure, not a new one
	}
	if err := l.w.Flush(); err != nil {
		l.f.Close()
		return err
	}
	if err := l.f.Sync(); err != nil {
		l.f.Close()
		return err
	}
	if err := l.f.Close(); err != nil {
		return err
	}
	return nil
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "writer: "+format+"\n", args...)
	os.Exit(1)
}
