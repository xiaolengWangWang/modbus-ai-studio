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
type DiscoverSpec struct {
	AutoScanSlaves bool
	FromSlave      int
	ToSlave        int
	SlaveTimeout   time.Duration
	SlaveProbes    []slavescan.Probe
	Search         SearchSpec
}

// Discover runs Stage 1 (when AutoScanSlaves is true) via internal/slavescan and passes
// all discovered online Slave IDs into Stage 2 Scan.
func Discover(ctx context.Context, c Client, spec DiscoverSpec, progress func(Progress)) (Snapshot, error) {
	if c == nil {
		return Snapshot{}, errors.New("未连接设备")
	}

	var slaveHits []SlaveHitSummary
	searchSpec := spec.Search

	if spec.AutoScanSlaves {
		from, to := spec.FromSlave, spec.ToSlave
		if from == 0 && to == 0 {
			from, to = 1, 247
		}
		toTimeout := spec.SlaveTimeout
		if toTimeout == 0 {
			toTimeout = 200 * time.Millisecond
		}
		if err := slavescan.Validate(from, to, toTimeout); err != nil {
			return Snapshot{}, err
		}
		probes := slavescan.Probes(spec.SlaveProbes...)
		totalSlaves := to - from + 1
		res, err := slavescan.ScanDetailed(ctx, c, from, to, toTimeout, probes, func(id int, r slavescan.Result) {
			if progress == nil {
				return
			}
			progress(Progress{
				Stage:      "slavescan",
				Slave:      byte(id),
				DoneUnits:  r.Completed,
				TotalUnits: totalSlaves,
				Hits:       len(r.Hits),
				Requests:   r.Completed * len(probes),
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
			}, err
		}
		if res.Canceled || len(searchSpec.Slaves) == 0 {
			return Snapshot{
				Version:    SnapshotVersion,
				CreatedAt:  time.Now().UTC(),
				Spec:       searchSpec,
				SlaveHits:  slaveHits,
				Entries:    []RegisterEntry{},
				Spans:      []AddressSpan{},
				Candidates: []Candidate{},
				Summary:    Summary{Canceled: res.Canceled, Strategy: searchSpec.Strategy},
			}, nil
		}
	}

	snap, err := Scan(ctx, c, searchSpec, progress)
	snap.SlaveHits = slaveHits
	return snap, err
}
