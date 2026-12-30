package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

// Facts come from the local executor. Free text is never used as a device
// verdict, even when it cites an existing tool invocation.
var positiveWrite = regexp.MustCompile(`(?i)(写入|写操作|控制|下发|write)[ 已经]*(成功|生效|完成|pass|succeeded|successful)|成功写入`)
var deviceAdvice = regexp.MustCompile(`(?i)[\pN\r\n#]|站号|地址|偏移|写入|控制成功|已生效|唯一|slave|offset|address|write|\bpass\b`)

func localDebugResult(s Snapshot, model Result) (Result, error) {
	var out Result
	verdict := ""
	for _, e := range s.Evidence {
		if e.Kind != "diagnostic_tool" {
			continue
		}
		var step struct {
			Request ToolCall
			Result  json.RawMessage
		}
		if json.Unmarshal(e.Data, &step) != nil || !step.Request.Valid() {
			return Result{}, errors.New("工具证据不完整，无法生成调试结论")
		}
		a := step.Request
		var r struct {
			Result, Status, Note, Diagnosis string
			Readbacks, Readable, Total      int
			Words                           []uint16
			Answered                        []struct {
				Slave  int
				Normal bool
			}
			Matches []struct {
				Reference string
				Offset    int
				Value     float64
			} `json:"verified_matches"`
			Interpretations []struct{ Label, Value string }
			Changes         []struct{ Offset int }
			Confirmed       []int `json:"confirmed_offsets"`
			Success         int
			Incomplete      bool
		}
		// Legacy tools may return a string instead of structured details.
		if json.Unmarshal(step.Result, &r) != nil && a.Tool == "apply" {
			return Result{}, errors.New("控制证据无法解析")
		}
		text := a.Tool
		if a.Slave > 0 {
			text += fmt.Sprintf(" · 站号 %d", a.Slave)
		}
		if a.Offset != nil {
			text += fmt.Sprintf(" · 偏移 %d · 数量 %d", *a.Offset, a.Count)
		}
		switch a.Tool {
		case "apply":
			verdict = r.Result
			if verdict == "" {
				return Result{}, errors.New("缺少本地控制结论")
			}
			if verdict == "ACK_ONLY" {
				text += " · 收到正常写应答，未回读"
			} else {
				text += fmt.Sprintf(" · 本地控制结论 %s（回读 %d 次）", verdict, r.Readbacks)
			}
		case "stations":
			var ok, exceptions []int
			for _, h := range r.Answered {
				if h.Normal {
					ok = append(ok, h.Slave)
				} else {
					exceptions = append(exceptions, h.Slave)
				}
			}
			text += fmt.Sprintf(" · 正常应答 %v · 异常应答 %v", ok, exceptions)
		case "search":
			text += fmt.Sprintf(" · 可读 %d 项", r.Readable)
		case "locate":
			text += fmt.Sprintf(" · 重复异常 02 偏移 %v", r.Confirmed)
		case "watch":
			text += fmt.Sprintf(" · 采样成功 %d 次", r.Success)
		case "decode":
			for _, item := range r.Interpretations {
				text += " · " + item.Label + " " + item.Value
			}
		case "compare", "changes":
			var offsets []int
			for _, v := range r.Changes {
				offsets = append(offsets, v.Offset)
			}
			if a.Tool == "compare" {
				r.Total = len(offsets)
			}
			if r.Status == "" || r.Status == "正常响应" {
				text += fmt.Sprintf(" · 曾变化 %d 项 · 已列偏移 %v", r.Total, offsets)
			}
		case "find":
			seen := map[int]bool{}
			for _, v := range r.Matches {
				if !seen[v.Offset] {
					text += fmt.Sprintf(" · %s（偏移 %d）复读 %g", v.Reference, v.Offset, v.Value)
					seen[v.Offset] = true
				}
			}
			text += " " + r.Note
		case "probe", "verify":
			text += " " + r.Diagnosis
		case "panel":
			text += " · " + a.Panel
		}
		if r.Status != "" {
			text += " · " + r.Status
		}
		if len(r.Words) > 0 {
			text += fmt.Sprintf(" · 原始值 %v", r.Words)
		}
		if r.Incomplete {
			text += " · 未完成"
		}
		out.Observations = append(out.Observations, Claim{Text: text, EvidenceIDs: []string{e.ID}})
	}
	out.Summary = fmt.Sprintf("本轮记录 %d 个工具步骤。", len(out.Observations))
	if verdict == "" {
		out.Summary += "本轮无写入回读记录。"
	} else {
		switch verdict {
		case "ACK_ONLY":
			out.Summary += "设备已应答，未验证实际动作。"
		case "FEEDBACK_MATCH":
			out.Summary += "末次反馈符合期望，不能单凭反馈确认本次动作。"
		default:
			out.Summary += "本地控制结论为 " + verdict + "。"
		}
	}
	if verdict != "PASS" {
		conflict := positiveWrite.MatchString(model.Summary)
		for _, v := range model.Observations {
			conflict = conflict || positiveWrite.MatchString(v.Text)
		}
		if conflict {
			return Result{}, errors.New("模型声称写入成功，但无本地 PASS 回读证据，已拒绝该结论")
		}
	}
	for _, v := range model.Hypotheses {
		if !deviceAdvice.MatchString(v.Text) && !positiveWrite.MatchString(v.Text) {
			out.Hypotheses = append(out.Hypotheses, v)
		}
	}
	for _, v := range model.NextChecks {
		if !deviceAdvice.MatchString(v) && !positiveWrite.MatchString(v) {
			out.NextChecks = append(out.NextChecks, v)
		}
	}
	return out, nil
}
