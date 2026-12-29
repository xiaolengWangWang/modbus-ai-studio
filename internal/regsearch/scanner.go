package regsearch

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"modbus-ai-studio/internal/modbus"
)

// fastJumpSteps defines the empty-gap stride progression used by StrategyFast in full 0–65535 scans.
var fastJumpSteps = []uint32{240, 480, 960, 2000}

const fastEmptyChunksThreshold = 4

// Scan executes Stage 2 read-only register/coil scanning for spec.Slaves across segmented or full ranges.
func Scan(ctx context.Context, c Client, spec SearchSpec, progress func(Progress)) (Snapshot, error) {
	if c == nil {
		return Snapshot{}, errors.New("未连接设备")
	}
	if err := spec.Normalize(); err != nil {
		return Snapshot{}, err
	}

	snap := Snapshot{
		Version:    SnapshotVersion,
		CreatedAt:  time.Now().UTC(),
		Spec:       spec,
		Entries:    []RegisterEntry{},
		Spans:      []AddressSpan{},
		Candidates: []Candidate{},
		Summary:    Summary{Strategy: spec.Strategy},
	}

	perSlaveUnits := 0
	for _, a := range spec.Areas {
		for _, r := range spec.rangesForArea(a) {
			perSlaveUnits += r.Count
		}
	}
	totalUnits := perSlaveUnits * len(spec.Slaves)
	if spec.Mode == ModeFull && spec.Resume == nil {
		snap.Entries = make([]RegisterEntry, 0, min(totalUnits, 65536))
	}
	doneUnits := 0

	var (
		lastEmit  time.Time
		lastSlave byte
		lastArea  modbus.Area
	)
	emit := func(slave byte, area modbus.Area, off uint32, note string, force bool) {
		if progress == nil {
			return
		}
		now := time.Now()
		if !force && slave == lastSlave && area == lastArea && now.Sub(lastEmit) < 100*time.Millisecond {
			return
		}
		lastEmit, lastSlave, lastArea = now, slave, area
		progress(Progress{
			Stage:      "regsearch",
			Slave:      slave,
			Area:       area,
			Offset:     off,
			DoneUnits:  doneUnits,
			TotalUnits: totalUnits,
			Hits:       snap.Summary.ReadableEntries,
			NonZero:    snap.Summary.NonZeroEntries,
			Requests:   snap.Summary.Requests,
			Note:       note,
		})
	}

	resuming := spec.Resume != nil && !spec.Resume.Complete
	resumeReached := !resuming

	var connErr error
	for _, slave := range spec.Slaves {
		if ctx.Err() != nil {
			snap.Summary.Canceled = true
			break
		}
		if !resumeReached {
			if slave != spec.Resume.Slave {
				doneUnits += perSlaveUnits
				continue
			}
		}

		snap.Summary.SlavesScanned++
		consecTimeouts := 0
		slaveAborted := false
		slaveHadResponse := spec.knownOnline[slave]

		for _, area := range spec.Areas {
			if ctx.Err() != nil {
				snap.Summary.Canceled = true
				break
			}
			if slaveAborted {
				break
			}
			ranges := spec.rangesForArea(area)
			if !resumeReached {
				if area != spec.Resume.Area {
					for _, r := range ranges {
						doneUnits += r.Count
					}
					continue
				}
			}

			chunk := uint32(DefaultChunkRegs)
			if spec.ChunkRegs > 0 {
				chunk = uint32(spec.ChunkRegs)
			}
			if isBitArea(area) {
				chunk = uint32(DefaultChunkBits)
			}
			areaPruned := false

			for _, rng := range ranges {
				if ctx.Err() != nil {
					snap.Summary.Canceled = true
					break
				}
				if slaveAborted || areaPruned {
					break
				}
				segStart := uint32(rng.Start)
				segEnd := segStart + uint32(rng.Count)
				off := segStart
				if !resumeReached {
					if spec.Resume.NextOffset >= segEnd {
						doneUnits += rng.Count
						continue
					}
					if spec.Resume.NextOffset > segStart {
						doneUnits += int(spec.Resume.NextOffset - segStart)
						off = spec.Resume.NextOffset
					}
					resumeReached = true
				}

				consecEmptyChunks := 0
				jumpIdx := 0

			scanChunk:
				for off < segEnd {
					if ctx.Err() != nil {
						snap.Summary.Canceled = true
						snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
						break
					}
					if slaveAborted || areaPruned {
						break
					}

					// Fast full-scan exponential jump across long illegal-address deserts.
					if spec.Mode == ModeFull && spec.Strategy == StrategyFast && !isBitArea(area) && consecEmptyChunks >= fastEmptyChunksThreshold {
						step := fastJumpSteps[jumpIdx]
						probeOff := off + step - 1
						if probeOff >= segEnd {
							probeOff = segEnd - 1
						}
						resp, err := readOnce(ctx, c, slave, area, uint16(probeOff), 1, spec.Timeout, spec.RequestDelay, &snap.Summary.Requests)
						if ctx.Err() != nil {
							snap.Summary.Canceled = true
							snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
							break
						}
						if errors.Is(err, modbus.ErrConnection) {
							connErr = err
							snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
							break
						}
						if ex, ok := modbus.AsException(err); ok && ex.Code == modbus.ExceptionIllegalFunction {
							slaveHadResponse = true
							consecTimeouts = 0
							appendSpan(&snap, slave, area, off, segEnd, SpanUnsupported, byte(ex.Code), 0, 0)
							doneUnits += int(segEnd - off)
							areaPruned = true
							break
						}
						if ex, ok := modbus.AsException(err); ok && ex.Code == modbus.ExceptionIllegalDataAddress {
							slaveHadResponse = true
							consecTimeouts = 0
							appendSpan(&snap, slave, area, off, probeOff+1, SpanSampled, byte(ex.Code), 0, 0)
							doneUnits += int(probeOff + 1 - off)
							off = probeOff + 1
							snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
							if jumpIdx+1 < len(fastJumpSteps) {
								jumpIdx++
							}
							emit(slave, area, off, "快速跳过空段", false)
							continue
						}
						if errors.Is(err, modbus.ErrTimeout) {
							consecTimeouts++
							if consecTimeouts >= spec.MaxConsecutiveTimeouts {
								appendSpan(&snap, slave, area, off, segEnd, SpanTimeout, 0, 0, 0)
								snap.Summary.SkippedSlaves = append(snap.Summary.SkippedSlaves, slave)
								slaveAborted = true
								break
							}
						} else if err == nil && resp != nil {
							slaveHadResponse = true
							consecTimeouts = 0
						} else if _, ok := modbus.AsException(err); ok {
							slaveHadResponse = true
							consecTimeouts = 0
						}
						// Probe did not return 0x02: bisect [off, probeOff] to skip remaining empty desert quickly.
						if !slaveAborted && !areaPruned && probeOff > off && probeOff-off > chunk {
							lo, hi := off, probeOff
							for hi-lo > chunk {
								if ctx.Err() != nil {
									snap.Summary.Canceled = true
									snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: lo}
									break
								}
								mid := lo + (hi-lo)/2
								_, merr := readOnce(ctx, c, slave, area, uint16(mid), 1, spec.Timeout, spec.RequestDelay, &snap.Summary.Requests)
								if ctx.Err() != nil {
									snap.Summary.Canceled = true
									snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: lo}
									break
								}
								if errors.Is(merr, modbus.ErrConnection) {
									connErr = merr
									snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: lo}
									break
								}
								if mex, ok := modbus.AsException(merr); ok {
									slaveHadResponse = true
									consecTimeouts = 0
									if mex.Code == modbus.ExceptionIllegalFunction {
										appendSpan(&snap, slave, area, lo, segEnd, SpanUnsupported, byte(mex.Code), 0, 0)
										doneUnits += int(segEnd - lo)
										areaPruned = true
										break
									}
									if mex.Code == modbus.ExceptionIllegalDataAddress {
										appendSpan(&snap, slave, area, lo, mid+1, SpanSampled, byte(mex.Code), 0, 0)
										doneUnits += int(mid + 1 - lo)
										lo = mid + 1
										snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: lo}
										continue
									}
									hi = mid
									continue
								}
								if errors.Is(merr, modbus.ErrTimeout) {
									consecTimeouts++
									if consecTimeouts >= spec.MaxConsecutiveTimeouts {
										appendSpan(&snap, slave, area, lo, segEnd, SpanTimeout, 0, 0, 0)
										snap.Summary.SkippedSlaves = append(snap.Summary.SkippedSlaves, slave)
										slaveAborted = true
									}
									break
								}
								slaveHadResponse = true
								consecTimeouts = 0
								hi = mid
							}
							off = lo
							if snap.Summary.Canceled || connErr != nil || slaveAborted || areaPruned {
								break
							}
						}
						consecEmptyChunks = 0
						jumpIdx = 0
					}

					qty := min(chunk, segEnd-off)
					resp, err := readOnce(ctx, c, slave, area, uint16(off), uint16(qty), spec.Timeout, spec.RequestDelay, &snap.Summary.Requests)
					if ctx.Err() != nil {
						snap.Summary.Canceled = true
						snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
						break
					}
					if errors.Is(err, modbus.ErrConnection) {
						connErr = err
						snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
						break
					}
					if err == nil {
						slaveHadResponse = true
						consecTimeouts = 0
						consecEmptyChunks = 0
						jumpIdx = 0
						recordReadable(&snap, slave, area, off, qty, resp, qty > 1)
						doneUnits += int(qty)
						off += qty
						snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
						emit(slave, area, off, "", false)
						continue
					}

					if ex, ok := modbus.AsException(err); ok {
						slaveHadResponse = true
						consecTimeouts = 0
						switch ex.Code {
						case modbus.ExceptionIllegalFunction:
							appendSpan(&snap, slave, area, off, segEnd, SpanUnsupported, byte(ex.Code), 0, 0)
							doneUnits += int(segEnd - off)
							areaPruned = true
							emit(slave, area, segEnd, "功能码不支持（01），已跳过本区", true)
							continue
						case modbus.ExceptionIllegalDataValue:
							// Many PLCs return 0x03 when batch quantity exceeds device max registers per read.
							if qty > 1 {
								nextChunk := max(qty/2, 1)
								if nextChunk < chunk {
									chunk = nextChunk
								}
								emit(slave, area, off, fmt.Sprintf("设备限制单次长度（03），降载至 %d 重试", chunk), true)
								continue
							}
							appendSpan(&snap, slave, area, off, off+qty, SpanError, byte(ex.Code), 0, 0)
							doneUnits += int(qty)
							off += qty
							snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
							emit(slave, area, off, "", false)
							continue
						case modbus.ExceptionIllegalDataAddress:
							fast := spec.Mode == ModeFull && spec.Strategy == StrategyFast
							var probeCache map[uint16]probeOutcome
							if fast && qty > 3 {
								probeCache = make(map[uint16]probeOutcome, 16)
								// Check start, mid, end-1 before paying binary-split cost on an empty chunk.
								probeFound, pruned, timedOut, cErr := checkChunkEndpoints(ctx, c, slave, area, off, qty, spec.Timeout, spec.RequestDelay, &snap.Summary.Requests, &consecTimeouts, spec.MaxConsecutiveTimeouts, probeCache)
								if ctx.Err() != nil {
									snap.Summary.Canceled = true
									snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
									break scanChunk
								}
								if cErr != nil {
									connErr = cErr
									snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
									break scanChunk
								}
								if pruned {
									appendSpan(&snap, slave, area, off, segEnd, SpanUnsupported, byte(modbus.ExceptionIllegalFunction), 0, 0)
									doneUnits += int(segEnd - off)
									areaPruned = true
									continue
								}
								if timedOut {
									appendSpan(&snap, slave, area, off, segEnd, SpanTimeout, 0, 0, 0)
									snap.Summary.SkippedSlaves = append(snap.Summary.SkippedSlaves, slave)
									slaveAborted = true
									continue
								}
								if !probeFound {
									appendSpan(&snap, slave, area, off, off+qty, SpanSampled, byte(ex.Code), 0, 0)
									doneUnits += int(qty)
									off += qty
									consecEmptyChunks++
									snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
									emit(slave, area, off, "", false)
									continue
								}
							}
							foundInChunk, bothFullOK, pruned, timedOut, cErr := splitIllegal(ctx, c, &snap, slave, area, off, qty, spec.Timeout, spec.RequestDelay, &consecTimeouts, spec.MaxConsecutiveTimeouts, fast, probeCache)
							// Splitting visits subranges in order. Resume at the first unfinished address.
							if ctx.Err() != nil || cErr != nil {
								if n := len(snap.Spans); n > 0 {
									last := snap.Spans[n-1]
									if last.Slave == slave && last.Area == area && uint32(last.End) >= off && uint32(last.End) < off+qty {
										off = uint32(last.End) + 1
									}
								}
							}
							if ctx.Err() != nil {
								snap.Summary.Canceled = true
								snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
								break scanChunk
							}
							if cErr != nil {
								connErr = cErr
								snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
								break scanChunk
							}
							if pruned {
								appendSpan(&snap, slave, area, off, segEnd, SpanUnsupported, byte(modbus.ExceptionIllegalFunction), 0, 0)
								doneUnits += int(segEnd - off)
								areaPruned = true
								continue
							}
							if timedOut {
								appendSpan(&snap, slave, area, off, segEnd, SpanTimeout, 0, 0, 0)
								snap.Summary.SkippedSlaves = append(snap.Summary.SkippedSlaves, slave)
								slaveAborted = true
								continue
							}
							// If both halves succeeded intact, the device likely caps max registers per read via 0x02.
							if bothFullOK && !isBitArea(area) && qty > 16 {
								adapted := max(qty/2, 16)
								if adapted < chunk {
									chunk = adapted
								}
							}
							if foundInChunk {
								consecEmptyChunks = 0
								jumpIdx = 0
							} else {
								consecEmptyChunks++
							}
							doneUnits += int(qty)
							off += qty
							snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
							emit(slave, area, off, "", false)
							continue
						default:
							appendSpan(&snap, slave, area, off, off+qty, SpanError, byte(ex.Code), 0, 0)
							doneUnits += int(qty)
							off += qty
							snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
							emit(slave, area, off, "", false)
							continue
						}
					}

					if errors.Is(err, modbus.ErrTimeout) {
						consecTimeouts++
						if consecTimeouts >= spec.MaxConsecutiveTimeouts {
							appendSpan(&snap, slave, area, off, off+qty, SpanTimeout, 0, 0, 0)
							doneUnits += int(qty)
							off += qty
							snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
							snap.Summary.SkippedSlaves = append(snap.Summary.SkippedSlaves, slave)
							slaveAborted = true
							emit(slave, area, off, "连续超时，已跳过当前站号", true)
							break
						}
						// On a confirmed-live slave, a multi-register batch timeout often indicates a
						// silent-drop unmapped hole or oversized read; halve chunk and retry before skipping.
						if slaveHadResponse && qty > 1 {
							nextChunk := max(qty/2, 1)
							if nextChunk < chunk {
								chunk = nextChunk
							}
							emit(slave, area, off, fmt.Sprintf("批量读取超时，降载至 %d 重试", chunk), true)
							continue
						}
						appendSpan(&snap, slave, area, off, off+qty, SpanTimeout, 0, 0, 0)
						doneUnits += int(qty)
						off += qty
						snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
						emit(slave, area, off, "", false)
						continue
					}

					// Other transport/frame error (CRC/LRC/nonstandard): record span and continue.
					consecTimeouts = 0
					appendSpan(&snap, slave, area, off, off+qty, SpanError, 0, 0, 0)
					doneUnits += int(qty)
					off += qty
					snap.Cursor = &Cursor{Slave: slave, Area: area, NextOffset: off}
					emit(slave, area, off, "", false)
				}
				if connErr != nil {
					break
				}
			}
			// If resuming at the exact end of the final range in Resume.Area, mark reached
			// so subsequent areas and slaves are scanned instead of skipped.
			if !resumeReached && slave == spec.Resume.Slave && area == spec.Resume.Area {
				resumeReached = true
			}
			if connErr != nil {
				break
			}
		}
		if connErr != nil {
			break
		}
	}

	if !snap.Summary.Canceled && connErr == nil {
		snap.Cursor = &Cursor{Complete: true}
	}
	cands, truncated := scanCandidates(snap.Entries, spec.Query, spec.MaxCandidates)
	snap.Candidates = cands
	snap.Summary.Candidates = len(cands)
	snap.Summary.Truncated = truncated
	snap.Summary.ErrorSpans = countErrorSpans(snap.Spans)
	return snap, connErr
}

type probeOutcome struct {
	ok      bool
	raw     uint16
	illegal bool
}

// WaitForFeedback waits once before taking the connection polling lock.
func WaitForFeedback(ctx context.Context, delayMS int) bool {
	return sleepCtx(ctx, time.Duration(delayMS)*time.Millisecond)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func readOnce(ctx context.Context, c Client, slave byte, area modbus.Area, addr, qty uint16, timeout, delay time.Duration, reqCount *int) (*modbus.Response, error) {
	const maxBusyRetries = 2
	for attempt := 0; ; attempt++ {
		if delay > 0 && !sleepCtx(ctx, delay) {
			return nil, ctx.Err()
		}
		*reqCount++
		resp, err := c.Do(ctx, modbus.Request{
			Slave:    slave,
			Function: area.ReadFunction(),
			Address:  addr,
			Quantity: qty,
			Timeout:  timeout,
			NoRetry:  true,
		})
		if ex, ok := modbus.AsException(err); ok &&
			(ex.Code == modbus.ExceptionSlaveDeviceBusy || ex.Code == modbus.ExceptionAcknowledge) &&
			attempt < maxBusyRetries {
			backoff := time.Duration(attempt+1) * 50 * time.Millisecond
			if !sleepCtx(ctx, backoff) {
				return nil, ctx.Err()
			}
			continue
		}
		return resp, err
	}
}

func checkChunkEndpoints(ctx context.Context, c Client, slave byte, area modbus.Area, off, qty uint32, timeout, delay time.Duration, reqCount *int, consecTimeouts *int, maxTimeouts int, cache map[uint16]probeOutcome) (found, pruned, timedOut bool, connErr error) {
	pts := []uint32{off, off + qty/2, off + qty - 1}
	for _, p := range pts {
		if ctx.Err() != nil {
			return false, false, false, nil
		}
		addr := uint16(p)
		if cache != nil {
			if oc, hit := cache[addr]; hit {
				if oc.ok {
					return true, false, false, nil
				}
				if oc.illegal {
					continue
				}
			}
		}
		resp, err := readOnce(ctx, c, slave, area, addr, 1, timeout, delay, reqCount)
		if ctx.Err() != nil {
			return false, false, false, nil
		}
		if errors.Is(err, modbus.ErrConnection) {
			return false, false, false, err
		}
		if err == nil {
			*consecTimeouts = 0
			if cache != nil {
				cache[addr] = probeOutcome{ok: true, raw: extractSingle(area, resp, 0)}
			}
			return true, false, false, nil
		}
		if ex, ok := modbus.AsException(err); ok {
			*consecTimeouts = 0
			if ex.Code == modbus.ExceptionIllegalFunction {
				return false, true, false, nil
			}
			if ex.Code == modbus.ExceptionIllegalDataAddress {
				if cache != nil {
					cache[addr] = probeOutcome{illegal: true}
				}
				continue
			}
			return true, false, false, nil
		}
		if errors.Is(err, modbus.ErrTimeout) {
			*consecTimeouts++
			if *consecTimeouts >= maxTimeouts {
				return false, false, true, nil
			}
			return true, false, false, nil
		}
		return true, false, false, nil
	}
	return false, false, false, nil
}

func splitIllegal(ctx context.Context, c Client, snap *Snapshot, slave byte, area modbus.Area, off, qty uint32, timeout, delay time.Duration, consecTimeouts *int, maxTimeouts int, fast bool, cache map[uint16]probeOutcome) (found, bothFullOK, pruned, timedOut bool, connErr error) {
	if ctx.Err() != nil {
		return false, false, false, false, nil
	}
	if qty == 1 {
		appendSpan(snap, slave, area, off, off+1, SpanIllegal, byte(modbus.ExceptionIllegalDataAddress), 0, 0)
		return false, false, false, false, nil
	}
	// In exact mode, linearly scan small <=8-register 0x02 blocks rather than paying 2*qty-1
	// binary-split overhead on empty sub-blocks.
	if !fast && qty <= 8 {
		allOK := true
		for cur := off; cur < off+qty; cur++ {
			if ctx.Err() != nil {
				return found, false, false, false, nil
			}
			addr := uint16(cur)
			if cache != nil {
				if oc, hit := cache[addr]; hit {
					if oc.ok {
						recordSingleCached(snap, slave, area, addr, oc.raw)
						found = true
						continue
					}
					if oc.illegal {
						allOK = false
						appendSpan(snap, slave, area, cur, cur+1, SpanIllegal, byte(modbus.ExceptionIllegalDataAddress), 0, 0)
						continue
					}
				}
			}
			resp, err := readOnce(ctx, c, slave, area, addr, 1, timeout, delay, &snap.Summary.Requests)
			if ctx.Err() != nil {
				return found, false, false, false, nil
			}
			if errors.Is(err, modbus.ErrConnection) {
				return found, false, false, false, err
			}
			if err == nil {
				*consecTimeouts = 0
				recordReadable(snap, slave, area, cur, 1, resp, false)
				found = true
				continue
			}
			allOK = false
			if ex, ok := modbus.AsException(err); ok {
				*consecTimeouts = 0
				switch ex.Code {
				case modbus.ExceptionIllegalFunction:
					return found, false, true, false, nil
				case modbus.ExceptionIllegalDataAddress:
					appendSpan(snap, slave, area, cur, cur+1, SpanIllegal, byte(ex.Code), 0, 0)
				default:
					appendSpan(snap, slave, area, cur, cur+1, SpanError, byte(ex.Code), 0, 0)
				}
				continue
			}
			if errors.Is(err, modbus.ErrTimeout) {
				*consecTimeouts++
				appendSpan(snap, slave, area, cur, cur+1, SpanTimeout, 0, 0, 0)
				if *consecTimeouts >= maxTimeouts {
					return found, false, false, true, nil
				}
				continue
			}
			*consecTimeouts = 0
			appendSpan(snap, slave, area, cur, cur+1, SpanError, 0, 0, 0)
		}
		return found, allOK, false, false, nil
	}
	half := qty / 2
	halves := [][2]uint32{{off, half}, {off + half, qty - half}}
	directOKHalves := 0
	for _, h := range halves {
		if ctx.Err() != nil {
			return found, false, false, false, nil
		}
		hOff, hQty := h[0], h[1]
		if hQty == 1 && cache != nil {
			if oc, hit := cache[uint16(hOff)]; hit {
				if oc.ok {
					recordSingleCached(snap, slave, area, uint16(hOff), oc.raw)
					found = true
					directOKHalves++
					continue
				}
				if oc.illegal {
					appendSpan(snap, slave, area, hOff, hOff+1, SpanIllegal, byte(modbus.ExceptionIllegalDataAddress), 0, 0)
					continue
				}
			}
		}
		resp, err := readOnce(ctx, c, slave, area, uint16(hOff), uint16(hQty), timeout, delay, &snap.Summary.Requests)
		if ctx.Err() != nil {
			return found, false, false, false, nil
		}
		if errors.Is(err, modbus.ErrConnection) {
			return found, false, false, false, err
		}
		if err == nil {
			*consecTimeouts = 0
			recordReadable(snap, slave, area, hOff, hQty, resp, hQty > 1)
			found = true
			directOKHalves++
			continue
		}
		if ex, ok := modbus.AsException(err); ok {
			*consecTimeouts = 0
			switch ex.Code {
			case modbus.ExceptionIllegalFunction:
				return found, false, true, false, nil
			case modbus.ExceptionIllegalDataAddress, modbus.ExceptionIllegalDataValue:
				if ex.Code == modbus.ExceptionIllegalDataAddress && fast && hQty > 6 {
					probeFound, subPruned, subTimeout, subConn := checkChunkEndpoints(ctx, c, slave, area, hOff, hQty, timeout, delay, &snap.Summary.Requests, consecTimeouts, maxTimeouts, cache)
					if ctx.Err() != nil {
						return found, false, false, false, nil
					}
					if subConn != nil {
						return found, false, false, false, subConn
					}
					if subPruned || subTimeout {
						return found, false, subPruned, subTimeout, nil
					}
					if !probeFound {
						appendSpan(snap, slave, area, hOff, hOff+hQty, SpanSampled, byte(ex.Code), 0, 0)
						continue
					}
				}
				subFound, _, subPruned, subTimeout, subConn := splitIllegal(ctx, c, snap, slave, area, hOff, hQty, timeout, delay, consecTimeouts, maxTimeouts, fast, cache)
				if subFound {
					found = true
				}
				if subPruned || subTimeout || subConn != nil {
					return found, false, subPruned, subTimeout, subConn
				}
			default:
				appendSpan(snap, slave, area, hOff, hOff+hQty, SpanError, byte(ex.Code), 0, 0)
			}
			continue
		}
		if errors.Is(err, modbus.ErrTimeout) {
			*consecTimeouts++
			appendSpan(snap, slave, area, hOff, hOff+hQty, SpanTimeout, 0, 0, 0)
			if *consecTimeouts >= maxTimeouts {
				return found, false, false, true, nil
			}
			continue
		}
		*consecTimeouts = 0
		appendSpan(snap, slave, area, hOff, hOff+hQty, SpanError, 0, 0, 0)
	}
	return found, directOKHalves == 2, false, false, nil
}

func recordSingleCached(snap *Snapshot, slave byte, area modbus.Area, addr uint16, raw uint16) {
	nonZero, zero := 0, 0
	if raw != 0 {
		nonZero = 1
	} else {
		zero = 1
	}
	snap.Entries = append(snap.Entries, RegisterEntry{
		Slave:     slave,
		Area:      area,
		AreaName:  areaName(area),
		Offset:    addr,
		Ref:       modbus.Reference(area, addr),
		Status:    "ok",
		Raw:       raw,
		Zero:      raw == 0,
		BatchOnly: false,
	})
	snap.Summary.ReadableEntries++
	snap.Summary.NonZeroEntries += nonZero
	snap.Summary.ZeroEntries += zero
	appendSpan(snap, slave, area, uint32(addr), uint32(addr)+1, SpanReadable, 0, nonZero, zero)
}

func recordReadable(snap *Snapshot, slave byte, area modbus.Area, off, qty uint32, resp *modbus.Response, batchOnly bool) {
	if resp == nil {
		return
	}
	nonZero, zero := 0, 0
	if isBitArea(area) {
		n := min(int(qty), len(resp.Bits))
		for i := 0; i < n; i++ {
			addr := uint16(off + uint32(i))
			var raw uint16
			if resp.Bits[i] {
				raw = 1
				nonZero++
			} else {
				zero++
			}
			snap.Entries = append(snap.Entries, RegisterEntry{
				Slave:     slave,
				Area:      area,
				AreaName:  areaName(area),
				Offset:    addr,
				Ref:       modbus.Reference(area, addr),
				Status:    "ok",
				Raw:       raw,
				Zero:      raw == 0,
				BatchOnly: batchOnly,
			})
		}
	} else {
		n := min(int(qty), len(resp.Registers))
		for i := 0; i < n; i++ {
			addr := uint16(off + uint32(i))
			raw := resp.Registers[i]
			if raw != 0 {
				nonZero++
			} else {
				zero++
			}
			snap.Entries = append(snap.Entries, RegisterEntry{
				Slave:     slave,
				Area:      area,
				AreaName:  areaName(area),
				Offset:    addr,
				Ref:       modbus.Reference(area, addr),
				Status:    "ok",
				Raw:       raw,
				Zero:      raw == 0,
				BatchOnly: batchOnly,
			})
		}
	}
	snap.Summary.ReadableEntries += nonZero + zero
	snap.Summary.NonZeroEntries += nonZero
	snap.Summary.ZeroEntries += zero
	appendSpan(snap, slave, area, off, off+uint32(nonZero+zero), SpanReadable, 0, nonZero, zero)
}

func appendSpan(snap *Snapshot, slave byte, area modbus.Area, start, end uint32, state SpanState, exc byte, nonZero, zero int) {
	if end <= start {
		return
	}
	if n := len(snap.Spans); n > 0 {
		last := &snap.Spans[n-1]
		if last.Slave == slave && last.Area == area && last.State == state && last.ExcCode == exc && uint32(last.End)+1 == start {
			last.End = uint16(end - 1)
			last.Count = int(end - uint32(last.Start))
			last.RefSpan = modbus.ReferenceSpan(area, last.Start, last.Count)
			last.NonZeroCount += nonZero
			last.ZeroCount += zero
			return
		}
	}
	cnt := int(end - start)
	snap.Spans = append(snap.Spans, AddressSpan{
		Slave:        slave,
		Area:         area,
		AreaName:     areaName(area),
		Start:        uint16(start),
		End:          uint16(end - 1),
		Count:        cnt,
		RefSpan:      modbus.ReferenceSpan(area, uint16(start), cnt),
		State:        state,
		ExcCode:      exc,
		NonZeroCount: nonZero,
		ZeroCount:    zero,
	})
}

func countErrorSpans(spans []AddressSpan) int {
	n := 0
	for _, sp := range spans {
		if sp.State != SpanReadable {
			n++
		}
	}
	return n
}

type entryKey struct {
	slave  byte
	area   modbus.Area
	offset uint16
}

// MergeSnapshots combines a previous partial Snapshot with a resumed continuation Snapshot
// and re-evaluates candidates over the merged entries.
func MergeSnapshots(prev, next Snapshot) Snapshot {
	out := next
	if len(prev.SlaveHits) > 0 && len(out.SlaveHits) == 0 {
		out.SlaveHits = slices.Clone(prev.SlaveHits)
	}
	seen := make(map[entryKey]int, len(prev.Entries)+len(next.Entries))
	entries := make([]RegisterEntry, 0, len(prev.Entries)+len(next.Entries))
	addEntry := func(e RegisterEntry) {
		k := entryKey{e.Slave, e.Area, e.Offset}
		if idx, ok := seen[k]; ok {
			entries[idx] = e
			return
		}
		seen[k] = len(entries)
		entries = append(entries, e)
	}
	for _, e := range prev.Entries {
		addEntry(e)
	}
	for _, e := range next.Entries {
		addEntry(e)
	}
	out.Entries = entries
	out.Spans = append(slices.Clone(prev.Spans), next.Spans...)
	nonZero, zero := 0, 0
	for _, e := range entries {
		if e.Status != "ok" {
			continue
		}
		if e.Zero {
			zero++
		} else {
			nonZero++
		}
	}
	out.Summary.Requests = prev.Summary.Requests + next.Summary.Requests
	out.Summary.ReadableEntries = nonZero + zero
	out.Summary.NonZeroEntries = nonZero
	out.Summary.ZeroEntries = zero
	out.Summary.ErrorSpans = countErrorSpans(out.Spans)
	maxC := out.Spec.MaxCandidates
	if maxC <= 0 {
		maxC = DefaultMaxCandidates
	}
	cands, truncated := scanCandidates(out.Entries, out.Spec.Query, maxC)
	out.Candidates = cands
	out.Summary.Candidates = len(cands)
	out.Summary.Truncated = truncated
	return out
}

// RefineSpec configures a targeted re-read over previously discovered candidates.
type RefineSpec struct {
	Filter    FilterSpec    `json:"filter,omitempty"`
	Delta     RefineDelta   `json:"delta,omitempty"`
	Target    float64       `json:"target,omitempty"`
	Tolerance float64       `json:"tolerance,omitempty"`
	Timeout   time.Duration `json:"timeout,omitempty"`
}

// Refine re-reads only the addresses covered by prev (after optional local Filter)
// and filters candidates by Delta (eq / changed / unchanged / inc / dec).
func Refine(ctx context.Context, c Client, prev Snapshot, spec RefineSpec, progress func(Progress)) (Snapshot, error) {
	if c == nil {
		return Snapshot{}, errors.New("未连接设备")
	}
	if spec.Delta == "" {
		spec.Delta = DeltaChanged
	}
	if err := ValidateRefineSpec(spec); err != nil {
		return Snapshot{}, err
	}

	if spec.Delta == DeltaToggle && prev.Spec.Query.Kind != "" && prev.Spec.Query.Kind != QueryAny {
		return Snapshot{}, errors.New("按位寻点请先清空目标值、Hex 和字符串，再开始搜索")
	}
	filter := spec.Filter
	if filter.Preset == "" && !filter.Usable && !filter.NonZero && !filter.ZeroOnly && !filter.ChangedOnly && !filter.ErrorsOnly {
		filter.Usable = true
	}
	view := FilterSnapshot(prev, filter)
	if prev.Spec.Query.Kind == QueryAny || prev.Spec.Query.Kind == "" {
		return refineRaw(ctx, c, prev, view, spec, progress)
	}

	prevEntryMap := make(map[entryKey]RegisterEntry, len(prev.Entries))
	for _, e := range prev.Entries {
		if e.Status == "ok" {
			prevEntryMap[entryKey{e.Slave, e.Area, e.Offset}] = e
		}
	}

	// Collect all required offsets (covering multi-register candidates as well as filtered entries).
	type groupKey struct {
		slave byte
		area  modbus.Area
	}
	needed := make(map[groupKey]map[uint16]struct{})
	addOff := func(slave byte, area modbus.Area, off uint16) {
		if slave == 0 || !isValidArea(area) {
			return
		}
		gk := groupKey{slave, area}
		if needed[gk] == nil {
			needed[gk] = make(map[uint16]struct{})
		}
		needed[gk][off] = struct{}{}
	}
	for _, e := range view.Entries {
		if e.Status == "ok" {
			addOff(e.Slave, e.Area, e.Offset)
		}
	}
	for _, cand := range view.Candidates {
		w := CandidateWordWidth(cand)
		for k := 0; k < w && int(cand.Offset)+k < 65536; k++ {
			addOff(cand.Slave, cand.Area, cand.Offset+uint16(k))
		}
	}

	var gkeys []groupKey
	for gk := range needed {
		gkeys = append(gkeys, gk)
	}
	sort.Slice(gkeys, func(i, j int) bool {
		if gkeys[i].slave != gkeys[j].slave {
			return gkeys[i].slave < gkeys[j].slave
		}
		return gkeys[i].area < gkeys[j].area
	})

	out := Snapshot{
		Version:    SnapshotVersion,
		CreatedAt:  time.Now().UTC(),
		Spec:       prev.Spec,
		SlaveHits:  slices.Clone(prev.SlaveHits),
		Entries:    []RegisterEntry{},
		Spans:      []AddressSpan{},
		Candidates: []Candidate{},
		Summary:    Summary{Strategy: prev.Spec.Strategy},
	}

	timeout := spec.Timeout
	if timeout == 0 {
		timeout = prev.Spec.Timeout
	}

	newVals := make(map[entryKey]RegisterEntry)
	seenSlaves := map[byte]bool{}
	var connErr error
	for _, gk := range gkeys {
		if ctx.Err() != nil {
			out.Summary.Canceled = true
			break
		}
		if !seenSlaves[gk.slave] {
			seenSlaves[gk.slave] = true
			out.Summary.SlavesScanned++
		}
		offs := make([]uint16, 0, len(needed[gk]))
		for off := range needed[gk] {
			offs = append(offs, off)
		}
		slices.Sort(offs)

		maxSpan := DefaultChunkRegs
		if prev.Spec.ChunkRegs > 0 {
			maxSpan = prev.Spec.ChunkRegs
		}
		if isBitArea(gk.area) {
			maxSpan = DefaultChunkBits
		}

		// Batch adjacent/nearby offsets (gap <= 8) to minimize round trips while staying inside chunk limits.
		for i := 0; i < len(offs); {
			if ctx.Err() != nil {
				out.Summary.Canceled = true
				break
			}
			start := uint32(offs[i])
			end := start + 1
			j := i + 1
			for j < len(offs) {
				next := uint32(offs[j])
				if next-end <= 8 && int(next+1-start) <= maxSpan {
					end = next + 1
					j++
				} else {
					break
				}
			}
			targetSet := needed[gk]
			resp, err := readOnce(ctx, c, gk.slave, gk.area, uint16(start), uint16(end-start), timeout, prev.Spec.RequestDelay, &out.Summary.Requests)
			if errors.Is(err, modbus.ErrConnection) {
				connErr = err
				break
			}
			if errors.Is(err, modbus.ErrTimeout) {
				return out, err
			}
			if err != nil {
				// Fall back to per-offset single reads when a merged batch encounters an exception across a gap.
				for k := i; k < j; k++ {
					if ctx.Err() != nil {
						out.Summary.Canceled = true
						break
					}
					o := offs[k]
					sr, serr := readOnce(ctx, c, gk.slave, gk.area, o, 1, timeout, prev.Spec.RequestDelay, &out.Summary.Requests)
					if errors.Is(serr, modbus.ErrTimeout) {
						return out, serr
					}
					if errors.Is(serr, modbus.ErrConnection) {
						connErr = serr
						break
					}
					if serr == nil {
						recordRefineEntry(&out, prevEntryMap, newVals, gk.slave, gk.area, o, extractSingle(gk.area, sr, 0), false)
					}
				}
			} else {
				for pos := start; pos < end; pos++ {
					o := uint16(pos)
					if _, want := targetSet[o]; !want {
						continue
					}
					recordRefineEntry(&out, prevEntryMap, newVals, gk.slave, gk.area, o, extractSingle(gk.area, resp, int(pos-start)), end-start > 1)
				}
			}
			i = j
			if progress != nil {
				progress(Progress{
					Stage:      "refine",
					Slave:      gk.slave,
					Area:       gk.area,
					Offset:     end,
					DoneUnits:  len(out.Entries),
					TotalUnits: len(view.Entries),
					Hits:       out.Summary.ReadableEntries,
					NonZero:    out.Summary.NonZeroEntries,
					Requests:   out.Summary.Requests,
				})
			}
			if connErr != nil {
				break
			}
		}
		if connErr != nil {
			break
		}
	}

	// Apply raw-word constraints before decoding. A multi-word candidate
	// survives only if every backing word returned to its initial value.
	if spec.Delta == DeltaInitial {
		for k, e := range newVals {
			if e.InitialRaw == nil || e.Raw != *e.InitialRaw {
				delete(newVals, k)
			}
		}
		spec.Delta = DeltaAny
	}
	// Re-evaluate previous candidates against freshly read words and filter by Delta.
	for _, old := range view.Candidates {
		if isBitArea(old.Area) {
			cur, ok := newVals[entryKey{old.Slave, old.Area, old.Offset}]
			if !ok {
				continue
			}
			newVal := 0.0
			newText := "0"
			newHex := "00"
			if cur.Raw != 0 {
				newVal = 1.0
				newText = "1"
				newHex = "01"
			}
			if !matchDelta(old.Value, newVal, old.ValueText, newText, true, spec) {
				continue
			}
			updated := old
			updated.ToggleMask = cur.ToggleMask
			updated.PrevValueText = old.ValueText
			updated.Value = newVal
			updated.ValueText = newText
			updated.Hex = newHex
			updated.Zero = cur.Zero
			updated.Changed = newText != old.ValueText
			if spec.Delta == DeltaEq {
				updated.Delta = math.Abs(newVal - spec.Target)
			}
			out.Candidates = append(out.Candidates, updated)
			continue
		}

		w := CandidateWordWidth(old)
		regs := make([]uint16, w)
		complete := true
		allZero := true
		anyChanged := false
		for k := 0; k < w; k++ {
			cur, ok := newVals[entryKey{old.Slave, old.Area, old.Offset + uint16(k)}]
			if !ok {
				complete = false
				break
			}
			regs[k] = cur.Raw
			if cur.Raw != 0 {
				allZero = false
			}
			if cur.Changed {
				anyChanged = true
			}
		}
		if !complete {
			continue
		}
		sc := old.Scale
		if sc == 0 {
			sc = 1
		}
		updated := old
		updated.ToggleMask = newVals[entryKey{old.Slave, old.Area, old.Offset}].ToggleMask
		updated.PrevValueText = old.ValueText
		updated.Hex = formatRegsHex(regs)
		updated.Zero = allZero
		updated.Changed = anyChanged
		if old.HasNumeric {
			rawVal, err := modbus.DecodeRaw(old.Type, old.Order, regs)
			if err != nil || math.IsNaN(rawVal) || math.IsInf(rawVal, 0) {
				continue
			}
			scaled := rawVal * sc
			if math.IsNaN(scaled) || math.IsInf(scaled, 0) {
				continue
			}
			newText := formatValueText(old.Type, old.Order, regs, scaled, sc)
			if !matchDelta(old.Value, scaled, old.ValueText, newText, true, spec) {
				continue
			}
			updated.Value = scaled
			updated.ValueText = newText
			updated.Changed = newText != old.ValueText
			if spec.Delta == DeltaEq {
				updated.Delta = math.Abs(scaled - spec.Target)
			}
		} else if old.Type == modbus.DataType("STRING") {
			newText := decodeStringRegs(regs, old.Order)
			if !matchDelta(0, 0, old.ValueText, newText, false, spec) {
				continue
			}
			updated.ValueText = newText
			updated.Changed = newText != old.ValueText
		} else {
			newHexCompact := strings.ReplaceAll(updated.Hex, " ", "")
			if !matchDelta(0, 0, old.Hex, updated.Hex, false, spec) {
				continue
			}
			updated.ValueText = newHexCompact
			updated.Changed = updated.Hex != old.Hex
		}
		out.Candidates = append(out.Candidates, updated)
	}

	// Keep Entries aligned with surviving candidates (so multi-word types and chained Refines
	// retain all backing words) and with Delta on raw QueryAny scans.
	candEntryKeys := make(map[entryKey]struct{}, len(out.Candidates))
	for _, c := range out.Candidates {
		w := CandidateWordWidth(c)
		for k := 0; k < w && int(c.Offset)+k < 65536; k++ {
			candEntryKeys[entryKey{c.Slave, c.Area, c.Offset + uint16(k)}] = struct{}{}
		}
	}
	filteredEntries := make([]RegisterEntry, 0, len(out.Entries))
	nonZero, zero := 0, 0
	for _, e := range out.Entries {
		k := entryKey{e.Slave, e.Area, e.Offset}
		_, keptByCand := candEntryKeys[k]
		if !keptByCand {
			continue
		}
		filteredEntries = append(filteredEntries, e)
		if e.Zero {
			zero++
		} else {
			nonZero++
		}
	}
	out.Entries = filteredEntries
	out.Summary.ReadableEntries = len(filteredEntries)
	out.Summary.NonZeroEntries = nonZero
	out.Summary.ZeroEntries = zero
	out.Summary.Candidates = len(out.Candidates)
	out.Cursor = &Cursor{Complete: !out.Summary.Canceled && connErr == nil}
	return out, connErr
}

func extractSingle(area modbus.Area, resp *modbus.Response, idx int) uint16 {
	if isBitArea(area) {
		if idx < len(resp.Bits) && resp.Bits[idx] {
			return 1
		}
		return 0
	}
	if idx < len(resp.Registers) {
		return resp.Registers[idx]
	}
	return 0
}

func recordRefineEntry(out *Snapshot, prevMap map[entryKey]RegisterEntry, newMap map[entryKey]RegisterEntry, slave byte, area modbus.Area, off uint16, raw uint16, batchOnly bool) {
	k := entryKey{slave: slave, area: area, offset: off}
	var prevPtr *uint16
	changed := false
	if old, ok := prevMap[k]; ok {
		v := old.Raw
		prevPtr = &v
		changed = raw != old.Raw
	}
	entry := RegisterEntry{
		Slave:     slave,
		Area:      area,
		AreaName:  areaName(area),
		Offset:    off,
		Ref:       modbus.Reference(area, off),
		Status:    "ok",
		Raw:       raw,
		PrevRaw:   prevPtr,
		Changed:   changed,
		Zero:      raw == 0,
		BatchOnly: batchOnly,
	}
	entry.InitialRaw = prevMap[k].InitialRaw
	if entry.InitialRaw == nil {
		entry.InitialRaw = prevPtr
	}
	entry.ToggleMask = prevMap[k].ToggleMask
	out.Entries = append(out.Entries, entry)
	newMap[k] = entry
	if raw == 0 {
		out.Summary.ZeroEntries++
	} else {
		out.Summary.NonZeroEntries++
	}
	out.Summary.ReadableEntries++
	appendSpan(out, slave, area, uint32(off), uint32(off)+1, SpanReadable, 0, boolInt(raw != 0), boolInt(raw == 0))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func matchDelta(oldVal, newVal float64, oldText, newText string, numeric bool, spec RefineSpec) bool {
	switch spec.Delta {
	case DeltaAny:
		return true
	case DeltaChanged:
		if numeric {
			return newVal != oldVal
		}
		return newText != oldText
	case DeltaUnchanged:
		if numeric {
			return newVal == oldVal
		}
		return newText == oldText
	case DeltaInc:
		return numeric && newVal > oldVal
	case DeltaDec:
		return numeric && newVal < oldVal
	case DeltaEq:
		return numeric && math.Abs(newVal-spec.Target) <= spec.Tolerance
	default:
		return true
	}
}
