// Package store persists the firm's records in SQLite. Most records are
// stored as JSON documents with a few indexed columns for filtering.
package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cryptofirm/internal/model"

	_ "modernc.org/sqlite"
)

// Store has one writer connection and a pool of readers. In WAL mode readers
// never wait for the writer, so the dashboard stays responsive while agents
// write.
type Store struct {
	db *sql.DB // the single writer
	rd *sql.DB // read-only pool
	mu sync.Mutex
}

const schema = `
CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, level TEXT, kind TEXT,
  dept TEXT, agent_id TEXT, cycle_id INTEGER, message TEXT, data TEXT);
CREATE INDEX IF NOT EXISTS ev_agent ON events(agent_id, id);
CREATE INDEX IF NOT EXISTS ev_cycle ON events(cycle_id, id);
CREATE INDEX IF NOT EXISTS ev_dept ON events(dept, id);

CREATE TABLE IF NOT EXISTS llm_calls (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, cycle_id INTEGER, agent_id TEXT,
  model TEXT, stage TEXT, status TEXT, cost_usd REAL, duration_ms INTEGER, doc TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS llm_agent ON llm_calls(agent_id, id);
CREATE INDEX IF NOT EXISTS llm_cycle ON llm_calls(cycle_id, id);

CREATE TABLE IF NOT EXISTS cycles (id INTEGER PRIMARY KEY AUTOINCREMENT, started_at INTEGER, status TEXT, doc TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS forecasts (id INTEGER PRIMARY KEY AUTOINCREMENT, cycle_id INTEGER, coin TEXT, created_at INTEGER, resolved INTEGER DEFAULT 0, doc TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS fc_resolved ON forecasts(resolved, id);
CREATE TABLE IF NOT EXISTS proposals (id INTEGER PRIMARY KEY AUTOINCREMENT, cycle_id INTEGER, coin TEXT, status TEXT, created_at INTEGER, doc TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS orders (id INTEGER PRIMARY KEY AUTOINCREMENT, cycle_id INTEGER, coin TEXT, ts INTEGER, doc TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS trades (id INTEGER PRIMARY KEY AUTOINCREMENT, coin TEXT, closed_at INTEGER, doc TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS reports (id INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT, agent_id TEXT, ts INTEGER, doc TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS memos (
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER, cycle_id INTEGER, from_agent TEXT, to_agent TEXT,
  kind TEXT, doc TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS memo_to ON memos(to_agent, id);
CREATE INDEX IF NOT EXISTS memo_from ON memos(from_agent, id);
CREATE TABLE IF NOT EXISTS tasks (id INTEGER PRIMARY KEY AUTOINCREMENT, cycle_id INTEGER, from_agent TEXT, to_agent TEXT, status TEXT, doc TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS task_to ON tasks(to_agent, id);
CREATE TABLE IF NOT EXISTS equity (ts INTEGER PRIMARY KEY, doc TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS state (key TEXT PRIMARY KEY, doc TEXT NOT NULL);
`

// Pragmas for every connection. synchronous=OFF means SQLite never calls
// fsync: commits and WAL checkpoints hand pages to the OS and return. A crash
// of the firm process or the container loses nothing (the OS still writes the
// pages out); only a kernel panic or power loss before the OS flushes could
// lose recent writes or damage the file.
const pragmas = "_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(OFF)" +
	"&_pragma=temp_store(MEMORY)&_pragma=mmap_size(268435456)"

func Open(dir string) (*Store, error) {
	path := "file:" + filepath.Join(dir, "firm.db") + "?" + pragmas
	db, err := sql.Open("sqlite", path+"&_pragma=cache_size(-32768)&_pragma=journal_size_limit(67108864)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetConnMaxIdleTime(0)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	rd, err := sql.Open("sqlite", path+"&_pragma=cache_size(-16384)&_pragma=query_only(1)")
	if err != nil {
		db.Close()
		return nil, err
	}
	rd.SetMaxOpenConns(6)
	rd.SetMaxIdleConns(6)
	rd.SetConnMaxIdleTime(0)
	return &Store{db: db, rd: rd}, nil
}

func (s *Store) Close() error {
	s.rd.Close()
	return s.db.Close()
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ---------- events ----------

type EventFilter struct {
	Level   string
	Kind    string
	Dept    string
	AgentID string
	CycleID int64
	Query   string
	Before  int64
	After   int64
	Limit   int
}

func (s *Store) AddEvent(e *model.Event) error {
	data := string(e.Data)
	if data == "" {
		data = "null"
	}
	res, err := s.db.Exec(`INSERT INTO events(ts,level,kind,dept,agent_id,cycle_id,message,data) VALUES(?,?,?,?,?,?,?,?)`,
		ms(e.TS), e.Level, e.Kind, e.Dept, e.AgentID, e.CycleID, e.Message, data)
	if err != nil {
		return err
	}
	e.ID, _ = res.LastInsertId()
	return nil
}

func (s *Store) ListEvents(f EventFilter) ([]model.Event, error) {
	var where []string
	var args []any
	add := func(cond string, v any) { where = append(where, cond); args = append(args, v) }
	if f.Level != "" {
		levels := strings.Split(f.Level, ",")
		ph := strings.TrimSuffix(strings.Repeat("?,", len(levels)), ",")
		where = append(where, "level IN ("+ph+")")
		for _, l := range levels {
			args = append(args, l)
		}
	}
	if f.Kind != "" {
		add("kind = ?", f.Kind)
	}
	if f.Dept != "" {
		add("dept = ?", f.Dept)
	}
	if f.AgentID != "" {
		add("agent_id = ?", f.AgentID)
	}
	if f.CycleID > 0 {
		add("cycle_id = ?", f.CycleID)
	}
	if f.Query != "" {
		add("message LIKE ?", "%"+f.Query+"%")
	}
	if f.Before > 0 {
		add("id < ?", f.Before)
	}
	if f.After > 0 {
		add("id > ?", f.After)
	}
	q := "SELECT id,ts,level,kind,dept,agent_id,cycle_id,message,data FROM events"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit(f.Limit, 100, 1000))
	rows, err := s.rd.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Event{}
	for rows.Next() {
		var e model.Event
		var ts int64
		var data string
		if err := rows.Scan(&e.ID, &ts, &e.Level, &e.Kind, &e.Dept, &e.AgentID, &e.CycleID, &e.Message, &data); err != nil {
			return nil, err
		}
		e.TS = time.UnixMilli(ts)
		if data != "" && data != "null" {
			e.Data = json.RawMessage(data)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func limit(n, def, max int) int {
	if n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

// ---------- llm calls ----------

func (s *Store) AddLLMCall(c *model.LLMCall) error {
	return s.insertDoc(`INSERT INTO llm_calls(ts,cycle_id,agent_id,model,stage,status,cost_usd,duration_ms,doc) VALUES(?,?,?,?,?,?,?,?,'{}')`,
		[]any{ms(c.TS), c.CycleID, c.AgentID, c.Model, c.Stage, c.Status, c.CostUSD, c.DurationMS},
		func(id int64) { c.ID = id }, func() any { return c }, "llm_calls")
}

type LLMFilter struct {
	AgentID string
	CycleID int64
	Model   string
	Before  int64
	Limit   int
}

// ListLLMCalls returns calls without the (large) prompt and response bodies.
func (s *Store) ListLLMCalls(f LLMFilter) ([]model.LLMCall, error) {
	var where []string
	var args []any
	if f.AgentID != "" {
		where, args = append(where, "agent_id = ?"), append(args, f.AgentID)
	}
	if f.CycleID > 0 {
		where, args = append(where, "cycle_id = ?"), append(args, f.CycleID)
	}
	if f.Model != "" {
		where, args = append(where, "model = ?"), append(args, f.Model)
	}
	if f.Before > 0 {
		where, args = append(where, "id < ?"), append(args, f.Before)
	}
	q := "SELECT json_remove(doc,'$.system_prompt','$.prompt','$.response') FROM llm_calls"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit(f.Limit, 50, 500))
	rows, err := s.rd.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.LLMCall{}
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		var c model.LLMCall
		if json.Unmarshal([]byte(doc), &c) == nil {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetLLMCall(id int64) (*model.LLMCall, error) {
	var doc string
	if err := s.rd.QueryRow(`SELECT doc FROM llm_calls WHERE id=?`, id).Scan(&doc); err != nil {
		return nil, err
	}
	var c model.LLMCall
	return &c, json.Unmarshal([]byte(doc), &c)
}

type AgentStats struct {
	Calls      int     `json:"calls"`
	Errors     int     `json:"errors"`
	CostUSD    float64 `json:"cost_usd"`
	AvgMS      float64 `json:"avg_ms"`
	LastCallAt int64   `json:"last_call_at"`
}

func (s *Store) AgentStats() (map[string]AgentStats, error) {
	rows, err := s.rd.Query(`SELECT agent_id, COUNT(*), SUM(CASE WHEN status='error' THEN 1 ELSE 0 END),
		COALESCE(SUM(cost_usd),0), COALESCE(AVG(duration_ms),0), MAX(ts) FROM llm_calls GROUP BY agent_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]AgentStats{}
	for rows.Next() {
		var id string
		var st AgentStats
		if err := rows.Scan(&id, &st.Calls, &st.Errors, &st.CostUSD, &st.AvgMS, &st.LastCallAt); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

type Usage struct {
	Calls   int                `json:"calls"`
	Errors  int                `json:"errors"`
	CostUSD float64            `json:"cost_usd"`
	AvgMS   float64            `json:"avg_ms"`
	ByModel map[string]int     `json:"by_model"`
	CostBy  map[string]float64 `json:"cost_by_model"`
}

func (s *Store) UsageSince(since time.Time) (Usage, error) {
	u := Usage{ByModel: map[string]int{}, CostBy: map[string]float64{}}
	rows, err := s.rd.Query(`SELECT model, COUNT(*), SUM(CASE WHEN status='error' THEN 1 ELSE 0 END),
		COALESCE(SUM(cost_usd),0), COALESCE(SUM(duration_ms),0) FROM llm_calls WHERE ts >= ? GROUP BY model`, ms(since))
	if err != nil {
		return u, err
	}
	defer rows.Close()
	var totalMS float64
	for rows.Next() {
		var m string
		var n, e int
		var c, d float64
		if err := rows.Scan(&m, &n, &e, &c, &d); err != nil {
			return u, err
		}
		u.Calls += n
		u.Errors += e
		u.CostUSD += c
		totalMS += d
		u.ByModel[m] = n
		u.CostBy[m] = c
	}
	if u.Calls > 0 {
		u.AvgMS = totalMS / float64(u.Calls)
	}
	return u, rows.Err()
}

// ---------- generic JSON documents ----------

// insertDoc inserts a row to learn its id, then stores the document (which
// carries that id) in the same transaction, so the row reaches the WAL once.
func (s *Store) insertDoc(q string, args []any, set func(id int64), doc func() any, table string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(q, args...)
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	set(id)
	if _, err = tx.Exec("UPDATE "+table+" SET doc=? WHERE id=?", mustJSON(doc()), id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) getDoc(table string, id int64, v any) error {
	var doc string
	if err := s.rd.QueryRow("SELECT doc FROM "+table+" WHERE id=?", id).Scan(&doc); err != nil {
		return err
	}
	return json.Unmarshal([]byte(doc), v)
}

func listDocs[T any](s *Store, q string, args ...any) ([]T, error) {
	rows, err := s.rd.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		var doc string
		if err := rows.Scan(&doc); err != nil {
			return nil, err
		}
		var v T
		if json.Unmarshal([]byte(doc), &v) == nil {
			out = append(out, v)
		}
	}
	return out, rows.Err()
}

// ---------- cycles ----------

func (s *Store) CreateCycle(c *model.Cycle) error {
	return s.insertDoc(`INSERT INTO cycles(started_at,status,doc) VALUES(?,?,'{}')`, []any{ms(c.StartedAt), c.Status},
		func(id int64) { c.ID = id }, func() any { return c }, "cycles")
}

func (s *Store) SaveCycle(c *model.Cycle) error {
	_, err := s.db.Exec(`UPDATE cycles SET status=?, doc=? WHERE id=?`, c.Status, mustJSON(c), c.ID)
	return err
}

func (s *Store) GetCycle(id int64) (*model.Cycle, error) {
	var c model.Cycle
	return &c, s.getDoc("cycles", id, &c)
}

func (s *Store) ListCycles(n int) ([]model.Cycle, error) {
	return listDocs[model.Cycle](s, `SELECT doc FROM cycles ORDER BY id DESC LIMIT ?`, limit(n, 50, 500))
}

// ListCycleSummaries is ListCycles without the per-stage records and outputs,
// which the cycles table does not show (a full cycle document is up to ~250 KB).
func (s *Store) ListCycleSummaries(n int) ([]model.Cycle, error) {
	return listDocs[model.Cycle](s, `SELECT json_remove(doc,'$.stages') FROM cycles ORDER BY id DESC LIMIT ?`, limit(n, 50, 500))
}

func (s *Store) CountCycles() int {
	var n int
	s.rd.QueryRow(`SELECT COUNT(*) FROM cycles`).Scan(&n)
	return n
}

// MarkInterruptedCycles closes cycles that were running when the process stopped.
func (s *Store) MarkInterruptedCycles() {
	cycles, _ := listDocs[model.Cycle](s, `SELECT doc FROM cycles WHERE status='running'`)
	now := time.Now()
	for i := range cycles {
		c := &cycles[i]
		c.Status = "aborted"
		c.EndedAt = &now
		c.Summary = "Interrupted by a restart of the firm."
		for j := range c.Stages {
			if c.Stages[j].Status == "running" || c.Stages[j].Status == "pending" {
				c.Stages[j].Status = "skipped"
			}
		}
		s.SaveCycle(c)
	}
}

// ---------- forecasts ----------

func (s *Store) CreateForecast(f *model.Forecast) error {
	return s.insertDoc(`INSERT INTO forecasts(cycle_id,coin,created_at,resolved,doc) VALUES(?,?,?,0,'{}')`, []any{f.CycleID, f.Coin, ms(f.CreatedAt)},
		func(id int64) { f.ID = id }, func() any { return f }, "forecasts")
}

func (s *Store) SaveForecast(f *model.Forecast) error {
	res := 0
	if f.Resolved {
		res = 1
	}
	_, err := s.db.Exec(`UPDATE forecasts SET resolved=?, doc=? WHERE id=?`, res, mustJSON(f), f.ID)
	return err
}

func (s *Store) GetForecast(id int64) (*model.Forecast, error) {
	var f model.Forecast
	return &f, s.getDoc("forecasts", id, &f)
}

func (s *Store) ListForecasts(cycleID int64, n int) ([]model.Forecast, error) {
	if cycleID > 0 {
		return listDocs[model.Forecast](s, `SELECT doc FROM forecasts WHERE cycle_id=? ORDER BY id`, cycleID)
	}
	return listDocs[model.Forecast](s, `SELECT doc FROM forecasts ORDER BY id DESC LIMIT ?`, limit(n, 100, 2000))
}

// ListForecastsByResolution returns resolved (true) or unresolved forecasts.
func (s *Store) ListForecastsByResolution(resolved bool, n int) ([]model.Forecast, error) {
	r := 0
	if resolved {
		r = 1
	}
	return listDocs[model.Forecast](s, `SELECT doc FROM forecasts WHERE resolved=? ORDER BY id DESC LIMIT ?`, r, limit(n, 500, 20000))
}

// ---------- proposals ----------

func (s *Store) CreateProposal(p *model.Proposal) error {
	return s.insertDoc(`INSERT INTO proposals(cycle_id,coin,status,created_at,doc) VALUES(?,?,?,?,'{}')`, []any{p.CycleID, p.Coin, p.Status, ms(p.CreatedAt)},
		func(id int64) { p.ID = id }, func() any { return p }, "proposals")
}

func (s *Store) GetProposal(id int64) (*model.Proposal, error) {
	var p model.Proposal
	return &p, s.getDoc("proposals", id, &p)
}

func (s *Store) SaveProposal(p *model.Proposal) error {
	_, err := s.db.Exec(`UPDATE proposals SET status=?, doc=? WHERE id=?`, p.Status, mustJSON(p), p.ID)
	return err
}

func (s *Store) ListProposals(cycleID int64, status string, n int) ([]model.Proposal, error) {
	switch {
	case cycleID > 0:
		return listDocs[model.Proposal](s, `SELECT doc FROM proposals WHERE cycle_id=? ORDER BY id`, cycleID)
	case status != "":
		return listDocs[model.Proposal](s, `SELECT doc FROM proposals WHERE status=? ORDER BY id DESC LIMIT ?`, status, limit(n, 100, 1000))
	}
	return listDocs[model.Proposal](s, `SELECT doc FROM proposals ORDER BY id DESC LIMIT ?`, limit(n, 100, 1000))
}

// ---------- orders & trades ----------

func (s *Store) CreateOrder(o *model.Order) error {
	return s.insertDoc(`INSERT INTO orders(cycle_id,coin,ts,doc) VALUES(?,?,?,'{}')`, []any{o.CycleID, o.Coin, ms(o.TS)},
		func(id int64) { o.ID = id }, func() any { return o }, "orders")
}

func (s *Store) SaveOrder(o *model.Order) error {
	_, err := s.db.Exec(`UPDATE orders SET doc=? WHERE id=?`, mustJSON(o), o.ID)
	return err
}

func (s *Store) ListOrders(cycleID int64, n int) ([]model.Order, error) {
	if cycleID > 0 {
		return listDocs[model.Order](s, `SELECT doc FROM orders WHERE cycle_id=? ORDER BY id`, cycleID)
	}
	return listDocs[model.Order](s, `SELECT doc FROM orders ORDER BY id DESC LIMIT ?`, limit(n, 200, 5000))
}

func (s *Store) CreateTrade(t *model.Trade) error {
	return s.insertDoc(`INSERT INTO trades(coin,closed_at,doc) VALUES(?,?,'{}')`, []any{t.Coin, ms(t.ClosedAt)},
		func(id int64) { t.ID = id }, func() any { return t }, "trades")
}

func (s *Store) GetTrade(id int64) (*model.Trade, error) {
	var t model.Trade
	return &t, s.getDoc("trades", id, &t)
}

func (s *Store) SaveTrade(t *model.Trade) error {
	_, err := s.db.Exec(`UPDATE trades SET doc=? WHERE id=?`, mustJSON(t), t.ID)
	return err
}

func (s *Store) ListTrades(n int) ([]model.Trade, error) {
	return listDocs[model.Trade](s, `SELECT doc FROM trades ORDER BY id DESC LIMIT ?`, limit(n, 500, 10000))
}

// ---------- reports ----------

func (s *Store) CreateReport(r *model.Report) error {
	return s.insertDoc(`INSERT INTO reports(kind,agent_id,ts,doc) VALUES(?,?,?,'{}')`, []any{r.Kind, r.AgentID, ms(r.TS)},
		func(id int64) { r.ID = id }, func() any { return r }, "reports")
}

func (s *Store) ListReports(kind string, n int) ([]model.Report, error) {
	if kind != "" {
		return listDocs[model.Report](s, `SELECT doc FROM reports WHERE kind=? ORDER BY id DESC LIMIT ?`, kind, limit(n, 50, 500))
	}
	return listDocs[model.Report](s, `SELECT doc FROM reports ORDER BY id DESC LIMIT ?`, limit(n, 50, 500))
}

func (s *Store) GetReport(id int64) (*model.Report, error) {
	var r model.Report
	return &r, s.getDoc("reports", id, &r)
}

// ---------- memos ----------

func (s *Store) CreateMemo(m *model.Memo) error {
	return s.insertDoc(`INSERT INTO memos(ts,cycle_id,from_agent,to_agent,kind,doc) VALUES(?,?,?,?,?,'{}')`,
		[]any{ms(m.TS), m.CycleID, m.From, m.To, m.Kind},
		func(id int64) { m.ID = id }, func() any { return m }, "memos")
}

type MemoFilter struct {
	Agent   string // from or to
	To      string
	Kind    string
	CycleID int64
	AfterID int64
	Before  int64
	Limit   int
}

func (s *Store) ListMemos(f MemoFilter) ([]model.Memo, error) {
	var where []string
	var args []any
	if f.Agent != "" {
		where, args = append(where, "(from_agent = ? OR to_agent = ?)"), append(args, f.Agent, f.Agent)
	}
	if f.To != "" {
		where, args = append(where, "to_agent = ?"), append(args, f.To)
	}
	if f.Kind != "" {
		where, args = append(where, "kind = ?"), append(args, f.Kind)
	}
	if f.CycleID > 0 {
		where, args = append(where, "cycle_id = ?"), append(args, f.CycleID)
	}
	if f.AfterID > 0 {
		where, args = append(where, "id > ?"), append(args, f.AfterID)
	}
	if f.Before > 0 {
		where, args = append(where, "id < ?"), append(args, f.Before)
	}
	q := "SELECT doc FROM memos"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit(f.Limit, 100, 1000))
	return listDocs[model.Memo](s, q, args...)
}

// ---------- tasks ----------

func (s *Store) CreateTask(t *model.Task) error {
	return s.insertDoc(`INSERT INTO tasks(cycle_id,from_agent,to_agent,status,doc) VALUES(?,?,?,?,'{}')`,
		[]any{t.CycleID, t.From, t.To, t.Status},
		func(id int64) { t.ID = id }, func() any { return t }, "tasks")
}

func (s *Store) SaveTask(t *model.Task) error {
	_, err := s.db.Exec(`UPDATE tasks SET status=?, doc=? WHERE id=?`, t.Status, mustJSON(t), t.ID)
	return err
}

func (s *Store) ListTasks(agent string, status string, cycleID int64, n int) ([]model.Task, error) {
	var where []string
	var args []any
	if agent != "" {
		where, args = append(where, "(from_agent = ? OR to_agent = ?)"), append(args, agent, agent)
	}
	if status != "" {
		where, args = append(where, "status = ?"), append(args, status)
	}
	if cycleID > 0 {
		where, args = append(where, "cycle_id = ?"), append(args, cycleID)
	}
	q := "SELECT doc FROM tasks"
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY id DESC LIMIT ?"
	args = append(args, limit(n, 100, 1000))
	return listDocs[model.Task](s, q, args...)
}

// ---------- equity ----------

func (s *Store) AddEquity(p model.EquityPoint) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO equity(ts,doc) VALUES(?,?)`, ms(p.TS), mustJSON(p))
	return err
}

// ListEquity returns points since t, downsampled to at most max points.
func (s *Store) ListEquity(since time.Time, max int) ([]model.EquityPoint, error) {
	pts, err := listDocs[model.EquityPoint](s, `SELECT doc FROM equity WHERE ts >= ? ORDER BY ts`, ms(since))
	if err != nil || max <= 0 || len(pts) <= max {
		return pts, err
	}
	step := float64(len(pts)) / float64(max)
	out := make([]model.EquityPoint, 0, max+1)
	for i := 0.0; int(i) < len(pts); i += step {
		out = append(out, pts[int(i)])
	}
	if last := pts[len(pts)-1]; out[len(out)-1].TS != last.TS {
		out = append(out, last)
	}
	return out, nil
}

// ---------- key/value state ----------

func (s *Store) GetState(key string, v any) (bool, error) {
	var doc string
	err := s.rd.QueryRow(`SELECT doc FROM state WHERE key=?`, key).Scan(&doc)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(doc), v)
}

func (s *Store) SetState(key string, v any) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO state(key,doc) VALUES(?,?)`, key, mustJSON(v))
	return err
}
