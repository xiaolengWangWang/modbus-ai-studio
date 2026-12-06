package ui

import (
 "context"
 "fmt"
 "strings"
 "time"

 "fyne.io/fyne/v2"
 "fyne.io/fyne/v2/container"
 "fyne.io/fyne/v2/dialog"
 "fyne.io/fyne/v2/widget"
 "modbus-ai-studio/internal/recorder"
)

func (ws *Workspace) openUnifiedHistory(parent fyne.Window,path string){
 term:=widget.NewEntry();term.SetPlaceHolder("FTS5 检索词，例如 FC03")
 direction:=widget.NewSelect([]string{"全部","TX","RX","SYS"},nil);direction.SetSelected("全部")
 errorsOnly:=widget.NewCheck("仅异常",nil)
 status:=widget.NewLabel("仅已投影记录，不含原始报文。")
 output:=widget.NewMultiLineEntry();output.Disable()
 scroll:=container.NewScroll(output);scroll.SetMinSize(fyne.NewSize(720,360))
 var cursor recorder.UnifiedCursor
 var closed,busy bool
 var search,more *widget.Button
 load:=func(reset bool){
  if busy||closed{return}
  if reset{cursor=recorder.UnifiedCursor{}}
  f:=recorder.UnifiedFilter{Cursor:cursor,ErrorsOnly:errorsOnly.Checked,Limit:100}
  if direction.Selected!="全部"{f.Direction=direction.Selected}
  q:=strings.TrimSpace(term.Text)
  busy=true;search.Disable();more.Disable();term.Disable();direction.Disable();errorsOnly.Disable();status.SetText("查询中…")
  go func(){
   v,err:=recorder.OpenEventVolume(path)
   var rows []recorder.UnifiedEvent
   var next recorder.UnifiedCursor
   if err==nil{
    if q==""{rows,err=v.QueryEventsCursor(context.Background(),f)}else{rows,err=v.SearchEventsFTS(context.Background(),f,q)}
    if len(rows)==100{next=recorder.UnifiedCursor{VolumeID:v.ID,EventID:rows[len(rows)-1].ID}}
    v.Close()
   }
   var b strings.Builder
   for _,e:=range rows{
    rtt:="—";if e.RTTUS!=nil{rtt=fmt.Sprint(*e.RTTUS)}
    fmt.Fprintf(&b,"%s  %s  %s  RTT %s µs\n%s\n\n",time.UnixMilli(e.CreatedAt).Format("2006-01-02 15:04:05.000"),e.Direction,e.Status,rtt,e.Summary)
   }
   fyne.Do(func(){
    if closed{return};busy=false;search.Enable();term.Enable();direction.Enable();errorsOnly.Enable()
    if err!=nil{cursor=recorder.UnifiedCursor{};status.SetText("检索失败："+err.Error());output.SetText("");return}
    cursor=next;output.SetText(b.String());status.SetText(fmt.Sprintf("%d 条；仅已投影记录。",len(rows)))
    if cursor.EventID>0{more.Enable()}
   })
  }()
 }
 search=widget.NewButton("检索",func(){load(true)})
 more=widget.NewButton("下一页",func(){load(false)});more.Disable()
 invalidate:=func(){cursor=recorder.UnifiedCursor{};more.Disable()}
 term.OnChanged=func(string){invalidate()};direction.OnChanged=func(string){invalidate()};errorsOnly.OnChanged=func(bool){invalidate()}
 // A new search always resets the cursor.
 body:=container.NewBorder(container.NewVBox(term,container.NewHBox(direction,errorsOnly,search,more),status),nil,nil,nil,scroll)
 dlg:=dialog.NewCustom("统一事件检索","关闭",body,parent)
 dlg.SetOnClosed(func(){closed=true})
 dlg.Resize(fyne.NewSize(800,510));dlg.Show()
 load(true)
}
