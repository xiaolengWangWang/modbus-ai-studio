package regsearch

import (
	"context"
	"errors"
	"fmt"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/slavescan"
)

// DiscoverSpec orchestrates Stage 1 (Slave ID scan) followed by Stage 2 (Register search).
// When SlavesOnly is true, Discover executes only Stage 1 so the caller can let the user
// pick target Slave IDs before launching Stage 2.
type DiscoverSpec struct {
	AutoScanSlaves bool
	SlavesOnly     bool
	FromSlave      int
	ToSlave        int
	SlaveTimeout   time.Duration
	SlaveProbes    []slavescan.Probe
	Search         SearchSpec
}

type countingClient struct {
	inner Client
	reqs  *int
}

func (c *countingClient) Do(ctx context.Context, req modbus.Request) (*modbus.Response, error) {
	*c.reqs++
	return c.inner.Do(ctx, req)
}

// Discover runs Stage 1 (when AutoScanSlaves is true) via internal/slavescan and passes
// all discovered online Slave IDs into Stage 2 Scan.
func Discover(ctx context.Context, c Client, spec DiscoverSpec, progress func(Progress)) (Snapshot, error) {
	if c == nil {
		return Snapshot{}, errors.New("未连接设备")
	}
	if err := spec.Validate(); err != nil {
		return Snapshot{}, err
	}

	var slaveHits []SlaveHitSummary
	searchSpec := spec.Search
	stage1Reqs := 0

	if spec.AutoScanSlaves || spec.SlavesOnly {
		from, to := spec.FromSlave, spec.ToSlave
		if from == 0 && to == 0 {
			from, to = 1, 247
		}
		toTimeout := spec.SlaveTimeout
		if toTimeout == 0 {
			toTimeout = 200 * time.Millisecond
		}
		probes := slavescan.Probes(spec.SlaveProbes...)
		totalSlaves := to - from + 1
		cc := &countingClient{inner: c, reqs: &stage1Reqs}
		res, err := slavescan.ScanDetailed(ctx, cc, from, to, toTimeout, probes, func(id int, r slavescan.Result) {
			if progress == nil {
				return
			}
			progress(Progress{
				Stage:      "slavescan",
				Slave:      byte(id),
				DoneUnits:  r.Completed,
				TotalUnits: totalSlaves,
				Hits:       len(r.Hits),
				Requests:   stage1Reqs,
				Note:       fmt.Sprintf("已扫描站号 %d / %d，命中 %d 个", id, to, len(r.Hits)),
			})
		})
		for _, h := range res.Hits {
			var exc byte
			if ex, ok := modbus.AsException(h.Err); ok {
				exc = byte(ex.Code)
			}
			slaveHits = append(slaveHits, SlaveHitSummary{
				Slave:           byte(h.ID),
				Probe:           h.Probe.String(),
				RTTMS:           float64(h.RTT.Microseconds()) / 1000,
				Note:            h.Note(),
				ExceptionCode:   exc,
				RecommendedArea: modbus.AreaOf(h.Probe.Function),
			})
			searchSpec.Slaves = append(searchSpec.Slaves, byte(h.ID))
			if searchSpec.knownOnline == nil {
				searchSpec.knownOnline = make(map[byte]bool, len(res.Hits))
			}
			searchSpec.knownOnline[byte(h.ID)] = true
		}
		if err != nil {
			return Snapshot{
				Version:    SnapshotVersion,
				CreatedAt:  time.Now().UTC(),
				Spec:       searchSpec,
				SlaveHits:  slaveHits,
				Entries:    []RegisterEntry{},
				Spans:      []AddressSpan{},
				Candidates: []Candidate{},
				Summary:    Summary{Requests: stage1Reqs, Strategy: searchSpec.Strategy},
			}, err
		}
		if spec.SlavesOnly || res.Canceled || len(searchSpec.Slaves) == 0 {
			return Snapshot{
				Version:    SnapshotVersion,
				CreatedAt:  time.Now().UTC(),
				Spec:       searchSpec,
				SlaveHits:  slaveHits,
				Entries:    []RegisterEntry{},
				Spans:      []AddressSpan{},
				Candidates: []Candidate{},
				Summary:    Summary{Requests: stage1Reqs, Canceled: res.Canceled, Strategy: searchSpec.Strategy},
			}, nil
		}
	}

	snap, err := Scan(ctx, c, searchSpec, progress)
	snap.SlaveHits = slaveHits
	snap.Summary.Requests += stage1Reqs
	return snap, err
}
