// modbus-cli 是命令行 Modbus 主站：读写寄存器和线圈、识别协议、搜索站号、发自定义请求。
// 加 -json 时每条命令在标准输出打印一个 JSON 对象，方便脚本和 AI 调用；modbus-cli manual 打印完整说明。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strconv"
	"modbus-ai-studio/internal/devicecapture"
	"modbus-ai-studio/internal/recorder"
	"os"
	"strings"
	"time"

	"modbus-ai-studio/internal/diagnose"
	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/transport"
)

// version 在打包时用 -ldflags "-X main.version=…" 覆盖。
var version = "dev"

var (
	captureFile = flag.String("db", "", "报文数据库文件（默认使用本机 ModbusAIStudio 数据目录）")
	target      = flag.String("target", "", "TCP 地址，例如 192.168.1.100:502")
	port        = flag.String("port", "", "串口，例如 COM3、/dev/ttyUSB0、/dev/cu.usbserial-xxx")
	baud        = flag.Int("baud", 9600, "波特率")
	parity      = flag.String("parity", "N", "校验位：N、E、O")
	stop        = flag.Int("stop", 1, "停止位：1 或 2")
	modeArg     = flag.String("mode", "", "协议：tcp、rtu-over-tcp、ascii-over-tcp、rtu、ascii（默认 TCP 地址用 tcp，串口用 rtu）")
	dataBit     = flag.Int("databits", 8, "数据位：8，Modbus ASCII 常用 7")
	slave       = flag.Uint("slave", 1, "Slave ID（站号）")
	timeout     = flag.Duration("timeout", time.Second, "响应超时，例如 500ms、3s；scan 没指定时每个站号等 200ms")
	fcArg       = flag.Int("fc", 0, "功能码。read：1 线圈、2 离散输入、3 保持寄存器、4 输入寄存器；\nwrite：5 单个线圈、6 单个寄存器、16 多个寄存器。不填时按地址写法判断（40001 → 3，30001 → 4，10001 → 2）")
	typ         = flag.String("type", "uint16", "寄存器的数据类型：int16、uint16、int32、uint32、float32、int64、uint64、float64")
	order       = flag.String("order", "", "字节序：AB、BA、ABCD、CDAB、BADC、DCBA，64 位还可写 ABCDEFGH、GHEFCDAB、BADCFEHG、HGFEDCBA\n（默认标准大端；64 位写 32 位的名字时按同样规则换算，CDAB 即 GHEFCDAB）")
	scale       = flag.Float64("scale", 1, "工程值 = 原始值 × scale")
	pointsFile  = flag.String("points", "", "点表文件（CSV 或 xlsx，本程序的点表或平台导出的设备属性表），points、get、set、export 命令用")
	reportFile  = flag.String("report", "", "checklist 报告（.md/.html/.csv）或 probe 报告（.md，另存 JSONL 和 CSV）")
	reportNote  = flag.String("report-note", "", "写进检测报告的实际设备备注（例如经过 DTU 转发时设备真正的地址），只是备注，不用于连接")
	jsonOut     = flag.Bool("json", false, "结果按 JSON 打印到标准输出（一个对象，ok 表示是否成功），方便脚本和 AI 解析")
	trace       = flag.Bool("trace", false, "把收发报文打印到标准错误")
	echo        = flag.Bool("echo", false, "丢弃 RS485 转换器回显的发送帧")
	strictUnitID = flag.Bool("strict-unit-id", false, "严格校验 Modbus TCP 响应的 Unit ID")
)

var cliRecorder *recorder.Recorder

func cliCapture() devicecapture.Session {
	if cliRecorder == nil {
		path := *captureFile
		var err error
		if path == "" {
			path, err = recorder.DefaultPath()
		}
		if err == nil {
			cliRecorder, err = recorder.OpenProduction(path)
		}
		if err != nil {
			fail("打开报文数据库：%v", err)
		}
	}
	return devicecapture.Session{Recorder: cliRecorder, Mode: mode(), Notify: func(msg string) { fmt.Fprintln(os.Stderr, msg) }}
}

// Unwind open clients before flushing the recorder, including on error exits.
type exitCLIStatus int

func exitCLI(code int) { panic(exitCLIStatus(code)) }

func main() { os.Exit(runCLI()) }
func runCLI() (status int) {
	defer func() {
		if v := recover(); v != nil {
			code, ok := v.(exitCLIStatus)
			if !ok {
				panic(v)
			}
			status = int(code)
		}
		if cliRecorder != nil {
			if err := cliRecorder.Close(); err != nil {
				fmt.Fprintln(os.Stderr, "保存设备记录失败：", err)
				status = 1
			}
		}
	}()

	flag.Usage = func() { fmt.Fprint(os.Stderr, usage); flag.PrintDefaults() }
	flag.Parse()
	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		exitCLI(2)
	}
	ctx := context.Background()
	switch cmd, rest := args[0], args[1:]; {
	case cmd == "version" && len(rest) == 0:
		output(map[string]any{"ok": true, "version": version}, func() { fmt.Println("modbus-cli", version) })
	case cmd == "archive-snapshot" && len(rest) == 2:
		result, err := recorder.CreateSnapshotArchive(ctx, rest[0], rest[1])
		if err != nil { fail("归档失败：%v", err) }
		output(result, func() { fmt.Println("归档 SHA256：", result.SHA256) })
	case cmd == "restore-snapshot" && len(rest) == 3:
		result, err := recorder.RestoreSnapshotArchive(ctx, rest[0], rest[1], rest[2])
		if err != nil { fail("恢复失败：%v", err) }
		output(result, func() { fmt.Println("已校验并恢复：", rest[2]) })
	case cmd == "archive-evidence" && len(rest) == 3:
		result,err:=recorder.CreateEvidenceBundle(ctx,rest[0],rest[1],rest[2]);if err!=nil{fail("证据归档失败：%v",err)}
		output(result,func(){fmt.Println("证据归档 SHA256：",result.SHA256)})
	case cmd == "evidence-space" && len(rest) == 2:
		limit,err:=strconv.ParseInt(rest[1],10,64);if err!=nil{fail("无效空间预算：%v",err)}
		result,err:=recorder.PlanEvidenceSpace(ctx,rest[0],limit);if err!=nil{fail("空间预算失败：%v",err)}
		output(result,func(){fmt.Printf("已计入 %d 字节，归档预算余量是否足够：%t；外部缓存未计量\n",result.UsedBytes,result.ArchiveAllowed)})
	case cmd == "hold-evidence-archive" && len(rest) == 3:
		result,err:=recorder.HoldEvidenceArchive(ctx,rest[0],rest[1],rest[2]);if err!=nil{fail("引用登记失败：%v",err)}
		output(result,func(){fmt.Println("归档引用 UID：",result.UID)})
	case cmd == "list-evidence-holds" && len(rest) == 1:
		result,err:=recorder.ListEvidenceArchiveHolds(ctx,rest[0]);if err!=nil{fail("引用查询失败：%v",err)}
		output(result,func(){for _,h:=range result{fmt.Printf("%s %s %s\n",h.UID,h.ArchiveUID,h.Kind)}})
	case cmd == "release-evidence-hold" && len(rest) == 2:
		if err:=recorder.ReleaseEvidenceArchiveHold(ctx,rest[0],rest[1]);err!=nil{fail("引用释放失败：%v",err)}
		output(map[string]any{"ok":true},func(){fmt.Println("已释放指定引用，不删除归档")})
	case cmd == "archive-sealed" && len(rest) == 2:
		result,err:=recorder.RegisterSealedEvidenceArchive(ctx,rest[0],rest[1]);if err!=nil{fail("封存归档登记失败：%v",err)}
		output(result,func(){fmt.Printf("已恢复验证并登记 %s，SHA256：%s\n",result.RelativePath,result.SHA256)})
	case cmd == "plan-evidence-retention" && len(rest) == 1:
		result,err:=recorder.PlanEvidenceRetention(ctx,rest[0]);if err!=nil{fail("保留评估失败：%v",err)}
		output(result,func(){for _,e:=range result{fmt.Printf("%s %s %s\n",e.Archive.RelativePath,e.Decision,e.Reason)};fmt.Println("仅评估，不删除任何文件")})
	case cmd == "seal-evidence" && len(rest) == 1:
		result,err:=recorder.SealEvidenceStore(ctx,rest[0]);if err!=nil{fail("证据封存失败：%v",err)}
		output(result,func(){fmt.Printf("已封存 %d 个证据段；继续采集请使用新记录器根目录\n",result.SegmentCount)})
	case cmd == "freeze-fault-window" && len(rest) == 3:
		sid,err:=strconv.ParseInt(rest[1],10,64);if err!=nil{fail("无效会话 ID：%v",err)}
		at,err:=time.Parse(time.RFC3339Nano,rest[2]);if err!=nil{fail("无效故障时间：%v",err)}
		result,err:=recorder.FreezeFaultWindow(ctx,rest[0],sid,at);if err!=nil{fail("冻结窗口失败：%v",err)}
		output(result,func(){fmt.Printf("已固定 %d 条证据，完整性覆盖尚无法证明：%s\n",result.EvidenceCount,result.UID)})
	case cmd == "restore-evidence" && len(rest) == 3:
		result,err:=recorder.RestoreEvidenceBundle(ctx,rest[0],rest[1],rest[2]);if err!=nil{fail("联合归档恢复失败：%v",err)}
		output(result,func(){fmt.Println("已恢复至：",rest[2]+"/data")})
	case cmd == "verify-evidence-archive" && len(rest) == 2:
		result,err:=recorder.VerifyEvidenceBundle(ctx,rest[0],rest[1]);if err!=nil{fail("证据归档校验失败：%v",err)}
		output(result,func(){fmt.Printf("已校验 %d 个文件\n",len(result.Manifest.Files))})
	case cmd == "recover-evr" && len(rest) == 1:
		result,err:=recorder.RecoverEVREvidence(ctx,rest[0]);if err!=nil{fail("EVR1 恢复失败：%v",err)}
		output(result,func(){fmt.Printf("已核对 %d 段，重建 %d 段，部分 %d 段，隔离 %d 段\n",result.Indexed,result.Recovered,result.Partial,result.Quarantined)})
	case cmd == "replay-capture-gaps" && len(rest) == 2:
		result,err:=recorder.ReplayCaptureGapFile(rest[0],rest[1]);if err!=nil{fail("缺口回放失败：%v",err)}
		output(result,func(){fmt.Printf("已新增 %d 条缺口，已有 %d 条\n",result.Inserted,result.AlreadyPresent)})
	case cmd == "export-evr" && len(rest) == 2:
		result,err:=recorder.ExportEVR1(ctx,rest[0],rest[1]);if err!=nil{fail("EVR1 导出失败：%v",err)}
		output(result,func(){fmt.Printf("已验证 %d 条 EVR1 记录\n",result.Records)})
	case cmd == "verify-evr" && len(rest) == 1:
		result,err:=recorder.ScanEVR1(ctx,rest[0],nil);if err!=nil{fail("EVR1 验证失败：%v",err)}
		output(result,func(){fmt.Printf("已验证 %d 条 EVR1 记录\n",result.Records)})
	case cmd == "recover-pcapng" && len(rest) == 2:
		result,err:=recorder.RecoverPCAPNGIndex(ctx,rest[0],rest[1]);if err!=nil{fail("PCAPNG 索引恢复失败：%v",err)}
		output(result,func(){fmt.Printf("已索引 %d 个网络包，有效前缀 %d 字节，问题：%s\n",result.Packets,result.ValidEnd,result.Issue)})
	case cmd == "export-pcapng" && len(rest) == 2:
		result,err:=recorder.ExportPCAPNG(ctx,rest[0],rest[1]);if err!=nil{fail("PCAPNG 导出失败：%v",err)}
		output(result,func(){fmt.Printf("已导出 %d 个实际网络包，截断 %d 个\n",result.Packets,result.TruncatedPackets)})
	case cmd == "export-ai" && len(rest) == 2:
		if err:=recorder.ExportDiagnosticPackage(ctx,rest[0],rest[1]);err!=nil{fail("诊断包导出失败：%v",err)}
		output(map[string]any{"ok":true,"path":rest[1]},func(){fmt.Println("已本地导出默认脱敏诊断包：",rest[1])})
	case cmd == "backfill-live" && len(rest) == 1:
		n,err:=recorder.BackfillVolume(ctx,rest[0],100)
		if err!=nil{fail("回填失败：%v",err)}
		output(map[string]any{"ok":true,"inserted":n},func(){fmt.Printf("本批回填 %d 条；重复执行至 0 条（操作前备份并停止旧版写入者）。\n",n)})
	case cmd == "export-unified" && len(rest) == 2:
		if err := recorder.ExportUnifiedVolume(ctx, rest[0], rest[1]); err != nil {
			fail("导出统一数据库：%v", err)
		}
		output(map[string]any{"ok": true, "path": rest[1]}, func() { fmt.Println("已导出统一数据库：", rest[1]) })
	case cmd == "manual" && len(rest) == 0:
		fmt.Print(manual())
	case cmd == "read" && len(rest) == 2:
		runRead(ctx, rest[0], rest[1])
	case cmd == "write" && len(rest) == 2:
		runWrite(ctx, rest[0], rest[1])
	case cmd == "detect" && len(rest) == 0:
		runDetect(ctx)
	case cmd == "scan" && (len(rest) == 0 || len(rest) == 2 || len(rest) == 3):
		runScan(ctx, rest)
	case cmd == "raw" && len(rest) > 0:
		runRaw(ctx, strings.Join(rest, ""))
	case cmd == "diff" && len(rest) == 2, cmd == "project" && len(rest) <= 1:
		runProject(cmd, rest)
	case cmd == "health" && len(rest) > 0:
		runHealth(rest)
	case cmd == "checklist" && (len(rest) == 1 || len(rest) == 2):
		runChecklist(rest)
	case cmd == "export" && len(rest) == 1:
		runExport(rest[0])
	case cmd == "points" && len(rest) == 0:
		runPoints()
	case cmd == "get":
		runGet(ctx, rest)
	case cmd == "set" && len(rest) == 2:
		runSet(ctx, rest[0], rest[1])
	case cmd == "probe":
		runProbe(ctx, rest)
	case cmd == "discover":
		runDiscover(ctx, rest)
	default:
		badUsage()
	}
	return 0
}

// badUsage 报命令或参数个数写错，以退出码 2 结束。
func badUsage() {
	if *jsonOut {
		output(failure{Error: "命令或参数个数不对，运行 modbus-cli manual 查看用法"}, nil)
	} else {
		flag.Usage()
	}
	exitCLI(2)
}

// modes 是 -mode 的写法，JSON 输出里的 mode 也用它。
var modes = map[string]modbus.Mode{"tcp": modbus.ModeTCP, "rtu-over-tcp": modbus.ModeRTUOverTCP, "ascii-over-tcp": modbus.ModeASCIIOverTCP,
	"rtu": modbus.ModeRTU, "ascii": modbus.ModeASCII}

func mode() modbus.Mode {
	if m, ok := modes[*modeArg]; ok {
		return m
	}
	if *modeArg != "" {
		fail("不支持的协议 %q", *modeArg)
	}
	if *port != "" {
		return modbus.ModeRTU
	}
	return modbus.ModeTCP
}

func modeName(m modbus.Mode) string {
	for name, x := range modes {
		if x == m {
			return name
		}
	}
	return string(m)
}

func slaveID(allowZero bool) byte {
	if *slave > 255 {
		fail("Slave ID 应为 0–255")
	}
	if !allowZero && *slave == 0 {
		fail("Slave ID 应为 1–255")
	}
	return byte(*slave)
}

// connect 按选项连接。retries 是读请求超时后的重试次数，扫描从站、检测寄存器时不重试；observe 另外接收收发的报文。
func connect(ctx context.Context, retries int, observe ...func(modbus.Packet)) *modbus.Client {
	m := mode()
	opts := modbus.DefaultOptions(m)
	opts.Timeout, opts.DiscardEcho, opts.ReadRetries = *timeout, *echo, retries
	opts.StrictUnitID = *strictUnitID
	opts.Observer = observer(observe...)
	var t modbus.Transport
	var err error
	switch {
	case *port != "":
		t, err = cliCapture().OpenSerial(transport.SerialConfig{Port: *port, BaudRate: *baud, DataBits: *dataBit, Parity: *parity, StopBits: *stop})
	case *target != "":
		t, err = cliCapture().DialTCP(ctx, *target, dialTimeout())
	default:
		fail("需要 -target 或 -port")
	}
	if err != nil {
		fail("连接失败：%v", err)
	}
	return modbus.NewClient(t, opts)
}

// dialTimeout 是建 TCP 连接的超时：至少 3 秒。-timeout 是等响应的时间，scan 默认只有 200 ms，
// 拿来建连接太短，设备或网络慢一点就连不上。
func dialTimeout() time.Duration { return max(*timeout, 3*time.Second) }

// observer 把收发的报文交给 observe，加 -trace 时还打印到标准错误；都没有时返回 nil。
func observer(observe ...func(modbus.Packet)) modbus.Observer {
	if *trace {
		observe = append(observe, printPacket)
	}
	if len(observe) == 0 {
		return nil
	}
	return modbus.ObserverFunc(func(p modbus.Packet) {
		for _, f := range observe {
			f(p)
		}
	})
}

// printPacket 用和 Modbus Poll 通信报文窗口相同的格式打印到标准错误：Tx:000001-01 03 …
func printPacket(p modbus.Packet) {
	tag := "Rx"
	if p.Dir == modbus.DirTX {
		tag = "Tx"
	}
	data := hexs(p.Raw)
	if p.Mode.IsASCII() {
		data = strings.TrimSuffix(string(p.Raw), "\r\n") // ASCII 帧本身就是可读字符
	}
	line := fmt.Sprintf("%s:%06d-%s", tag, p.RequestID, data)
	if p.Raw == nil {
		line = fmt.Sprintf("%s:%06d-（无数据）", tag, p.RequestID)
	}
	if p.Status != modbus.StatusSent && p.Status != modbus.StatusSuccess {
		line += "  ← " + string(p.Status)
		if p.Err != nil {
			line += "：" + p.Err.Error()
		}
	}
	fmt.Fprintln(os.Stderr, line)
}

func hexs(b []byte) string {
	parts := make([]string, len(b))
	for i, v := range b {
		parts[i] = fmt.Sprintf("%02X", v)
	}
	return strings.Join(parts, " ")
}

// failure 是 -json 时出错的输出。
type failure struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// output 打印结果：-json 时打印 v 的 JSON，否则调用 text 打印给人看的文字。
func output(v any, text func()) {
	if !*jsonOut {
		text()
		return
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintln(os.Stderr, "modbus-cli:", err)
		exitCLI(1)
	}
}

// fail 报错并以退出码 1 结束：-json 时在标准输出打印 {"ok": false, "error": …}。
func fail(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	if *jsonOut {
		output(failure{Error: msg}, nil)
	} else {
		fmt.Fprintln(os.Stderr, "modbus-cli: "+msg)
	}
	exitCLI(1)
}

// explain 说明通信错误后报错，见 describe。
func explain(req modbus.Request, err error) { fail("%s", describe(req, err)) }

// describe 用和桌面版、Web 版同一套规则（internal/diagnose）说明通信错误：出了什么错、可能的原因、建议怎么做。
func describe(req modbus.Request, err error) string {
	r := diagnose.Analyze(diagnose.Request{Slave: req.Slave, Function: req.Function, Start: req.Address, Qty: req.Count()},
		diagnose.Context{Mode: mode(), Timeout: *timeout}, err)
	text := r.Text
	if r.Hint != "" {
		text += "。" + strings.TrimSuffix(r.Hint, "。")
	}
	if a := cliAdvice(r); a != "" {
		text += "。建议：" + a
	}
	return text
}

// cliAdvice 把一键处理换成命令行上的做法。
func cliAdvice(r diagnose.Result) string {
	switch r.Action {
	case diagnose.SetTimeout:
		return fmt.Sprintf("加 -timeout %dms 重试", r.Timeout.Milliseconds())
	case diagnose.UseFC03:
		return "改用 -fc 3 读保持寄存器"
	case diagnose.UseFC04:
		return "改用 -fc 4 读输入寄存器"
	case diagnose.HalveQty:
		return "把数量减半"
	case diagnose.ProbeRange:
		return "缩小范围逐段读，找出哪些地址读不通"
	case diagnose.ScanSlaves:
		return "运行 scan 找出在应答的站号"
	case diagnose.DetectProtocol:
		return "运行 detect 识别协议，或加 -trace 查看收发报文"
	case diagnose.ScanSerial:
		return "核对 -baud、-parity、-stop 和站号，加 -trace 查看收发报文"
	}
	return ""
}
