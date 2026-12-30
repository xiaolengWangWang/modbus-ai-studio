package control

import (
	"context"
	"errors"
	"fmt"
	"modbus-ai-studio/internal/modbus"
)

// The zero value preserves the original baseline/write/readback sequence.
type Verification struct {
	Mode     VerificationMode    `json:"mode"`
	Function modbus.FunctionCode `json:"feedback_fc,omitempty"`
	Address  uint16              `json:"feedback_offset"`
	Expected uint16              `json:"feedback_expected"`
}
type VerificationMode string

const (
	Original            VerificationMode = ""
	WriteOnly           VerificationMode = "write_only"
	Feedback            VerificationMode = "feedback"
	ResultAcknowledged  Result           = "ACK_ONLY"
	ResultFeedbackMatch Result           = "FEEDBACK_MATCH"
)

func (v Verification) Validate(t Target) error {
	if v.Mode == Original {
		return nil
	}
	if t.Bit != nil {
		return errors.New("按位写入必须读取整字并按原地址回读")
	}
	if v.Mode == WriteOnly {
		return nil
	}
	if v.Mode != Feedback || v.Function < 1 || v.Function > 4 {
		return errors.New("请选择有效的反馈数据区")
	}
	if v.Function <= 2 && v.Expected > 1 {
		return errors.New("位反馈期望值只能为 0 或 1")
	}
	if (t.coil() && v.Function == 1 && v.Address == t.Address) || (!t.coil() && v.Function == 3 && v.Address >= t.Address && int(v.Address) < int(t.Address)+t.Type.Registers()) {
		return errors.New("反馈地址与写入范围重叠，请另选反馈点或使用原地址回读")
	}
	return nil
}
func (v Verification) Description() string {
	switch v.Mode {
	case WriteOnly:
		return "仅写入，不读原值、不回读。应答不代表实际动作生效。"
	case Feedback:
		return fmt.Sprintf("同站反馈 FC%02d · 偏移 %d · 期望原始值 %d", v.Function, v.Address, v.Expected)
	default:
		return "原地址回读，回读一致不代表现场动作完成。"
	}
}
func (v Verification) read(ctx context.Context, c *modbus.Client, slave byte, group string, baseline bool) (uint16, error) {
	r, e := c.Do(ctx, modbus.Request{Slave: slave, ControlGroup: group, ControlBaseline: baseline, Function: v.Function, Address: v.Address, Quantity: 1})
	if e != nil {
		return 0, e
	}
	if r != nil && v.Function <= 2 && len(r.Bits) == 1 {
		if r.Bits[0] {
			return 1, nil
		}
		return 0, nil
	}
	if r != nil && v.Function >= 3 && len(r.Registers) == 1 {
		return r.Registers[0], nil
	}
	return 0, modbus.ErrMalformed
}
func (v Verification) classifyFeedback(rep Report, initial uint16) (Result, string) {
	last := rep.Readbacks[len(rep.Readbacks)-1]
	if last.Err != nil || rep.WriteErr != nil {
		return ResultUnknown, "应答或末次反馈异常，不能确认写入效果，请人工核对，勿盲目重发"
	}
	if last.Registers[0] != v.Expected {
		return ResultMismatch, "末次反馈与期望不符，请检查动作延时、反馈点和设备状态"
	}
	if initial == v.Expected {
		return ResultFeedbackMatch, "写入前反馈已符合期望，无法确认本次写入造成变化"
	}
	return ResultFeedbackMatch, "末次反馈与期望相符，仍需确认现场动作"
}
