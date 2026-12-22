package review

import (
	"io/fs"
	"syscall"
)

// changeStamp returns the inode change time, which moves even when a tool restores the old mtime.
func changeStamp(info fs.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Ctim.Nano()
	}
	return 0
}
