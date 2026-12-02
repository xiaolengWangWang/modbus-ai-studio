package recorder

import (
	"path/filepath"
	"testing"
	"time"

	"modbus-ai-studio/internal/modbus"
)

func TestPacketsRangeFileFiltersBeforeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "range.db")
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.StartSession(modbus.ModeTCP, "test", 1)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Unix(1700000000, 0)
	for i := 0; i < 5; i++ {
		r.Record(id, modbus.Packet{Time: base.Add(time.Duration(i) * time.Second), RequestID: uint64(i + 1), Dir: modbus.DirTX, Mode: modbus.ModeTCP})
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	packets, truncated, err := r.PacketsRangeFile(path, id, base.Add(time.Second), base.Add(3*time.Second), 2)
	if err != nil || !truncated || len(packets) != 2 || packets[0].RequestID != 2 || packets[1].RequestID != 3 {
		t.Fatalf("packets=%v truncated=%v err=%v", packets, truncated, err)
	}
	packets, truncated, err = r.PacketsRangeFile(path, id, base.Add(time.Second), base.Add(3*time.Second), 3)
	if err != nil || truncated || len(packets) != 3 || packets[2].RequestID != 4 {
		t.Fatalf("packets=%v truncated=%v err=%v", packets, truncated, err)
	}
}
