package web

import (
 "net/http"
 "os"
 "path/filepath"
 "slices"
 "strconv"
 "strings"

 "modbus-ai-studio/internal/recorder"
)

type historySearchRequest struct {
 Term string `json:"term"`
 VolumeID string `json:"volumeID"`
 Before string `json:"before"`
 Direction string `json:"direction"`
 ErrorsOnly bool `json:"errorsOnly"`
}
type historyEventView struct {
 ID string `json:"id"`
 SessionUID string `json:"sessionUID"`
 CreatedAt int64 `json:"createdAt"`
 Direction string `json:"direction"`
 Status string `json:"status"`
 Summary string `json:"summary"`
 RTTUS *int64 `json:"rttUS"`
}
func (s *Server) handleHistorySearch(w http.ResponseWriter,r *http.Request){
 rec:=s.opts.Recorder
 if rec==nil{writeError(w,404,"没有记录文件");return}
 var req historySearchRequest
 if !readJSON(w,r,&req){return}
 if len(req.Term)>1024{writeError(w,400,"检索词过长");return}
 var before int64
 if req.Before!=""{
  n,err:=strconv.ParseInt(req.Before,10,64)
  if err!=nil||n<=0||req.VolumeID==""{writeError(w,400,"无效游标");return};before=n
 }
 files,err:=rec.Files()
 if err!=nil{writeError(w,500,"读取分卷清单失败");return}
 name:=r.PathValue("name")
 i:=slices.IndexFunc(files,func(p string)bool{return filepath.Base(p)==name})
 if i<0{writeError(w,404,"没有这个记录文件");return}
 info,err:=os.Lstat(files[i])
 if err!=nil||!info.Mode().IsRegular(){writeError(w,404,"记录文件不可用");return}
 v,err:=recorder.OpenEventVolume(files[i])
 if err!=nil{writeError(w,409,"该卷没有可用统一索引，请先本地备份并回填或导出");return}
 defer v.Close()
 f:=recorder.UnifiedFilter{Cursor:recorder.UnifiedCursor{VolumeID:req.VolumeID,EventID:before},Direction:req.Direction,ErrorsOnly:req.ErrorsOnly,Limit:100}
 term:=strings.TrimSpace(req.Term)
 var events []recorder.UnifiedEvent
 if term==""{events,err=v.QueryEventsCursor(r.Context(),f)}else{events,err=v.SearchEventsFTS(r.Context(),f,term)}
 if err!=nil{writeError(w,400,"检索失败：请检查 FTS5 表达式、卷身份及游标");return}
 out:=make([]historyEventView,0,len(events))
 for _,e:=range events{out=append(out,historyEventView{strconv.FormatInt(e.ID,10),e.SessionUID,e.CreatedAt,e.Direction,e.Status,e.Summary,e.RTTUS})}
 next:=""
 if len(out)==100{next=out[len(out)-1].ID}
 writeJSON(w,200,map[string]any{"volumeID":v.ID,"events":out,"next":next})
}

func (s *Server) handleMultiHistorySearch(w http.ResponseWriter,r *http.Request){
 rec:=s.opts.Recorder
 if rec==nil{writeError(w,404,"没有记录文件");return}
 var req struct{
  Term string `json:"term"`
  Direction string `json:"direction"`
  ErrorsOnly bool `json:"errorsOnly"`
  Cursor *recorder.MultiVolumeCursor `json:"cursor"`
  UseSnapshots bool `json:"useSnapshots"`
 }
 if !readJSON(w,r,&req){return}
 if len(req.Term)>1024{writeError(w,400,"检索关键词过长");return}
 f:=recorder.UnifiedFilter{Direction:req.Direction,ErrorsOnly:req.ErrorsOnly,Limit:100}
 var page recorder.VolumeSearchPage
 var err error
 if req.UseSnapshots{page,err=rec.SearchHistoryWithSnapshots(r.Context(),f,req.Term,req.Cursor)}else{
  files,e:=rec.Files();if e!=nil{writeError(w,500,"读取分卷清单失败");return}
  page,err=recorder.SearchEventVolumes(r.Context(),files,f,req.Term,req.Cursor)
 }
 if err!=nil{writeError(w,400,"跨卷检索失败：请确认卷数量、统一索引、FTS 表达式及游标；分卷变化后重新检索");return}
 type row struct {
  historyEventView
  VolumeID string `json:"volumeID"`
  Name string `json:"name"`
 }
 out:=make([]row,0,len(page.Events))
 for _,e:=range page.Events{
  out=append(out,row{historyEventView:historyEventView{ID:strconv.FormatInt(e.ID,10),SessionUID:e.SessionUID,CreatedAt:e.CreatedAt,Direction:e.Direction,Status:e.Status,Summary:e.Summary,RTTUS:e.RTTUS},VolumeID:e.VolumeID,Name:e.Name})
 }
 writeJSON(w,200,map[string]any{"events":out,"next":page.Next})
}
