//go:build !linux

package review

import "io/fs"

func changeStamp(fs.FileInfo) int64 { return 0 }
