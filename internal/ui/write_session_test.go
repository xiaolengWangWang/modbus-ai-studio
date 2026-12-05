package ui

import (
	"context"
	"testing"
)

func TestWriteSessionGuard(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	owner := &session{ctx: ctx}
	other := &session{ctx: context.Background()}
	for _, tc := range []struct {
		name string
		current *session
		owner *session
		readOnly, closed, allowed bool
	}{
		{"same session", owner, owner, false, false, true},
		{"switched device", other, owner, false, false, false},
		{"disconnected", nil, owner, false, false, false},
		{"no owner", other, nil, false, false, false},
		{"read only enabled", owner, owner, true, false, false},
		{"closed workspace", owner, owner, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := &Workspace{session: tc.current, readOnly: tc.readOnly, closed: tc.closed}
			if got := ws.writeSessionError(tc.owner) == nil; got != tc.allowed {
				t.Fatalf("allowed = %v, want %v", got, tc.allowed)
			}
		})
	}
	cancel()
	ws := &Workspace{session: owner}
	if ws.writeSessionError(owner) == nil {
		t.Fatal("cancelled session still allows write")
	}
}
