// Command migrate copies the firm's SQLite database into Postgres (Neon) and
// verifies the copy row by row.
//
//	migrate -from ./backup-dir            # copy into $DATABASE_URL, then verify
//	migrate -from ./backup-dir -verify    # verify only
//	migrate -from ./backup-dir -reset     # empty every firm table in the target first
//
// The source is opened read-only; run it on a copy of firm.db taken while the
// firm is stopped. Rows are streamed with COPY inside one transaction, so a
// failure leaves the target unchanged. LLM prompt and response bodies and a
// cycle's stage records move out of the documents into their own columns, as
// the store keeps them.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"cryptofirm/internal/store"

	"github.com/jackc/pgx/v5"
	_ "modernc.org/sqlite"
)

// table describes how one SQLite table maps to Postgres. cols are the
// target columns in order; src is the SELECT list on the source (legacy
// files lack some columns, which read as NULL).
type table struct {
	name string
	key  string // primary key column
	cols []string
	// row turns one source row (scanned as cols, before any split) into
	// target values.
	row func(v []any) ([]any, error)
}

var tables = []table{
	{name: "events", key: "id", cols: []string{"id", "ts", "level", "kind", "dept", "agent_id", "cycle_id", "message", "data"}, row: eventRow},
	{name: "llm_calls", key: "id", cols: []string{"id", "ts", "cycle_id", "agent_id", "model", "stage", "status", "cost_usd", "duration_ms", "doc", "system_prompt", "prompt", "response"}, row: llmRow},
	{name: "cycles", key: "id", cols: []string{"id", "started_at", "status", "updated_at", "doc", "stages"}, row: cycleRow},
	{name: "forecasts", key: "id", cols: []string{"id", "cycle_id", "coin", "created_at", "resolved", "updated_at", "doc"}, row: forecastRow},
	{name: "proposals", key: "id", cols: []string{"id", "cycle_id", "coin", "status", "created_at", "updated_at", "doc"}, row: plainRow},
	{name: "orders", key: "id", cols: []string{"id", "cycle_id", "coin", "ts", "updated_at", "doc"}, row: plainRow},
	{name: "trades", key: "id", cols: []string{"id", "coin", "closed_at", "updated_at", "doc"}, row: plainRow},
	{name: "reports", key: "id", cols: []string{"id", "kind", "agent_id", "ts", "doc"}, row: plainRow},
	{name: "memos", key: "id", cols: []string{"id", "ts", "cycle_id", "from_agent", "to_agent", "kind", "doc"}, row: plainRow},
	{name: "tasks", key: "id", cols: []string{"id", "cycle_id", "from_agent", "to_agent", "status", "updated_at", "doc"}, row: plainRow},
	{name: "equity", key: "ts", cols: []string{"ts", "doc"}, row: plainRow},
	{name: "state", key: "key", cols: []string{"key", "updated_at", "doc"}, row: plainRow},
}

// Defaults for NOT NULL columns that legacy rows may leave NULL.
var defaults = map[string]any{
	"level": "", "kind": "", "dept": "", "agent_id": "", "cycle_id": int64(0), "message": "", "model": "", "stage": "",
	"status": "", "cost_usd": 0.0, "duration_ms": int64(0), "updated_at": int64(0), "coin": "", "from_agent": "", "to_agent": "",
}

func main() {
	from := flag.String("from", "", "directory holding the SQLite firm.db to copy")
	to := flag.String("to", os.Getenv("DATABASE_URL"), "Postgres URL (default $DATABASE_URL)")
	verifyOnly := flag.Bool("verify", false, "only compare the target with the source")
	reset := flag.Bool("reset", false, "empty the target tables before copying")
	flag.Parse()
	if *from == "" || !store.IsPostgres(*to) {
		log.Fatal("usage: migrate -from <dir with firm.db> [-to postgres://…] [-verify] [-reset]")
	}
	src, err := sql.Open("sqlite", "file:"+filepath.Join(*from, "firm.db")+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		log.Fatal(err)
	}
	defer src.Close()

	// Create the schema through the store, exactly as the firm will.
	st, err := store.Open(*to)
	if err != nil {
		log.Fatal(err)
	}
	st.Close()

	ctx := context.Background()
	dst, err := pgx.Connect(ctx, *to)
	if err != nil {
		log.Fatal(err)
	}
	defer dst.Close(ctx)

	if !*verifyOnly {
		start := time.Now()
		if err := copyAll(ctx, src, dst, *reset); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("copied in %s\n", time.Since(start).Round(time.Millisecond))
	}
	start := time.Now()
	if err := verifyAll(ctx, src, dst); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("verified in %s\n", time.Since(start).Round(time.Millisecond))
}

func copyAll(ctx context.Context, src *sql.DB, dst *pgx.Conn, reset bool) error {
	tx, err := dst.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	// Every firm table: the copied ones, plus the live ticks and the
	// Realtime change feed, which start empty after a move.
	all := []string{"ticks", "changes"}
	for _, t := range tables {
		all = append(all, t.name)
	}
	for _, name := range all {
		var n int64
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+name).Scan(&n); err != nil {
			return err
		}
		if n > 0 && !reset {
			return fmt.Errorf("%s already has %d rows in the target; pass -reset to replace them", name, n)
		}
	}
	if reset {
		if _, err := tx.Exec(ctx, "TRUNCATE "+strings.Join(all, ", ")+" RESTART IDENTITY"); err != nil {
			return err
		}
	}
	// The target's triggers write ids into new documents (these already have
	// them) and feed the Realtime change log; neither applies to old rows.
	// DDL is transactional, so a failed copy re-enables them on rollback.
	for _, t := range tables {
		if _, err := tx.Exec(ctx, "ALTER TABLE "+t.name+" DISABLE TRIGGER USER"); err != nil {
			return err
		}
	}
	for _, t := range tables {
		start := time.Now()
		rows, err := selectSource(src, t)
		if err != nil {
			return fmt.Errorf("%s: %w", t.name, err)
		}
		var count int64
		n, err := tx.CopyFrom(ctx, pgx.Identifier{t.name}, t.cols, pgx.CopyFromFunc(func() ([]any, error) {
			if !rows.Next() {
				return nil, rows.Err()
			}
			v, err := scan(rows, t)
			if err != nil {
				return nil, err
			}
			count++
			return t.row(v)
		}))
		rows.Close()
		if err != nil {
			return fmt.Errorf("copy %s: %w", t.name, err)
		}
		fmt.Printf("%-10s %7d rows  %s\n", t.name, n, time.Since(start).Round(time.Millisecond))
		if t.key == "id" {
			if _, err := tx.Exec(ctx, fmt.Sprintf("SELECT setval(pg_get_serial_sequence('%s','id'), GREATEST((SELECT max(id) FROM %s), 1))", t.name, t.name)); err != nil {
				return err
			}
		}
	}
	for _, t := range tables {
		if _, err := tx.Exec(ctx, "ALTER TABLE "+t.name+" ENABLE TRIGGER USER"); err != nil {
			return err
		}
	}
	for _, name := range []string{"ticks", "changes"} {
		var n int64
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+name).Scan(&n); err != nil || n != 0 {
			return fmt.Errorf("%s must be empty after the copy, has %d rows (%v)", name, n, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	_, err = dst.Exec(ctx, "ANALYZE")
	return err
}

// selectSource reads a table's target columns from SQLite in key order;
// columns a legacy file lacks read as NULL.
func selectSource(src *sql.DB, t table) (*sql.Rows, error) {
	have := map[string]bool{}
	cr, err := src.Query("SELECT name FROM pragma_table_info('" + t.name + "')")
	if err != nil {
		return nil, err
	}
	for cr.Next() {
		var n string
		cr.Scan(&n)
		have[n] = true
	}
	cr.Close()
	if len(have) == 0 {
		return nil, errors.New("missing in the source")
	}
	sel := make([]string, len(t.cols))
	for i, c := range t.cols {
		sel[i] = c
		if !have[c] {
			sel[i] = "NULL AS " + c
		}
	}
	return src.Query("SELECT " + strings.Join(sel, ", ") + " FROM " + t.name + " ORDER BY " + t.key)
}

func scan(rows *sql.Rows, t table) ([]any, error) {
	v := make([]any, len(t.cols))
	ptr := make([]any, len(v))
	for i := range v {
		ptr[i] = &v[i]
	}
	if err := rows.Scan(ptr...); err != nil {
		return nil, err
	}
	for i, c := range t.cols {
		if b, ok := v[i].([]byte); ok {
			v[i] = string(b)
		}
		if v[i] == nil {
			if d, ok := defaults[c]; ok {
				v[i] = d
			}
		}
		if s, ok := v[i].(string); ok {
			v[i] = cleanText(s, c)
		}
	}
	return v, nil
}

// cleanText makes a value storable in Postgres: jsonb cannot hold \u0000 and
// text cannot hold NUL bytes or invalid UTF-8.
func cleanText(s, col string) string {
	switch col {
	case "doc", "data", "stages":
		return strings.ReplaceAll(s, `\u0000`, `�`)
	}
	return strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "�")
}

func plainRow(v []any) ([]any, error) { return v, nil }

func eventRow(v []any) ([]any, error) {
	if v[8] == nil || v[8] == "" {
		v[8] = "null"
	}
	return v, nil
}

func forecastRow(v []any) ([]any, error) {
	r, _ := v[4].(int64)
	v[4] = r != 0
	return v, nil
}

// llmRow moves the prompt and response bodies out of a legacy document.
func llmRow(v []any) ([]any, error) {
	doc, err := splitDoc(v[9].(string), "system_prompt", "prompt", "response")
	if err != nil {
		return nil, err
	}
	for i, k := range []string{"system_prompt", "prompt", "response"} {
		if v[10+i] == nil {
			v[10+i] = doc.taken[k]
		}
	}
	v[9] = doc.rest
	return v, nil
}

// cycleRow moves the stage records out of a legacy document.
func cycleRow(v []any) ([]any, error) {
	doc, err := splitDoc(v[4].(string), "stages")
	if err != nil {
		return nil, err
	}
	if v[5] == nil {
		v[5] = doc.raw["stages"]
	}
	v[4] = doc.rest
	return v, nil
}

type split struct {
	rest  string            // the document without the taken string fields (stages becomes null)
	taken map[string]any    // string fields taken out, as strings (nil when absent)
	raw   map[string]string // taken fields as raw JSON
}

func splitDoc(doc string, keys ...string) (split, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(doc), &m); err != nil {
		return split{}, err
	}
	sp := split{taken: map[string]any{}, raw: map[string]string{}}
	for _, k := range keys {
		raw, ok := m[k]
		if !ok {
			sp.taken[k] = nil
			continue
		}
		sp.raw[k] = string(raw)
		var s string
		if json.Unmarshal(raw, &s) == nil {
			sp.taken[k] = s
			delete(m, k) // omitempty fields: the store leaves them out
		} else {
			m[k] = json.RawMessage("null") // stages: the store writes null
		}
	}
	b, err := json.Marshal(m)
	sp.rest = string(b)
	return sp, err
}

// verifyAll compares every row of every table: counts, keys, columns and
// documents (as parsed JSON, with the split-out fields merged back).
func verifyAll(ctx context.Context, src *sql.DB, dst *pgx.Conn) error {
	bad := 0
	for _, t := range tables {
		rows, err := selectSource(src, t)
		if err != nil {
			return err
		}
		srcRows := map[string][]any{}
		for rows.Next() {
			v, err := scan(rows, t)
			if err != nil {
				rows.Close()
				return err
			}
			srcRows[fmt.Sprint(v[0])] = v
		}
		rows.Close()

		sel := make([]string, len(t.cols))
		for i, c := range t.cols {
			sel[i] = c
			if c == "doc" || c == "data" || c == "stages" {
				sel[i] = c + "::text"
			}
		}
		pr, err := dst.Query(ctx, "SELECT "+strings.Join(sel, ", ")+" FROM "+t.name)
		if err != nil {
			return err
		}
		seen, mismatched := 0, 0
		for pr.Next() {
			got, err := pr.Values()
			if err != nil {
				pr.Close()
				return err
			}
			key := fmt.Sprint(got[0])
			want, ok := srcRows[key]
			if !ok {
				mismatched++
				continue
			}
			seen++
			if !sameRow(t, want, got) {
				mismatched++
				if mismatched <= 3 {
					fmt.Printf("  %s %s differs\n", t.name, key)
				}
			}
		}
		pr.Close()
		status := "ok"
		if seen != len(srcRows) || mismatched > 0 {
			status = "MISMATCH"
			bad++
		}
		fmt.Printf("verify %-10s source %7d  target matched %7d  differing %d  %s\n", t.name, len(srcRows), seen, mismatched, status)
	}
	if bad > 0 {
		return fmt.Errorf("%d tables differ", bad)
	}
	return nil
}

func sameRow(t table, want, got []any) bool {
	var srcDoc, dstDoc any
	hasDoc := false
	split := map[string]any{} // fields the store keeps beside the document
	for i, c := range t.cols {
		w, g := want[i], got[i]
		switch c {
		case "doc":
			hasDoc = true
			json.Unmarshal([]byte(w.(string)), &srcDoc)
			json.Unmarshal([]byte(g.(string)), &dstDoc)
		case "data":
			if !sameJSON(w, g) {
				return false
			}
		case "system_prompt", "prompt", "response":
			if s, ok := g.(string); ok && s != "" {
				split[c] = s
			}
		case "stages":
			var v any
			if s, ok := g.(string); ok {
				json.Unmarshal([]byte(s), &v)
			}
			split[c] = v
		case "resolved":
			r, _ := w.(int64)
			if (r != 0) != g.(bool) {
				return false
			}
		case "updated_at":
			// legacy rows have none
		default:
			if fmt.Sprint(w) != fmt.Sprint(g) {
				return false
			}
		}
	}
	if !hasDoc {
		return true
	}
	// Merge the split-out fields back, as the store does on read.
	if d, ok := dstDoc.(map[string]any); ok {
		for k, v := range split {
			d[k] = v
		}
	}
	return reflect.DeepEqual(srcDoc, dstDoc)
}

func sameJSON(a, b any) bool {
	var x, y any
	json.Unmarshal([]byte(fmt.Sprint(a)), &x)
	json.Unmarshal([]byte(fmt.Sprint(b)), &y)
	return reflect.DeepEqual(x, y)
}
