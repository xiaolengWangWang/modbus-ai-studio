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

// OpenProduction is the Desktop and CLI recording entry point.
func OpenProduction(path string)(*Recorder,error){
	if err:=preflightProductionFamily(path,false);err!=nil{return nil,err}
	return Open(path)
}

// OpenProductionDaily is the Web recording entry point. Like Desktop and
// CLI it rejects incompatible existing volumes before opening a writer.
func OpenProductionDaily(dir string)(*Recorder,error){
	if err:=os.MkdirAll(dir,0700);err!=nil{return nil,err}
	path:=filepath.Join(dir,"packets.sqlite3")
	if err:=preflightProductionFamily(path,true);err!=nil{return nil,err}
	return OpenDaily(dir)
}

func preflightProductionFamily(path string,daily bool)error{
	r:=&Recorder{root:path,daily:daily}
	files,err:=r.diskFiles()
	if err!=nil{return err}
	// diskFiles deliberately omits directories. The non-daily root is
	// nevertheless a direct open target, so validate it even if omitted.
	if !daily {
		info,err:=os.Lstat(path)
		if err==nil&&!info.Mode().IsRegular(){return fmt.Errorf("unsafe recorder file: %s",path)}
		if err!=nil&&!os.IsNotExist(err){return err}
	}
	for _,p:=range files{
		info,err:=os.Lstat(p);if err!=nil{return err}
		if !info.Mode().IsRegular(){return fmt.Errorf("unsafe recorder file: %s",p)}
		if info.Size()==0{continue}
		if err:=checkProductionSchema(p);err!=nil{return fmt.Errorf("recording volume %s: %w",filepath.Base(p),err)}
	}
	return nil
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
