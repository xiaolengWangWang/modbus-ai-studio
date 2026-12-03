package ui

import (
	"testing"
	"time"
)

func TestNextPollDelaySkipsCatchUpAfterOverrun(t *testing.T) {
	period := 250 * time.Millisecond
	for _, tc := range []struct{ elapsed, want time.Duration }{
		{50 * time.Millisecond, 200 * time.Millisecond},
		{period, period},
		{3*period + time.Millisecond, period},
	} {
		if got := nextPollDelay(period, tc.elapsed); got != tc.want {
			t.Errorf("elapsed %v: next delay = %v, want %v", tc.elapsed, got, tc.want)
		}
	}
}
