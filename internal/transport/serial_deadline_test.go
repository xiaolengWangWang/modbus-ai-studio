package transport

import (
	"errors"
	"os"
	"testing"
	"time"

	"go.bug.st/serial"
)

type timeoutPort struct {
	serial.Port
	timeout time.Duration
	started chan struct{}
}

func (p *timeoutPort) SetReadTimeout(d time.Duration) error {
	p.timeout = d
	return nil
}
func (p *timeoutPort) Read(b []byte) (int, error) {
	select { case p.started <- struct{}{}: default: }
	time.Sleep(p.timeout)
	return 0, nil
}

func TestSerialReadObservesChangedDeadline(t *testing.T) {
	p := &timeoutPort{started: make(chan struct{}, 1)}
	s := &Serial{port: p}
	_ = s.SetReadDeadline(time.Now().Add(time.Minute))
	done := make(chan error, 1)
	go func() { _, err := s.Read(make([]byte, 1)); done <- err }()
	select { case <-p.started: case <-time.After(time.Second): t.Fatal("read did not start") }
	_ = s.SetReadDeadline(time.Now())
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) { t.Fatalf("unexpected error: %v", err) }
	case <-time.After(time.Second):
		t.Fatal("read did not observe new deadline")
	}
}
