package ui

import (
	"encoding/json"
	"modbus-ai-studio/internal/aidebug"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/recorder"
	"strings"
	"testing"
)

func TestAIReviewPairing(t *testing.T) {
	scope := aidebug.Scope{From: 1, To: 1, Function: 3, End: 31}
	tx := modbus.Packet{ConnectionID: "current", Slave: 1, Function: 3, Address: 2, Count: 5, RequestID: 123, Dir: modbus.DirTX, Status: modbus.StatusSent}
	rx := tx
	rx.Dir = modbus.DirRX
	rx.Status = modbus.StatusException
	rx.Err = &modbus.ExceptionError{Function: 3, Code: 2}
	other := rx
	other.ConnectionID = "previous"
	outside := rx
	outside.Address = 30
	outside.RequestID = 8
	late := rx
	late.Status = modbus.StatusLate
	late.RequestID = 9
	logs := []logEntry{{Event: recorder.Event{Kind: recorder.EventReadFail, Detail: "secret"}, tx: &tx, res: &rx}}
	r := reviewFailures(scope, "current", []modbus.Packet{tx, rx, other, outside, late}, logs)
	if r.LateFrames != 1 || r.Results != 1 || r.Failures != 1 || r.LogEvents != 1 || len(r.Top) != 1 || !r.Top[0].Paired || r.Top[0].Code != 2 {
		t.Fatal(r)
	}
	b, _ := json.Marshal(r)
	if strings.Contains(string(b), "secret") || !strings.Contains(string(b), `"Code":2`) {
		t.Fatal(string(b))
	}
}
