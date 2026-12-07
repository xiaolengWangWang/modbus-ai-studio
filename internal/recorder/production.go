package recorder

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ProductionRecordDir isolates the new recording family from prior versions.
const ProductionRecordDir = "records-v1.6.0"

// OpenProduction is the CLI's explicit-file entry point. Existing files and
// numbered successors must be current live-projection stores, not old tables
// that would otherwise be silently migrated. The default path is isolated.
func OpenProduction(path string)(*Recorder,error){
	r:=&Recorder{root:path}
	files,err:=r.diskFiles()
	if err!=nil{return nil,err}
	for _,p:=range files{
		info,err:=os.Lstat(p);if err!=nil{return nil,err}
		if !info.Mode().IsRegular(){return nil,fmt.Errorf("unsafe recorder file: %s",p)}
		if info.Size()==0{continue}
		if err:=checkProductionSchema(p);err!=nil{return nil,err}
	}
	return Open(path)
}

func checkProductionSchema(path string)error{
	db,err:=sql.Open(driverName,readDSN(path));if err!=nil{return err}
	defer db.Close()
	ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second)
	defer cancel()
	var count int
	err=db.QueryRowContext(ctx,"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name IN ('sessions','packets','live_events','live_event_payloads','live_volume_identity')").Scan(&count)
	if err!=nil{return err}
	if count!=5{return errors.New("旧版报文数据库不支持直接写入，请指定新的 -db 文件")}
	return nil
}
