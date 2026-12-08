package v16

import (
	"context"
	"errors"
	"testing"
)

func TestRetainedRecordsKeepSessionIdentity(t *testing.T){
	w:=newAsyncWriter(func(context.Context,Session,[]Event)error{return errors.New("injected failure")})
	s:=Session{UID:"failed-session",Target:"plc:502",StartedAt:1}
	rtt:=int64(17)
	if err:=w.Enqueue(s,Event{Direction:"RX",CreatedAt:2,Raw:[]byte{1,2},RTTUS:&rtt});err!=nil{t.Fatal(err)}
	if err:=w.Close();err==nil{t.Fatal("failure hidden")}
	rows:=w.RetainedRecords()
	if len(rows)!=1||rows[0].Session!=s||*rows[0].Event.RTTUS!=17{t.Fatalf("lost correlation: %+v",rows)}
	rows[0].Event.Raw[0]=99;*rows[0].Event.RTTUS=99
	again:=w.RetainedRecords()
	if again[0].Event.Raw[0]!=1||*again[0].Event.RTTUS!=17{t.Fatal("mutable failure evidence")}
}
