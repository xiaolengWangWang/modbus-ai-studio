package points

import (
	"fmt"
	"math"
	"modbus-ai-studio/internal/modbus"
	"strings"
)

// Audit never includes user-provided names, values or free text in its findings.
type Audit struct {
	Checked  int
	Issues   int
	Findings []string
}

func AuditTable(ps []Point) Audit {
	var a Audit
	seen := Table{}
	names := map[string]string{}
	for _, p := range ps {
		a.Checked++
		flag := func(reason string) {
			a.Issues++
			if len(a.Findings) < 32 {
				a.Findings = append(a.Findings, fmt.Sprintf("%s（偏移 %d） %s", p.Ref(), p.Offset, reason))
			}
		}
		if p.Area.Prefix() == "" {
			flag("数据区未定义")
			continue
		}
		if p.RW && !p.Area.Writable() {
			flag("只读区被标记为可写")
		}
		if p.Scale == 0 || math.IsNaN(p.Scale) || math.IsInf(p.Scale, 0) {
			flag("倍率为空、零或非有限值，请确认默认倍率")
		}
		if (p.Min == nil) != (p.Max == nil) {
			flag("仅设置一侧限值，无法执行双边校验")
		}
		if p.RW && p.Min == nil && p.Max == nil && p.Type != modbus.TypeBool && p.Type != TypeString {
			flag("可写数值点未配置工程值上下限，建议核实")
		}
		if p.Min != nil && p.Max != nil && *p.Min > *p.Max {
			flag("最小值大于最大值")
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			flag("缺少名称")
		} else if prev, ok := names[name]; ok && prev != p.Ref() {
			flag("与 " + prev + " 同名，核实是否有意复用")
		} else {
			names[name] = p.Ref()
		}
		p.Min, p.Max = nil, nil
		p.Scale = 1
		if err := p.Normalize(); err != nil {
			flag("检查类型、位号、字符串长度、字节序或读写属性")
			continue
		}
		if int(p.Offset)+p.Regs() > 65536 {
			flag("多字地址越界")
			continue
		}
		if err := seen.Add(p); err != nil {
			flag("地址重复或与其他点重叠")
		}
	}
	return a
}
func (a Audit) String() string {
	s := fmt.Sprintf("点表审核 · %d 项 · %d 处需核对", a.Checked, a.Issues)
	if a.Issues > len(a.Findings) {
		s += fmt.Sprintf("（仅列前 %d 处）", len(a.Findings))
	}
	return s + "\n" + strings.Join(a.Findings, "\n")
}
