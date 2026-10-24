package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"cryptofirm/internal/model"
)

// eachBackend runs fn on SQLite and, when TEST_DATABASE_URL is set, on
// Postgres in a schema of its own that is dropped afterwards.
func eachBackend(t *testing.T, fn func(t *testing.T, s *Store)) {
	t.Run("sqlite", func(t *testing.T) {
		s, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		fn(t, s)
	})
	t.Run("postgres", func(t *testing.T) {
		s := OpenTestPostgres(t)
		fn(t, s)
	})
}

// OpenTestPostgres opens a store on TEST_DATABASE_URL in a fresh schema, or
// skips the test when it is not set.
func OpenTestPostgres(t *testing.T) *Store {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	if prod := os.Getenv("DATABASE_URL"); prod != "" && sameDatabase(base, prod) {
		t.Skip("TEST_DATABASE_URL is the production database (DATABASE_URL); point it at a test branch")
	}
	schema := fmt.Sprintf("firm_test_%d", time.Now().UnixNano())
	admin, err := sql.Open("pgx", base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.Exec("DROP SCHEMA " + schema + " CASCADE")
		admin.Close()
	})
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	s, err := Open(u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	var cur string
	if err := s.queryRow("SELECT current_schema()", nil, &cur); err != nil || cur != schema {
		t.Fatalf("the test store must use its own schema %s, got %q (%v)", schema, cur, err)
	}
	return s
}

func TestDocsRoundTrip(t *testing.T) {
	eachBackend(t, func(t *testing.T, s *Store) {
		c := &model.Cycle{StartedAt: time.Now(), Status: "running", Stages: []model.StageRecord{{Key: "market_data", Output: []byte(`{"coins":41}`)}}}
		if err := s.CreateCycle(c); err != nil || c.ID == 0 {
			t.Fatalf("create cycle: id=%d err=%v", c.ID, err)
		}
		got, err := s.GetCycle(c.ID)
		if err != nil || got.ID != c.ID || len(got.Stages) != 1 || string(got.Stages[0].Output) != `{"coins": 41}` && string(got.Stages[0].Output) != `{"coins":41}` {
			t.Fatalf("a cycle must come back with its id and stages: %+v %v", got, err)
		}
		c.Stages = append(c.Stages, model.StageRecord{Key: "learning"})
		c.Status = "completed"
		if err := s.SaveCycle(c); err != nil {
			t.Fatal(err)
		}
		sums, err := s.ListCycleSummaries(10)
		if err != nil || len(sums) != 1 || sums[0].ID != c.ID || sums[0].Status != "completed" || len(sums[0].Stages) != 0 {
			t.Fatalf("summaries must keep the id and drop stages: %+v %v", sums, err)
		}
		full, _ := s.ListCycles(10)
		if len(full) != 1 || len(full[0].Stages) != 2 {
			t.Fatalf("full cycles must carry their stages: %+v", full)
		}

		call := &model.LLMCall{TS: time.Now(), AgentID: "pm", Model: "m", Status: "ok", Prompt: strings.Repeat("p", 5000), Response: "r", SystemPrompt: "s", Output: []byte(`{"a":1}`)}
		if err := s.AddLLMCall(call); err != nil || call.ID == 0 {
			t.Fatalf("add llm call: %v", err)
		}
		list, err := s.ListLLMCalls(LLMFilter{})
		if err != nil || len(list) != 1 || list[0].ID != call.ID || list[0].Prompt != "" || list[0].Response != "" || list[0].AgentID != "pm" || len(list[0].Output) == 0 {
			t.Fatalf("list must strip bodies and keep metadata: %+v %v", list, err)
		}
		detail, err := s.GetLLMCall(call.ID)
		if err != nil || len(detail.Prompt) != 5000 || detail.Response != "r" || detail.SystemPrompt != "s" || detail.ID != call.ID {
			t.Fatalf("detail must keep the bodies: %+v %v", detail, err)
		}
		stats, err := s.AgentStats()
		if err != nil || stats["pm"].Calls != 1 {
			t.Fatalf("agent stats: %+v %v", stats, err)
		}
		u, err := s.UsageSince(time.Now().Add(-time.Hour))
		if err != nil || u.Calls != 1 || u.ByModel["m"] != 1 {
			t.Fatalf("usage: %+v %v", u, err)
		}
	})
}

// Every document table must store the row's id inside the document.
func TestIDsInsideDocuments(t *testing.T) {
	eachBackend(t, func(t *testing.T, s *Store) {
		f := &model.Forecast{CycleID: 7, Coin: "BTC", CreatedAt: time.Now()}
		p := &model.Proposal{CycleID: 7, Coin: "BTC", Status: "pending", CreatedAt: time.Now()}
		o := &model.Order{CycleID: 7, Coin: "BTC", TS: time.Now()}
		tr := &model.Trade{Coin: "BTC", ClosedAt: time.Now()}
		r := &model.Report{Kind: "daily", AgentID: "ceo", TS: time.Now()}
		tk := &model.Task{CycleID: 7, From: "a", To: "b", Status: "open"}
		for _, err := range []error{s.CreateForecast(f), s.CreateProposal(p), s.CreateOrder(o), s.CreateTrade(tr), s.CreateReport(r), s.CreateTask(tk)} {
			if err != nil {
				t.Fatal(err)
			}
		}
		gf, _ := s.GetForecast(f.ID)
		gp, _ := s.GetProposal(p.ID)
		gt, _ := s.GetTrade(tr.ID)
		gr, _ := s.GetReport(r.ID)
		if gf.ID != f.ID || gp.ID != p.ID || gt.ID != tr.ID || gr.ID != r.ID || f.ID == 0 {
			t.Fatalf("ids: forecast %d/%d proposal %d/%d trade %d/%d report %d/%d", gf.ID, f.ID, gp.ID, p.ID, gt.ID, tr.ID, gr.ID, r.ID)
		}
		ords, _ := s.ListOrders(7, 0)
		ts, _ := s.ListTasks("b", "open", 7, 0)
		if len(ords) != 1 || ords[0].ID != o.ID || len(ts) != 1 || ts[0].ID != tk.ID {
			t.Fatalf("orders %+v tasks %+v", ords, ts)
		}

		f.Resolved = true
		if err := s.SaveForecast(f); err != nil {
			t.Fatal(err)
		}
		res, _ := s.ListForecastsByResolution(true, 0)
		open, _ := s.ListForecastsByResolution(false, 0)
		if len(res) != 1 || len(open) != 0 || !res[0].Resolved {
			t.Fatalf("resolution filter: resolved %d open %d", len(res), len(open))
		}
		p.Status = "approved"
		s.SaveProposal(p)
		if ps, _ := s.ListProposals(0, "approved", 0); len(ps) != 1 || ps[0].ID != p.ID {
			t.Fatalf("proposal status filter: %+v", ps)
		}
		if ps, _ := s.ListProposals(7, "", 0); len(ps) != 1 {
			t.Fatalf("proposal cycle filter: %+v", ps)
		}
	})
}

func TestEventsStateAndEquity(t *testing.T) {
	eachBackend(t, func(t *testing.T, s *Store) {
		for i, msg := range []string{"Bought BTC", "sold eth", "bought SOL\x00 with a NUL"} {
			e := &model.Event{TS: time.Now(), Level: "info", Kind: "trade", Dept: "execution", AgentID: "trader", CycleID: int64(i + 1), Message: msg, Data: []byte(`{"note":"a\u0000b"}`)}
			if err := s.AddEvent(e); err != nil || e.ID == 0 {
				t.Fatalf("add event %q: %v", msg, err)
			}
		}
		got, err := s.ListEvents(EventFilter{Query: "bought"})
		if err != nil || len(got) != 2 {
			t.Fatalf("search must be case-insensitive: %d %v", len(got), err)
		}
		got, _ = s.ListEvents(EventFilter{Level: "info,warn", AgentID: "trader", CycleID: 2})
		if len(got) != 1 || got[0].Message != "sold eth" || len(got[0].Data) == 0 {
			t.Fatalf("filters: %+v", got)
		}

		if ok, _ := s.GetState("missing", &struct{}{}); ok {
			t.Fatal("a missing key must report false")
		}
		for i := 0; i < 3; i++ {
			if err := s.SetState("ledger", map[string]int{"v": i}); err != nil {
				t.Fatal(err)
			}
		}
		var v map[string]int
		if ok, err := s.GetState("ledger", &v); !ok || err != nil || v["v"] != 2 {
			t.Fatalf("state upsert: %v %v %v", ok, err, v)
		}

		t0 := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
		for i := 0; i < 10; i++ {
			s.AddEquity(model.EquityPoint{TS: t0.Add(time.Duration(i) * time.Minute), Equity: float64(100 + i)})
		}
		s.AddEquity(model.EquityPoint{TS: t0, Equity: 99}) // replaces the first point
		pts, err := s.ListEquity(t0, 0)
		if err != nil || len(pts) != 10 || pts[0].Equity != 99 || pts[9].Equity != 109 {
			t.Fatalf("equity: %d points, %v", len(pts), err)
		}
		if pts, _ := s.ListEquity(t0, 4); len(pts) > 5 || pts[len(pts)-1].Equity != 109 {
			t.Fatalf("downsampling must keep the last point: %+v", pts)
		}
	})
}

// Concurrent writers and readers must not fail or lose rows.
func TestConcurrentReadsAndWrites(t *testing.T) {
	eachBackend(t, func(t *testing.T, s *Store) {
		var wg sync.WaitGroup
		errs := make(chan error, 64)
		for w := 0; w < 4; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 25; i++ {
					m := &model.Memo{TS: time.Now(), From: "a", To: "b", Kind: "note"}
					if err := s.CreateMemo(m); err != nil {
						errs <- err
						return
					}
					if err := s.SetState("k", map[string]int{"i": i}); err != nil {
						errs <- err
						return
					}
				}
			}()
		}
		for r := 0; r < 4; r++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 25; i++ {
					if _, err := s.ListMemos(MemoFilter{Limit: 20}); err != nil {
						errs <- err
						return
					}
					var v map[string]int
					if _, err := s.GetState("k", &v); err != nil {
						errs <- err
						return
					}
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatal(err)
		}
		ms, _ := s.ListMemos(MemoFilter{Limit: 1000})
		if len(ms) != 100 {
			t.Fatalf("want 100 memos, got %d", len(ms))
		}
		seen := map[int64]bool{}
		for _, m := range ms {
			if m.ID == 0 || seen[m.ID] {
				t.Fatalf("memo ids must be unique and stored in the doc: %d", m.ID)
			}
			seen[m.ID] = true
		}
		if got, _ := s.ListMemos(MemoFilter{Agent: "b", Limit: 5}); len(got) != 5 {
			t.Fatalf("agent filter: %d", len(got))
		}
	})
}

// A SQLite file in the first layout (bodies and stages inside the documents)
// gains the new columns and still reads correctly.
func TestSQLiteUpgradesOldLayout(t *testing.T) {
	dir := t.TempDir()
	old, err := sql.Open("sqlite", "file:"+dir+"/firm.db")
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`CREATE TABLE llm_calls (id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, cycle_id INTEGER, agent_id TEXT,
		model TEXT, stage TEXT, status TEXT, cost_usd REAL, duration_ms INTEGER, doc TEXT NOT NULL);
		CREATE TABLE cycles (id INTEGER PRIMARY KEY AUTOINCREMENT, started_at INTEGER, status TEXT, doc TEXT NOT NULL);
		CREATE TABLE state (key TEXT PRIMARY KEY, doc TEXT NOT NULL);
		INSERT INTO llm_calls(id,ts,agent_id,status,doc) VALUES(1,1,'pm','ok','{"id":1,"agent_id":"pm","prompt":"old prompt","status":"ok"}');
		INSERT INTO cycles(id,started_at,status,doc) VALUES(1,1,'completed','{"id":1,"status":"completed","stages":[{"key":"market_data"}]}');
		INSERT INTO state(key,doc) VALUES('ledger','{"v":1}');`)
	old.Close()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	c, err := s.GetLLMCall(1)
	if err != nil || c.Prompt != "old prompt" {
		t.Fatalf("old llm call: %+v %v", c, err)
	}
	cy, err := s.GetCycle(1)
	if err != nil || len(cy.Stages) != 1 {
		t.Fatalf("old cycle: %+v %v", cy, err)
	}
	if err := s.SetState("ledger", map[string]int{"v": 2}); err != nil {
		t.Fatal(err)
	}
}

func TestRebindAndJSONText(t *testing.T) {
	if got := rebind("a=? AND b IN (?,?) LIMIT ?"); got != "a=$1 AND b IN ($2,$3) LIMIT $4" {
		t.Fatal(got)
	}
	pg := &Store{pg: true}
	for in, want := range map[string]string{
		`{"a":"x\u0000y"}`:  `{"a":"x\ufffdy"}`,
		`{"a":"x\\u0000y"}`: `{"a":"x\\u0000y"}`, // a literal backslash, not a NUL
		`{"a":"plain"}`:     `{"a":"plain"}`,
	} {
		if got := pg.jsonText(in); got != want {
			t.Errorf("jsonText(%s) = %s, want %s", in, got, want)
		}
	}
	if got := pg.text("a\x00b\xffc"); got != "ab\ufffdc" {
		t.Errorf("text: %q", got)
	}
}

// TestLiveCopyTimings measures list queries on a copy of the production
// database: STORE_BENCH_TARGET=<dir with firm.db, or a postgres URL> go test -run LiveCopy -v
func TestLiveCopyTimings(t *testing.T) {
	target := os.Getenv("STORE_BENCH_TARGET")
	if target == "" {
		t.Skip("STORE_BENCH_TARGET not set")
	}
	s, err := Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	timeIt := func(name string, fn func() error) {
		st := time.Now()
		if err := fn(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Logf("%-28s %v", name, time.Since(st).Round(time.Microsecond))
	}
	timeIt("ListCycles(20)", func() error { _, err := s.ListCycles(20); return err })
	timeIt("ListCycleSummaries(200)", func() error { _, err := s.ListCycleSummaries(200); return err })
	timeIt("GetCycle(latest)", func() error { _, err := s.GetCycle(int64(s.CountCycles())); return err })
	timeIt("ListLLMCalls(50)", func() error { _, err := s.ListLLMCalls(LLMFilter{}); return err })
	timeIt("AgentStats", func() error { _, err := s.AgentStats(); return err })
	timeIt("UsageSince(24h)", func() error { _, err := s.UsageSince(time.Now().Add(-24 * time.Hour)); return err })
	timeIt("ListForecasts(2000)", func() error { _, err := s.ListForecasts(0, 2000); return err })
	timeIt("ListProposals(100)", func() error { _, err := s.ListProposals(0, "", 100); return err })
	timeIt("ListMemos(100)", func() error { _, err := s.ListMemos(MemoFilter{}); return err })
	timeIt("ListEvents(search)", func() error { _, err := s.ListEvents(EventFilter{Query: "regime"}); return err })
	timeIt("ListEquity(7d,400)", func() error { _, err := s.ListEquity(time.Now().Add(-7*24*time.Hour), 400); return err })
	timeIt("GetState(ledger)", func() error { var v any; _, err := s.GetState("ledger", &v); return err })
}

// The read cache must never serve a read older than the last write, and
// repeated reads must come from memory.
func TestReadCache(t *testing.T) {
	eachBackend(t, func(t *testing.T, s *Store) {
		p := &model.Proposal{CycleID: 1, Coin: "ETH", Status: "pending", CreatedAt: time.Now()}
		s.CreateProposal(p)
		if ps, _ := s.ListProposals(0, "", 10); len(ps) != 1 || ps[0].Status != "pending" {
			t.Fatalf("first read: %+v", ps)
		}
		hits := s.CacheStats()["hits"].(uint64)
		if ps, _ := s.ListProposals(0, "", 10); len(ps) != 1 {
			t.Fatal("second read")
		}
		if s.CacheStats()["hits"].(uint64) != hits+1 {
			t.Fatal("a repeated read must be a cache hit")
		}
		p.Status = "approved"
		s.SaveProposal(p)
		if ps, _ := s.ListProposals(0, "", 10); ps[0].Status != "approved" {
			t.Fatal("a read after a write must see the write")
		}
		if g, _ := s.GetProposal(p.ID); g.Status != "approved" {
			t.Fatal("get after write")
		}
		// Callers get their own copies.
		ps, _ := s.ListProposals(0, "", 10)
		ps[0].Coin = "MUTATED"
		if again, _ := s.ListProposals(0, "", 10); again[0].Coin != "ETH" {
			t.Fatal("a caller's change must not reach the cache")
		}

		var ids []int64
		for i := 0; i < 30; i++ {
			q := &model.Proposal{CycleID: 2, Coin: "BTC", CreatedAt: time.Now()}
			s.CreateProposal(q)
			ids = append(ids, q.ID)
		}
		if err := s.Prefetch("proposals", ids); err != nil {
			t.Fatal(err)
		}
		misses := s.CacheStats()["misses"].(uint64)
		for _, id := range ids {
			if g, err := s.GetProposal(id); err != nil || g.ID != id {
				t.Fatalf("prefetched get %d: %v", id, err)
			}
		}
		if s.CacheStats()["misses"].(uint64) != misses {
			t.Fatal("gets after a prefetch must not query")
		}
		if _, err := s.GetProposal(999999); err != sql.ErrNoRows {
			t.Fatalf("missing id: %v", err)
		}

		s.SetState("k", map[string]int{"v": 1})
		var v map[string]int
		s.GetState("k", &v)
		s.SetState("k", map[string]int{"v": 2})
		if s.GetState("k", &v); v["v"] != 2 {
			t.Fatal("state read after write")
		}
	})
}

// A write that lands while a read is running must leave no stale entry.
func TestCacheVersionRace(t *testing.T) {
	c := newDocCache()
	ver := c.version("t") // a reader starts
	c.bump("t")           // a writer commits
	c.put("t", "k", ver, []string{"old"})
	if _, ok := c.get("t", "k"); ok {
		t.Fatal("a result read before a write must not be cached as current")
	}
	c.put("t", "k", c.version("t"), []string{"new"})
	if v, ok := c.get("t", "k"); !ok || v[0] != "new" {
		t.Fatal("a current result must be served")
	}
}

// Postgres writes a small change-feed row for every insert or update of a
// record table (what the dashboard streams over Realtime).
func TestChangeFeed(t *testing.T) {
	s := OpenTestPostgres(t)
	cur, err := s.ChangeCursor()
	if err != nil {
		t.Fatal(err)
	}
	p := &model.Proposal{CycleID: 9, Coin: "SOL", Status: "pending", CreatedAt: time.Now()}
	s.CreateProposal(p)
	p.Status = "approved"
	s.SaveProposal(p)
	s.CreateMemo(&model.Memo{TS: time.Now(), CycleID: 9, From: "pm", To: "cio", Kind: "note"})
	s.SetState("ledger", map[string]int{"v": 1})
	s.SetState("other", map[string]int{"v": 1}) // not fed
	s.AddLLMCall(&model.LLMCall{TS: time.Now(), CycleID: 9, AgentID: "pm", Status: "ok", Prompt: strings.Repeat("x", 300000)})
	type change struct{ tbl, status, coin, agent, to string }
	var got []change
	err = s.query(`SELECT tbl, COALESCE(status,''), COALESCE(coin,''), COALESCE(agent,''), COALESCE(to_agent,'') FROM changes WHERE id > ? ORDER BY id`, []any{cur}, func(rows *sql.Rows) error {
		var c change
		if err := rows.Scan(&c.tbl, &c.status, &c.coin, &c.agent, &c.to); err != nil {
			return err
		}
		got = append(got, c)
		return nil
	})
	want := []change{{"proposals", "pending", "SOL", "", ""}, {"proposals", "approved", "SOL", "", ""}, {"memos", "note", "", "pm", "cio"}, {"state", "ledger", "", "", ""}, {"llm_calls", "ok", "", "pm", ""}}
	if err != nil || fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("feed:\n got  %v\n want %v (%v)", got, want, err)
	}
	if err := s.PruneLive(time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	var left int
	s.queryRow(`SELECT count(*) FROM changes`, nil, &left)
	if left != 0 {
		t.Fatalf("prune must drop old changes, %d left", left)
	}
	// Ids are never reused, so a session started on an empty feed still
	// sees only what comes after.
	if _, err := s.ChangeCursor(); err != nil {
		t.Fatal(err)
	}
}

// The Trade Lifecycle's lookups by proposal, order and review reference.
func TestLifecycleLookups(t *testing.T) {
	eachBackend(t, func(t *testing.T, s *Store) {
		entry := &model.Order{ProposalID: 5, CycleID: 1, Coin: "BTC", TS: time.Now()}
		exit := &model.Order{ProposalID: 5, CycleID: 0, Coin: "BTC", TS: time.Now()}
		other := &model.Order{ProposalID: 6, CycleID: 1, Coin: "ETH", TS: time.Now()}
		for _, o := range []*model.Order{entry, exit, other} {
			if err := s.CreateOrder(o); err != nil {
				t.Fatal(err)
			}
		}
		opened := &model.Trade{Coin: "BTC", ProposalID: 5, OrderID: exit.ID, ClosedAt: time.Now()}
		sold := &model.Trade{Coin: "ETH", ProposalID: 6, OrderID: 777, ClosedAt: time.Now()}
		s.CreateTrade(opened)
		s.CreateTrade(sold)
		s.CreateReport(&model.Report{Kind: "review", Ref: fmt.Sprintf("trade:%d", opened.ID), TS: time.Now()})
		s.CreateReport(&model.Report{Kind: "review", Ref: "trade:999", TS: time.Now()})
		s.CreateReport(&model.Report{Kind: "audit", Ref: fmt.Sprintf("trade:%d", opened.ID), TS: time.Now()})

		if os, err := s.ListOrdersByProposal(5); err != nil || len(os) != 2 || os[0].ID != entry.ID || os[1].ID != exit.ID {
			t.Fatalf("orders by proposal: %+v %v", os, err)
		}
		if os, _ := s.ListOrdersByID([]int64{other.ID, exit.ID, 424242}); len(os) != 2 || os[0].ID != exit.ID {
			t.Fatalf("orders by id: %+v", os)
		}
		if ts, _ := s.ListTradesFor(5, -1); len(ts) != 1 || ts[0].ID != opened.ID {
			t.Fatalf("trades by proposal: %+v", ts)
		}
		if ts, _ := s.ListTradesFor(-1, 777); len(ts) != 1 || ts[0].ID != sold.ID {
			t.Fatalf("trades by closing order: %+v", ts)
		}
		if rs, _ := s.ListReportsByRef("review", []string{fmt.Sprintf("trade:%d", opened.ID)}); len(rs) != 1 || rs[0].Kind != "review" {
			t.Fatalf("reviews by ref: %+v", rs)
		}
		if rs, _ := s.ListReportsByRef("review", nil); len(rs) != 0 {
			t.Fatal("no refs, no reviews")
		}
		if !s.Postgres() {
			return
		}
		// Every lookup can use an index (with plain scans off, as on tables
		// big enough for the planner to prefer the index).
		ctx := context.Background()
		conn, err := s.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.ExecContext(ctx, "SET enable_seqscan = off")
		for _, q := range []string{
			"SELECT doc FROM orders WHERE proposal_id = 5 ORDER BY id",
			"SELECT doc FROM trades WHERE proposal_id = 5 OR order_id = 777 ORDER BY id",
			"SELECT doc FROM reports WHERE kind = 'review' AND ref IN ('trade:1') ORDER BY id",
			"SELECT doc FROM llm_calls WHERE model = 'm' ORDER BY id DESC LIMIT 50",
			"SELECT id FROM events WHERE level IN ('error') ORDER BY id DESC LIMIT 100",
			"SELECT doc FROM memos WHERE to_agent = 'ceo' ORDER BY id DESC LIMIT 100",
			"SELECT doc FROM forecasts WHERE resolved = true ORDER BY id DESC LIMIT 500",
			"SELECT doc FROM proposals WHERE status = 'executed' ORDER BY id DESC LIMIT 300",
			"SELECT doc FROM tasks WHERE status = 'open' ORDER BY id DESC LIMIT 100",
			"SELECT id FROM events WHERE message ILIKE '%regime%' ORDER BY id DESC LIMIT 100",
		} {
			var plan []string
			rows, err := conn.QueryContext(ctx, "EXPLAIN "+q)
			if err != nil {
				t.Fatalf("%s: %v", q, err)
			}
			for rows.Next() {
				var line string
				rows.Scan(&line)
				plan = append(plan, line)
			}
			rows.Close()
			if p := strings.Join(plan, "\n"); !strings.Contains(p, "Index") {
				t.Errorf("no index for %s:\n%s", q, p)
			}
		}
	})
}

// Paging walks every row once, newest first; filters and the database's
// totals and counts cover the whole table.
func TestPagesAndTotals(t *testing.T) {
	eachBackend(t, func(t *testing.T, s *Store) {
		statuses := []string{"executed", "rejected", "expired"}
		for i := 0; i < 120; i++ {
			s.CreateProposal(&model.Proposal{CycleID: int64(i / 10), Coin: "BTC", Status: statuses[i%3], CreatedAt: time.Now()})
		}
		var seen []int64
		for before := int64(0); ; {
			page, err := s.PageProposals("", Page{Before: before, Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range page {
				seen = append(seen, p.ID)
			}
			if len(page) < 50 {
				break
			}
			before = page[len(page)-1].ID
		}
		if len(seen) != 120 {
			t.Fatalf("paging must reach every row once: %d", len(seen))
		}
		for i := 1; i < len(seen); i++ {
			if seen[i] >= seen[i-1] {
				t.Fatalf("pages must run newest first without repeats: %d after %d", seen[i], seen[i-1])
			}
		}
		rej, _ := s.PageProposals("rejected", Page{Limit: 50})
		if len(rej) != 40 || rej[0].Status != "rejected" {
			t.Fatalf("status filter: %d", len(rej))
		}
		if c, err := s.ProposalCounts(); err != nil || c["executed"] != 40 || c["rejected"] != 40 || c["expired"] != 40 {
			t.Fatalf("counts: %v %v", c, err)
		}
		if p, _ := s.PageProposals("", Page{Limit: 5000}); len(p) != 120 {
			t.Fatalf("a large limit still returns the rows: %d", len(p))
		}

		for _, o := range []model.Order{{Status: "filled", NotionalINR: 1000, FeeINR: 1, SlippageBps: 2}, {Status: "filled", NotionalINR: 3000, FeeINR: 3, SlippageBps: 4},
			{Status: "rejected", NotionalINR: 99999, FeeINR: 0, SlippageBps: 0}} {
			o.TS = time.Now()
			s.CreateOrder(&o)
		}
		ot, err := s.OrderTotals()
		if err != nil || ot.Executions != 3 || ot.TurnoverINR != 4000 || ot.FeesINR != 4 || ot.AvgSlippageBps != 3 {
			t.Fatalf("order totals: %+v %v", ot, err)
		}
		for _, pnl := range []float64{120, -40, 15} {
			s.CreateTrade(&model.Trade{Coin: "BTC", PnLINR: pnl, ClosedAt: time.Now()})
		}
		tt, err := s.TradeTotals()
		if err != nil || tt.Trades != 3 || tt.Wins != 2 || tt.PnLINR != 95 {
			t.Fatalf("trade totals: %+v %v", tt, err)
		}
		s.CreateTrade(&model.Trade{Coin: "ETH", PnLINR: 5, ClosedAt: time.Now()})
		if tt, _ := s.TradeTotals(); tt.Trades != 4 || tt.PnLINR != 100 {
			t.Fatalf("totals must follow a new trade: %+v", tt)
		}
	})
}

// sameDatabase reports whether two Postgres URLs reach the same database on
// the same endpoint (a Neon pooler host and its direct host count as one).
func sameDatabase(a, b string) bool {
	ua, err1 := url.Parse(a)
	ub, err2 := url.Parse(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	host := func(u *url.URL) string { return strings.Replace(strings.ToLower(u.Hostname()), "-pooler.", ".", 1) }
	return host(ua) == host(ub) && strings.Trim(ua.Path, "/") == strings.Trim(ub.Path, "/")
}

func TestSameDatabase(t *testing.T) {
	prod := "postgresql://u:p@ep-cool-1-pooler.eu-central-1.aws.neon.tech/firm?sslmode=require"
	for _, c := range []struct {
		url  string
		same bool
	}{
		{"postgresql://u:p@ep-cool-1.eu-central-1.aws.neon.tech/firm?sslmode=require", true},
		{"postgresql://x:y@EP-COOL-1-POOLER.eu-central-1.aws.neon.tech/firm", true},
		{"postgresql://u:p@ep-test-2-pooler.eu-central-1.aws.neon.tech/firm?sslmode=require", false},
		{"postgresql://u:p@ep-cool-1-pooler.eu-central-1.aws.neon.tech/other", false},
	} {
		if got := sameDatabase(c.url, prod); got != c.same {
			t.Errorf("sameDatabase(%s) = %v, want %v", c.url, got, c.same)
		}
	}
}
