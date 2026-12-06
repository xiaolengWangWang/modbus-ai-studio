package web

import (
	"testing"
)

func TestReplacingMissingTableDoesNotStartPoller(t *testing.T) {
	s, err := New(Options{Password: "test"})
	if err != nil { t.Fatal(err) }
	defer s.Close()
	old, err := newTable(TableConfig{Slave: 1, Function: 3, Address: "0", Count: 1})
	if err != nil { t.Fatal(err) }
	next, err := newTable(old.cfg)
	if err != nil { t.Fatal(err) }
	s.replaceTable(old, next)
	next.mu.Lock()
	defer next.mu.Unlock()
	if next.cancel != nil { t.Fatal("unregistered table started polling") }
}
