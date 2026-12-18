package ui

import (
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

// LayoutPreset identifies one of the three workspace layout modes defined in v2.8.12.
type LayoutPreset string

const (
	LayoutPresetInspect      LayoutPreset = "inspect"      // 巡检：主表最大化，折叠底部详情并暂停 Diff 重算
	LayoutPresetTroubleshoot LayoutPreset = "troubleshoot" // 排障：上表 55% + 下停靠 45%，切至「诊断台 → 规则预判」
	LayoutPresetCompare      LayoutPreset = "compare"      // 对比：上表 45% + 下停靠 55%，切至「诊断台 → 快照对比」
)

// LayoutPresetSpec describes split ratios, dock visibility, and the workbench sub-view.
type LayoutPresetSpec struct {
	Preset      LayoutPreset
	Label       string
	Shortcut    string
	DockVisible bool
	SplitOffset float64 // VSplit offset (top fraction for main MDI area)
	SubView     WorkbenchSubView
}

// SpecForLayoutPreset returns the canonical configuration for a workspace layout preset.
func SpecForLayoutPreset(preset LayoutPreset) LayoutPresetSpec {
	switch preset {
	case LayoutPresetTroubleshoot:
		return LayoutPresetSpec{
			Preset:      LayoutPresetTroubleshoot,
			Label:       "排障",
			Shortcut:    "Ctrl/Cmd+2",
			DockVisible: true,
			SplitOffset: 0.55,
			SubView:     SubViewRules,
		}
	case LayoutPresetCompare:
		return LayoutPresetSpec{
			Preset:      LayoutPresetCompare,
			Label:       "对比",
			Shortcut:    "Ctrl/Cmd+3",
			DockVisible: true,
			SplitOffset: 0.45,
			SubView:     SubViewSnapshot,
		}
	default:
		return LayoutPresetSpec{
			Preset:      LayoutPresetInspect,
			Label:       "巡检",
			Shortcut:    "Ctrl/Cmd+1",
			DockVisible: false,
			SplitOffset: 0.85,
			SubView:     "",
		}
	}
}

// LayoutPresetController coordinates preset switching across a VSplit dock and the single
// merged DiagnosticWorkbenchPanel dock tab.
type LayoutPresetController struct {
	split      *container.Split
	tabs       *container.DocTabs
	diagTab    *container.TabItem
	panel      *DiagnosticWorkbenchPanel
	current    LayoutPreset
	onSelected func(LayoutPresetSpec)

	inspectBtn      *widget.Button
	troubleshootBtn *widget.Button
	compareBtn      *widget.Button
	presetDescLbl   *widget.Label
	toolbar         *fyne.Container
}

// NewLayoutPresetController builds a reusable preset switcher over the single workbench tab.
func NewLayoutPresetController(
	split *container.Split,
	tabs *container.DocTabs,
	diagTab *container.TabItem,
	panel *DiagnosticWorkbenchPanel,
	onSelected func(LayoutPresetSpec),
) *LayoutPresetController {
	c := &LayoutPresetController{
		split:      split,
		tabs:       tabs,
		diagTab:    diagTab,
		panel:      panel,
		current:    LayoutPresetInspect,
		onSelected: onSelected,
	}

	c.inspectBtn = widget.NewButton("巡检", func() { c.Apply(LayoutPresetInspect) })
	c.troubleshootBtn = widget.NewButton("排障", func() { c.Apply(LayoutPresetTroubleshoot) })
	c.compareBtn = widget.NewButton("对比", func() { c.Apply(LayoutPresetCompare) })
	c.presetDescLbl = widget.NewLabel("主表最大化 · 暂停 Diff")

	c.toolbar = container.New(flowLayout{},
		widget.NewLabel("布局"),
		c.inspectBtn,
		c.troubleshootBtn,
		c.compareBtn,
		c.presetDescLbl,
	)
	c.syncButtonImportance()
	return c
}

// Toolbar returns the compact preset button bar for embedding in the workspace toolbar.
func (c *LayoutPresetController) Toolbar() fyne.CanvasObject {
	return c.toolbar
}

// Current returns the currently active layout preset.
func (c *LayoutPresetController) Current() LayoutPreset {
	return c.current
}

// Apply activates a preset, updates VSplit visibility/offset, switches the workbench sub-view,
// and notifies onSelected.
func (c *LayoutPresetController) Apply(preset LayoutPreset) LayoutPresetSpec {
	spec := SpecForLayoutPreset(preset)
	c.current = spec.Preset

	if c.split != nil {
		if spec.DockVisible {
			c.split.Show()
		} else {
			c.split.Hide()
		}
		c.split.SetOffset(spec.SplitOffset)
		c.split.Refresh()
	}

	if c.panel != nil {
		c.panel.SetActive(spec.DockVisible)
		if spec.SubView != "" {
			c.panel.SetSubView(spec.SubView)
		}
	}

	if c.tabs != nil && c.diagTab != nil && spec.DockVisible {
		c.tabs.Select(c.diagTab)
		c.tabs.Refresh()
	}

	c.syncButtonImportance()
	if c.onSelected != nil {
		c.onSelected(spec)
	}
	return spec
}

// ApplyShortcut maps Ctrl/Cmd+1/2/3 preset shortcuts cleanly.
func (c *LayoutPresetController) ApplyShortcut(key string) (LayoutPresetSpec, error) {
	switch key {
	case "1":
		return c.Apply(LayoutPresetInspect), nil
	case "2":
		return c.Apply(LayoutPresetTroubleshoot), nil
	case "3":
		return c.Apply(LayoutPresetCompare), nil
	default:
		return LayoutPresetSpec{}, fmt.Errorf("未知布局快捷键: %s", key)
	}
}

func (c *LayoutPresetController) syncButtonImportance() {
	if c.inspectBtn == nil {
		return
	}
	setImp := func(btn *widget.Button, active bool) {
		if active {
			btn.Importance = widget.HighImportance
		} else {
			btn.Importance = widget.MediumImportance
		}
		btn.Refresh()
	}
	setImp(c.inspectBtn, c.current == LayoutPresetInspect)
	setImp(c.troubleshootBtn, c.current == LayoutPresetTroubleshoot)
	setImp(c.compareBtn, c.current == LayoutPresetCompare)

	if c.presetDescLbl != nil {
		switch c.current {
		case LayoutPresetTroubleshoot:
			c.presetDescLbl.SetText("规则预判 · 55/45")
		case LayoutPresetCompare:
			c.presetDescLbl.SetText("快照对比 · 45/55")
		default:
			c.presetDescLbl.SetText("主表最大化 · 暂停 Diff")
		}
	}
}
