// Package trend stores bounded, read-only acquisition samples and portable archives.
package trend

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"
)

const (
	MaxSamples = 1200
	MaxSeries = 8
	ArchiveVersion = 1
)

type Series struct {
	Label string `json:"label"`
	Unit string `json:"unit,omitempty"`
}

type Sample struct {
	Time time.Time `json:"time"`
	Values []string `json:"values"` // exact decimal text; empty means missing, not zero
}

type Document struct {
	Version int `json:"version"`
	Target string `json:"target"`
	Series []Series `json:"series"`
	Samples []Sample `json:"samples"`
}

type Buffer struct {
	mu sync.Mutex
	doc Document
	next int
	revision uint64
}

func New(target string, series []Series) *Buffer {
	return &Buffer{doc: Document{Version: ArchiveVersion, Target: target, Series: slices.Clone(series)}}
}

func Number(s string) (float64, bool) {
	if s == "" || len(s) > 128 {
		return 0, false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || c == '.' || c == '+' || c == '-' || c == 'e' || c == 'E') { return 0, false }
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func (b *Buffer) Add(at time.Time, values []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if at.IsZero() || len(values) != len(b.doc.Series) || len(values) == 0 || len(values) > MaxSeries {
		return
	}
	values = slices.Clone(values)
	for i, value := range values {
		if _, ok := Number(value); !ok {
			values[i] = ""
		}
	}
	row := Sample{Time: at, Values: values}
	if len(b.doc.Samples) < MaxSamples {
		b.doc.Samples = append(b.doc.Samples, row)
	} else {
		b.doc.Samples[b.next] = row
		b.next = (b.next+1)%MaxSamples
	}
	b.revision++
}

func (b *Buffer) Revision() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.revision
}

func (b *Buffer) Snapshot() Document {
	b.mu.Lock()
	defer b.mu.Unlock()
	d := b.doc
	d.Series = slices.Clone(d.Series)
	d.Samples = make([]Sample, 0, len(b.doc.Samples))
	for i := range b.doc.Samples {
		s := b.doc.Samples[(b.next+i)%len(b.doc.Samples)]
		s.Values = slices.Clone(s.Values)
		d.Samples = append(d.Samples, s)
	}
	return d
}

func (d Document) Validate() error {
	if d.Version != ArchiveVersion || len(d.Series) == 0 || len(d.Series) > MaxSeries || len(d.Samples) > MaxSamples {
		return errors.New("趋势文件版本、测点数量或样本数量无效")
	}
	for _, series := range d.Series {
		if series.Label == "" || len(series.Label) > 4096 || len(series.Unit) > 256 || series.Unit != d.Series[0].Unit {
			return errors.New("趋势测点名称或单位无效")
		}
	}
	for _, row := range d.Samples {
		if row.Time.IsZero() || len(row.Values) != len(d.Series) {
			return errors.New("趋势样本时间或列数无效")
		}
		for _, value := range row.Values {
			if value != "" {
				if _, ok := Number(value); !ok || len(value) > 128 {
					return errors.New("趋势数值无效")
				}
			}
		}
	}
	return nil
}

func Decode(data []byte) (Document, error) {
	var d Document
	if err := json.Unmarshal(data, &d); err != nil {
		return d, err
	}
	return d, d.Validate()
}

func (d Document) Between(from, to time.Time) Document {
	out := d
	out.Samples = make([]Sample, 0, len(d.Samples))
	for _, row := range d.Samples {
		if (from.IsZero() || !row.Time.Before(from)) && (to.IsZero() || !row.Time.After(to)) {
			out.Samples = append(out.Samples, row)
		}
	}
	return out
}
