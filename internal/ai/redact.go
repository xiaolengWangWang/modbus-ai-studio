package ai

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

var (
	privateText  = regexp.MustCompile(`(?i)(?:https?|wss?|ftp|tcp|rtu|modbus|opc\.tcp|s7|mqtts?|postgres(?:ql)?|mysql|redis|mongodb|amqp)://[^\s，。]+|[\w.+-]+@[\w.-]+\.[a-z]{2,}|\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}(?::[0-9]+)?\b|\b(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b|\bsk-[a-z0-9_-]{8,}|\bbearer\s+[^\s,;]+|(?-i:\bBasic\s+[A-Za-z0-9+/=]{8,})|\bbasic\s+(?:[A-Za-z0-9+/=]*[0-9+/=][A-Za-z0-9+/=]*|[A-Za-z0-9+/=]{16,})|\bdigest\s+(?:username|realm|nonce|response|uri|algorithm|opaque|qop|nc|cnonce)=[^\s,;]+`)
	assignment   = regexp.MustCompile(`(?i)(?:password|passphrase|passwd|api[_ -]?key|authorization|secret|token|serial[_ -]?(?:number|no)|密码|令牌|序列号)["']?\s*[:=：]\s*(?:(?:bearer|basic|digest|token|apikey)\s+)?(?:"[^"]*"|'[^']*'|[^\s,;，；]+)`)
	privateField = regexp.MustCompile(`(?i)^(?:.*[_-])?(?:password|passwd|passphrase|authorization|secret|token|accessToken|authToken|clientSecret|userPassword|api[_-]?key|access[_-]?key|private[_-]?key|serial[_-]?(?:number|no)|serialNumber|mac|mac[_-]?address|hostname|hostName|ip|ip[_-]?address|deviceIp|remote[_-]?addr|endpoint|url|brokerUrl|email|userEmail|密码|令牌|序列号)$`)
)

func RedactText(text, key string) string {
	if key = strings.TrimSpace(key); key != "" {
		text = strings.ReplaceAll(text, key, "[已隐藏]")
	}
	return privateText.ReplaceAllString(assignment.ReplaceAllString(text, "[已隐藏]"), "[已隐藏]")
}

func RedactQuestion(q, key string) string {
	if q = strings.TrimSpace(q); q == "" {
		q = "请诊断当前证据"
	}
	return RedactText(q, key)
}

func redactValue(v any, key string) any {
	switch x := v.(type) {
	case string:
		return RedactText(x, key)
	case []any:
		for i := range x {
			x[i] = redactValue(x[i], key)
		}
	case map[string]any:
		for field, value := range x {
			if privateField.MatchString(field) {
				x[field] = "[已隐藏]"
			} else {
				x[field] = redactValue(value, key)
			}
		}
	}
	return v
}

// RedactSnapshot copies evidence, preserving identifiers and exact JSON numbers.
// Raw frames, point names and process values still require operator review.
func RedactSnapshot(s Snapshot, key string) (Snapshot, error) {
	out := s
	out.Source, out.Note = RedactText(s.Source, key), RedactText(s.Note, key)
	out.Evidence = make([]Evidence, len(s.Evidence))
	for i, e := range s.Evidence {
		dec := json.NewDecoder(bytes.NewReader(e.Data))
		dec.UseNumber()
		var v any
		if !json.Valid(e.Data) || dec.Decode(&v) != nil {
			return Snapshot{}, errors.New("无法脱敏无效证据")
		}
		b, err := json.Marshal(redactValue(v, key))
		if err != nil {
			return Snapshot{}, err
		}
		e.Data = b
		out.Evidence[i] = e
	}
	return out, nil
}
