package installer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/gofrs/flock"

	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/manifest"
)

const (
	// skillFile 是包内必需的入口文件。
	skillFile = "SKILL.md"

	lockFileName   = ".polaris-cli.lock"
	reservedPrefix = ".polaris-cli-"
	stagingPrefix  = ".polaris-cli-staging-"
	backupPrefix   = ".polaris-cli-backup-"
	trashPrefix    = ".polaris-cli-trash-"
	sdkPrivateFile = ".polaris-skill.json"

	lockRetryDelay = 100 * time.Millisecond
)

// 测试注入点。
var (
	renameFunc   = os.Rename
	saveManifest = manifest.Save
)

// errUnsupportedEntry 表示目录中出现符号链接或非常规文件。
var errUnsupportedEntry = errors.New("symlinks and special files are not allowed")

// lockDir 获取 <dir>/.polaris-cli.lock 排他锁，最多等待 LockTimeout。
func lockDir(dir string) (func(), error) {
	path := filepath.Join(dir, lockFileName)
	fl := flock.New(path)
	var ok bool
	var err error
	if LockTimeout <= 0 {
		ok, err = fl.TryLock()
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), LockTimeout)
		ok, err = fl.TryLockContext(ctx, lockRetryDelay)
		cancel()
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		return nil, errs.Wrap(errs.CodeDisk, err, "lock %s", path)
	}
	if !ok {
		return nil, errs.New(errs.CodeLocked, "skills dir %s is locked by another polaris-cli process", dir).
			WithHint("wait for the other process to finish and retry")
	}
	return func() { _ = fl.Unlock() }, nil
}

// cleanupStale 清理之前进程崩溃遗留的 staging/trash 与清单临时文件（调用方须持锁）。
// backup 可能是旧版本唯一副本，不自动删除。
func cleanupStale(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, stagingPrefix) || strings.HasPrefix(n, trashPrefix) ||
			strings.HasPrefix(n, manifest.FileName+".tmp-") {
			_ = os.RemoveAll(filepath.Join(dir, n))
		}
	}
}

// freeName 返回 dir 下一个尚不存在的 <prefix><随机> 路径（不创建）。
func freeName(dir, prefix string) (string, error) {
	for n := 0; n < 10; n++ {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", errs.Wrap(errs.CodeInternal, err, "generate random name")
		}
		p := filepath.Join(dir, prefix+hex.EncodeToString(b[:]))
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			return p, nil
		}
	}
	return "", errs.New(errs.CodeDisk, "cannot allocate temporary name in %s", dir)
}

// checkName 校验 Skill 名可安全作为 skillsDir 下的单层目录名。
func checkName(name string) error {
	switch {
	case name == "":
		return errors.New("must not be empty")
	case strings.TrimSpace(name) != name:
		return errors.New("must not have leading or trailing whitespace")
	case name == "." || name == "..":
		return errors.New("must not be . or ..")
	case strings.ContainsAny(name, `/\:@`):
		return errors.New(`must not contain / \ : @`)
	case strings.HasPrefix(name, reservedPrefix):
		return fmt.Errorf("must not start with %q", reservedPrefix)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("must not contain control characters")
		}
	}
	if filepath.Base(name) != name || filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return errors.New("must be a single path element")
	}
	return nil
}

// entryPath 返回清单记录对应的绝对目录；拒绝被篡改的 Dir（含分隔符、..）。
func entryPath(dir string, e *manifest.Entry) (string, error) {
	rel := e.Dir
	if err := checkName(rel); err != nil {
		return "", errs.Wrap(errs.CodeDisk, err, "manifest entry %q has invalid dir %q (manifest tampered?)", e.Name, rel)
	}
	return filepath.Join(dir, rel), nil
}

// within 判断 p 是否严格位于 base 之内。
func within(base, p string) bool {
	rel, err := filepath.Rel(base, p)
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func skipName(name string) bool {
	return strings.HasPrefix(name, reservedPrefix)
}

// copyTree 把 src 下全部常规文件复制到已存在的空目录 dst。
// 排除 SDK 私有文件 .polaris-skill.json 与 .polaris-cli-* 条目；拒绝符号链接与其它非常规文件。
func copyTree(src, dst string) error {
	root, err := filepath.EvalSymlinks(src)
	if err != nil {
		return errs.Wrap(errs.CodePackageInvalid, err, "package root %s not accessible", src)
	}
	fi, err := os.Stat(root)
	if err != nil {
		return errs.Wrap(errs.CodePackageInvalid, err, "package root %s not accessible", src)
	}
	if !fi.IsDir() {
		return errs.New(errs.CodePackageInvalid, "package root %s is not a directory", src)
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return errs.Wrap(errs.CodeDisk, werr, "read package %s", path)
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || rel == "." || filepath.IsAbs(rel) || rel == ".." ||
			strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return errs.New(errs.CodePackageInvalid, "package entry %s escapes package root", path)
		}
		if d.Name() == sdkPrivateFile || skipName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		if !within(dst, target) {
			return errs.New(errs.CodePackageInvalid, "package entry %s escapes staging dir", filepath.ToSlash(rel))
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			return errs.Wrap(errs.CodePackageInvalid, errUnsupportedEntry, "package contains symlink %s", filepath.ToSlash(rel))
		case d.IsDir():
			if err := os.Mkdir(target, 0o755); err != nil {
				return errs.Wrap(errs.CodeDisk, err, "create %s", target)
			}
			if err := os.Chmod(target, 0o755); err != nil {
				return errs.Wrap(errs.CodeDisk, err, "chmod %s", target)
			}
			return nil
		case d.Type().IsRegular():
			return copyFile(path, target, filepath.ToSlash(rel))
		default:
			return errs.Wrap(errs.CodePackageInvalid, errUnsupportedEntry, "package contains special file %s", filepath.ToSlash(rel))
		}
	})
}

func copyFile(src, dst, rel string) error {
	in, err := os.Open(src)
	if err != nil {
		return errs.Wrap(errs.CodeDisk, err, "open %s", src)
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return errs.Wrap(errs.CodeDisk, err, "stat %s", src)
	}
	if !fi.Mode().IsRegular() {
		return errs.Wrap(errs.CodePackageInvalid, errUnsupportedEntry, "package contains special file %s", rel)
	}
	perm := fs.FileMode(0o644)
	if fi.Mode()&0o111 != 0 {
		perm = 0o755
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return errs.Wrap(errs.CodeDisk, err, "create %s", dst)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return errs.Wrap(errs.CodeDisk, err, "copy %s", rel)
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return errs.Wrap(errs.CodeDisk, err, "sync %s", dst)
	}
	if err := out.Close(); err != nil {
		return errs.Wrap(errs.CodeDisk, err, "close %s", dst)
	}
	if err := os.Chmod(dst, perm); err != nil { // 抵消 umask
		return errs.Wrap(errs.CodeDisk, err, "chmod %s", dst)
	}
	return nil
}

type digestFile struct {
	rel  string
	path string
}

// treeDigest 实现 TreeDigest：sha256 over 按 / 分隔相对路径排序的
// "<path>\x00<exec 0|1>\x00<size>\x00<sha256hex>\n" 记录；跳过 .polaris-cli-* 条目。
func treeDigest(dir string) (string, error) {
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", errs.Wrap(errs.CodeDisk, err, "stat %s", dir)
	}
	if !fi.IsDir() {
		return "", errs.Wrap(errs.CodePackageInvalid, errUnsupportedEntry, "%s is not a directory", dir)
	}
	var files []digestFile
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return errs.Wrap(errs.CodeDisk, werr, "read %s", path)
		}
		if path == dir {
			return nil
		}
		if skipName(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return errs.Wrap(errs.CodeInternal, err, "relative path of %s", path)
		}
		switch {
		case d.IsDir():
			return nil
		case d.Type().IsRegular():
			files = append(files, digestFile{rel: filepath.ToSlash(rel), path: path})
			return nil
		default:
			return errs.Wrap(errs.CodePackageInvalid, errUnsupportedEntry, "unsupported entry %s", filepath.ToSlash(rel))
		}
	})
	if err != nil {
		return "", err
	}
	sort.Slice(files, func(a, b int) bool { return files[a].rel < files[b].rel })
	h := sha256.New()
	for _, f := range files {
		exec, size, sum, err := hashFile(f.path)
		if err != nil {
			return "", err
		}
		x := 0
		if exec {
			x = 1
		}
		fmt.Fprintf(h, "%s\x00%d\x00%d\x00%s\n", f.rel, x, size, sum)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashFile(path string) (exec bool, size int64, sum string, err error) {
	f, err := os.Open(path)
	if err != nil {
		return false, 0, "", errs.Wrap(errs.CodeDisk, err, "open %s", path)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return false, 0, "", errs.Wrap(errs.CodeDisk, err, "stat %s", path)
	}
	if !fi.Mode().IsRegular() {
		return false, 0, "", errs.Wrap(errs.CodePackageInvalid, errUnsupportedEntry, "unsupported entry %s", path)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return false, 0, "", errs.Wrap(errs.CodeDisk, err, "read %s", path)
	}
	return fi.Mode()&0o111 != 0, n, hex.EncodeToString(h.Sum(nil)), nil
}

// syncDir 尽力 fsync 目录，使 rename 持久化（Windows 不支持）。
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
