package web

import (
	"strings"
	"testing"

	"modbus-ai-studio/internal/modbus"
)

// 导入点表：相近的点合成读取表，替换原来的表；值和桌面版一样带枚举含义。批量改站号改全部读取表。
func TestImportPointsAndSetSlave(t *testing.T) {
	e := newEnv(t)
	e.login()
	if code := e.call("POST", "/api/demo", nil, nil); code != 200 {
		t.Fatalf("示例 %d", code)
	}
	table := "地址,名称,类型,字节序,倍率,单位,读写,最小,最大,枚举\n" +
		"40001,二次供水温度,FLOAT32,CDAB,1,℃,R,,,\n" +
		"40005,二次温差,INT16,,0.1,℃,R,,,\n" +
		"40353,运行模式,UINT16,,,,RW,,,0=手动;1=自动\n" +
		"40601,室外温度,FLOAT32,CDAB,1,℃,R,,,\n"
	var res importView
	if code := e.call("POST", "/api/points", importRequest{Name: "点表.csv", Data: []byte(table)}, &res); code != 200 || res.Points != 4 || res.Tables != 3 || res.Slave != 1 {
		t.Fatalf("导入 %d：%+v", code, res)
	}
	st := e.wait("按点表读出", func(st stateView) bool {
		r1, ok1 := rowByName(st, "运行模式")
		r2, ok2 := rowByName(st, "室外温度")
		r3, ok3 := rowByName(st, "二次温差")
		return ok1 && ok2 && ok3 && r1.Value != "" && r2.Value != "" && r3.Value == "13.2"
	})
	if len(st.Tables) != 3 {
		t.Fatalf("应替换示例的三张读取表：%d 张", len(st.Tables))
	}
	for name, want := range map[string]string{"运行模式": "1 自动", "室外温度": "-3.5", "二次温差": "13.2"} {
		if r, _ := rowByName(st, name); r.Value != want {
			t.Errorf("%s：%q，期望 %q", name, r.Value, want)
		}
	}
	if r, _ := rowByName(st, "运行模式"); !r.Writable || r.Type != "UINT16" {
		t.Errorf("可写点应能写，类型给写入框预填：%+v", r)
	}

	var out map[string]int
	if code := e.call("POST", "/api/slave", slaveRequest{To: 7}, &out); code != 200 || out["changed"] != 3 {
		t.Fatalf("改站号 %d：%v", code, out)
	}
	e.wait("全部读取表改用 Slave 7", func(st stateView) bool {
		for _, tv := range st.Tables {
			if tv.Config.Slave != 7 || len(tv.Config.Points) == 0 {
				return false
			}
		}
		return len(st.Tables) == 3
	})
	if code := e.call("POST", "/api/slave", slaveRequest{From: 7, To: 0}, nil); code != 400 {
		t.Errorf("站号 0 是广播，应拒绝：%d", code)
	}
	if code := e.call("POST", "/api/points", importRequest{Name: "a.csv", Data: []byte("地址,名称\n")}, nil); code != 400 {
		t.Errorf("不是点表的文件应拒绝：%d", code)
	}
}

// 事务号不是本连接发出的帧，报文里单独标出来，页面按“非本连接的响应”显示。
func TestForeignPacketFlag(t *testing.T) {
	var r packetRing
	r.add(modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusLate, Err: &modbus.ForeignError{TxID: 0x1CA6}})
	r.add(modbus.Packet{Dir: modbus.DirRX, Status: modbus.StatusLate, Err: &modbus.LateError{Timeout: 1}})
	got := r.since(0)
	if len(got) != 2 || !got[0].Foreign || got[1].Foreign {
		t.Fatalf("只有别的主站的帧标 foreign：%+v", got)
	}
}

// 读取表出错时，原因和建议和桌面版同一套规则（internal/diagnose）；网页上没有的一键处理改成文字建议。
func TestTableErrorUsesSharedDiagnosis(t *testing.T) {
	e := newEnv(t)
	e.login()
	if code := e.call("POST", "/api/demo", nil, nil); code != 200 {
		t.Fatalf("示例 %d", code)
	}
	if code := e.call("POST", "/api/tables", TableConfig{Slave: 1, Function: 3, Address: "0x0FA0", Count: 2}, nil); code != 200 {
		t.Fatalf("新建读取表 %d", code)
	}
	st := e.wait("越界的读取表出错", func(st stateView) bool {
		for _, tv := range st.Tables {
			if tv.Status == "error" {
				return true
			}
		}
		return false
	})
	for _, tv := range st.Tables {
		if tv.Status == "error" && (!strings.Contains(tv.Error, "异常 02 非法数据地址") || !strings.Contains(tv.Hint, "检测寄存器")) {
			t.Errorf("出错说明：%q，建议：%q", tv.Error, tv.Hint)
		}
	}
}

// 寄存器里的位点：导入 40353#0、一格里写的 40353#1:BOOL，读出 0 / 1；按位写只改这一位，用 FC06 写回整个寄存器。
func TestBitPointsReadWrite(t *testing.T) {
	e := newEnv(t)
	e.login()
	if code := e.call("POST", "/api/demo", nil, nil); code != 200 {
		t.Fatalf("示例 %d", code)
	}
	table := "地址,名称,类型,读写,枚举\n" + // 示例里 40353 是运行模式，值为 1
		"40353#0,自动位,BOOL,R,0=手动;1=自动\n" +
		"40353#1:BOOL,测试位,,RW,\n"
	var res importView
	if code := e.call("POST", "/api/points", importRequest{Name: "位点.csv", Data: []byte(table)}, &res); code != 200 || res.Points != 2 || res.Tables != 1 {
		t.Fatalf("导入 %d：%+v", code, res)
	}
	e.wait("按位读出", func(st stateView) bool {
		r0, ok0 := rowByName(st, "自动位")
		r1, ok1 := rowByName(st, "测试位")
		return ok0 && ok1 && r0.Value == "1 自动" && r1.Value == "0" && r0.Ref == "40353#0" && r1.Writable && !r0.Writable
	})

	var w writeResult
	if code := e.call("POST", "/api/write", writeRequest{Slave: 1, Address: "40353#1", Type: "BOOL", Value: "1"}, &w); code != 200 || w.Result != "PASS" ||
		w.Written != "0003" || w.Original != "0" || w.Target != "1" {
		t.Fatalf("按位写 %d：%+v", code, w)
	}
	e.wait("写入后读出", func(st stateView) bool { r, _ := rowByName(st, "测试位"); return r.Value == "1" })
	if code := e.call("POST", "/api/write", writeRequest{Slave: 1, Address: "40353#1", Type: "BOOL", Value: "1", Function: 16}, nil); code != 400 {
		t.Errorf("按位写只能用 06：%d", code)
	}
	if code := e.call("POST", "/api/write", writeRequest{Slave: 1, Address: "40353#16", Type: "BOOL", Value: "1"}, nil); code != 400 {
		t.Errorf("位号超出应拒绝：%d", code)
	}
}
