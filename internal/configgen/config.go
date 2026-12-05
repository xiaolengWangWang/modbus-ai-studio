// Package configgen builds read-only configuration drafts from validated
// Modbus TCP read definitions. It never connects to a device or deploys a flow.
package configgen

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/points"
)

type ReadSpec struct {
	Target string
	Slave byte
	Function modbus.FunctionCode
	Start uint16
	Quantity int
	Interval, Timeout time.Duration
	Points []points.Point
}

func (s ReadSpec) endpoint() (string,int,error) {
	host,port,err:=net.SplitHostPort(s.Target)
	if err!=nil || host=="" || strings.ContainsAny(host," /@?#\\\r\n\t") {
		return "",0,errors.New("请输入有效的 TCP 主机及端口")
	}
	n,err:=strconv.Atoi(port)
	if err!=nil || n<1 || n>65535 { return "",0,errors.New("端口应为 1–65535") }
	return host,n,nil
}

func (s ReadSpec) validate() error {
	if _,_,err:=s.endpoint();err!=nil { return err }
	if s.Slave<1 || s.Slave>247 || !s.Function.IsRead() { return errors.New("只支持站号 1–247、FC01–04 的只读配置") }
	limit:=modbus.MaxReadRegisters
	if s.Function==modbus.FuncReadCoils || s.Function==modbus.FuncReadDiscreteInputs { limit=modbus.MaxReadBits }
	if s.Quantity<1 || s.Quantity>limit || int(s.Start)+s.Quantity>65536 { return errors.New("读取地址或数量超出协议范围") }
	if s.Interval<20*time.Millisecond || s.Interval>time.Hour || s.Timeout<50*time.Millisecond || s.Timeout>time.Minute { return errors.New("读取周期或超时参数超出范围") }
	return nil
}

func (s ReadSpec) validatedPoints() ([]points.Point,error) {
	if err:=s.validate();err!=nil { return nil,err }
	if len(s.Points)==0 || len(s.Points)>modbus.MaxReadBits { return nil,errors.New("没有可导出的点位或点位数量过多") }
	ps:=slices.Clone(s.Points)
	seen:=map[points.Key]bool{}
	for i:=range ps {
		p:=&ps[i]
		if err:=p.Normalize();err!=nil { return nil,fmt.Errorf("%s: %w",p.Ref(),err) }
		if p.Area!=modbus.AreaOf(s.Function) || p.Regs()<1 || int(p.Offset)<int(s.Start) || int(p.Offset)+p.Regs()>int(s.Start)+s.Quantity || seen[p.Key()] {
			return nil,fmt.Errorf("%s 超出读取范围或重复",p.Ref())
		}
		if math.IsNaN(p.Scale)||math.IsInf(p.Scale,0) { return nil,fmt.Errorf("%s 倍率无效",p.Ref()) }
		seen[p.Key()]=true
	}
	return ps,nil
}

// Stable field names are protocol addresses rather than potentially duplicate
// or user-provided names; display names can be looked up in the original point table.
func fieldName(p points.Point) string {
	return fmt.Sprintf("p%d_%d%s",p.Area.ReadFunction(),p.Offset,func()string{if p.Bit!=nil{return fmt.Sprintf("_b%d",*p.Bit)};return ""}())
}

func quote(s string) string { b,_:=json.Marshal(s);return string(b) }

// Telegraf uses the v1.33 register schema. Unverified conversions fail closed.
func Telegraf(s ReadSpec) ([]byte,error) {
	ps,err:=s.validatedPoints()
	if err!=nil { return nil,err }
	area:=modbus.AreaOf(s.Function)
	key:=map[modbus.Area]string{modbus.AreaCoils:"coils",modbus.AreaDiscreteInputs:"discrete_inputs",modbus.AreaHoldingRegisters:"holding_registers",modbus.AreaInputRegisters:"input_registers"}[area]
	var b strings.Builder
	fmt.Fprintf(&b,"# Modbus AI Studio v2.7.0; Telegraf v1.33 register schema\n# Read only; protocol offsets are 0-based. Review before deployment.\n[[inputs.modbus]]\n  name = \"modbus_device\"\n  controller = %s\n  transmission_mode = \"TCP\"\n  slave_id = %d\n  interval = %s\n  timeout = %s\n  configuration_type = \"register\"\n  %s = [\n",quote("tcp://"+s.Target),s.Slave,quote(s.Interval.String()),quote(s.Timeout.String()),key)
	for _,p:=range ps {
		name:=fieldName(p)
		if area==modbus.AreaCoils||area==modbus.AreaDiscreteInputs {
			if p.Scale!=1 { return nil,fmt.Errorf("%s 位区倍率不受支持",p.Ref()) }
			typ:="UINT16";if p.Type==modbus.TypeBool {typ="BOOL"} else if p.Type!=modbus.TypeUint16 {return nil,fmt.Errorf("%s 位区类型不受支持",p.Ref())}
			fmt.Fprintf(&b,"    { name = %s, data_type = %s, address = [%d] },\n",quote(name),quote(typ),p.Offset)
			continue
		}
		typ,order:=string(p.Type),string(p.Order)
		switch p.Type {
		case modbus.TypeUint16,modbus.TypeInt16,modbus.TypeUint32,modbus.TypeInt32:
		case modbus.TypeFloat32: typ="FLOAT32-IEEE"
		case modbus.TypeBool:
			if p.Bit==nil { return nil,fmt.Errorf("%s 整寄存器 BOOL 无法无损映射，请明确位号",p.Ref()) }
			typ="BIT"
		default:
			return nil,fmt.Errorf("%s 类型 %s 尚未验证 Telegraf v1.33 兼容性",p.Ref(),p.Type)
		}
		var addresses []string
		for i:=0;i<p.Regs();i++ { addresses=append(addresses,strconv.Itoa(int(p.Offset)+i)) }
		fmt.Fprintf(&b,"    { name = %s, byte_order = %s, data_type = %s",quote(name),quote(order),quote(typ))
		if p.Bit!=nil { fmt.Fprintf(&b,", bit = %d",*p.Bit) } else if p.Scale!=1 { fmt.Fprintf(&b,", scale = %s",floatLiteral(p.Scale)) }
		fmt.Fprintf(&b,", address = [%s] },\n",strings.Join(addresses,", "))
	}
	b.WriteString("  ]\n")
	return []byte(b.String()),nil
}

func floatLiteral(n float64) string {
	s:=strconv.FormatFloat(n,'g',-1,64)
	if !strings.ContainsAny(s,".eE") {s+=".0"}
	return s
}

// NodeRED exports a disabled tab with a single native TCP read node and raw
// array debug output. No writes, credentials, automatic enable, or deploy.
func NodeRED(s ReadSpec) ([]byte,error) {
	if err:=s.validate();err!=nil {return nil,err}
	host,port,_:=s.endpoint()
	tab,client,read,debug:=rand.Text(),rand.Text(),rand.Text(),rand.Text()
	dt:=map[modbus.FunctionCode]string{modbus.FuncReadCoils:"Coil",modbus.FuncReadDiscreteInputs:"Input",modbus.FuncReadHoldingRegisters:"HoldingRegister",modbus.FuncReadInputRegisters:"InputRegister"}[s.Function]
	nodes:=[]map[string]any{
		{"id":tab,"type":"tab","label":"Modbus AI Studio v2.7.0 · 只读采集","disabled":true,"info":"需要 node-red-contrib-modbus v5。默认禁用；检查设备、站号、地址、周期和单连接限制后手动启用。仅输出原始寄存器或位数组，不包含工程值转换。"},
		{"id":client,"type":"modbus-client","z":tab,"name":"Modbus TCP","clienttype":"tcp","bufferCommands":true,"tcpHost":host,"tcpPort":port,"tcpType":"DEFAULT","serialPort":"/dev/ttyUSB0","serialType":"RTU-BUFFERD","serialBaudrate":9600,"serialDatabits":8,"serialStopbits":1,"serialParity":"none","serialConnectionDelay":100,"serialAsciiResponseStartDelimiter":"0x3A","unit_id":s.Slave,"commandDelay":1,"clientTimeout":s.Timeout.Milliseconds(),"reconnectOnTimeout":true,"reconnectTimeout":2000,"parallelUnitIdsAllowed":false,"showErrors":true,"showWarnings":true},
		{"id":read,"type":"modbus-read","z":tab,"name":"FC"+strconv.Itoa(int(s.Function))+" 只读采集","topic":"modbus/read","unitid":strconv.Itoa(int(s.Slave)),"dataType":dt,"adr":strconv.Itoa(int(s.Start)),"quantity":strconv.Itoa(s.Quantity),"rate":strconv.FormatInt(s.Interval.Milliseconds(),10),"rateUnit":"ms","delayOnStart":false,"startDelayTime":"","server":client,"showStatusActivities":true,"showErrors":true,"showWarnings":true,"useIOFile":false,"ioFile":"","useIOForPayload":false,"emptyMsgOnFail":false,"x":180,"y":100,"wires":[][]string{{debug},{}}},
		{"id":debug,"type":"debug","z":tab,"name":"原始数据","active":true,"tosidebar":true,"console":false,"tostatus":false,"complete":"payload","targetType":"msg","x":420,"y":100,"wires":[][]string{}},
	}
	return json.MarshalIndent(nodes,"","  ")
}
