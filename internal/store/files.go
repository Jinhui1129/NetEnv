package store

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"netenv/internal/network"
)

func DefaultDir() (string, error) {
	if root := os.Getenv("NETENV_HOME"); root != "" {
		if !filepath.IsAbs(root) {
			return "", errors.New("NETENV_HOME 需要绝对路径")
		}
		return filepath.Clean(root), nil
	}
	if runtime.GOOS == "windows" {
		d := os.Getenv("LOCALAPPDATA")
		if d == "" {
			return "", errors.New("缺少 LOCALAPPDATA")
		}
		return filepath.Join(d, "NetEnv"), nil
	}
	base := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(base) {
		home, e := os.UserHomeDir()
		if e != nil {
			return "", e
		}
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "netenv"), nil
}

// Check every path component before opening a user-supplied file.
func ordinaryPath(path string) error {
	if strings.HasPrefix(filepath.VolumeName(path), "\\\\") {
		return errors.New("不允许网络路径")
	}
	for dir := path; ; {
		st, err := os.Lstat(dir)
		if err != nil || st.Mode()&os.ModeSymlink != 0 || isReparse(st) {
			return fmt.Errorf("路径不可用，禁止链接和重解析点")
		}
		next := filepath.Dir(dir)
		if next == dir {
			break
		}
		dir = next
	}
	return nil
}

func ReadProfile(path string) (network.Profile, error) {
	var empty network.Profile
	abs, err := filepath.Abs(path)
	if err != nil || ordinaryPath(abs) != nil || !localFile(abs) {
		return empty, errors.New("配置须为本机普通文件，禁止链接和网络路径")
	}
	st, e := os.Lstat(abs)
	if e != nil || !st.Mode().IsRegular() || st.Size() > network.MaxSize {
		return empty, errors.New("配置须为不超过 64 KiB 的普通文件")
	}
	f, e := os.Open(abs)
	if e != nil {
		return empty, errors.New("无法读取配置文件")
	}
	defer f.Close()
	now, e := f.Stat()
	if e != nil || !now.Mode().IsRegular() || !os.SameFile(st, now) {
		return empty, errors.New("配置文件发生变化")
	}
	raw, e := io.ReadAll(io.LimitReader(f, network.MaxSize+1))
	if e != nil {
		return empty, errors.New("配置读取失败")
	}
	return network.Parse(raw)
}

func writePrivate(file string, body string) error {
	tmp, e := os.CreateTemp(filepath.Dir(file), ".writing-")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	if _, e = tmp.WriteString(body); e == nil {
		e = tmp.Sync()
	}
	if err := tmp.Close(); e == nil {
		e = err
	}
	if e != nil {
		return e
	}
	return os.Rename(tmp.Name(), file)
}
