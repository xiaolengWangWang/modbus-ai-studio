package ui

import (
	"errors"
	"net"
	"net/netip"
	"strings"
	"unicode"
)

func (ws *Workspace) setNetworkInputsEnabled(enabled bool) {
	if enabled {
		ws.targetIP.Enable()
		ws.targetPort.Enable()
	} else {
		ws.targetIP.Disable()
		ws.targetPort.Disable()
	}
}

func (ws *Workspace) networkTarget() string {
	host, port := ws.networkTargetFields()
	if port == "" {
		if _, _, err := net.SplitHostPort(host); err != nil {
			return host
		}
		// Keep a pasted endpoint in the host field from becoming a valid saved connection.
	}
	return net.JoinHostPort(host, port)
}

func (ws *Workspace) setNetworkTarget(target string) {
	target = strings.TrimSpace(target)
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		// Retain incomplete old input for correction instead of dialing a default target.
		host, port = target, ""
	}
	ws.targetIP.SetText(host)
	ws.targetPort.SetText(port)
}

func (ws *Workspace) networkTargetFields() (host, port string) {
	host = strings.TrimSpace(ws.targetIP.Text)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	return host, strings.TrimSpace(ws.targetPort.Text)
}

func (ws *Workspace) validatedNetworkTarget() (string, error) {
	host, port := ws.networkTargetFields()
	if host == "" || strings.ContainsAny(host, "[]/\\") || strings.IndexFunc(host, unicode.IsSpace) >= 0 {
		return "", errors.New("请填写设备 IP 或主机名")
	}
	if strings.Contains(host, ":") {
		if addr, err := netip.ParseAddr(host); err != nil || !addr.Is6() {
			return "", errors.New("IP 框填写 IP 地址或主机名，端口请单独填写")
		}
	}
	if n, err := net.LookupPort("tcp", port); err != nil || n == 0 {
		return "", errors.New("端口应为 1–65535，例如 502")
	}
	return net.JoinHostPort(host, port), nil
}
