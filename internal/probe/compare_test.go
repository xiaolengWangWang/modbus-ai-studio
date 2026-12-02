package probe

import (
	"strings"
	"testing"
)

func TestCompareRequestsKeepsUnmatchedAndPhase(t *testing.T) {
	a, err := ReadJSONL(strings.NewReader(`{"slave":1,"function":3,"address":12,"quantity":1,"phase":"word","result":"SUCCESS","duration_ms":5}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := ReadJSONL(strings.NewReader("{\"slave\":1,\"function\":3,\"address\":12,\"quantity\":1,\"phase\":\"word\",\"result\":\"EXCEPTION\",\"duration_ms\":9}\n{\"slave\":1,\"function\":3,\"address\":12,\"quantity\":1,\"phase\":\"batch\",\"result\":\"SUCCESS\"}"))
	if err != nil {
		t.Fatal(err)
	}
	rows := CompareRequests(a, b)
	if len(rows) != 2 || rows[0].Before != nil || rows[1].Before == nil || rows[1].After.Result != "EXCEPTION" || rows[1].After.DurationMS-rows[1].Before.DurationMS != 4 {
		t.Fatalf("unexpected rows: %+v", rows)
	}
}

func TestReadJSONLRejectsInvalid(t *testing.T) {
	for _, s := range []string{"", `{}`, `not json`} {
		if _, err := ReadJSONL(strings.NewReader(s)); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
}
