package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"modbus-ai-studio/internal/diag"
	ecosystem "modbus-ai-studio/internal/export"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
	"modbus-ai-studio/internal/workbench"
)

// Keep two immutable reads, not rendered rows. A logical session survives
// automatic reconnects, but never a manual switch to another device.
type pollCache struct {
	owner    context.Context
	last     reading
	previous reading
	fault    string
}

type reading struct {
	at    time.Time
	words []uint16
}

// Caller holds table.mu. A failed read breaks the dead-value comparison.
func (c *pollCache) record(owner context.Context, resp *modbus.Response, now time.Time, fault string) {
	if owner != c.owner {
		*c = pollCache{owner: owner}
	}
	if resp == nil && fault == "" {
		fault = "缺少采样"
	}
	if fault != "" {
		c.fault, c.previous = fault, reading{}
		return
	}
	if c.fault == "" {
		c.previous = c.last
	}
	c.fault = ""
	words := slices.Clone(resp.Registers)
	if len(resp.Bits) > 0 {
		words = make([]uint16, len(resp.Bits))
		for i, on := range resp.Bits {
			if on {
				words[i] = 1
			}
		}
	}
	c.last = reading{at: now, words: words}
}

func (t *table) fieldPoints() []points.Point {
	if len(t.points) != 0 {
		return t.points
	}
	// A plain FC01/02 window has no explicit point definitions.
	out := make([]points.Point, t.cfg.Count)
	for i := range out {
		out[i] = points.Point{Area: modbus.AreaOf(t.fn), Offset: t.start + uint16(i),
			Type: modbus.TypeBool, Order: modbus.OrderAB, Scale: 1, RW: t.fn == modbus.FuncReadCoils}
	}
	return out
}

func (t *table) cachedSamples(owner context.Context, compare bool) []diag.ChecklistSample {
	t.mu.Lock()
	cache := t.cache
	t.mu.Unlock()
	if owner == nil || cache.owner != owner {
		cache = pollCache{}
	}
	pts := t.fieldPoints()
	window := t.label()
	scan := time.Duration(t.cfg.IntervalMs) * time.Millisecond
	decode := func(r reading, fault string) []diag.ChecklistSample {
		out := make([]diag.ChecklistSample, 0, len(pts))
		for _, p := range pts {
			i := int(p.Offset) - int(t.start)
			end := i + p.Regs()
			var words []uint16
			if i >= 0 && end <= len(r.words) {
				words = r.words[i:end]
			}
			out = append(out, diag.CachedPoint(window, byte(t.cfg.Slave), p, words, r.at, scan, fault))
		}
		return out
	}
	result := decode(cache.last, cache.fault)
	if compare && !cache.previous.at.IsZero() {
		diag.MarkUnchanged(result, decode(cache.previous, ""))
	}
	return result
}

// Copy the table list once. The configurations are immutable after creation.
// Bound per-request rendering on gateways with many large coil windows.
func (s *Server) fieldTables(id int) ([]*table, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var tables []*table
	total := 0
	for _, t := range s.tables {
		if id != 0 && id != t.id {
			continue
		}
		n := len(t.points)
		if n == 0 {
			n = t.cfg.Count
		}
		total += n
		if total > 10000 {
			return nil, errors.New("单次处理最多 10000 个点，请选择单个读取窗口")
		}
		tables = append(tables, t)
	}
	if len(tables) == 0 {
		return nil, errors.New("没有可用的读取窗口，请新建窗口或导入点表")
	}
	return tables, nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	s.dev.mu.Lock()
	health, active := s.dev.health, s.dev.cancel != nil
	s.dev.mu.Unlock()
	if !active || health == nil {
		writeError(w, http.StatusConflict, "请先连接设备，再查看当前会话的链路体检")
		return
	}
	report := health.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{"report": report, "text": report.Format(nil)})
}

func (s *Server) handleChecklist(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Table   int
		Options diag.ChecklistOptions
	}
	if !readJSON(w, r, &in) {
		return
	}
	tables, err := s.fieldTables(in.Table)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.dev.mu.Lock()
	owner := s.dev.ctx
	active := s.dev.cancel != nil
	s.dev.mu.Unlock()
	if !active || owner == nil {
		writeError(w, http.StatusConflict, "请先连接设备并等待轮询")
		return
	}
	var samples []diag.ChecklistSample
	for _, t := range tables {
		samples = append(samples, t.cachedSamples(owner, in.Options.WarnUnchanged)...)
	}
	if owner.Err() != nil {
		writeError(w, http.StatusConflict, "连接已切换，请重新点检")
		return
	}
	scope := "全部读取窗口"
	if in.Table != 0 {
		scope = "指定读取窗口"
	}
	report := diag.EvaluateChecklist(time.Now(), scope, samples, in.Options)
	// Deliver exact JSON text. JavaScript number parsing would round 64-bit IDs.
	snapshot, err := json.Marshal(workbench.Capture("web", samples))
	if err != nil {
		writeError(w, http.StatusBadRequest, "快照包含不可编码的数据")
		return
	}
	// All formats are generated from the same snapshot, even if polling
	// continues before the user downloads the report.
	writeJSON(w, http.StatusOK, map[string]any{
		"report": report, "summary": report.Summary(), "snapshot": string(snapshot),
		"files": map[string]string{"html": report.HTML(), "md": report.Markdown(), "csv": string(report.CSV())},
	})
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Table   int
		Target  ecosystem.TargetPlatform
		Profile ecosystem.ExportProfile
	}
	if !readJSON(w, r, &in) {
		return
	}
	tables, err := s.fieldTables(in.Table)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var pts []points.Point
	for _, t := range tables {
		if t.cfg.Slave != tables[0].cfg.Slave {
			writeError(w, http.StatusBadRequest, "请按站号分别导出，当前选择包含多个站号")
			return
		}
		pts = append(pts, t.fieldPoints()...)
	}
	result := ecosystem.GenerateExplicit(pts, in.Target, in.Profile)
	writeJSON(w, http.StatusOK, map[string]any{
		"blocked": result.Blocked(), "issues": result.Issues, "blocks": result.Blocks,
		"count": len(pts), "content": string(result.Data), "mappingCSV": string(result.MappingCSV()),
	})
}
