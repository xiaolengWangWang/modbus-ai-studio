package recorder

import (
 "bufio"
 "context"
 "time"
 "database/sql"
 "errors"
 "fmt"
 "os"
 "path/filepath"
)

const networkIndexSchema=`
CREATE TABLE IF NOT EXISTS network_files(
 name TEXT PRIMARY KEY, sha256 TEXT NOT NULL,size_bytes INTEGER NOT NULL,packet_count INTEGER NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('INDEXED','QUARANTINED'))
) STRICT;
CREATE TABLE IF NOT EXISTS network_packets(
 capture_uid TEXT PRIMARY KEY,name TEXT NOT NULL REFERENCES network_files(name),
 seq INTEGER NOT NULL,session_id INTEGER NOT NULL,connection_id TEXT NOT NULL,
 direction TEXT NOT NULL,block_offset INTEGER NOT NULL,payload_offset INTEGER NOT NULL,
 block_len INTEGER NOT NULL,captured_len INTEGER NOT NULL,original_len INTEGER NOT NULL,
 interface_id INTEGER NOT NULL,link_type INTEGER NOT NULL,timestamp_ns INTEGER NOT NULL,sha256 TEXT NOT NULL,
 UNIQUE(name,seq)
) STRICT;
`

// A group keeps its existing record/byte bounds. At most two segment
// preparations run concurrently, so independent file syncs can overlap without
// increasing ingress capacity, sharing a file writer, or weakening durability.
const networkPrepareWorkers = 2
const networkIndexChunk = 64 // 15 columns * 64 = 960 SQL parameters

type preparedNetworkSegment struct {
	name string
	hash string
	size int64
	rows []PCAPNGIndex
	items []item
	err error
}

// writeNetwork persists only genuine NETWORK observations in a separate
// PCAPNG file. Capture UID and association metadata are in the index, not
// standard EPBs. A file orphan therefore cannot recreate those identities.
func (s *evrStore) writeNetwork(ctx context.Context, items []item) error {
	var batch []item
	for _, it := range items {
		if it.capture != nil && it.capture.record.Layer == "NETWORK" && it.evidenceUID != (EvidenceUID{}) {
			batch = append(batch, it)
		}
	}
	if len(batch) == 0 {
		return nil
	}
	if len(batch) > networkGroupLimit {
		return fmt.Errorf("NETWORK group exceeds %d", networkGroupLimit)
	}
	started := time.Now()
	defer func() { s.transactionNS.Add(time.Since(started).Nanoseconds()) }()
	return s.locked(ctx, func(c *sql.Conn) error {
		if err := requireEvidenceOpen(ctx, c); err != nil {
			return err
		}
		// Hold the existing cross-process transaction lock through file
		// preparation, directory sync and indexing. Recovery cannot see a
		// segment while it is still being written. Workers never use SQL.
		for offset := 0; offset < len(batch); {
			var prepared [networkPrepareWorkers]preparedNetworkSegment
			var done [networkPrepareWorkers]chan struct{}
			n := 0
			for n < networkPrepareWorkers && offset < len(batch) {
				end := min(offset+evrSegmentLimit, len(batch))
				part := batch[offset:end]
				slot := n
				done[slot] = make(chan struct{})
				go func() {
					defer close(done[slot])
					prepared[slot] = s.prepareNetworkSegment(ctx, part)
				}()
				offset = end
				n++
			}
			// Always join all workers, even on failure, before releasing
			// the transaction lock or returning to compatibility accounting.
			var prepareErr error
			for i := 0; i < n; i++ {
				<-done[i]
				prepareErr = errors.Join(prepareErr, prepared[i].err)
			}
			if prepareErr != nil {
				return errors.Join(prepareErr, syncEvidenceDir(s.dir))
			}
			for i := 0; i < n; i++ {
				if err := s.indexNetworkSegment(ctx, c, prepared[i]); err != nil {
					return errors.Join(err, syncEvidenceDir(s.dir))
				}
			}
		}
		// Every file is fully synced before the directory and encompassing
		// FULL index commit. On failure the transaction rolls back; original
		// PCAPNG files remain available to orphan/integrity recovery.
		return syncEvidenceDir(s.dir)
	})
}

func (s *evrStore) prepareNetworkSegment(ctx context.Context, batch []item) (out preparedNetworkSegment) {
	out.items = batch
	out.err = func() error {
		started := time.Now()
		if err := ctx.Err(); err != nil {
			return err
		}
		out.name = newEvidenceUID().String() + ".pcapng"
		path := filepath.Join(s.dir, out.name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
		writer := bufio.NewWriterSize(f, 128<<10)
		w := pcapngWriter{w: writer}
		if err := w.start(); err != nil {
			return err
		}
		for _, it := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := w.record(it.capture.record); err != nil {
				return err
			}
		}
		if err := writer.Flush(); err != nil {
			return err
		}
		if err := errors.Join(f.Sync(), f.Close()); err != nil {
			return err
		}
		s.writeNS.Add(time.Since(started).Nanoseconds())
		scanStart := time.Now()
		defer func() { s.scanNS.Add(time.Since(scanStart).Nanoseconds()) }()
		out.rows = make([]PCAPNGIndex, 0, len(batch))
		result, err := ScanPCAPNG(ctx, path, func(p PCAPNGIndex) error {
			if len(out.rows) >= len(batch) {
				return errors.New("network index count exceeds batch")
			}
			out.rows = append(out.rows, p)
			return nil
		})
		if err != nil {
			return err
		}
		if result.Packets != int64(len(batch)) || len(out.rows) != len(batch) {
			return errors.New("network index count mismatch")
		}
		out.hash, out.size, err = archiveDigest(ctx, path, evrMaxFile)
		return err
	}()
	return out
}

func (s *evrStore) indexNetworkSegment(ctx context.Context, c *sql.Conn, segment preparedNetworkSegment) error {
	indexStart := time.Now()
	defer func() { s.indexNS.Add(time.Since(indexStart).Nanoseconds()) }()
	if segment.err != nil || len(segment.rows) == 0 || len(segment.rows) != len(segment.items) {
		return errors.New("invalid prepared network segment")
	}
	if _, err := c.ExecContext(ctx, "INSERT INTO network_files VALUES(?,?,?,?,'INDEXED')", segment.name, segment.hash, segment.size, len(segment.rows)); err != nil {
		return err
	}
	const prefix = "INSERT INTO network_packets VALUES "
	const values = "(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)"
	full, err := c.PrepareContext(ctx, prefix+multiValues(values, networkIndexChunk))
	if err != nil {
		return err
	}
	defer full.Close()
	args := make([]any, 0, networkIndexChunk*15)
	for offset := 0; offset < len(segment.rows); offset += networkIndexChunk {
		end := min(offset+networkIndexChunk, len(segment.rows))
		args = args[:0]
		for i := offset; i < end; i++ {
			p, it := segment.rows[i], segment.items[i]
			args = append(args, it.evidenceUID.String(), segment.name, p.Seq, it.session, it.capture.connection, it.capture.record.Direction, p.BlockOffset, p.PayloadOffset, p.BlockLen, p.CapturedLen, p.OriginalLen, p.InterfaceID, p.LinkType, p.TimestampNS, p.SHA256)
		}
		if end-offset == networkIndexChunk {
			_, err = full.ExecContext(ctx, args...)
		} else {
			_, err = c.ExecContext(ctx, prefix+multiValues(values, end-offset), args...)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Network orphans are reported, not assigned invented capture UIDs.
func(s *evrStore)checkNetwork(ctx context.Context,c *sql.Conn)error{
 rows,err:=c.QueryContext(ctx,"SELECT name,sha256,size_bytes,packet_count FROM network_files WHERE status='INDEXED'");if err!=nil{return err}
 type entry struct{name,hash string;size,count int64}
 var entries []entry
 for rows.Next(){var e entry;if err:=rows.Scan(&e.name,&e.hash,&e.size,&e.count);err!=nil{rows.Close();return err};entries=append(entries,e)}
 err=rows.Err();rows.Close();if err!=nil{return err}
 known:=map[string]bool{}
 for _,e:=range entries{
  known[e.name]=true
  if filepath.Base(e.name)!=e.name||!bundleNetworkName("evidence/"+e.name){return errors.New("invalid network segment name")}
  path:=filepath.Join(s.dir,e.name)
  info,statErr:=os.Lstat(path)
  if statErr!=nil&&!os.IsNotExist(statErr){return statErr}
  valid:=statErr==nil&&info.Mode().IsRegular()
  if valid{
   hash,size,err:=archiveDigest(ctx,path,evrMaxFile)
   result,scanErr:=ScanPCAPNG(ctx,path,func(p PCAPNGIndex)error{
    var n int
    err:=c.QueryRowContext(ctx,"SELECT count(*) FROM network_packets WHERE name=? AND seq=? AND block_offset=? AND payload_offset=? AND block_len=? AND captured_len=? AND original_len=? AND interface_id=? AND link_type=? AND timestamp_ns=? AND sha256=?",e.name,p.Seq,p.BlockOffset,p.PayloadOffset,p.BlockLen,p.CapturedLen,p.OriginalLen,p.InterfaceID,p.LinkType,p.TimestampNS,p.SHA256).Scan(&n)
    if err!=nil{return err};if n!=1{return errors.New("network packet index mismatch")};return nil
   })
   if ctx.Err()!=nil{return ctx.Err()}
   var count int64
   if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM network_packets WHERE name=?",e.name).Scan(&count);err!=nil{return err}
   valid=err==nil&&scanErr==nil&&hash==e.hash&&size==e.size&&result.Packets==e.count&&count==e.count
  }
  if !valid{
   if _,err:=c.ExecContext(ctx,"UPDATE network_files SET status='QUARANTINED' WHERE name=?",e.name);err!=nil{return err}
   if err:=s.issue(ctx,c,e.name,"NETWORK_INDEX_FILE_MISMATCH",0);err!=nil{return err}
  }
 }
 files,err:=os.ReadDir(s.dir);if err!=nil{return err}
 for _,f:=range files{
  if filepath.Ext(f.Name())!=".pcapng"||known[f.Name()]{continue}
  var n int
  if err:=c.QueryRowContext(ctx,"SELECT count(*) FROM evr_integrity_issues WHERE name=? AND reason IN ('NETWORK_ORPHAN','NETWORK_INDEX_FILE_MISMATCH')",f.Name()).Scan(&n);err!=nil{return err}
  if n==0{if err:=s.issue(ctx,c,f.Name(),"NETWORK_ORPHAN",0);err!=nil{return fmt.Errorf("network orphan: %w",err)}}
 }
 return nil
}
func bundleNetworkName(name string)bool{
 if filepath.Ext(name)!=".pcapng"{return false}
 return bundleNameValid(name[:len(name)-7]+".mbraw")
}
