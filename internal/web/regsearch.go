package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/regsearch"
	"modbus-ai-studio/internal/slavescan"
)

type regSearchRequest struct {
	AutoScanSlaves bool     `json:"autoScanSlaves"`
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
	Filter    string  `json:"filter"`
	Delta     string  `json:"delta"` // "changed" | "inc" | "dec" | "unchanged" | "eq" | "any"
	Target    float64 `json:"target"`
	Tolerance float64 `json:"tolerance"`
	TimeoutMS int     `json:"timeoutMs"`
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
	Stopped   bool                        `json:"stopped,omitempty"`
	Error     string                      `json:"error,omitempty"`
}

type regSearchJob struct {
	cancel context.CancelFunc

	mu      sync.Mutex
	brief   regSearchBrief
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
	b.HasSnap = j.hasSnap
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

	dspec := regsearch.DiscoverSpec{Search: spec}
	if in.AutoScanSlaves {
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
		dspec.AutoScanSlaves = true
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
	ctx, cancel := context.WithCancel(connCtx)
	j := &regSearchJob{cancel: cancel}
	j.brief = regSearchBrief{
		Running:  true,
		Stage:    "regsearch",
		Mode:     string(spec.Mode),
		Progress: "等待读取表在途请求结束…",
	}
	if dspec.AutoScanSlaves {
		j.brief.Stage = "slavescan"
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
	s.wg.Go(func() {
		defer cancel()
		var snap regsearch.Snapshot
		var runErr error
		if ctx.Err() == nil {
			s.pollGate.Lock()
			if ctx.Err() == nil {
				snap, runErr = regsearch.Discover(ctx, client, dspec, func(p regsearch.Progress) {
					j.mu.Lock()
					j.brief.Stage = p.Stage
					j.brief.Done = p.DoneUnits
					j.brief.Total = p.TotalUnits
					j.brief.Progress = fmt.Sprintf("[%s] Slave %d 偏移 %d · 可用 %d（非0 %d）· 请求 %d %s",
						p.Stage, p.Slave, p.Offset, p.Hits, p.NonZero, p.Requests, p.Note)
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
		j.snap = snap
		j.hasSnap = true
		j.brief.Running = false
		j.brief.Stopped = ctx.Err() != nil || snap.Summary.Canceled
		j.brief.Summary = snap.Summary
		j.brief.SlaveHits = snap.SlaveHits
		j.brief.Progress = fmt.Sprintf("完成：站号 %d · 可用 %d（非0 %d / 全0 %d）· 异常段 %d · 请求 %d",
			snap.Summary.SlavesScanned, snap.Summary.ReadableEntries, snap.Summary.NonZeroEntries,
			snap.Summary.ZeroEntries, snap.Summary.ErrorSpans, snap.Summary.Requests)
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

func (s *Server) handleRegSearchRefine(w http.ResponseWriter, r *http.Request) {
	var in regSearchRefineRequest
	if !readJSON(w, r, &in) {
		return
	}
	filter, err := regsearch.FilterFromPreset(in.Filter)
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
	hasPrev, prevSnap := prevJob.hasSnap, prevJob.snap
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
	j := &regSearchJob{cancel: cancel, snap: prevSnap, hasSnap: true}
	j.brief = regSearchBrief{
		Running:   true,
		Stage:     "refine",
		Mode:      "refine",
		Progress:  "正在执行二次筛选…",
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
	s.wg.Go(func() {
		defer cancel()
		var snap regsearch.Snapshot
		var runErr error
		if ctx.Err() == nil {
			s.pollGate.Lock()
			if ctx.Err() == nil {
				snap, runErr = regsearch.Refine(ctx, client, prevSnap, rspec, func(p regsearch.Progress) {
					j.mu.Lock()
					j.brief.Done = p.DoneUnits
					j.brief.Total = p.TotalUnits
					j.brief.Progress = fmt.Sprintf("[refine] 已重读 %d / %d · 请求 %d", p.DoneUnits, p.TotalUnits, p.Requests)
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
			j.snap = snap
			j.hasSnap = true
			j.brief.Summary = snap.Summary
			j.brief.SlaveHits = snap.SlaveHits
			j.brief.Progress = fmt.Sprintf("二次筛选完成：保留 %d 项（非0 %d）· 请求 %d",
				max(len(snap.Candidates), len(snap.Entries)), snap.Summary.NonZeroEntries, snap.Summary.Requests)
		} else {
			j.brief.Progress = "二次筛选未完成，已保留原搜索快照"
		}
		j.brief.Running = false
		j.brief.Stopped = canceled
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
	filter, err := filterFromQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	j.mu.Lock()
	brief := j.brief
	hasSnap, snap := j.hasSnap, j.snap
	j.mu.Unlock()
	brief.HasSnap = hasSnap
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
	view := regsearch.FilterSnapshot(snap, filter)
	totalEntries, totalCands, totalSpans := len(view.Entries), len(view.Candidates), len(view.Spans)
	truncatedView := false
	entries, cands, spans := view.Entries, view.Candidates, view.Spans
	if limit > 0 {
		if len(entries) > limit {
			entries = entries[:limit]
			truncatedView = true
		}
		if len(cands) > limit {
			cands = cands[:limit]
			truncatedView = true
		}
		if len(spans) > limit {
			spans = spans[:limit]
			truncatedView = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"brief":           brief,
		"hasSnap":         true,
		"slaveHits":       snap.SlaveHits,
		"summary":         snap.Summary,
		"filter":          view.Filter,
		"entries":         entries,
		"candidates":      cands,
		"spans":           spans,
		"totalEntries":    totalEntries,
		"totalCandidates": totalCands,
		"totalSpans":      totalSpans,
		"truncatedView":   truncatedView,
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
	filter, err := filterFromQuery(r)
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
	var data []byte
	var name, ctype string
	switch format {
	case "csv":
		view := regsearch.FilterSnapshot(snap, filter)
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
		view := regsearch.FilterSnapshot(snap, filter)
		data = regsearch.ExportMarkdownReport(snap, view)
		name = "regsearch-report.md"
		ctype = "text/markdown; charset=utf-8"
	case "json":
		data, err = json.MarshalIndent(snap, "", "  ")
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		data = append(data, '\n')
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

func filterFromQuery(r *http.Request) (regsearch.FilterSpec, error) {
	q := r.URL.Query()
	preset := q.Get("filter")
	if preset == "" {
		preset = "nonzero"
	}
	f, err := regsearch.FilterFromPreset(preset)
	if err != nil {
		return f, err
	}
	f.Text = strings.TrimSpace(q.Get("text"))
	if len(f.Text) > 256 {
		return f, fmt.Errorf("筛选关键词过长")
	}
	if sv := strings.TrimSpace(q.Get("slave")); sv != "" {
		n, err := strconv.Atoi(sv)
		if err != nil || n < 1 || n > 255 {
			return f, fmt.Errorf("站号筛选参数无效")
		}
		f.Slave = byte(n)
	}
	if av := strings.TrimSpace(q.Get("area")); av != "" {
		areas, err := regsearch.ParseAreas(av)
		if err != nil {
			return f, err
		}
		f.Area = areas[0]
	}
	return f, nil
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
