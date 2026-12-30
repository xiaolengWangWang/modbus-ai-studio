package ai

import (
	"strings"
	"testing"
)

func TestReadOnlyFollowUp(t *testing.T) {
	const scope = `{"scope":{"from_slave":1,"to_slave":3,"first_offset":0,"last_offset":31,"allow_values":true}}`
	const stations = `{"request":{"tool":"stations","offset":0,"count":1},"result":{"remaining_requests":93,"answered":[{"slave":1,"normal":true}]}}`
	const search = `{"request":{"tool":"search","slave":1,"offset":0,"count":32},"result":{"remaining_requests":92,"readable":32}}`
	const locate = `{"request":{"tool":"locate","slave":1,"offset":0,"count":32},"result":{"remaining_requests":80,"confirmed_offsets":[0]}}`
	const q = "检索偏移0到31，核对现场值65.3，容差0.01。"
	run := func(auth, ev, question string) (ToolCall, bool) {
		return followUp(Snapshot{Evidence: []Evidence{{ID: "E1", Kind: "debug_scope", Data: []byte(auth)}, {ID: "T1", Kind: "diagnostic_tool", Data: []byte(ev)}}}, question)
	}
	if a, ok := run(scope, stations, q); !ok || a.Tool != "search" || a.Slave != 1 || *a.Offset != 0 || a.Count != 32 {
		t.Fatal(a)
	}
	if a, ok := run(scope, search, q); !ok || a.Tool != "find" || *a.Target != 65.3 || a.Tolerance != 0.01 {
		t.Fatal(a)
	}
	if a, ok := run(scope, locate, "复核相邻点"); !ok || a.Tool != "verify" || *a.Offset != 0 || a.Count != 2 {
		t.Fatal(a)
	}
	for _, tc := range [][3]string{
		{strings.Replace(scope, "true", "false", 1), stations, q},
		{scope, strings.Replace(stations, "true", "false", 1), q},
		{scope, strings.Replace(stations, `"answered":[`, `"answered":[{"slave":2,"normal":true},`, 1), q},
		{scope, stations, strings.Replace(q, "31", "32", 1)},
		{scope, search, "不要复读，" + q},
		{scope, search, q + "现场值123。"},
		{scope, search, "核对现场值65.3"},
		{scope, strings.Replace(locate, "80", "1", 1), "复核相邻点"},
		{scope, strings.Replace(locate, "[0]", "[0,1]", 1), "复核相邻点"},
		{scope, strings.Replace(locate, `"result":{`, `"result":{"incomplete":true,`, 1), "复核相邻点"},
	} {
		if a, ok := run(tc[0], tc[1], tc[2]); ok {
			t.Fatalf("unexpected follow-up %v", a)
		}
	}
}
