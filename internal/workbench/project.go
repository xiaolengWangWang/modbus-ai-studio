// Package workbench handles offline files. Import and comparison never open a device.
package workbench

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"modbus-ai-studio/internal/diag"
	"modbus-ai-studio/internal/modbus"
)

const (
	Format = "modbus-studio/project-1"
	MaxSnapshot = 16 << 20
	MaxProject = 96 << 20
)

// Snapshot is compatible with CLI get -snapshot v1.
type Snapshot struct {
	Version int
	Source  string
	At      time.Time
	Samples []diag.ChecklistSample
	Slave   byte
	Events  []diag.LinkEvent
}

func Capture(source string, samples []diag.ChecklistSample) Snapshot {
	s := Snapshot{Version: 1, Source: source, At: time.Now().UTC(), Samples: samples}
	if len(samples) > 0 {
		s.Slave = samples[0].Point.Key.SlaveID
		for _, row := range samples {
			if row.Point.Key.SlaveID != s.Slave {
				s.Slave = 0
				break
			}
		}
	}
	return s
}

func Read(r io.Reader, limit int64) (string, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(b)) > limit || !utf8.Valid(b) {
		return "", errors.New("文件过大或不是有效的 UTF-8")
	}
	return string(b), nil
}

var areas = map[string]modbus.Area{
	"holding": modbus.AreaHoldingRegisters, "4x": modbus.AreaHoldingRegisters,
	"input": modbus.AreaInputRegisters, "3x": modbus.AreaInputRegisters,
	"coil": modbus.AreaCoils, "0x": modbus.AreaCoils,
	"discrete": modbus.AreaDiscreteInputs, "1x": modbus.AreaDiscreteInputs,
}

func Parse(text string) (diag.PointSnapshot, error) {
	// Keep zero distinct from a missing address. TCP snapshots may contain
	// unit 0 and offset 0. Skip unused checklist and traffic data here.
	var s struct {
		Version int
		Source  string
		At      time.Time
		Samples []struct {
			Point struct {
				diag.SnapshotItem
				Key struct {
					SlaveID *uint8
					Area    string
					Offset  *uint16
					Name    string
				}
			}
		}
	}
	var out diag.PointSnapshot
	if len(text) > MaxSnapshot || !utf8.ValidString(text) ||
		json.Unmarshal([]byte(strings.TrimPrefix(text, "\uFEFF")), &s) != nil ||
		s.Version != 1 || strings.TrimSpace(s.Source) == "" || s.At.IsZero() ||
		len(s.Samples) == 0 || len(s.Samples) > 10000 {
		return out, errors.New("需要有效的 v1 快照，最多 10000 点、16 MiB")
	}
	out.Source, out.CreatedAt = s.Source, s.At
	out.Items = make(map[diag.PointKey]diag.SnapshotItem, len(s.Samples))
	for i, sample := range s.Samples {
		item, raw := sample.Point.SnapshotItem, sample.Point.Key
		area, ok := areas[strings.ToLower(strings.TrimSpace(raw.Area))]
		if !ok || raw.SlaveID == nil || raw.Offset == nil || len(item.RawRegs) > 125 {
			return diag.PointSnapshot{}, fmt.Errorf("快照第 %d 行地址或数据无效", i+1)
		}
		item.Key = diag.PointKey{SlaveID: *raw.SlaveID, Area: area.Prefix(), Offset: *raw.Offset, Name: strings.TrimSpace(raw.Name)}
		k := &item.Key
		ref := modbus.Reference(area, k.Offset)
		if k.Name == ref {
			k.Name = ""
		} else {
			k.Name = strings.TrimSpace(strings.TrimPrefix(k.Name, ref+" "))
		}
		if _, dup := out.Items[*k]; dup {
			return diag.PointSnapshot{}, fmt.Errorf("重复点位 %d / %s %s，请分别保存窗口", k.SlaveID, ref, k.Name)
		}
		out.Items[*k] = item
	}
	return out, nil
}

type Device struct {
	Gateway  string `json:"gateway"`
	Slave    int    `json:"slave"`
	Alias    string `json:"alias"`
	Model    string `json:"model"`
	Note     string `json:"note"`
	Evidence string `json:"evidence"`
}

type Project struct {
	Format string `json:"format"`
	Name string `json:"name"`
	Left string `json:"left"`
	Right string `json:"right"`
	LeftSHA string `json:"leftSHA256"`
	RightSHA string `json:"rightSHA256"`
	Devices []Device `json:"devices"`
}

func digest(text string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
}

func (p Project) Validate() error {
	if p.Format != Format || strings.TrimSpace(p.Name) == "" || len(p.Devices) > 4096 {
		return errors.New("项目格式、名称或设备数量无效")
	}
	if digest(p.Left) != p.LeftSHA || digest(p.Right) != p.RightSHA {
		return errors.New("项目快照 SHA-256 不匹配")
	}
	for _, raw := range []string{p.Left, p.Right} {
		if raw != "" {
			if _, err := Parse(raw); err != nil {
				return err
			}
		}
	}
	type key struct {
		gateway string
		slave int
	}
	seen := make(map[key]bool)
	for _, d := range p.Devices {
		k := key{strings.TrimSpace(d.Gateway), d.Slave}
		if k.gateway == "" || k.gateway != d.Gateway || d.Slave < 1 || d.Slave > 255 || seen[k] {
			return errors.New("设备档案的网关或站号无效、重复")
		}
		seen[k] = true
	}
	return nil
}

func (p Project) Encode() ([]byte, error) {
	if len(p.Left) > MaxSnapshot || len(p.Right) > MaxSnapshot {
		return nil, errors.New("快照超过 16 MiB")
	}
	approx := len(p.Name) + len(p.Left) + len(p.Right)
	for _, d := range p.Devices {
		approx += len(d.Gateway) + len(d.Alias) + len(d.Model) + len(d.Note) + len(d.Evidence) + 128
		if approx > MaxProject {
			return nil, errors.New("项目超过 96 MiB")
		}
	}
	p.Format, p.LeftSHA, p.RightSHA = Format, digest(p.Left), digest(p.Right)
	if p.Devices == nil {
		p.Devices = []Device{}
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxProject {
		return nil, errors.New("项目超过 96 MiB")
	}
	return b, nil
}

func Open(text string) (Project, error) {
	var p Project
	if len(text) > MaxProject || !utf8.ValidString(text) || json.Unmarshal([]byte(strings.TrimPrefix(text, "\uFEFF")), &p) != nil {
		return Project{}, errors.New("项目过大或 JSON 无效")
	}
	if err := p.Validate(); err != nil {
		return Project{}, err
	}
	return p, nil
}

func (p Project) Compare(all bool) ([]diag.SnapshotDiffRow, error) {
	a, err := Parse(p.Left)
	if err != nil {
		return nil, fmt.Errorf("基准：%w", err)
	}
	b, err := Parse(p.Right)
	if err != nil {
		return nil, fmt.Errorf("对比：%w", err)
	}
	return diag.DiffSnapshots(a, b, diag.DiffOptions{OnlyChanged: !all}), nil
}

// Upsert keeps an operator's metadata when importing a new observation.
func (p *Project) Upsert(d Device, observation bool) error {
	d.Gateway = strings.TrimSpace(d.Gateway)
	if d.Gateway == "" || d.Slave < 1 || d.Slave > 255 {
		return errors.New("请填写网关名和 1–255 的站号")
	}
	for i, old := range p.Devices {
		if old.Gateway == d.Gateway && old.Slave == d.Slave {
			if observation {
				p.Devices[i].Evidence = d.Evidence
			} else {
				d.Evidence = old.Evidence
				p.Devices[i] = d
			}
			return nil
		}
	}
	if len(p.Devices) >= 4096 {
		return errors.New("项目最多保存 4096 台设备")
	}
	p.Devices = append(p.Devices, d)
	return nil
}

func (p *Project) Sort() {
	slices.SortFunc(p.Devices, func(a, b Device) int {
		return cmp.Or(cmp.Compare(a.Gateway, b.Gateway), cmp.Compare(a.Slave, b.Slave))
	})
}

// ImportScan accepts finished CLI and Web search results. No response or
// inconclusive entries aren't evidence of a slave and cannot erase saved data.
func (p *Project) ImportScan(gateway, raw string) error {
	var scan struct {
		Running, Stopped bool
		OK *bool
		Error string
		Found []struct {
			Slave int
			Note, Probe string
		}
	}
	if len(raw) > MaxSnapshot || json.Unmarshal([]byte(strings.TrimPrefix(raw, "\uFEFF")), &scan) != nil ||
		scan.Running || scan.Stopped || (scan.OK != nil && !*scan.OK) || scan.Error != "" || len(scan.Found) == 0 || len(scan.Found) > 255 {
		return errors.New("请导入已完成且有应答的站号搜索 JSON")
	}
	next := Project{Devices: slices.Clone(p.Devices)}
	for _, hit := range scan.Found {
		evidence := strings.TrimSpace(hit.Probe + " " + hit.Note)
		if evidence == "" {
			return errors.New("搜索结果缺少应答说明")
		}
		if err := next.Upsert(Device{Gateway: gateway, Slave: hit.Slave, Evidence: evidence}, true); err != nil {
			return err
		}
	}
	next.Sort()
	p.Devices = next.Devices
	return nil
}
