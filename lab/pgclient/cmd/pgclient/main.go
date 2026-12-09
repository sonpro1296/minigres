// Command pgclient runs one query against Postgres with no driver.
//
//	go run ./lab/pgclient/cmd/pgclient -addr 127.0.0.1:5432 -user postgres "SELECT 1"
//	go run ./lab/pgclient/cmd/pgclient "SELECT generate_series(1,1000)"
//	go run ./lab/pgclient/cmd/pgclient "SELEC 1"    # prints the SQLSTATE
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/sonpro1296/minigres/lab/pgclient"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:5432", "server address")
	user := flag.String("user", "postgres", "user name")
	db := flag.String("db", "postgres", "database name")
	timeout := flag.Duration("timeout", 5*time.Second, "dial timeout")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, `usage: pgclient [flags] "SQL"`)
		os.Exit(2)
	}

	conn, err := pgclient.Connect(*addr, *user, *db, *timeout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "connect:", err)
		os.Exit(1)
	}
	defer conn.Close()

	results, err := conn.Query(flag.Arg(0))
	for _, r := range results {
		printResult(r)
	}
	if err != nil {
		var pgErr *pgclient.PgError
		if errors.As(err, &pgErr) {
			fmt.Fprintf(os.Stderr, "ERROR %s (SQLSTATE %s): %s\n", pgErr.Severity, pgErr.Code, pgErr.Message)
		} else {
			fmt.Fprintln(os.Stderr, "query:", err)
		}
		conn.Close()
		os.Exit(1)
	}
}

// printResult prints a result roughly like psql does.
func printResult(r *pgclient.Result) {
	if len(r.Columns) > 0 {
		names := make([]string, len(r.Columns))
		for i, c := range r.Columns {
			names[i] = c.Name
		}
		fmt.Println(strings.Join(names, " | "))
		for _, row := range r.Rows {
			vals := make([]string, len(row))
			for i, v := range row {
				if v.Valid {
					vals[i] = v.String
				} else {
					vals[i] = "NULL"
				}
			}
			fmt.Println(strings.Join(vals, " | "))
		}
	}
	fmt.Printf("(%s)\n", r.Tag)
}
