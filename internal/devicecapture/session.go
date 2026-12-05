// Package devicecapture binds wire capture and decoded Modbus packets to the
// same database session and physical connection generation.
package devicecapture

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"
	"time"

	"modbus-ai-studio/internal/modbus"
	"modbus-ai-studio/internal/recorder"
	"modbus-ai-studio/internal/transport"
)

// Session.ID is supplied by the owner of a long-lived workspace session.
// With ID zero, each dial opens its own session and ends it at socket close.
type Session struct {
	Recorder *recorder.Recorder
	ID       int64
	Mode     modbus.Mode
	Window   int
	Notify   func(string)
}

type recording struct {
	Session
	connection string
	owned      bool
	finished   sync.Once
	reported   sync.Once
}

func (s Session) start(target string) (*recording, error) {
	own := s.ID == 0
	if own {
		id, err := s.Recorder.StartSession(s.Mode, target, s.Window)
		if err != nil {
			return nil, fmt.Errorf("创建抓包会话：%w", err)
		}
		s.ID = id
	}
	return &recording{Session: s, connection: rand.Text(), owned: own}, nil
}

func (r *recording) sink(p transport.CaptureRecord) {
	err := r.Recorder.Capture(r.ID, r.connection, p)
	if p.Layer == "STATUS" && r.Notify != nil {
		r.Notify(p.Detail)
	}
	if p.Layer == "STATUS" && err == nil {
		err = r.Recorder.Log(r.ID, recorder.Event{Time: p.Time, Kind: "CAPTURE", Detail: r.connection + " · " + p.Detail})
	}
	if err != nil {
		r.reported.Do(func() { log.Printf("设备抓包会话 %d 写入失败：%v", r.ID, err) })
	}
}

func (r *recording) finish() (err error) {
	if r.owned {
		r.finished.Do(func() { err = r.Recorder.EndSession(r.ID) })
	}
	return
}
func (r *recording) CaptureConnectionID() string  { return r.connection }
func (r *recording) RecordPacket(p modbus.Packet) {
	if err := r.Recorder.Record(r.ID, p); err != nil {
		r.reported.Do(func() { log.Printf("设备报文会话 %d 入队失败：%v", r.ID, err) })
	}
}
func (r *recording) RecordControlResult(conn, group, result, detail string) {
	if err := r.Recorder.RecordControlResult(r.ID, conn, group, result, detail); err != nil {
		r.reported.Do(func() { log.Printf("设备控制记录会话 %d 入队失败：%v", r.ID, err) })
	}
}

type recordedTCP struct {
	net.Conn
	*recording
}

func (c *recordedTCP) Close() error { return errors.Join(c.Conn.Close(), c.finish()) }

type recordedSerial struct {
	modbus.Transport
	*recording
}

func (c *recordedSerial) Close() error { return errors.Join(c.Transport.Close(), c.finish()) }

func (s Session) DialTCP(ctx context.Context, target string, timeout time.Duration) (net.Conn, error) {
	if s.Recorder == nil {
		return transport.DialTCP(ctx, target, timeout)
	}
	r, err := s.start(target)
	if err != nil {
		return nil, err
	}
	c, err := transport.DialCapturedTCP(ctx, target, timeout, r.sink)
	if err != nil {
		return nil, errors.Join(err, r.finish())
	}
	return &recordedTCP{c, r}, nil
}
func (s Session) OpenSerial(cfg transport.SerialConfig) (modbus.Transport, error) {
	if s.Recorder == nil {
		p, err := transport.OpenSerial(cfg)
		if err != nil {
			return nil, err
		}
		return p, nil
	}
	r, err := s.start(fmt.Sprintf("%s %d %d%s%d", cfg.Port, cfg.BaudRate, cfg.DataBits, cfg.Parity, cfg.StopBits))
	if err != nil {
		return nil, err
	}
	p, err := transport.OpenSerial(cfg)
	if err != nil {
		return nil, errors.Join(err, r.finish())
	}
	return &recordedSerial{transport.CaptureSerial(p, r.sink), r}, nil
}
