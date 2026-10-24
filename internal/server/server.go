// Package server exposes the firm over a JSON API, a server-sent event
// stream and the embedded dashboard.
package server

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"

	"cryptofirm/internal/events"
	"cryptofirm/internal/firm"
	"cryptofirm/internal/model"
	"cryptofirm/internal/store"
)

type Server struct {
	f      *firm.Firm
	st     *store.Store
	bus    *events.Bus
	static fs.FS
}

func New(f *firm.Firm, st *store.Store, bus *events.Bus, static fs.FS) *Server {
	return &Server{f: f, st: st, bus: bus, static: static}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/overview", s.json(func(r *http.Request) (any, error) { return s.f.Overview(), nil }))
	mux.HandleFunc("GET /api/config", s.json(func(r *http.Request) (any, error) { return s.f.Config(), nil }))
	mux.HandleFunc("GET /api/org", s.json(func(r *http.Request) (any, error) { return s.f.OrgView(), nil }))
	mux.HandleFunc("GET /api/agents/{id}", s.json(func(r *http.Request) (any, error) {
		if v := s.f.AgentDetail(r.PathValue("id")); v != nil {
			return v, nil
		}
		return nil, notFound
	}))
	mux.HandleFunc("GET /api/cycles", s.json(func(r *http.Request) (any, error) { return s.st.ListCycleSummaries(qi(r, "limit")) }))
	mux.HandleFunc("GET /api/cycles/{id}", s.json(s.cycleDetail))
	mux.HandleFunc("GET /api/forecasts", s.json(func(r *http.Request) (any, error) { return s.st.ListForecasts(qi64(r, "cycle"), qi(r, "limit")) }))
	mux.HandleFunc("GET /api/forecasts/{id}", s.json(s.forecastDetail))
	mux.HandleFunc("GET /api/calibration", s.json(func(r *http.Request) (any, error) { return s.f.CalibrationView(), nil }))
	mux.HandleFunc("GET /api/learning", s.json(func(r *http.Request) (any, error) { return s.f.LearningView(), nil }))
	mux.HandleFunc("GET /api/officers", s.json(func(r *http.Request) (any, error) { return s.f.OfficersView(), nil }))
	mux.HandleFunc("GET /api/proposals", s.json(func(r *http.Request) (any, error) {
		return s.st.ListProposals(qi64(r, "cycle"), r.URL.Query().Get("status"), qi(r, "limit"))
	}))
	mux.HandleFunc("GET /api/lifecycle/{id}", s.json(func(r *http.Request) (any, error) { return s.f.Lifecycle(pathID(r)) }))
	mux.HandleFunc("GET /api/portfolio", s.json(func(r *http.Request) (any, error) { return s.f.PortfolioView(), nil }))
	mux.HandleFunc("GET /api/desk", s.json(func(r *http.Request) (any, error) { return s.f.DeskView(), nil }))
	mux.HandleFunc("GET /api/orders", s.json(func(r *http.Request) (any, error) { return s.st.ListOrders(qi64(r, "cycle"), qi(r, "limit")) }))
	mux.HandleFunc("GET /api/trades", s.json(func(r *http.Request) (any, error) { return s.st.ListTrades(qi(r, "limit")) }))
	mux.HandleFunc("GET /api/equity", s.json(s.equity))
	mux.HandleFunc("GET /api/market", s.json(func(r *http.Request) (any, error) { return s.f.MarketView(), nil }))
	mux.HandleFunc("GET /api/events", s.json(func(r *http.Request) (any, error) {
		q := r.URL.Query()
		return s.st.ListEvents(store.EventFilter{Level: q.Get("level"), Kind: q.Get("kind"), Dept: q.Get("dept"), AgentID: q.Get("agent"),
			CycleID: qi64(r, "cycle"), Query: q.Get("q"), Before: qi64(r, "before"), Limit: qi(r, "limit")})
	}))
	mux.HandleFunc("GET /api/llm-calls", s.json(func(r *http.Request) (any, error) {
		q := r.URL.Query()
		return s.st.ListLLMCalls(store.LLMFilter{AgentID: q.Get("agent"), CycleID: qi64(r, "cycle"), Model: q.Get("model"), Before: qi64(r, "before"), Limit: qi(r, "limit")})
	}))
	mux.HandleFunc("GET /api/llm-calls/{id}", s.json(func(r *http.Request) (any, error) { return s.st.GetLLMCall(pathID(r)) }))
	mux.HandleFunc("GET /api/reports", s.json(func(r *http.Request) (any, error) { return s.st.ListReports(r.URL.Query().Get("kind"), qi(r, "limit")) }))
	mux.HandleFunc("GET /api/reports/{id}", s.json(func(r *http.Request) (any, error) { return s.st.GetReport(pathID(r)) }))
	mux.HandleFunc("GET /api/memos", s.json(func(r *http.Request) (any, error) {
		q := r.URL.Query()
		return s.f.Comms(store.MemoFilter{Agent: q.Get("agent"), To: q.Get("to"), Kind: q.Get("kind"), CycleID: qi64(r, "cycle"), Before: qi64(r, "before"), Limit: qi(r, "limit")}), nil
	}))
	mux.HandleFunc("GET /api/tasks", s.json(func(r *http.Request) (any, error) {
		q := r.URL.Query()
		return s.st.ListTasks(q.Get("agent"), q.Get("status"), qi64(r, "cycle"), qi(r, "limit"))
	}))
	mux.HandleFunc("GET /api/access", s.json(func(r *http.Request) (any, error) { return s.f.AccessView(), nil }))
	mux.HandleFunc("GET /api/evidence/list", s.json(func(r *http.Request) (any, error) {
		q := r.URL.Query()
		path, entries, err := s.f.Evidence().List(q.Get("as"), q.Get("path"))
		if err != nil {
			return nil, forbidden(err)
		}
		root := ""
		if as := q.Get("as"); as != "" {
			root = strings.ReplaceAll(s.f.Evidence().AgentDir(as), "\\", "/")
		}
		return map[string]any{"path": path, "root": root, "entries": entries}, nil
	}))
	mux.HandleFunc("GET /api/evidence/file", s.json(func(r *http.Request) (any, error) {
		q := r.URL.Query()
		body, err := s.f.Evidence().Read(q.Get("as"), q.Get("path"))
		if err != nil {
			return nil, forbidden(err)
		}
		return map[string]any{"path": q.Get("path"), "content": body}, nil
	}))
	mux.HandleFunc("POST /api/control/{action}", s.json(func(r *http.Request) (any, error) {
		switch r.PathValue("action") {
		case "run":
			return map[string]any{"queued": s.f.RunNow()}, nil
		case "pause":
			s.f.SetPaused(true)
		case "resume":
			s.f.SetPaused(false)
		case "reports":
			s.f.RequestReports()
		default:
			return nil, notFound
		}
		return s.f.Status(), nil
	}))
	mux.HandleFunc("GET /api/stream", s.stream)
	mux.Handle("/", s.spa())
	return logRequests(mux)
}

type httpErr struct {
	code int
	msg  string
}

func (e httpErr) Error() string { return e.msg }

var notFound = httpErr{404, "not found"}

func forbidden(err error) error {
	if strings.Contains(err.Error(), "access denied") {
		return httpErr{403, err.Error()}
	}
	return httpErr{400, err.Error()}
}

func (s *Server) json(fn func(r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v, err := fn(r)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err != nil {
			code := 500
			if he, ok := err.(httpErr); ok {
				code = he.code
			} else if strings.Contains(err.Error(), "no rows") {
				code = 404
			}
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(v)
	}
}

func qi(r *http.Request, k string) int {
	n, _ := strconv.Atoi(r.URL.Query().Get(k))
	return n
}

func qi64(r *http.Request, k string) int64 {
	n, _ := strconv.ParseInt(r.URL.Query().Get(k), 10, 64)
	return n
}

func pathID(r *http.Request) int64 {
	n, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return n
}

func (s *Server) cycleDetail(r *http.Request) (any, error) {
	id := pathID(r)
	c, err := s.st.GetCycle(id)
	if err != nil {
		return nil, err
	}
	props, _ := s.st.ListProposals(id, "", 0)
	forecasts, _ := s.st.ListForecasts(id, 0)
	orders, _ := s.st.ListOrders(id, 0)
	calls, _ := s.st.ListLLMCalls(store.LLMFilter{CycleID: id, Limit: 500})
	tasks, _ := s.st.ListTasks("", "", id, 200)
	memos := s.f.Comms(store.MemoFilter{CycleID: id, Limit: 400})
	return map[string]any{"cycle": c, "proposals": props, "forecasts": forecasts, "orders": orders, "calls": calls, "tasks": tasks, "memos": memos}, nil
}

func (s *Server) forecastDetail(r *http.Request) (any, error) {
	fc, err := s.st.GetForecast(pathID(r))
	if err != nil {
		return nil, err
	}
	props, _ := s.st.ListProposals(fc.CycleID, "", 0)
	related := []model.Proposal{}
	for _, p := range props {
		if p.ForecastID == fc.ID {
			related = append(related, p)
		}
	}
	return map[string]any{"forecast": fc, "proposals": related, "calibration": s.f.CalibrationView()}, nil
}

func (s *Server) equity(r *http.Request) (any, error) {
	since := time.Time{}
	switch r.URL.Query().Get("range") {
	case "1d":
		since = time.Now().Add(-24 * time.Hour)
	case "7d":
		since = time.Now().Add(-7 * 24 * time.Hour)
	case "30d":
		since = time.Now().Add(-30 * 24 * time.Hour)
	}
	return s.st.ListEquity(since, 400)
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	ch := s.bus.Subscribe()
	defer s.bus.Unsubscribe(ch)
	fmt.Fprintf(w, "retry: 3000\n\n")
	fl.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprintf(w, ": ping\n\n")
			fl.Flush()
		case m := <-ch:
			b, err := json.Marshal(m)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		}
	}
}

// spa serves static files and falls back to index.html.
func (s *Server) spa() http.Handler {
	files := http.FileServer(http.FS(s.static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(s.static, p); err != nil {
			r.URL.Path = "/"
		}
		if strings.HasSuffix(p, ".html") || p == "index.html" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

func logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
	})
}
