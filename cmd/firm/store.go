package main

import "cryptofirm/internal/store"

func openStore(dir string) (*store.Store, error) { return store.Open(dir) }
