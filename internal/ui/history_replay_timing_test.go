package ui

import (
	"testing"
	"time"
)

func TestReplayInterval(t *testing.T) {
	for _, tc := range []struct{ gap time.Duration; speed float64; want time.Duration }{
		{time.Second, 2, 500*time.Millisecond},
		{time.Second, 0.5, 2*time.Second},
		{time.Hour, 1, 5*time.Second},
		{-time.Second, 1, 20*time.Millisecond},
		{time.Second, 0, time.Second},
	} {
		if got := replayInterval(tc.gap, tc.speed); got != tc.want { t.Fatalf("%+v: got %s", tc, got) }
	}
}
