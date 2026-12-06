package web

import (
 "bytes"
 "encoding/json"
 "net/http"
 "net/http/httptest"
 "path/filepath"
 "testing"
 "modbus-ai-studio/internal/recorder"
 "modbus-ai-studio/internal/modbus"
)

func TestHistorySearchAllowlistedFileAndNoRaw(t *testing.T){
 r,err:=recorder.Open(filepath.Join(t.TempDir(),"packets.sqlite3"));if err!=nil{t.Fatal(err)};defer r.Close()
 id,err:=r.StartSession(modbus.ModeTCP,"sim",1);if err!=nil{t.Fatal(err)}
 if err:=r.Log(id,recorder.Event{Kind:recorder.EventReadFail,Detail:"historical timeout",TX:[]byte{1,2,3}});err!=nil{t.Fatal(err)}
 s,err:=New(Options{Password:"test",Recorder:r});if err!=nil{t.Fatal(err)};defer s.Close()
 request:=func(name string)*httptest.ResponseRecorder{
  req:=httptest.NewRequest(http.MethodPost,"/api/records/test/search",bytes.NewBufferString(`{"term":"timeout"}`))
  req.Header.Set("Content-Type","application/json");req.SetPathValue("name",name)
  w:=httptest.NewRecorder();s.handleHistorySearch(w,req);return w
 }
 if w:=request("../packets.sqlite3");w.Code!=404{t.Fatalf("unexpected traversal response %d",w.Code)}
 w:=request(filepath.Base(r.Path()));if w.Code!=200{t.Fatalf("%d %s",w.Code,w.Body)}
 var data struct{Events []map[string]any}
 if err:=json.Unmarshal(w.Body.Bytes(),&data);err!=nil||len(data.Events)!=1{t.Fatalf("%v %s",err,w.Body)}
 e:=data.Events[0];if _,ok:=e["id"].(string);!ok{t.Fatal("cursor ID is not a string")}
 for _,k:=range []string{"Raw","raw","MetaJSON","metaJSON"}{if _,ok:=e[k];ok{t.Fatal("unexpected payload field")}}
 unauth:=httptest.NewRequest(http.MethodPost,"/api/records/"+filepath.Base(r.Path())+"/search",bytes.NewBufferString("{}"));unauth.Header.Set("Content-Type","application/json")
 denied:=httptest.NewRecorder();s.Handler().ServeHTTP(denied,unauth)
 if denied.Code!=401{t.Fatalf("unauthenticated status %d",denied.Code)}
}
