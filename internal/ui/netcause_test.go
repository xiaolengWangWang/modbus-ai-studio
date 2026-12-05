package ui

import (
	"net"
	"strings"
	"testing"
)

func TestConnectionAddressUsesPortableSeparator(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()

	got := connAddrs(left)
	if !strings.Contains(got, " -> ") {
		t.Fatalf("connection address %q does not contain portable separator", got)
	}
	if strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("connection address contains replacement character: %q", got)
	}
}
