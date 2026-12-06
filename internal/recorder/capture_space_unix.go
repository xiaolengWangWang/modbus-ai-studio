//go:build linux || darwin

package recorder

import (
 "math"
 "golang.org/x/sys/unix"
)
func captureDiskFree(path string)(int64,error){
 var st unix.Statfs_t
 if err:=unix.Statfs(path,&st);err!=nil{return -1,err}
 block,available:=uint64(st.Bsize),uint64(st.Bavail)
 if block==0{return 0,nil}
 if available>uint64(math.MaxInt64)/block{return math.MaxInt64,nil}
 return int64(block*available),nil
}
