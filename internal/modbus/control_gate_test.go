package modbus

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestControlLockCancellation(t *testing.T) {
	c := NewClient(nil, Options{Mode: ModeTCP})
	release, err := c.LockControl(context.Background())
	if err != nil { t.Fatal(err) }
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if unlock, err := c.LockControl(ctx); !errors.Is(err, context.DeadlineExceeded) {
		if unlock != nil { unlock() }
		t.Fatalf("expected deadline, got %v", err)
	}
	release()
	unlock, err := c.LockControl(context.Background())
	if err != nil { t.Fatal(err) }
	unlock()
}
