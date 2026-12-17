package store

import (
	"fmt"
	"os"
	"syscall"
)

func isReparse(os.FileInfo) bool { return false }
func localFile(file string) bool {
	var stat syscall.Statfs_t
	if syscall.Statfs(file, &stat) != nil {
		return false
	}
	switch uint64(stat.Type) {
	case 0x6969, 0xFF534D42, 0xFE534D42, 0x517B:
		return false
	}
	return true
}
func secureDir(path string) error {
	st, e := os.Lstat(path)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("数据目录必须归当前用户所有，权限为 0700")
	}
	return nil
}
func lockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }
