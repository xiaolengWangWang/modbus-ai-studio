package points

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func BenchmarkDesktopCSV(b *testing.B) {
	var buf strings.Builder
	buf.WriteString("Address;Name;DataType;Scale;Unit\r\n")
	for i := 1; i <= 10000; i++ {
		fmt.Fprintf(&buf, "%d;温度%d;INT16;0.1;℃\r\n", 400000+i, i)
	}
	s := buf.String()
	data := []byte(s)
	b.Run("Delimiter", func(b *testing.B) {
		for b.Loop() {
			if DetectCSVDelimiter(s) != ';' {
				b.Fatal("delimiter")
			}
		}
	})
	b.Run("Preview", func(b *testing.B) {
		for b.Loop() {
			imp, _, err := ParseCSVPreview(context.Background(), data, CSVDecodeOptions{}, nil)
			if err != nil || len(imp.Points) != 10000 {
				b.Fatal(err)
			}
		}
	})
}
