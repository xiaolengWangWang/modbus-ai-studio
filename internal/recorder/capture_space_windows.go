//go:build windows

package recorder

import (
 "math"
 "golang.org/x/sys/windows"
)
func captureDiskFree(path string)(int64,error){
 p,err:=windows.UTF16PtrFromString(path);if err!=nil{return -1,err}
 var free uint64
 if err:=windows.GetDiskFreeSpaceEx(p,&free,nil,nil);err!=nil{return -1,err}
 if free>math.MaxInt64{return math.MaxInt64,nil}
 return int64(free),nil
}
