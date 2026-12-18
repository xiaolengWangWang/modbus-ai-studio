package ui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"modbus-ai-studio/internal/diag"
)

// DiagnosticWorkbenchPanel provides a non-modal Fyne diagnostic panel for P1 rule
// pre-checks, surrounding packet context, and read-only AI bundle handoff.
type DiagnosticWorkbenchPanel struct {
	root        fyne.CanvasObject
	targetLbl   *widget.Label
	findingsLbl *widget.Label
	framesLbl   *widget.Label
	previewBox  *widget.Entry
	sendAIBtn   *widget.Button
	copyBtn     *widget.Button

	bundle     diag.DiagnosticBundle
	onSendToAI func(diag.DiagnosticBundle, string)
	onCopy     func(string)
}

// NewDiagnosticWorkbenchPanel constructs a reusable Fyne panel for deterministic rules
// and read-only AI diagnostic context preview.
func NewDiagnosticWorkbenchPanel(
	onSendToAI func(bundle diag.DiagnosticBundle, formattedContext string),
	onCopy func(formattedContext string),
) *DiagnosticWorkbenchPanel {
	p := &DiagnosticWorkbenchPanel{
		onSendToAI: onSendToAI,
		onCopy:     onCopy,
	}

	p.targetLbl = widget.NewLabel("目标点位：未锁定（右键读取行可发起诊断）")
	p.targetLbl.Wrapping = fyne.TextWrapWord

	p.findingsLbl = widget.NewLabel("本地规则预判：暂无")
	p.findingsLbl.Wrapping = fyne.TextWrapWord

	p.framesLbl = widget.NewLabel("关联报文上下文：暂无")
	p.framesLbl.Wrapping = fyne.TextWrapWord

	p.previewBox = widget.NewMultiLineEntry()
	p.previewBox.SetMinRowsVisible(8)
	p.previewBox.Wrapping = fyne.TextWrapWord

	p.copyBtn = widget.NewButton("复制诊断包", func() {
		text := p.FormattedContext()
		if strings.TrimSpace(text) == "" {
			return
		}
		if p.onCopy != nil {
			p.onCopy(text)
		}
	})
	p.copyBtn.Disable()

	p.sendAIBtn = widget.NewButton("发送给 AI 深度分析（只读）", func() {
		text := p.FormattedContext()
		if strings.TrimSpace(text) == "" {
			return
		}
		if p.onSendToAI != nil {
			p.onSendToAI(p.bundle, text)
		}
	})
	p.sendAIBtn.Importance = widget.HighImportance
	p.sendAIBtn.Disable()

	topBar := container.New(flowLayout{}, p.copyBtn, p.sendAIBtn)
	header := container.NewVBox(
		topBar,
		p.targetLbl,
		p.findingsLbl,
		p.framesLbl,
		widget.NewSeparator(),
	)

	scrollPreview := container.NewScroll(p.previewBox)
	scrollPreview.SetMinSize(fyne.NewSize(1, 96))
	p.root = container.NewBorder(header, nil, nil, nil, scrollPreview)
	return p
}

// Object returns the root Fyne canvas object for embedding in the bottom dock tab.
func (p *DiagnosticWorkbenchPanel) Object() fyne.CanvasObject {
	return p.root
}

// SetBundle updates the diagnostic workbench view with a newly assembled DiagnosticBundle.
func (p *DiagnosticWorkbenchPanel) SetBundle(bundle diag.DiagnosticBundle) {
	p.bundle = bundle
	target := bundle.Target.Name
	if target == "" {
		target = fmt.Sprintf("%s:%d", bundle.Target.Area, bundle.Target.Offset)
	}
	p.targetLbl.SetText(fmt.Sprintf("目标点位：Slave %d · %s（质量：%s）",
		bundle.Target.SlaveID, target, emptyOr(bundle.PointMeta.Quality, "ok")))

	if len(bundle.RuleFindings) == 0 {
		p.findingsLbl.SetText("本地规则预判：未触发异常规则")
	} else {
		parts := make([]string, 0, len(bundle.RuleFindings))
		for _, f := range bundle.RuleFindings {
			parts = append(parts, fmt.Sprintf("[%s] %s", strings.ToUpper(string(f.Severity)), f.Title))
		}
		p.findingsLbl.SetText("本地规则预判：" + strings.Join(parts, "；"))
	}

	p.framesLbl.SetText("关联报文上下文：" + emptyOr(bundle.PacketLookup, "无"))
	p.previewBox.SetText(bundle.FormatPromptContext())
	p.copyBtn.Enable()
	p.sendAIBtn.Enable()
}

// Bundle returns the active DiagnosticBundle.
func (p *DiagnosticWorkbenchPanel) Bundle() diag.DiagnosticBundle {
	return p.bundle
}

// FormattedContext returns the editable/previewed diagnostic context text.
func (p *DiagnosticWorkbenchPanel) FormattedContext() string {
	if strings.TrimSpace(p.previewBox.Text) != "" {
		return p.previewBox.Text
	}
	return p.bundle.FormatPromptContext()
}

func emptyOr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return strings.TrimSpace(s)
}
