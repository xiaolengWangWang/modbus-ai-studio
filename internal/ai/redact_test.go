package ai

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactedPreview(t *testing.T) {
	s := Snapshot{ID: "S1", Source: "tcp://10.2.3.4:502", Note: "密码：abc", Evidence: []Evidence{
		{ID: "E1", Kind: "read", Data: json.RawMessage(`{"nested":[{"access_token":"foo","n":18446744073709551615,"detail":"alice@example.org 11:22:33:44:55:66 test-key"}]}`)},
	}}
	out, err := RedactSnapshot(s, "test-key")
	if err != nil {
		t.Fatal(err)
	}
	b, err := out.JSON()
	if err != nil || !strings.Contains(string(b), "18446744073709551615") || !strings.Contains(string(s.Evidence[0].Data), "foo") {
		t.Fatal(err, string(b))
	}
	for _, secret := range []string{"10.2.3.4", "abc", "foo", "alice", "11:22", "test-key"} {
		if strings.Contains(string(b), secret) {
			t.Fatal("not redacted", secret)
		}
	}
	twice, err := RedactSnapshot(out, "test-key")
	c, _ := twice.JSON()
	if err != nil || string(c) != string(b) || strings.Contains(RedactQuestion("Bearer test-key", "test-key"), "test-key") {
		t.Fatal("preview and request differ")
	}
}
