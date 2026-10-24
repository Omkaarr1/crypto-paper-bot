package server

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"cryptofirm/internal/realtime"
)

// liveQueries are the dashboard's Neon Realtime subscriptions. Realtime
// follows a query incrementally (each new row arrives as one upsert) only
// while the rows it watches are small: a compressed or out-of-line value
// makes it resync every subscription. So the dashboard watches the change
// feed (one small row per write to a record table, written by a trigger)
// and the ticks, never the large documents themselves. Postgres only.
var liveQueries = map[string]string{
	// Changes after the session's cursor ($1, a change id).
	"changes": `SELECT id, tbl, row_id, cycle_id, status, coin, agent, to_agent FROM changes WHERE id > $1`,
	// The live P&L chart: ticks since $1 (Unix ms, an hour before the session).
	"ticks": `SELECT ts, equity, pnl, day_pnl, realized, unrealized, marks FROM ticks WHERE ts >= $1`,
}

// newSealer returns nil (Realtime off) unless the store is on Postgres and
// the Realtime URL and secret are configured.
func (s *Server) newSealer() *realtime.Sealer {
	cfg := s.f.Config()
	if !s.st.Postgres() || cfg.RealtimeURL == "" || cfg.RealtimeSecret == "" {
		return nil
	}
	sl, err := realtime.New(cfg.RealtimeSecret, cfg.RealtimeURL, cfg.DatabaseURL)
	if err != nil {
		log.Printf("realtime off: %v", err)
		return nil
	}
	return sl
}

type liveView struct {
	Enabled    bool                       `json:"enabled"`
	URL        string                     `json:"url,omitempty"`
	Since      int64                      `json:"since"`                 // the change-feed cursor the session started at
	TicksSince int64                      `json:"ticks_since,omitempty"` // the live P&L chart's start, Unix ms
	Queries    map[string]realtime.Sealed `json:"queries,omitempty"`
}

// live seals the live queries for a session. A first call starts a session
// at the current change-feed cursor; renewals pass back since and
// ticks_since, which keeps each query, and so its fingerprint, the same.
// Sealed queries last 60 seconds, so the dashboard renews before then.
func (s *Server) live(r *http.Request) (any, error) {
	if s.sealer == nil {
		return liveView{Enabled: false}, nil
	}
	q := r.URL.Query()
	since, err := strconv.ParseInt(q.Get("since"), 10, 64)
	if err != nil || since < 0 {
		if since, err = s.st.ChangeCursor(); err != nil {
			return nil, err
		}
	}
	now := time.Now().UnixMilli()
	ticksSince, err := strconv.ParseInt(q.Get("ticks_since"), 10, 64)
	if err != nil || ticksSince < now-26*time.Hour.Milliseconds() || ticksSince > now {
		ticksSince = now - time.Hour.Milliseconds()
	}
	v := liveView{Enabled: true, URL: s.sealer.URL, Since: since, TicksSince: ticksSince, Queries: map[string]realtime.Sealed{}}
	for name, sql := range liveQueries {
		arg := since
		if name == "ticks" {
			arg = ticksSince
		}
		sealed, err := s.sealer.Seal(sql, strconv.FormatInt(arg, 10))
		if err != nil {
			return nil, errors.New("sealing " + name + ": " + err.Error())
		}
		v.Queries[name] = sealed
	}
	return v, nil
}
