package main

import (
	"cryptofirm/internal/config"
	"cryptofirm/internal/store"
)

// openStore opens Postgres (Neon) when DATABASE_URL is set, else SQLite in
// the data directory.
func openStore(cfg config.Config) (*store.Store, error) {
	if cfg.DatabaseURL != "" {
		return store.Open(cfg.DatabaseURL)
	}
	return store.Open(cfg.DataDir)
}
