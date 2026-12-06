//go:build !linux && !darwin && !windows

package recorder

import "errors"

func captureDiskFree(path string)(int64,error){return -1,errors.New("free-space query unsupported")}
