package server

import (
	"net/http/httptest"
	"testing"
)

// No list request gets more than 50 rows.
func TestPageIsCapped(t *testing.T) {
	for q, want := range map[string]int{"": 50, "?limit=10": 10, "?limit=2000": 50, "?limit=-3": 50} {
		p := page(httptest.NewRequest("GET", "/api/proposals"+q+"&before=77", nil))
		if q == "" {
			p = page(httptest.NewRequest("GET", "/api/proposals?before=77", nil))
		}
		if p.Limit != want || p.Before != 77 {
			t.Errorf("%q: %+v, want limit %d before 77", q, p, want)
		}
	}
}
