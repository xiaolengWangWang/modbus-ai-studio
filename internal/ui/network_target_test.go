package ui

import (
	"testing"

	"fyne.io/fyne/v2/test"
	"modbus-ai-studio/internal/modbus"
)

func TestLegacyWorkspaceNetworkTarget(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		for _, target := range []string{"192.168.1.20:502", "plc.example:1502", "[::1]:502", "[fe80::1%zone]:502"} {
			ws.applyWorkspaceFile(workspaceFile{Mode: modbus.ModeTCP, Target: target})
			if got := ws.networkTarget(); got != target {
				t.Errorf("legacy target %q restored as %q", target, got)
			}
			if got, err := ws.validatedNetworkTarget(); err != nil || got != target {
				t.Errorf("target %q validated as %q: %v", target, got, err)
			}
			data, err := ws.encodeWorkspace()
			if err != nil {
				t.Fatal(err)
			}
			f, err := parseWorkspace(data)
			if err != nil || f.Target != target {
				t.Errorf("target %q round trip: %q, %v", target, f.Target, err)
			}
		}
	})
}

func TestNetworkTargetRejectsInvalidPort(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.targetIP.SetText("127.0.0.1")
		for _, port := range []string{"", "0", "65536", "bad-port"} {
			ws.targetPort.SetText(port)
			if _, err := ws.validatedNetworkTarget(); err == nil {
				t.Errorf("accepted invalid port %q", port)
			}
		}
	})
}

func TestLegacyInvalidTargetIsPreserved(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		const target = "bad:target:format"
		ws.applyWorkspaceFile(workspaceFile{Mode: modbus.ModeTCP, Target: target})
		if ws.targetIP.Text != target || ws.targetPort.Text != "" {
			t.Fatalf("legacy target fields: %q %q", ws.targetIP.Text, ws.targetPort.Text)
		}
		if _, err := ws.validatedNetworkTarget(); err == nil {
			t.Error("invalid legacy target should not connect")
		}
		data, err := ws.encodeWorkspace()
		if err != nil {
			t.Fatal(err)
		}
		f, err := parseWorkspace(data)
		if err != nil || f.Target != target {
			t.Errorf("invalid target lost: %q, %v", f.Target, err)
		}
	})
}

func TestBracketedIPv6HostInput(t *testing.T) {
	ws := openWS(t, test.NewTempApp(t), false)
	locked(func() {
		ws.targetIP.SetText("[::1]")
		ws.targetPort.SetText("502")
		if got, err := ws.validatedNetworkTarget(); err != nil || got != "[::1]:502" {
			t.Errorf("bracketed IPv6 = %q, %v", got, err)
		}
	})
}
