package modbus

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTimeoutMetadataOnEachAttempt(t *testing.T) {
	c, packets := slowServer(t, Options{Timeout: 50 * time.Millisecond, Guard: 10 * time.Millisecond, ReadRetries: 1}, func(uint16) time.Duration { return 300 * time.Millisecond })
	if _, err := c.Do(context.Background(), read1); !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected timeout: %v", err)
	}
	count := 0
	for _, p := range packets() {
		if p.Dir == DirTX && p.ResponseTimeout != 0 {
			t.Fatalf("TX should not carry response timeout: %+v", p)
		}
		if p.Status == StatusTimeout {
			count++
			if p.ResponseTimeout != 50*time.Millisecond || p.RTT < 40*time.Millisecond {
				t.Fatalf("invalid timeout metadata: %+v", p)
			}
		}
	}
	if count != 2 {
		t.Fatalf("expected two attempts, got %d", count)
	}
}
