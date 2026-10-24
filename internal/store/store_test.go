package store

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"cryptofirm/internal/model"
)

func TestDocsRoundTripAcrossPools(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	c := &model.Cycle{StartedAt: time.Now(), Status: "running", Stages: []model.StageRecord{{Key: "market_data", Output: []byte(`{"coins":41}`)}}}
	if err := s.CreateCycle(c); err != nil || c.ID == 0 {
		t.Fatalf("create cycle: id=%d err=%v", c.ID, err)
	}
	got, err := s.GetCycle(c.ID)
	if err != nil || got.ID != c.ID || len(got.Stages) != 1 {
		t.Fatalf("reader pool must see the committed document with its id: %+v %v", got, err)
	}
	sums, err := s.ListCycleSummaries(10)
	if err != nil || len(sums) != 1 || sums[0].ID != c.ID || len(sums[0].Stages) != 0 {
		t.Fatalf("summaries must keep the id and drop stages: %+v %v", sums, err)
	}

	call := &model.LLMCall{TS: time.Now(), AgentID: "pm", Model: "m", Status: "ok", Prompt: strings.Repeat("p", 5000), Response: "r", SystemPrompt: "s"}
	if err := s.AddLLMCall(call); err != nil || call.ID == 0 {
		t.Fatalf("add llm call: %v", err)
	}
	list, err := s.ListLLMCalls(LLMFilter{})
	if err != nil || len(list) != 1 || list[0].ID != call.ID || list[0].Prompt != "" || list[0].Response != "" || list[0].AgentID != "pm" {
		t.Fatalf("list must strip bodies and keep metadata: %+v %v", list, err)
	}
	full, err := s.GetLLMCall(call.ID)
	if err != nil || len(full.Prompt) != 5000 {
		t.Fatalf("detail must keep the prompt: %v", err)
	}
}

// Readers must not block behind a long stream of writes.
func TestConcurrentReadsAndWrites(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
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
			for i := 0; i < 50; i++ {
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
	if len(ms) != 200 {
		t.Fatalf("want 200 memos, got %d", len(ms))
	}
	seen := map[int64]bool{}
	for _, m := range ms {
		if m.ID == 0 || seen[m.ID] {
			t.Fatalf("memo ids must be unique and stored in the doc: %d", m.ID)
		}
		seen[m.ID] = true
	}
}

// TestLiveCopyTimings measures list queries on a copy of the production
// database: STORE_BENCH_DIR=/path/to/dir-with-firm.db go test -run LiveCopy -v
func TestLiveCopyTimings(t *testing.T) {
	dir := os.Getenv("STORE_BENCH_DIR")
	if dir == "" {
		t.Skip("STORE_BENCH_DIR not set")
	}
	s, err := Open(dir)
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
	timeIt("ListCycles(200)", func() error { _, err := s.ListCycles(200); return err })
	timeIt("ListCycleSummaries(200)", func() error { _, err := s.ListCycleSummaries(200); return err })
	timeIt("ListLLMCalls(50)", func() error { _, err := s.ListLLMCalls(LLMFilter{}); return err })
	timeIt("AgentStats", func() error { _, err := s.AgentStats(); return err })
	timeIt("ListForecasts(2000)", func() error { _, err := s.ListForecasts(0, 2000); return err })
	timeIt("ListMemos(100)", func() error { _, err := s.ListMemos(MemoFilter{}); return err })
	timeIt("CreateMemo x200", func() error {
		for i := 0; i < 200; i++ {
			if err := s.CreateMemo(&model.Memo{TS: time.Now(), From: "bench", To: "bench", Kind: "note"}); err != nil {
				return err
			}
		}
		return nil
	})
}
