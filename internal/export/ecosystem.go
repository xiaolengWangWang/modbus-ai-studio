// Package export renders offline, read-only collector configurations.
package export

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
)

type TargetPlatform string

const (
	Telegraf TargetPlatform = "telegraf"
	ViSCADA  TargetPlatform = "viscada"
	NodeRED  TargetPlatform = "nodered"
)

type ExportProfile struct {
	DeviceName, Mode, Address string
	BaudRate                  int
	FrameFormat               string
	SlaveID                   uint8
	PollInterval              string
}
type Diagnostic struct{ Severity, Message string }
type Result struct {
	Mapping []FieldMapping
	Data   []byte
	Blocks int
	Issues []Diagnostic
}

func (r Result) Blocked() bool {
	for _, d := range r.Issues {
		if d.Severity == "ERROR" {
			return true
		}
	}
	return false
}
func (r *Result) issue(level, format string, args ...any) {
	r.Issues = append(r.Issues, Diagnostic{level, fmt.Sprintf(format, args...)})
}

func Preflight(pts []points.Point, target TargetPlatform) []Diagnostic {
	_, r := prepare(pts, target)
	return r.Issues
}
func unique(name string, off uint16, seen map[string]bool) string {
	base := name + "_" + strconv.Itoa(int(off))
	if seen[name] {
		name = base
	}
	for i := 2; seen[name]; i++ {
		name = base + "_" + strconv.Itoa(i)
	}
	seen[name] = true
	return name
}

func hasTelegrafEnvVar(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		c := s[i+1]
		if c == '{' || c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			return true
		}
	}
	return false
}

func prepare(pts []points.Point, target TargetPlatform) ([]points.Point, Result) {
	var r Result
	if target != Telegraf && target != ViSCADA && target != NodeRED {
		r.issue("ERROR", "未知目标平台")
	}
	if len(pts) == 0 {
		r.issue("ERROR", "点表为空，请先导入点表。")
	}
	table := make(points.Table)
	for _, p := range pts {
		if p.Area.Prefix() == "" || math.IsInf(p.Scale, 0) || math.IsNaN(p.Scale) {
			r.issue("ERROR", "%s 数据区或倍率无效", p.Name)
			continue
		}
		switch p.Type {
		case modbus.TypeBool, modbus.TypeInt16, modbus.TypeUint16, modbus.TypeInt32, modbus.TypeUint32, modbus.TypeInt64, modbus.TypeUint64, modbus.TypeFloat32, modbus.TypeFloat64, points.TypeString:
		default:
			r.issue("ERROR", "%s 不支持的数据类型 %s", p.Name, p.Type)
			continue
		}
		if target == ViSCADA {
			negativeKey := false
			for k := range p.Enum {
				if k < 0 {
					negativeKey = true
					break
				}
			}
			if formula(p.Name) || formula(p.Unit) || negativeKey {
				r.issue("WARN", "%s CSV 中可能触发公式的文本将加前置单引号，导入时请核对。", p.Ref())
			}
		}
		if target == Telegraf && hasTelegrafEnvVar(p.Name) {
			r.issue("ERROR", "%s 点名包含环境变量占位符。", p.Ref())
			continue
		}
		if err := p.Normalize(); err != nil {
			r.issue("ERROR", "%s %v", p.Name, err)
			continue
		}
		if err := table.Add(p); err != nil {
			r.issue("ERROR", "%v", err)
		}
	}
	out := table.List()
	seen := map[string]bool{}
	for i, p := range out {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = fmt.Sprintf("point_%s_%d", p.Area.Prefix(), p.Offset)
		}
		name = unique(name, p.Offset, seen)
		if name != p.Name {
			r.issue("WARN", "%s 空白或重复名称调整为 %s", p.Ref(), name)
		}
		out[i].Name = name
		if p.Bit != nil && target == Telegraf {
			r.issue("WARN", "%s 合并到 UINT16，位映射见注释。", p.Ref())
		}
		if p.Type == points.TypeString {
			r.issue("WARN", "%s 字符串占 %d 个寄存器，字节序 %s，核对填充与编码。", p.Ref(), p.Regs(), p.Order)
		}
		if target == Telegraf && p.Type == modbus.TypeBool && p.Bit == nil && p.Area >= modbus.AreaInputRegisters {
			r.issue("WARN", "%s 寄存器 BOOL 按 UINT16 导出。", p.Ref())
		}
		if target == Telegraf && p.Area <= modbus.AreaDiscreteInputs && p.Scale != 1 {
			r.issue("ERROR", "%s 位区不支持非单位倍率", p.Ref())
		}
		if target == Telegraf && scaledInteger(p) {
			if p.Type == modbus.TypeInt64 || p.Type == modbus.TypeUint64 {
				r.issue("WARN", "%s %s 按 float64 定点数导出，超出 ±2^53 时可能丢失低位精度。", p.Ref(), p.Type)
			} else {
				r.issue("WARN", "%s %s 按定点数导出，防止缩放后的小数被截断。", p.Ref(), p.Type)
			}
		}
		if target == NodeRED && (p.Type == modbus.TypeInt64 || p.Type == modbus.TypeUint64) {
			r.issue("WARN", "%s 超出 JS 安全整数范围时输出精确十进制字符串。", p.Ref())
		}
	}
	return out, r
}

type block struct {
	area       modbus.Area
	start, end int
	fields     []points.Point
}

func split(pts []points.Point) []block {
	var blocks []block
	for _, p := range pts {
		start, end := int(p.Offset), int(p.Offset)+p.Regs()
		n := len(blocks)
		if n == 0 || blocks[n-1].area != p.Area || start > blocks[n-1].end || end-blocks[n-1].start > 120 {
			blocks = append(blocks, block{area: p.Area, start: start})
		}
		b := &blocks[len(blocks)-1]
		b.end = max(b.end, end)
		b.fields = append(b.fields, p)
	}
	return blocks
}

func Generate(pts []points.Point, target TargetPlatform, c ExportProfile) Result {
	fields, r := prepare(pts, target)
	if r.Blocked() {
		return r
	}
	blocks := split(fields)
	r.Blocks = len(blocks)
	original := make(map[points.Key]string, len(pts))
	for _, p := range pts {
		original[p.Key()] = p.Name
	}
	record := func(p points.Point, field string) {
		r.Mapping = append(r.Mapping, FieldMapping{Address: p.Ref(), Name: original[p.Key()], Field: field})
	}
	if target == ViSCADA {
		r.Data = viscada(fields, record)
		return r
	}
	if target == Telegraf && (hasTelegrafEnvVar(c.Address) || hasTelegrafEnvVar(c.DeviceName)) {
		r.issue("ERROR", "设备名称或地址含环境变量占位符。")
	}
	if c.DeviceName == "" {
		c.DeviceName = "modbus_device"
	}
	if c.Mode == "" {
		c.Mode = "tcp"
	}
	if c.BaudRate == 0 {
		c.BaudRate = 9600
	}
	if c.FrameFormat == "" {
		c.FrameFormat = "8N1"
	}
	if c.PollInterval == "" {
		c.PollInterval = "10s"
	}
	if c.SlaveID == 0 {
		c.SlaveID = 1
	}
	if c.SlaveID > 247 {
		r.issue("ERROR", "站号应为 1–247")
	}
	interval, err := time.ParseDuration(c.PollInterval)
	if err != nil || interval < time.Millisecond {
		r.issue("ERROR", "轮询周期应至少为 1ms，例如 10s")
	}
	if target == NodeRED && interval.Milliseconds() > 2147483647 {
		r.issue("ERROR", "轮询周期超过 Node-RED 定时器范围")
	}
	switch c.Mode {
	case "tcp":
		host, port, err := net.SplitHostPort(c.Address)
		n, e := strconv.ParseUint(port, 10, 16)
		if err != nil || host == "" || e != nil || n == 0 || strings.ContainsAny(host, " /?#@\r\n\t") {
			r.issue("ERROR", "请填写 TCP 主机和端口，例如 192.168.1.10:502")
		}
	case "rtu":
		if strings.IndexFunc(c.Address, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			r.issue("ERROR", "串口地址不能包含控制字符。")
		}
		c.Address = strings.TrimSpace(c.Address)
		if strings.HasPrefix(strings.ToLower(c.Address), "file://") {
			c.Address = c.Address[len("file://"):]
		}
		if strings.Contains(c.Address, "://") {
			r.issue("ERROR", "串口地址包含重复或不支持的协议前缀。")
		}
		f := c.FrameFormat
		if strings.TrimSpace(c.Address) == "" || c.BaudRate < 1 || len(f) != 3 || f[0] != '8' || !strings.Contains("NEO", f[1:2]) || !strings.Contains("12", f[2:]) {
			r.issue("ERROR", "请核对串口、波特率和帧格式，例如 8N1")
		}
	default:
		r.issue("ERROR", "仅支持 Modbus TCP 或串口 RTU，请确认连接模式。")
	}
	if r.Blocked() {
		return r
	}
	if target == Telegraf {
		r.Data = toml(blocks, c, record)
	} else {
		for _, p := range fields {
			record(p, p.Name)
		}
		r.Data = flow(blocks, c, interval)
	}
	return r
}

func number(n float64) string { return strconv.FormatFloat(n, 'g', -1, 64) }
func jsonText(v any) string {
	data, _ := json.Marshal(v)
	return strings.ReplaceAll(string(data), "\x7f", `\u007f`)
}
func scaledInteger(p points.Point) bool {
	return p.Area >= modbus.AreaInputRegisters && p.Scale != 1 && (strings.HasPrefix(string(p.Type), "INT") || strings.HasPrefix(string(p.Type), "UINT"))
}
func tomlScale(n float64) string {
	s := number(n)
	if !strings.ContainsAny(s, "eE.") {
		s += ".0"
	}
	return s
}
func toml(blocks []block, c ExportProfile, record func(points.Point, string)) []byte {
	var b strings.Builder
	// Reserve point names across all blocks before naming raw register fields.
	seen := make(map[string]bool)
	for _, part := range blocks {
		for _, p := range part.fields {
			seen[p.Name] = true
		}
	}
	groups := []string{"", "coils", "discrete_inputs", "input_registers", "holding_registers"}
	for _, part := range blocks {
		fmt.Fprintf(&b, "[[inputs.modbus]]\n  name = %s\n  slave_id = %d\n  interval = %s\n  configuration_type = \"register\"\n", jsonText(c.DeviceName), c.SlaveID, jsonText(c.PollInterval))
		if c.Mode == "tcp" {
			fmt.Fprintf(&b, "  controller = %s\n", jsonText("tcp://"+c.Address))
		} else {
			// The RTU handler uses a zero read deadline if timeout is omitted.
			b.WriteString("  timeout = \"1s\"\n")
			addr := "file://" + c.Address
			fmt.Fprintf(&b, "  controller = %s\n  baud_rate = %d\n  data_bits = 8\n  parity = %q\n  stop_bits = %s\n", jsonText(addr), c.BaudRate, c.FrameFormat[1:2], c.FrameFormat[2:])
		}
		fmt.Fprintf(&b, "  %s = [\n", groups[part.area])
		lastBit := -1
		var rawField string
		for _, p := range part.fields {
			if p.Bit != nil {
				fmt.Fprintf(&b, "    # %d#%d -> %s\n", p.Offset, *p.Bit, jsonText(p.Name))
				if lastBit == int(p.Offset) {
					record(p, rawField)
					continue
				}
				lastBit = int(p.Offset)
				p.Name = unique(fmt.Sprintf("reg_%s_%d", p.Area.Prefix(), p.Offset), p.Offset, seen)
				rawField = p.Name
				p.Type, p.Order, p.Scale = modbus.TypeUint16, modbus.OrderAB, 1
			}
			record(p, p.Name)
			if p.Area <= modbus.AreaDiscreteInputs {
				fmt.Fprintf(&b, "    { name = %s, address = [%d] },\n", jsonText(p.Name), p.Offset)
				continue
			}
			kind := string(p.Type)
			if p.Type.Float() {
				kind += "-IEEE"
			}
			if p.Type == modbus.TypeBool {
				kind = "UINT16"
			}
			order := p.Order
			if scaledInteger(p) {
				if strings.HasPrefix(kind, "U") {
					kind = "UFIXED"
				} else {
					kind = "FIXED"
				}
			}
			fmt.Fprintf(&b, "    { name = %s, byte_order = %q, data_type = %q", jsonText(p.Name), order, kind)
			if p.Type != points.TypeString {
				fmt.Fprintf(&b, ", scale = %s", tomlScale(p.Scale))
			}
			addresses := make([]int, p.Regs())
			for i := range addresses {
				addresses[i] = int(p.Offset) + i
			}
			fmt.Fprintf(&b, ", address = %s },\n", jsonText(addresses))
		}
		b.WriteString("  ]\n\n")
	}
	return []byte(b.String())
}

func isPlainDecimal(s string) bool {
	if s == "" {
		return false
	}
	i := 0
	if s[0] == '+' || s[0] == '-' {
		i = 1
		if i == len(s) {
			return false
		}
	}
	digits, dot := false, false
	for ; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			digits = true
		} else if c == '.' && !dot {
			dot = true
		} else if (c == 'e' || c == 'E') && digits {
			i++
			if i < len(s) && (s[i] == '+' || s[i] == '-') {
				i++
			}
			expDigits := false
			for ; i < len(s); i++ {
				if s[i] < '0' || s[i] > '9' {
					return false
				}
				expDigits = true
			}
			return expDigits
		} else {
			return false
		}
	}
	return digits
}

func formula(s string) bool {
	if s == "" {
		return false
	}
	if s[0] == '\t' || s[0] == '\r' {
		return true
	}
	s = strings.TrimSpace(s)
	if len(s) == 0 || !strings.ContainsAny(s[:1], "=+-@") {
		return false
	}
	return !isPlainDecimal(s)
}

func identifier(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_' || r >= '0' && r <= '9' {
			if b.Len() == 0 && r >= '0' && r <= '9' {
				b.WriteByte('_')
			}
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}
func viscada(fields []points.Point, record func(points.Point, string)) []byte {
	var b strings.Builder
	b.WriteString("\uFEFF")
	w := csv.NewWriter(&b)
	w.UseCRLF = true
	w.Write(strings.Split("点位名称,标识符,数据区,协议地址(0-based),Modicon地址,数据类型,字节序,位号,缩放系数,单位,读写权限,下限,上限,枚举映射", ","))
	seen := map[string]bool{}
	limit := func(v *float64) string {
		if v == nil {
			return ""
		}
		return number(*v)
	}
	for _, p := range fields {
		id := identifier(p.Name)
		if strings.Trim(id, "_") == "" {
			id = fmt.Sprintf("point_%s_%d", p.Area.Prefix(), p.Offset)
		}
		id = unique(id, p.Offset, seen)
		record(p, id)
		var enums []string
		for _, k := range slices.Sorted(maps.Keys(p.Enum)) {
			enums = append(enums, fmt.Sprintf("%d:%s", k, p.Enum[k]))
		}
		bit := ""
		if p.Bit != nil {
			bit = strconv.Itoa(*p.Bit)
		}
		access := "RO"
		if p.RW {
			access = "RW"
		}
		kind := string(p.Type)
		if p.Type == points.TypeString {
			kind += fmt.Sprintf("[%d]", p.Len)
		}
		row := []string{p.Name, id, p.Area.Prefix(), strconv.Itoa(int(p.Offset)), modbus.Reference(p.Area, p.Offset), kind, string(p.Order), bit, number(p.Scale), p.Unit, access, limit(p.Min), limit(p.Max), strings.Join(enums, ";")}
		// Escape formula-like text in every column while preserving signed numbers.
		for i, cell := range row {
			if formula(cell) {
				row[i] = "'" + cell
			}
		}
		w.Write(row)
	}
	w.Flush()
	return []byte(b.String())
}

// The getter's first output is an array of words (or coil states).
// Descriptors are JSON literals, never executable user-supplied code.
const decoder = `
const input = msg.payload, out = Object.create(null);
if (!Array.isArray(input) || input.length < size) {node.error("Incomplete Modbus read",msg);return null;}
function scaledInteger(v,scale) {
  const s = String(scale);
  if (s === "1" || s === "1.0") {
    if (v <= BigInt(Number.MAX_SAFE_INTEGER) && v >= BigInt(Number.MIN_SAFE_INTEGER)) return Number(v);
    return v.toString();
  }
  const m = /^([+-]?)(\d+)(?:\.(\d+))?(?:[eE]([+-]?\d+))?$/.exec(s);
  if (!m) return Number(v)*Number(scale);
  const scaleNeg = m[1] === "-";
  const frac = m[3] || "";
  const decimals = frac.length - Number(m[4] || "0");
  let n = v * BigInt(m[2] + frac);
  if (n === 0n) return 0;
  if (scaleNeg) n = -n;
  const sign = n < 0n ? "-" : "";
  const mag = n < 0n ? -n : n;
  const text = decimals > 0
    ? (() => {
        const d = mag.toString().padStart(decimals + 1, "0");
        const intPart = d.slice(0, -decimals);
        const fracPart = d.slice(-decimals).replace(/0+$/, "");
        return fracPart ? intPart + "." + fracPart : intPart;
      })()
    : mag.toString() + "0".repeat(-decimals);
  if (!text.includes(".")) {
    const bi = BigInt(sign + text);
    if (bi <= BigInt(Number.MAX_SAFE_INTEGER) && bi >= BigInt(Number.MIN_SAFE_INTEGER)) return Number(bi);
  }
  return sign + text;
}
for(const f of fields) {
  const words=input.slice(f.start,f.start+f.width);
  if(f.bit!=null){out[f.name]=!!((words[0]>>>f.bit)&1);continue;}
  if(f.coil){out[f.name]=f.type==="BOOL"?!!words[0]:Number(words[0])*Number(f.scale);continue;}
  const raw=Buffer.alloc(2*f.width);
  for(let i=0;i<words.length;i++){
    const w=words[i];
    if(!Number.isInteger(w)||w<0||w>65535){node.error("Invalid Modbus register word",msg);return null;}
    raw.writeUInt16BE(w,2*i);
  }
  if(f.type==="STRING"){
    if(f.order==="BA")raw.swap16();
    out[f.name]=raw.subarray(0,f.len).toString("utf8").replace(/\x00+$/g,"");continue;
  }
  const b=Buffer.from(Array.from(f.order,ch=>raw[ch.charCodeAt(0)-65]));
  const readers={BOOL:"readUInt16BE",UINT16:"readUInt16BE",INT16:"readInt16BE",UINT32:"readUInt32BE",INT32:"readInt32BE",FLOAT32:"readFloatBE",FLOAT64:"readDoubleBE",UINT64:"readBigUInt64BE",INT64:"readBigInt64BE"};
  const v=b[readers[f.type]](0);
  out[f.name]=typeof v==="bigint"?scaledInteger(v,f.scale):f.type==="BOOL"?!!v:v*Number(f.scale);
}
msg.payload=out;
return msg;`

type node map[string]any

func flow(blocks []block, c ExportProfile, interval time.Duration) []byte {
	type seedField struct {
		Ref  string
		Name string
		Type modbus.DataType
		Bit  *int
	}
	type seedBlock struct {
		Area   modbus.Area
		Start  int
		End    int
		Fields []seedField
	}
	sb := make([]seedBlock, len(blocks))
	for i, b := range blocks {
		fs := make([]seedField, len(b.fields))
		for j, f := range b.fields {
			fs[j] = seedField{Ref: f.Ref(), Name: f.Name, Type: f.Type, Bit: f.Bit}
		}
		sb[i] = seedBlock{Area: b.area, Start: b.start, End: b.end, Fields: fs}
	}
	seed := jsonText(struct {
		Profile ExportProfile
		Blocks  []seedBlock
	}{c, sb})
	id := func(role string, i int) string {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%d", seed, role, i)))
		return fmt.Sprintf("%x", sum[:8])
	}
	tab, client := id("tab", 0), id("client", 0)
	cfg := node{"id": client, "type": "modbus-client", "name": c.DeviceName, "clienttype": "tcp", "unit_id": c.SlaveID, "bufferCommands": true, "commandDelay": 1, "clientTimeout": 1000, "reconnectOnTimeout": true, "reconnectTimeout": 2000, "tcpType": "DEFAULT"}
	if c.Mode == "rtu" {
		cfg["clienttype"] = "serial"
		cfg["serialPort"] = c.Address
		cfg["serialType"] = "RTU-BUFFERD"
		cfg["serialBaudrate"] = c.BaudRate
		cfg["serialDatabits"] = 8
		cfg["serialStopbits"] = int(c.FrameFormat[2] - '0')
		cfg["serialParity"] = map[byte]string{'N': "none", 'E': "even", 'O': "odd"}[c.FrameFormat[1]]
	} else {
		host, port, _ := net.SplitHostPort(c.Address)
		n, _ := strconv.Atoi(port)
		cfg["tcpHost"], cfg["tcpPort"] = host, n
	}
	nodes := []node{{"id": tab, "type": "tab", "label": c.DeviceName, "disabled": false}, cfg}
	for i, b := range blocks {
		var fields []node
		for _, p := range b.fields {
			fields = append(fields, node{"name": p.Name, "type": p.Type, "order": p.Order, "scale": number(p.Scale), "bit": p.Bit, "len": p.Len, "coil": p.Area <= modbus.AreaDiscreteInputs, "start": int(p.Offset) - b.start, "width": p.Regs()})
		}
		fc := []int{0, 1, 2, 4, 3}[b.area]
		y := 80 + i*80
		label := fmt.Sprintf("FC%02d · %d–%d", fc, b.start, b.end-1)
		payload := node{"fc": fc, "unitid": c.SlaveID, "address": b.start, "quantity": b.end - b.start}
		script := fmt.Sprintf("const size=%d, fields=%s;\n", b.end-b.start, jsonText(fields)) + decoder
		nodes = append(nodes,
			node{"id": id("poll", i), "type": "inject", "z": tab, "name": label, "props": []node{{"p": "payload"}}, "payload": jsonText(payload), "payloadType": "json", "repeat": strconv.FormatFloat(interval.Seconds(), 'f', -1, 64), "once": false, "x": 130, "y": y, "wires": [][]string{{id("read", i)}}},
			node{"id": id("read", i), "type": "modbus-flex-getter", "z": tab, "server": client, "showErrors": true, "x": 370, "y": y, "wires": [][]string{{id("decode", i)}, {}}},
			node{"id": id("decode", i), "type": "function", "z": tab, "name": "解码 " + label, "func": script, "outputs": 1, "x": 630, "y": y, "wires": [][]string{{id("debug", i)}}},
			node{"id": id("debug", i), "type": "debug", "z": tab, "active": true, "tosidebar": true, "complete": "payload", "targetType": "msg", "x": 860, "y": y, "wires": [][]string{}},
		)
	}
	data, _ := json.MarshalIndent(nodes, "", "  ")
	return data
}

// GenerateExplicit enforces the same user choices as the desktop form before
// Generate applies its legacy defaults. CSV does not require a connection.
func GenerateExplicit(pts []points.Point, target TargetPlatform, c ExportProfile) Result {
	if target != ViSCADA {
		r := Result{}
		if c.Mode != "tcp" && c.Mode != "rtu" {
			r.issue("ERROR", "请明确选择 TCP 或 RTU 并核对目标地址。")
		}
		if c.SlaveID < 1 || c.SlaveID > 247 {
			r.issue("ERROR", "站号应为 1–247")
		}
		if c.Mode == "rtu" && (c.BaudRate <= 0 || c.FrameFormat == "") {
			r.issue("ERROR", "请填写波特率和帧格式")
		}
		if r.Blocked() {
			r.Issues = append(r.Issues, Preflight(pts, target)...)
			return r
		}
	}
	return Generate(pts, target, c)
}
