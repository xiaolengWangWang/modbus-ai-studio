package web

import (
	"context"

	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
	"modbus-ai-studio/internal/regsearch"
	"modbus-ai-studio/internal/slavescan"
)

type regSearchRequest struct {
	AutoScanSlaves bool     `json:"autoScanSlaves"`
	SlavesOnly     bool     `json:"slavesOnly"`
	From           int      `json:"from"`
	To             int      `json:"to"`
	SlaveTimeoutMS int      `json:"slaveTimeoutMs"`
	ProbeAddress   string   `json:"probeAddress"`
	Slaves         []int    `json:"slaves"`
	Areas          string   `json:"areas"`    // e.g. "3,4" or "4x,3x"
	Mode           string   `json:"mode"`     // "segmented" | "full"
	Range          string   `json:"range"`    // e.g. "0:2000" or "40001:200"
	Strategy       string   `json:"strategy"` // "fast" | "exact"
	TimeoutMS      int      `json:"timeoutMs"`
	ChunkRegs      int      `json:"chunkRegs"`
	RequestDelayMS int      `json:"requestDelayMs"`
	Value          string   `json:"value"`
	Tolerance      float64  `json:"tolerance"`
	TryScales      bool     `json:"tryCommonScales"`
	Types          []string `json:"types"`
	Orders         []string `json:"orders"`
	Hex            string   `json:"hex"`
	Needle         string   `json:"needle"`
}

type regSearchRefineRequest struct {
	WaitMS    int     `json:"waitMs"`
	Filter    string  `json:"filter"`
	Delta     string  `json:"delta"` // "changed" | "inc" | "dec" | "unchanged" | "eq" | "any" | "initial" | "toggle"
	Target    float64 `json:"target"`
	Tolerance float64 `json:"tolerance"`
	TimeoutMS int     `json:"timeoutMs"`
}

type regSearchActionRequest struct {
	Filter string   `json:"filter"`
	Text   string   `json:"text"`
	Slave  int      `json:"slave"`
	Area   string   `json:"area"`
	Min    string   `json:"min"`
	Max    string   `json:"max"`
	Sort   string   `json:"sort"`
	Dir    string   `json:"dir"`
	Keys   []string `json:"keys"`
}

type regSearchBrief struct {
	ID        int                         `json:"id"`
	Running   bool                        `json:"running"`
	Stage     string                      `json:"stage,omitempty"`
	Mode      string                      `json:"mode,omitempty"`
	Progress  string                      `json:"progress,omitempty"`
	Done      int                         `json:"done"`
	Total     int                         `json:"total"`
	SlaveHits []regsearch.SlaveHitSummary `json:"slaveHits,omitempty"`
	Summary   regsearch.Summary           `json:"summary"`
	HasSnap   bool                        `json:"hasSnap"`
	CanUndo   bool                        `json:"canUndo,omitempty"`
	CanResume bool                        `json:"canResume,omitempty"`
	Stopped   bool                        `json:"stopped,omitempty"`
	Error     string                      `json:"error,omitempty"`
}

type regSearchJob struct {
	// Completed jobs own an immutable snapshot. Cache one sorted result for paging.
	pageMu     sync.Mutex
	pageKey    string
	pageView   regsearch.FilterView
	pageSlaves []int
	pageAreas  []string
	cancel     context.CancelFunc

	mu      sync.Mutex
	brief   regSearchBrief
	undo    *regsearch.Snapshot
	snap    regsearch.Snapshot
	hasSnap bool
}

func (j *regSearchJob) snapshotBrief() regSearchBrief {
	j.mu.Lock()
	defer j.mu.Unlock()
	b := j.brief
	b.SlaveHits = append([]regsearch.SlaveHitSummary(nil), b.SlaveHits...)
	if len(b.Summary.SkippedSlaves) > 0 {
		b.Summary.SkippedSlaves = append([]byte(nil), b.Summary.SkippedSlaves...)
	}
	b.CanUndo = j.undo != nil && !b.Running
	b.HasSnap = j.hasSnap
	b.CanResume = j.hasSnap && regsearch.CanResume(j.snap)
	return b
}

func (s *Server) regSearching() bool {
	s.mu.Lock()
	j := s.regSearch
	s.mu.Unlock()
	if j == nil {
		return false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.brief.Running
}

func (s *Server) stopRegSearch() {
	s.mu.Lock()
	j := s.regSearch
	s.mu.Unlock()
	if j != nil && j.cancel != nil {
		j.cancel()
	}
}

func (s *Server) handleRegSearch(w http.ResponseWriter, r *http.Request) {
	var in regSearchRequest
	if !readJSON(w, r, &in) {
		return
	}
	dspec := regsearch.DiscoverSpec{SlavesOnly: in.SlavesOnly}
	if !in.SlavesOnly {
		areas, err := regsearch.ParseAreas(in.Areas)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		tmo := 500 * time.Millisecond
		if in.TimeoutMS > 0 {
			if in.TimeoutMS < 20 || in.TimeoutMS > 10000 {
				writeError(w, http.StatusBadRequest, "单次超时应为 20–10000 ms")
				return
			}
			tmo = time.Duration(in.TimeoutMS) * time.Millisecond
		}
		if in.RequestDelayMS < 0 || in.RequestDelayMS > 5000 {
			writeError(w, http.StatusBadRequest, "请求间隔应为 0–5000 ms")
			return
		}
		spec := regsearch.SearchSpec{
			Areas:        areas,
			Mode:         regsearch.RangeMode(strings.ToLower(strings.TrimSpace(in.Mode))),
			Strategy:     regsearch.FullStrategy(strings.ToLower(strings.TrimSpace(in.Strategy))),
			Timeout:      tmo,
			ChunkRegs:    in.ChunkRegs,
			RequestDelay: time.Duration(in.RequestDelayMS) * time.Millisecond,
		}
		if spec.Mode == "" {
			spec.Mode = regsearch.ModeSegmented
		}
		if spec.Mode == regsearch.ModeSegmented {
			rng := strings.TrimSpace(in.Range)
			if rng == "" {
				rng = "0:2000"
			}
			parsed, err := regsearch.ParseRanges(rng)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			spec.Ranges = parsed
		}
		q, err := parseWebRegSearchQuery(in)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		spec.Query = q
		dspec.Search = spec
	}

	if in.AutoScanSlaves || in.SlavesOnly {
		from, to := in.From, in.To
		if from == 0 && to == 0 {
			from, to = 1, 247
		}
		stmo := 200 * time.Millisecond
		if in.SlaveTimeoutMS > 0 {
			stmo = time.Duration(in.SlaveTimeoutMS) * time.Millisecond
		}
		if err := slavescan.Validate(from, to, stmo); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		dspec.AutoScanSlaves = in.AutoScanSlaves
		dspec.SlavesOnly = in.SlavesOnly
		dspec.FromSlave = from
		dspec.ToSlave = to
		dspec.SlaveTimeout = stmo
		if a := strings.TrimSpace(in.ProbeAddress); a != "" {
			p, err := slavescan.ParseProbe(a)
			if err != nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("试探地址 %s：%v", a, err))
				return
			}
			dspec.SlaveProbes = []slavescan.Probe{p}
		}
	} else {
		if len(in.Slaves) == 0 {
			writeError(w, http.StatusBadRequest, "请指定至少一个站号（1–255），或开启“先搜站号”")
			return
		}
		slaves := make([]byte, 0, len(in.Slaves))
		for _, id := range in.Slaves {
			if id < 1 || id > 255 {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("站号 %d 无效（应为 1–255）", id))
				return
			}
			slaves = append(slaves, byte(id))
		}
		dspec.Search.Slaves = slaves
	}
	if err := dspec.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.probeStart.Lock()
	defer s.probeStart.Unlock()
	if s.busy() {
		writeError(w, http.StatusConflict, "正在执行检测、搜索站号或搜索寄存器，请稍候或先停止")
		return
	}
	client, connCtx := s.dev.currentSession()
	if client == nil {
		writeError(w, http.StatusConflict, "先连接设备，再搜索寄存器")
		return
	}

	// Preserve prior Stage 1 SlaveHits when running direct Stage 2 scan after SlavesOnly.
	var prevHits []regsearch.SlaveHitSummary
	s.mu.Lock()
	if s.regSearch != nil {
		s.regSearch.mu.Lock()
		if len(s.regSearch.snap.SlaveHits) > 0 {
			prevHits = append([]regsearch.SlaveHitSummary(nil), s.regSearch.snap.SlaveHits...)
		}
		s.regSearch.mu.Unlock()
	}
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(connCtx)
	j := &regSearchJob{cancel: cancel}
	modeLabel := string(dspec.Search.Mode)
	stageLabel := "regsearch"
	if dspec.SlavesOnly {
		modeLabel = "slaves"
		stageLabel = "slavescan"
	} else if dspec.AutoScanSlaves {
		stageLabel = "slavescan"
	}
	j.brief = regSearchBrief{
		Running:  true,
		Stage:    stageLabel,
		Mode:     modeLabel,
		Progress: "等待读取表在途请求结束…",
	}

	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		cancel()
		writeError(w, http.StatusServiceUnavailable, "服务正在关闭")
		return
	}
	if connCtx.Err() != nil {
		s.mu.Unlock()
		cancel()
		writeError(w, http.StatusConflict, "连接已断开，请重新连接后再搜索寄存器")
		return
	}
	s.regSearchID++
	j.brief.ID = s.regSearchID
	s.regSearch = j
	initial := j.snapshotBrief()
	started := time.Now()
	s.wg.Go(func() {
		defer cancel()
		var snap regsearch.Snapshot
		var runErr error
		if ctx.Err() == nil {
			s.pollGate.Lock()
			if ctx.Err() == nil {
				snap, runErr = regsearch.Discover(ctx, client, dspec, func(p regsearch.Progress) {
					eta := regsearch.FormatElapsedAndETA(time.Since(started), p.DoneUnits, p.TotalUnits)
					j.mu.Lock()
					j.brief.Stage = p.Stage
					j.brief.Done = p.DoneUnits
					j.brief.Total = p.TotalUnits
					j.brief.Progress = fmt.Sprintf("[%s] Slave %d 偏移 %d · 可用 %d（非0 %d）· 请求 %d · %s %s",
						p.Stage, p.Slave, p.Offset, p.Hits, p.NonZero, p.Requests, eta, p.Note)
					j.mu.Unlock()
					s.changed()
				})
			}
			s.pollGate.Unlock()
		}
		if errors.Is(runErr, modbus.ErrConnection) {
			s.dev.linkDown(client, runErr)
		}
		if !dspec.AutoScanSlaves && !dspec.SlavesOnly && len(snap.SlaveHits) == 0 && len(prevHits) > 0 {
			snap.SlaveHits = prevHits
		}
		j.mu.Lock()
		j.snap = snap
		j.hasSnap = true
		j.brief.Running = false
		j.brief.Stopped = ctx.Err() != nil || snap.Summary.Canceled
		j.brief.CanResume = regsearch.CanResume(snap)
		j.brief.Summary = snap.Summary
		j.brief.SlaveHits = snap.SlaveHits
		elapsedText := regsearch.FormatElapsedAndETA(time.Since(started), 1, 1)
		if dspec.SlavesOnly {
			j.brief.Progress = fmt.Sprintf("阶段 1 完成（%s）：发现 %d 个在线站号 · 请求 %d。请勾选站号后点击“扫描已选站号”。",
				elapsedText, len(snap.SlaveHits), snap.Summary.Requests)
		} else {
			j.brief.Progress = fmt.Sprintf("完成（%s）：站号 %d · 可用 %d（非0 %d / 全0 %d）· 异常段 %d · 请求 %d",
				elapsedText, snap.Summary.SlavesScanned, snap.Summary.ReadableEntries, snap.Summary.NonZeroEntries,
				snap.Summary.ZeroEntries, snap.Summary.ErrorSpans, snap.Summary.Requests)
		}
		if runErr != nil {
			if errors.Is(runErr, modbus.ErrConnection) {
				j.brief.Error = "搜索中途连接断开：" + runErr.Error()
			} else {
				j.brief.Error = "搜索失败：" + runErr.Error()
			}
		}
		detail := j.brief.Progress
		j.mu.Unlock()
		s.logs.add(logView{Time: time.Now().Format("15:04:05"), Kind: "REGSEARCH", Detail: detail})
		s.changed()
	})
	s.mu.Unlock()
	s.logs.add(logView{Time: time.Now().Format("15:04:05"), Kind: "REGSEARCH", Detail: "开始只读搜索站号与寄存器，读取表暂停"})
	s.changed()
	writeJSON(w, http.StatusAccepted, initial)
}

func (s *Server) handleRegSearchResume(w http.ResponseWriter, r *http.Request) {
	s.probeStart.Lock()
	defer s.probeStart.Unlock()
	if s.busy() {
		writeError(w, http.StatusConflict, "正在执行检测、搜索站号或搜索寄存器，请稍候或先停止")
		return
	}
	s.mu.Lock()
	prevJob := s.regSearch
	s.mu.Unlock()
	if prevJob == nil {
		writeError(w, http.StatusConflict, "暂无可断点续扫的搜索任务")
		return
	}
	prevJob.mu.Lock()
	hasPrev, prevSnap := prevJob.hasSnap, prevJob.snap
	prevJob.mu.Unlock()
	if !hasPrev || !regsearch.CanResume(prevSnap) {
		writeError(w, http.StatusConflict, "当前搜索已完成或没有可续扫的断点游标")
		return
	}
	client, connCtx := s.dev.currentSession()
	if client == nil {
		writeError(w, http.StatusConflict, "先连接设备，再执行断点续扫")
		return
	}
	ctx, cancel := context.WithCancel(connCtx)
	j := &regSearchJob{cancel: cancel, snap: prevSnap, hasSnap: true}
	j.brief = regSearchBrief{
		Running:   true,
		Stage:     "regsearch",
		Mode:      string(prevSnap.Spec.Mode),
		Progress:  "正在从断点游标继续扫描…",
		SlaveHits: append([]regsearch.SlaveHitSummary(nil), prevSnap.SlaveHits...),
		Summary:   prevSnap.Summary,
	}

	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		cancel()
		writeError(w, http.StatusServiceUnavailable, "服务正在关闭")
		return
	}
	if connCtx.Err() != nil {
		s.mu.Unlock()
		cancel()
		writeError(w, http.StatusConflict, "连接已断开")
		return
	}
	s.regSearchID++
	j.brief.ID = s.regSearchID
	s.regSearch = j
	initial := j.snapshotBrief()
	started := time.Now()
	s.wg.Go(func() {
		defer cancel()
		var merged regsearch.Snapshot
		var runErr error
		if ctx.Err() == nil {
			s.pollGate.Lock()
			if ctx.Err() == nil {
				merged, runErr = regsearch.Resume(ctx, client, prevSnap, 500*time.Millisecond, func(p regsearch.Progress) {
					eta := regsearch.FormatElapsedAndETA(time.Since(started), p.DoneUnits, p.TotalUnits)
					j.mu.Lock()
					j.brief.Stage = p.Stage
					j.brief.Done = p.DoneUnits
					j.brief.Total = p.TotalUnits
					j.brief.Progress = fmt.Sprintf("[resume] Slave %d 偏移 %d · 可用 %d（非0 %d）· 请求 %d · %s %s",
						p.Slave, p.Offset, p.Hits, p.NonZero, p.Requests, eta, p.Note)
					j.mu.Unlock()
					s.changed()
				})
			}
			s.pollGate.Unlock()
		}
		if errors.Is(runErr, modbus.ErrConnection) {
			s.dev.linkDown(client, runErr)
		}
		j.mu.Lock()
		if len(merged.Entries) > 0 || len(merged.Spans) > 0 || merged.Summary.Requests > 0 {
			j.snap = merged
			j.hasSnap = true
			j.brief.Summary = merged.Summary
			j.brief.SlaveHits = merged.SlaveHits
		}
		j.brief.Running = false
		j.brief.Stopped = ctx.Err() != nil || j.snap.Summary.Canceled
		j.brief.CanResume = regsearch.CanResume(j.snap)
		j.brief.Progress = fmt.Sprintf("续扫结束（%s）：可用 %d（非0 %d / 全0 %d）· 异常段 %d · 请求 %d",
			regsearch.FormatElapsedAndETA(time.Since(started), 1, 1),
			j.snap.Summary.ReadableEntries, j.snap.Summary.NonZeroEntries, j.snap.Summary.ZeroEntries,
			j.snap.Summary.ErrorSpans, j.snap.Summary.Requests)
		if runErr != nil {
			if errors.Is(runErr, modbus.ErrConnection) {
				j.brief.Error = "断点续扫中途连接断开（已合并已完成结果）：" + runErr.Error()
			} else {
				j.brief.Error = "断点续扫失败（已保留已完成结果）：" + runErr.Error()
			}
		}
		j.mu.Unlock()
		s.changed()
	})
	s.mu.Unlock()
	s.changed()
	writeJSON(w, http.StatusAccepted, initial)
}

func (s *Server) handleRegSearchRefine(w http.ResponseWriter, r *http.Request) {
	var in regSearchRefineRequest
	if !readJSON(w, r, &in) {
		return
	}
	if in.WaitMS < 0 || in.WaitMS > 60000 {
		writeError(w, http.StatusBadRequest, "反馈等待应为 0–60000 ms")
		return
	}
	filter, _, _, err := filterAndSortWithPreset(r, in.Filter)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tmo := 500 * time.Millisecond
	if in.TimeoutMS > 0 {
		if in.TimeoutMS < 20 || in.TimeoutMS > 10000 {
			writeError(w, http.StatusBadRequest, "单次超时应为 20–10000 ms")
			return
		}
		tmo = time.Duration(in.TimeoutMS) * time.Millisecond
	}
	rspec := regsearch.RefineSpec{
		Filter:    filter,
		Delta:     regsearch.RefineDelta(strings.ToLower(strings.TrimSpace(in.Delta))),
		Target:    in.Target,
		Tolerance: in.Tolerance,
		Timeout:   tmo,
	}
	if err := regsearch.ValidateRefineSpec(rspec); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.probeStart.Lock()
	defer s.probeStart.Unlock()
	if s.busy() {
		writeError(w, http.StatusConflict, "正在执行检测、搜索站号或搜索寄存器，请稍候或先停止")
		return
	}
	s.mu.Lock()
	prevJob := s.regSearch
	s.mu.Unlock()
	if prevJob == nil {
		writeError(w, http.StatusConflict, "请先完成一次寄存器搜索再执行二次筛选")
		return
	}
	prevJob.mu.Lock()
	hasPrev, prevSnap, undo := prevJob.hasSnap, prevJob.snap, prevJob.undo
	prevJob.mu.Unlock()
	if !hasPrev {
		writeError(w, http.StatusConflict, "暂无可二次筛选的搜索结果")
		return
	}

	client, connCtx := s.dev.currentSession()
	if client == nil {
		writeError(w, http.StatusConflict, "先连接设备，再执行二次筛选")
		return
	}
	ctx, cancel := context.WithCancel(connCtx)
	// Preserve prevSnap inside the job so a canceled or failed Refine never destroys the prior snapshot.
	j := &regSearchJob{cancel: cancel, undo: undo, snap: prevSnap, hasSnap: true}
	j.brief = regSearchBrief{
		Running:   true,
		Stage:     "refine",
		Mode:      "refine",
		Progress:  fmt.Sprintf("等待设备反馈 %d ms 后重读候选地址…", in.WaitMS),
		SlaveHits: append([]regsearch.SlaveHitSummary(nil), prevSnap.SlaveHits...),
		Summary:   prevSnap.Summary,
	}

	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		cancel()
		writeError(w, http.StatusServiceUnavailable, "服务正在关闭")
		return
	}
	if connCtx.Err() != nil {
		s.mu.Unlock()
		cancel()
		writeError(w, http.StatusConflict, "连接已断开")
		return
	}
	s.regSearchID++
	j.brief.ID = s.regSearchID
	s.regSearch = j
	initial := j.snapshotBrief()
	started := time.Now()
	s.wg.Go(func() {
		defer cancel()
		var snap regsearch.Snapshot
		var runErr error
		if regsearch.WaitForFeedback(ctx, in.WaitMS) {
			s.pollGate.Lock()
			if ctx.Err() == nil {
				snap, runErr = regsearch.Refine(ctx, client, prevSnap, rspec, func(p regsearch.Progress) {
					eta := regsearch.FormatElapsedAndETA(time.Since(started), p.DoneUnits, p.TotalUnits)
					j.mu.Lock()
					j.brief.Done = p.DoneUnits
					j.brief.Total = p.TotalUnits
					j.brief.Progress = fmt.Sprintf("[refine] 已重读 %d / %d · 请求 %d · %s", p.DoneUnits, p.TotalUnits, p.Requests, eta)
					j.mu.Unlock()
					s.changed()
				})
			}
			s.pollGate.Unlock()
		}
		if errors.Is(runErr, modbus.ErrConnection) {
			s.dev.linkDown(client, runErr)
		}
		j.mu.Lock()
		canceled := ctx.Err() != nil || snap.Summary.Canceled
		if runErr == nil && !canceled {
			j.undo = &prevSnap
			j.snap = snap
			j.hasSnap = true
			j.brief.Summary = snap.Summary
			j.brief.SlaveHits = snap.SlaveHits
			j.brief.Progress = fmt.Sprintf("二次筛选完成（%s）：保留 %d 项（非0 %d）· 请求 %d",
				regsearch.FormatElapsedAndETA(time.Since(started), 1, 1),
				max(len(snap.Candidates), len(snap.Entries)), snap.Summary.NonZeroEntries, snap.Summary.Requests)
		} else {
			j.brief.Progress = "二次筛选未完成，已保留原搜索快照"
		}
		j.brief.Running = false
		j.brief.Stopped = canceled
		j.brief.CanResume = regsearch.CanResume(j.snap)
		if runErr != nil {
			if errors.Is(runErr, modbus.ErrConnection) {
				j.brief.Error = "二次筛选中途连接断开（已保留原快照）：" + runErr.Error()
			} else {
				j.brief.Error = "二次筛选失败（已保留原快照）：" + runErr.Error()
			}
		}
		j.mu.Unlock()
		s.changed()
	})
	s.mu.Unlock()
	s.changed()
	writeJSON(w, http.StatusAccepted, initial)
}

func (s *Server) handleRegSearchStop(w http.ResponseWriter, r *http.Request) {
	s.stopRegSearch()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRegSearchResults(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	j := s.regSearch
	s.mu.Unlock()
	if j == nil {
		writeJSON(w, http.StatusOK, map[string]any{"hasSnap": false, "entries": []any{}, "candidates": []any{}, "spans": []any{}})
		return
	}
	filter, sortBy, sortDesc, err := filterAndSortFromQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	j.mu.Lock()
	brief := j.brief
	brief.CanUndo = j.undo != nil && !brief.Running
	hasSnap, snap := j.hasSnap, j.snap
	j.mu.Unlock()
	brief.HasSnap = hasSnap
	brief.CanResume = hasSnap && regsearch.CanResume(snap)
	if !hasSnap {
		writeJSON(w, http.StatusOK, map[string]any{"brief": brief, "hasSnap": false, "entries": []any{}, "candidates": []any{}, "spans": []any{}})
		return
	}
	limit := 0
	if lv := strings.TrimSpace(r.URL.Query().Get("limit")); lv != "" {
		n, err := strconv.Atoi(lv)
		if err != nil || n < 0 || n > 50000 {
			writeError(w, http.StatusBadRequest, "limit 应为 0–50000 的整数")
			return
		}
		limit = n
	}
	offset := 0
	if v := r.URL.Query().Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "offset 应为非负整数")
			return
		}
		offset = n
	}
	q := r.URL.Query()
	q.Del("offset")
	q.Del("limit")
	key := "view:" + q.Encode()
	j.pageMu.Lock()
	view, slaves, areaNames := j.pageView, j.pageSlaves, j.pageAreas
	if brief.Running || key != j.pageKey {
		view = sortedFilterView(snap, filter, sortBy, sortDesc)
		slaves = make([]int, 0)
		for _, id := range regsearch.UniqueSlaves(snap) {
			slaves = append(slaves, int(id))
		}
		areaNames = make([]string, 0)
		for _, a := range regsearch.UniqueAreas(snap) {
			switch a {
			case modbus.AreaCoils:
				areaNames = append(areaNames, "0x")
			case modbus.AreaDiscreteInputs:
				areaNames = append(areaNames, "1x")
			case modbus.AreaInputRegisters:
				areaNames = append(areaNames, "3x")
			case modbus.AreaHoldingRegisters:
				areaNames = append(areaNames, "4x")
			}
		}

		if !brief.Running {
			j.pageKey, j.pageView, j.pageSlaves, j.pageAreas = key, view, slaves, areaNames
		}
	}
	j.pageMu.Unlock()
	totalEntries, totalCands, totalSpans := len(view.Entries), len(view.Candidates), len(view.Spans)
	entries := resultPage(view.Entries, offset, limit)
	cands := resultPage(view.Candidates, offset, limit)
	spans := resultPage(view.Spans, offset, limit)
	truncatedView := len(entries) < totalEntries || len(cands) < totalCands || len(spans) < totalSpans
	writeJSON(w, http.StatusOK, map[string]any{
		"brief":           brief,
		"hasSnap":         true,
		"slaveHits":       snap.SlaveHits,
		"summary":         snap.Summary,
		"filter":          view.Filter,
		"entries":         entries,
		"candidates":      cands,
		"spans":           spans,
		"offset":          offset,
		"totalEntries":    totalEntries,
		"totalCandidates": totalCands,
		"totalSpans":      totalSpans,
		"truncatedView":   truncatedView,
		"availableSlaves": slaves,
		"availableAreas":  areaNames,
	})
}

func (s *Server) handleRegSearchDecode(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	j := s.regSearch
	s.mu.Unlock()
	if j == nil {
		writeError(w, http.StatusNotFound, "暂无搜索快照")
		return
	}
	j.mu.Lock()
	hasSnap, snap := j.hasSnap, j.snap
	j.mu.Unlock()
	if !hasSnap {
		writeError(w, http.StatusNotFound, "暂无搜索快照")
		return
	}
	q := r.URL.Query()
	slaveNum, err := strconv.Atoi(strings.TrimSpace(q.Get("slave")))
	if err != nil || slaveNum < 1 || slaveNum > 255 {
		writeError(w, http.StatusBadRequest, "站号参数无效")
		return
	}
	areas, err := regsearch.ParseAreas(q.Get("area"))
	if err != nil || len(areas) == 0 {
		writeError(w, http.StatusBadRequest, "区域参数无效")
		return
	}
	offNum, err := strconv.Atoi(strings.TrimSpace(q.Get("offset")))
	if err != nil || offNum < 0 || offNum > 65535 {
		writeError(w, http.StatusBadRequest, "偏移参数无效")
		return
	}
	items := regsearch.DecodeAt(snap, byte(slaveNum), areas[0], uint16(offNum))
	writeJSON(w, http.StatusOK, map[string]any{
		"slave":  slaveNum,
		"area":   q.Get("area"),
		"offset": offNum,
		"ref":    modbus.Reference(areas[0], uint16(offNum)),
		"items":  items,
	})
}

func (s *Server) handleRegSearchExport(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	j := s.regSearch
	s.mu.Unlock()
	if j == nil {
		writeError(w, http.StatusNotFound, "没有可导出的搜索结果")
		return
	}
	filter, sortBy, sortDesc, err := filterAndSortFromQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	j.mu.Lock()
	hasSnap, snap := j.hasSnap, j.snap
	j.mu.Unlock()
	if !hasSnap {
		writeError(w, http.StatusNotFound, "搜索尚未产生结果")
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	var keys []string
	if rawKeys := strings.TrimSpace(r.URL.Query().Get("keys")); rawKeys != "" {
		for _, k := range strings.Split(rawKeys, ",") {
			if tk := strings.TrimSpace(k); tk != "" {
				keys = append(keys, tk)
			}
		}
	}
	var data []byte
	var name, ctype string
	switch format {
	case "csv":
		view := subsetByKeys(sortedFilterView(snap, filter, sortBy, sortDesc), keys)
		data, err = regsearch.ExportDraftCSV(view)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		if filter.ErrorsOnly {
			name = "regsearch-errors.csv"
		} else {
			name = "regsearch-result.csv"
		}
		ctype = "text/csv; charset=utf-8"
	case "md", "markdown":
		view := subsetByKeys(sortedFilterView(snap, filter, sortBy, sortDesc), keys)
		data = regsearch.ExportMarkdownReport(snap, view)
		name = "regsearch-report.md"
		ctype = "text/markdown; charset=utf-8"
	case "json":
		data, err = regsearch.EncodeSnapshot(snap)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}

		name = "regsearch-snapshot.json"
		ctype = "application/json; charset=utf-8"
	default:
		writeError(w, http.StatusBadRequest, "format 仅支持 csv、md 或 json")
		return
	}
	w.Header().Set("Content-Type", ctype)
	if cd := mime.FormatMediaType("attachment", map[string]string{"filename": name}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func (s *Server) handleRegSearchBatchTables(w http.ResponseWriter, r *http.Request) {
	var in regSearchActionRequest
	if !readJSON(w, r, &in) {
		return
	}
	view, err := s.actionFilterView(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	plans := regsearch.BuildReadPlans(view, maxTables)
	if len(plans) == 0 {
		writeError(w, http.StatusBadRequest, "当前筛选范围内没有可用于批量建窗的可读测点")
		return
	}

	s.tableMut.Lock()
	defer s.tableMut.Unlock()
	if s.ctx.Err() != nil {
		writeError(w, http.StatusServiceUnavailable, "服务正在关闭")
		return
	}
	created, skipped := 0, 0
	for _, p := range plans {
		cfg := TableConfig{
			Name:       p.Name,
			Slave:      int(p.Slave),
			Function:   int(p.Function),
			Address:    fmt.Sprintf("0x%04X", p.Start),
			Count:      p.Count,
			IntervalMs: 1000,
		}
		if p.Function == 3 || p.Function == 4 {
			if p.Type != "" && p.Type != modbus.DataType("HEX") && p.Type != modbus.DataType("STRING") {
				cfg.Type = string(p.Type)
			} else {
				cfg.Type = string(modbus.TypeUint16)
			}
			if p.Order != "" && p.Type != modbus.DataType("HEX") && p.Type != modbus.DataType("STRING") {
				cfg.Order = string(p.Order)
			}
			if p.Scale > 0 && p.Scale != 1 {
				cfg.Scale = p.Scale
			}
		}
		if _, err := s.addTable(cfg); err != nil {
			skipped++
			continue
		}
		created++
	}
	if created == 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("未能新建读取表（已达上限 %d 个）", maxTables))
		return
	}
	s.logs.add(logView{Time: time.Now().Format("15:04:05"), Kind: "REGSEARCH", Detail: fmt.Sprintf("批量新建 %d 个读取表", created)})
	writeJSON(w, http.StatusOK, map[string]any{"created": created, "skipped": skipped, "totalPlans": len(plans)})
}

func (s *Server) handleRegSearchImportPoints(w http.ResponseWriter, r *http.Request) {
	var in regSearchActionRequest
	if !readJSON(w, r, &in) {
		return
	}
	view, err := s.actionFilterView(in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if view.Filter.ErrorsOnly {
		writeError(w, http.StatusBadRequest, "请切换到“可用”或“非 0”视图再导入为点表")
		return
	}
	data, err := regsearch.ExportDraftCSV(view)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	imp, err := points.Parse(ctx, "regsearch-points.csv", data, nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, "转换搜索结果为点表失败："+err.Error())
		return
	}
	slave := in.Slave
	if slave == 0 {
		if len(view.Candidates) > 0 {
			slave = int(view.Candidates[0].Slave)
		} else if len(view.Entries) > 0 {
			slave = int(view.Entries[0].Slave)
		} else {
			slave = 1
		}
	}

	s.tableMut.Lock()
	defer s.tableMut.Unlock()
	if s.ctx.Err() != nil {
		writeError(w, http.StatusServiceUnavailable, "服务正在关闭")
		return
	}
	var cfgs []TableConfig
	for _, rg := range points.Ranges(imp.Points) {
		cfg := TableConfig{
			Name:       "点表 " + modbus.ReferenceSpan(rg.Area, rg.Start, rg.Count),
			Slave:      slave,
			Function:   int(rg.Area.ReadFunction()),
			Address:    fmt.Sprintf("0x%04X", rg.Start),
			Count:      rg.Count,
			IntervalMs: 1000,
		}
		for _, p := range imp.Points {
			if p.Area == rg.Area && p.Offset >= rg.Start && int(p.Offset)+p.Regs() <= int(rg.Start)+rg.Count {
				cfg.Points = append(cfg.Points, configOf(p))
			}
		}
		cfgs = append(cfgs, cfg)
	}
	var tables []*table
	for _, cfg := range cfgs[:min(len(cfgs), maxTables)] {
		t, err := newTable(cfg)
		if err != nil {
			writeError(w, http.StatusBadRequest, "导入点表失败："+err.Error())
			return
		}
		tables = append(tables, t)
	}
	s.swapTables(tables)
	s.logs.add(logView{Time: time.Now().Format("15:04:05"), Kind: "IMPORT", Detail: fmt.Sprintf("从寄存器搜索导入点表：%d 个点，%d 个读取表，Slave %d", len(imp.Points), len(tables), slave)})
	s.changed()
	writeJSON(w, http.StatusOK, map[string]any{
		"points": len(imp.Points),
		"tables": len(tables),
		"left":   len(cfgs) - len(tables),
		"slave":  slave,
	})
}

func (s *Server) actionFilterView(in regSearchActionRequest) (regsearch.FilterView, error) {
	s.mu.Lock()
	j := s.regSearch
	s.mu.Unlock()
	if j == nil {
		return regsearch.FilterView{}, errors.New("暂无搜索结果")
	}
	j.mu.Lock()
	hasSnap, snap := j.hasSnap, j.snap
	j.mu.Unlock()
	if !hasSnap {
		return regsearch.FilterView{}, errors.New("搜索尚未产生结果")
	}
	preset := in.Filter
	if preset == "" {
		preset = "nonzero"
	}
	f, err := regsearch.FilterFromPreset(preset)
	if err != nil {
		return regsearch.FilterView{}, err
	}
	f.Text = strings.TrimSpace(in.Text)
	if in.Slave > 0 && in.Slave <= 255 {
		f.Slave = byte(in.Slave)
	}
	if av := strings.TrimSpace(in.Area); av != "" {
		areas, err := regsearch.ParseAreas(av)
		if err != nil {
			return regsearch.FilterView{}, err
		}
		f.Area = areas[0]
	}
	if mn := strings.TrimSpace(in.Min); mn != "" {
		v, err := strconv.ParseFloat(mn, 64)
		if err != nil {
			return regsearch.FilterView{}, errors.New("最小值筛选参数无效")
		}
		f.Min = &v
	}
	if mx := strings.TrimSpace(in.Max); mx != "" {
		v, err := strconv.ParseFloat(mx, 64)
		if err != nil {
			return regsearch.FilterView{}, errors.New("最大值筛选参数无效")
		}
		f.Max = &v
	}
	desc := strings.EqualFold(strings.TrimSpace(in.Dir), "desc")
	view := sortedFilterView(snap, f, in.Sort, desc)
	return subsetByKeys(view, in.Keys), nil
}

func sortedFilterView(snap regsearch.Snapshot, f regsearch.FilterSpec, sortBy string, desc bool) regsearch.FilterView {
	view := regsearch.FilterSnapshot(snap, f)
	regsearch.SortFilterView(&view, sortBy, desc)
	return view
}

func subsetByKeys(view regsearch.FilterView, keys []string) regsearch.FilterView {
	if len(keys) == 0 {
		return view
	}
	set := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		set[k] = struct{}{}
	}
	out := regsearch.FilterView{Filter: view.Filter}
	if view.Filter.ErrorsOnly {
		for _, sp := range view.Spans {
			k := fmt.Sprintf("sp:%d:%d:%d:%d", sp.Slave, sp.Area, sp.Start, sp.End)
			if _, ok := set[k]; ok {
				out.Spans = append(out.Spans, sp)
			}
		}
		return out
	}
	if len(view.Candidates) > 0 {
		for _, c := range view.Candidates {
			k := fmt.Sprintf("c:%d:%d:%d:%s:%s", c.Slave, c.Area, c.Offset, c.Type, c.Order)
			if _, ok := set[k]; ok {
				out.Candidates = append(out.Candidates, c)
			}
		}
		return out
	}
	for _, e := range view.Entries {
		k := fmt.Sprintf("e:%d:%d:%d", e.Slave, e.Area, e.Offset)
		if _, ok := set[k]; ok {
			out.Entries = append(out.Entries, e)
		}
	}
	return out
}

func filterAndSortFromQuery(r *http.Request) (regsearch.FilterSpec, string, bool, error) {
	preset := r.URL.Query().Get("filter")
	if preset == "" {
		preset = "nonzero"
	}
	return filterAndSortWithPreset(r, preset)
}

func filterAndSortWithPreset(r *http.Request, preset string) (regsearch.FilterSpec, string, bool, error) {
	q := r.URL.Query()
	f, err := regsearch.FilterFromPreset(preset)
	if err != nil {
		return f, "", false, err
	}
	f.Text = strings.TrimSpace(q.Get("text"))
	if len(f.Text) > 256 {
		return f, "", false, fmt.Errorf("筛选关键词过长")
	}
	if sv := strings.TrimSpace(q.Get("slave")); sv != "" {
		n, err := strconv.Atoi(sv)
		if err != nil || n < 1 || n > 255 {
			return f, "", false, fmt.Errorf("站号筛选参数无效")
		}
		f.Slave = byte(n)
	}
	if av := strings.TrimSpace(q.Get("area")); av != "" {
		areas, err := regsearch.ParseAreas(av)
		if err != nil {
			return f, "", false, err
		}
		f.Area = areas[0]
	}
	if mn := strings.TrimSpace(q.Get("min")); mn != "" {
		v, err := strconv.ParseFloat(mn, 64)
		if err != nil {
			return f, "", false, fmt.Errorf("最小值筛选参数无效")
		}
		f.Min = &v
	}
	if mx := strings.TrimSpace(q.Get("max")); mx != "" {
		v, err := strconv.ParseFloat(mx, 64)
		if err != nil {
			return f, "", false, fmt.Errorf("最大值筛选参数无效")
		}
		f.Max = &v
	}
	sortBy := strings.TrimSpace(q.Get("sort"))
	desc := strings.EqualFold(strings.TrimSpace(q.Get("dir")), "desc")
	return f, sortBy, desc, nil
}

func parseWebRegSearchQuery(in regSearchRequest) (regsearch.Query, error) {
	q := regsearch.Query{
		Kind:            regsearch.QueryAny,
		Tolerance:       in.Tolerance,
		TryCommonScales: in.TryScales,
	}
	selected := 0
	if s := strings.TrimSpace(in.Value); s != "" {
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return q, fmt.Errorf("目标值 %q 无效", s)
		}
		q.Kind = regsearch.QueryNumber
		q.Target = v
		selected++
	}
	if s := strings.TrimSpace(in.Hex); s != "" {
		q.Kind = regsearch.QueryHex
		q.Hex = s
		selected++
	}
	if s := strings.TrimSpace(in.Needle); s != "" {
		q.Kind = regsearch.QueryString
		q.Needle = s
		selected++
	}
	if selected > 1 {
		return q, fmt.Errorf("目标值、Hex、字符串一次只能填一种")
	}
	for _, t := range in.Types {
		s := strings.ToUpper(strings.TrimSpace(t))
		if s == "" {
			continue
		}
		q.Types = append(q.Types, modbus.DataType(s))
	}
	for _, o := range in.Orders {
		s := strings.ToUpper(strings.TrimSpace(o))
		if s == "" {
			continue
		}
		q.Orders = append(q.Orders, modbus.ByteOrder(s))
	}
	return q, q.Normalize()
}

func (s *Server) handleRegSearchUndo(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID int `json:"id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	s.probeStart.Lock()
	defer s.probeStart.Unlock()
	s.mu.Lock()
	j := s.regSearch
	if j == nil {
		s.mu.Unlock()
		writeError(w, http.StatusConflict, "没有可撤销的筛选")
		return
	}
	j.mu.Lock()
	if j.brief.Running || j.brief.ID != in.ID || j.undo == nil {
		j.mu.Unlock()
		s.mu.Unlock()
		writeError(w, http.StatusConflict, "当前搜索结果已改变或没有可撤销的筛选")
		return
	}
	snap := *j.undo
	j.mu.Unlock()
	s.regSearchID++
	restored := &regSearchJob{snap: snap, hasSnap: true, brief: regSearchBrief{
		ID: s.regSearchID, Mode: "undo", Summary: snap.Summary, SlaveHits: snap.SlaveHits, Progress: "已撤销上轮筛选，恢复上轮读取值（未重新读取设备）",
	}}
	s.regSearch = restored
	s.mu.Unlock()
	s.changed()
	writeJSON(w, http.StatusOK, restored.snapshotBrief())
}

func resultPage[T any](items []T, offset, limit int) []T {
	items = items[min(offset, len(items)):]
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}
