// Command diagnostics reads operational evidence from one Axottle project.
// It has no network clients other than PostgreSQL. Cancellation is a separate,
// explicitly requested operation on the exact reviewed queue of removed nodes.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
)

type report struct {
	Project  string            `json:"project"`
	AsOf     time.Time         `json:"as_of"`
	Queue    []task            `json:"removed_node_tasks"`
	Review   string            `json:"review,omitempty"`
	Canceled int               `json:"canceled"`
	Routes   []json.RawMessage `json:"route_windows,omitempty"`
	Binding  json.RawMessage   `json:"binding,omitempty"`
}

func inspect(ctx context.Context, db *sql.DB, project, node, approval string) (*report, error) {
	if project == "" || (approval != "" && node != "") {
		return nil, errors.New("specify one project; cancellation cannot be combined with node inspection")
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: approval == "", Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	r := &report{Project: project}
	if err = tx.QueryRowContext(ctx, "SELECT now() FROM projects WHERE id=$1", project).Scan(&r.AsOf); err != nil {
		return nil, err
	}
	if err = r.reviewQueue(ctx, tx, approval); err != nil {
		return nil, err
	}
	if approval == "" {
		if node != "" {
			var binding []byte
			if err = tx.QueryRowContext(ctx, bindingSQL, project, node).Scan(&binding); err != nil {
				return nil, err
			}
			r.Binding = binding
		}
		rows, err := tx.QueryContext(ctx, routesSQL, project)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var group []byte
			if err = rows.Scan(&group); err != nil {
				return nil, err
			}
			r.Routes = append(r.Routes, group)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return r, nil
}

func run() error {
	project := flag.String("project", "", "exact project ID")
	node := flag.String("node", "", "optional node ID for dependency review")
	approval := flag.String("cancel-reviewed", "", "cancel eligible removed-node tasks from this exact review digest")
	flag.Parse()
	if flag.NArg() != 0 || os.Getenv("AXOTTLE_DB_URL") == "" {
		return errors.New("use AXOTTLE_DB_URL and -project")
	}
	db, err := sql.Open("pgx", os.Getenv("AXOTTLE_DB_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r, err := inspect(ctx, db, *project, *node, *approval)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

func main() {
	if err := run(); err != nil {
		// Do not print a driver error containing the connection string or SQL data.
		var pg *pgconn.PgError
		switch {
		case errors.Is(err, errChanged):
			fmt.Fprintln(os.Stderr, errChanged)
		case errors.Is(err, sql.ErrNoRows):
			fmt.Fprintln(os.Stderr, "project or node not found in scope")
		case errors.As(err, &pg):
			fmt.Fprintln(os.Stderr, "database error", pg.Code)
		default:
			fmt.Fprintln(os.Stderr, "diagnostics failed; check flags, AXOTTLE_DB_URL and database availability")
		}
		os.Exit(1)
	}
}
