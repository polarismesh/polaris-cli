package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// warnOutput 是配置文件权限告警的输出目标（测试可替换）。
var warnOutput io.Writer = os.Stderr

// warnIfTooOpen 在配置文件权限宽于 0600 时向 stderr 告警（不失败）。
func warnIfTooOpen(p string) {
	if runtime.GOOS == "windows" {
		return
	}
	st, err := os.Stat(p)
	if err != nil {
		return
	}
	if perm := st.Mode().Perm(); perm&0o077 != 0 {
		fmt.Fprintf(warnOutput, "Warning: config file %s has permissions %04o; it contains a token and should be 0600 (run: chmod 600 %s)\n",
			p, perm, p)
	}
}

// atomicWrite 写临时文件 → chmod 0600 → fsync → rename。
func atomicWrite(p string, data []byte) (err error) {
	dir := filepath.Dir(p)
	tmp, err := os.CreateTemp(dir, ".config.yaml.tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err = tmp.Chmod(0o600); err != nil && runtime.GOOS != "windows" {
		return err
	}
	err = nil
	if _, err = tmp.Write(data); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, p); err != nil {
		return err
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
