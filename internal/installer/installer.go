// Package installer 把 SDK 缓存中的 Skill 落到 Agent 的 skills 目录，并维护清单。
//
// 契约（由 lead 定义，实现方不得修改导出签名；需要变更请联系 lead）：
//
//	布局：<skillsDir>/<name>/SKILL.md ...  （Agent 直接读取）
//	锁：  <skillsDir>/.polaris-cli.lock（gofrs/flock），等待上限 LockTimeout，超时返回 LOCKED
//	安装（Install）：
//	  1. 加锁；Load 清单
//	  2. 冲突检查：<skillsDir>/<name> 已存在但清单无记录 -> CONFLICT（Force 时覆盖）；
//	     清单有同名但 namespace 不同 -> CONFLICT（Force 时覆盖）
//	  3. 复制 pkg.RootDir 全部常规文件到 <skillsDir>/.polaris-cli-staging-<随机>/（排除 .polaris-skill.json；
//	     拒绝符号链接；保留可执行位；目录 0755、文件 0644/0755）
//	  4. 校验 staging 中存在 SKILL.md；计算 TreeDigest
//	  5. 原子替换：旧目录 rename 为 .polaris-cli-backup-<随机>，staging rename 为 <name>；
//	     任一步失败则回滚（backup rename 回原位）并清理 staging；成功后删除 backup
//	  6. 更新清单并 Save；Save 失败要回滚目录替换
//	  7. 任何失败都不得留下 staging/backup 残留，旧版本保持可用
//	卸载（Uninstall）：只删除清单中有记录的目录（先 rename 为 .polaris-cli-trash-<随机> 再 RemoveAll），再更新清单；
//	  无记录 -> NOT_FOUND
//	完整性（Check）：重新计算 TreeDigest 与清单比对：ok / modified / missing
//	TreeDigest：sha256，按相对路径（/ 分隔）排序，逐文件写入 path、mode&0111!=0、size、sha256(content)；
//	  排除以 ".polaris-cli-" 开头的条目
package installer

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/polarismesh/polaris-cli/internal/errs"
	"github.com/polarismesh/polaris-cli/internal/manifest"
	"github.com/polarismesh/polaris-cli/internal/registry"
)

// LockTimeout 是获取目录锁的最长等待时间。
var LockTimeout = 30 * time.Second

// Status 是已安装 Skill 的完整性状态。
type Status string

const (
	StatusOK       Status = "ok"
	StatusModified Status = "modified"
	StatusMissing  Status = "missing"
)

// Installer 操作单个 skills 目录。
type Installer struct {
	SkillsDir    string // 绝对路径；不存在时 Install 自动创建（0755）
	SkillAddress string // 写入清单的来源地址
	CLIVersion   string
	Now          func() time.Time // 为 nil 时用 time.Now
}

// InstallOptions 是安装选项。
type InstallOptions struct {
	Force bool
}

// InstallResult 是安装结果。
type InstallResult struct {
	Entry           *manifest.Entry
	PreviousVersion string // 覆盖安装前的版本，首次安装为空
	Path            string // <skillsDir>/<name> 绝对路径
}

// Install 安装（或覆盖安装）一个已由 registry.Fetch 下载好的包。
func (i *Installer) Install(pkg *registry.Package, opts InstallOptions) (*InstallResult, error) {
	if pkg == nil {
		return nil, errs.New(errs.CodeInternal, "nil package")
	}
	if err := checkName(pkg.Name); err != nil {
		return nil, errs.Wrap(errs.CodeInvalidArgument, err, "invalid skill name %q", pkg.Name)
	}
	if pkg.RootDir == "" {
		return nil, errs.New(errs.CodePackageInvalid, "package %s has empty root dir", pkg.Name)
	}
	dir, err := i.dir()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, errs.Wrap(errs.CodeDisk, err, "create skills dir %s", dir)
	}
	unlock, err := lockDir(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	cleanupStale(dir)

	m, err := manifest.Load(dir)
	if err != nil {
		return nil, err
	}
	name := pkg.Name
	target := filepath.Join(dir, name)
	old := m.Skills[name]

	exists := false
	if _, err := os.Lstat(target); err == nil {
		exists = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, errs.Wrap(errs.CodeDisk, err, "stat %s", target)
	}
	if !opts.Force {
		if exists && old == nil {
			return nil, errs.New(errs.CodeConflict, "%s already exists and is not managed by polaris-cli", target).
				WithHint("move it away, or use --force to overwrite")
		}
		if old != nil && old.Namespace != pkg.Namespace {
			return nil, errs.New(errs.CodeConflict, "skill %s is already installed from namespace %q", name, old.Namespace).
				WithHint("uninstall it first, or use --force to overwrite")
		}
	}

	// 3. staging
	staging, err := os.MkdirTemp(dir, stagingPrefix+"*")
	if err != nil {
		return nil, errs.Wrap(errs.CodeDisk, err, "create staging dir")
	}
	stagingLive := true
	defer func() {
		if stagingLive {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := os.Chmod(staging, 0o755); err != nil {
		return nil, errs.Wrap(errs.CodeDisk, err, "chmod staging dir")
	}
	if err := copyTree(pkg.RootDir, staging); err != nil {
		return nil, err
	}

	// 4. SKILL.md + TreeDigest
	if fi, err := os.Lstat(filepath.Join(staging, skillFile)); err != nil || !fi.Mode().IsRegular() {
		return nil, errs.New(errs.CodePackageInvalid, "package %s@%s has no %s", name, pkg.Version, skillFile)
	}
	digest, err := TreeDigest(staging)
	if err != nil {
		return nil, err
	}

	// 5. 两步 rename（Windows 上 rename 目标已存在会失败，不能直接覆盖）
	backup := ""
	if exists {
		backup, err = freeName(dir, backupPrefix)
		if err != nil {
			return nil, err
		}
		if err := renameFunc(target, backup); err != nil {
			return nil, errs.Wrap(errs.CodeDisk, err, "move old %s aside", target)
		}
	}
	if err := renameFunc(staging, target); err != nil {
		if rerr := restoreBackup(backup, target); rerr != nil {
			return nil, rerr
		}
		return nil, errs.Wrap(errs.CodeDisk, err, "move new version into %s", target)
	}
	stagingLive = false

	// 6. 清单
	entry := &manifest.Entry{
		Namespace:     pkg.Namespace,
		Name:          name,
		Version:       pkg.Version,
		Dir:           name,
		PackageDigest: pkg.Digest,
		TreeDigest:    digest,
		SkillAddress:  i.SkillAddress,
		InstalledAt:   i.now().UTC(),
		CLIVersion:    i.CLIVersion,
	}
	m.Skills[name] = entry
	if err := saveManifest(dir, m); err != nil {
		if rerr := discardNew(dir, target); rerr != nil {
			if backup != "" {
				return nil, errs.Wrap(errs.CodeDisk, err,
					"save manifest failed and rollback failed (%v); previous version kept at %s", rerr, backup)
			}
			return nil, errs.Wrap(errs.CodeDisk, err, "save manifest failed and rollback failed (%v)", rerr)
		}
		if rerr := restoreBackup(backup, target); rerr != nil {
			return nil, rerr
		}
		return nil, err
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	syncDir(dir)

	res := &InstallResult{Entry: entry, Path: target}
	if old != nil {
		res.PreviousVersion = old.Version
	}
	return res, nil
}

// restoreBackup 把 backup rename 回 target；backup 为空时什么也不做。
func restoreBackup(backup, target string) error {
	if backup == "" {
		return nil
	}
	if err := renameFunc(backup, target); err != nil {
		return errs.Wrap(errs.CodeDisk, err, "rollback failed; previous version kept at %s", backup)
	}
	return nil
}

// discardNew 删除刚放到 target 的新版本（先 rename 到 trash 再删，失败时直接 RemoveAll）。
func discardNew(dir, target string) error {
	trash, err := freeName(dir, trashPrefix)
	if err == nil {
		if err = renameFunc(target, trash); err == nil {
			_ = os.RemoveAll(trash)
			return nil
		}
	}
	if rerr := os.RemoveAll(target); rerr != nil {
		return rerr
	}
	return nil
}

// Uninstall 卸载清单中的 Skill，返回被删除的记录。
func (i *Installer) Uninstall(name string) (*manifest.Entry, error) {
	if err := checkName(name); err != nil {
		return nil, errs.Wrap(errs.CodeInvalidArgument, err, "invalid skill name %q", name)
	}
	dir, err := i.dir()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, notInstalled(name, dir)
		}
		return nil, errs.Wrap(errs.CodeDisk, err, "stat skills dir %s", dir)
	}
	unlock, err := lockDir(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	cleanupStale(dir)

	m, err := manifest.Load(dir)
	if err != nil {
		return nil, err
	}
	e := m.Skills[name]
	if e == nil {
		return nil, notInstalled(name, dir)
	}
	target, err := entryPath(dir, e)
	if err != nil {
		return nil, err
	}
	trash := ""
	if _, err := os.Lstat(target); err == nil {
		if trash, err = freeName(dir, trashPrefix); err != nil {
			return nil, err
		}
		if err := renameFunc(target, trash); err != nil {
			return nil, errs.Wrap(errs.CodeDisk, err, "remove %s", target)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, errs.Wrap(errs.CodeDisk, err, "stat %s", target)
	}
	delete(m.Skills, name)
	if err := saveManifest(dir, m); err != nil {
		if trash != "" {
			if rerr := renameFunc(trash, target); rerr != nil {
				return nil, errs.Wrap(errs.CodeDisk, err, "save manifest failed and rollback failed (%v); files kept at %s", rerr, trash)
			}
		}
		return nil, err
	}
	if trash != "" {
		_ = os.RemoveAll(trash) // 失败时残留由下次加锁操作的 cleanupStale 清理
	}
	syncDir(dir)
	return e, nil
}

func notInstalled(name, dir string) *errs.Error {
	return errs.New(errs.CodeNotFound, "skill %s is not installed in %s", name, dir).
		WithHint("run 'polaris-cli list --installed' to see installed skills")
}

// List 返回清单全部记录（按 name 排序）。只读，不加锁。
func (i *Installer) List() ([]*manifest.Entry, error) {
	dir, err := i.dir()
	if err != nil {
		return nil, err
	}
	m, err := manifest.Load(dir)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(m.Skills))
	for k := range m.Skills {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*manifest.Entry, 0, len(keys))
	for _, k := range keys {
		out = append(out, m.Skills[k])
	}
	return out, nil
}

// Check 返回某条记录的完整性状态。
func (i *Installer) Check(e *manifest.Entry) (Status, error) {
	if e == nil {
		return "", errs.New(errs.CodeInternal, "nil manifest entry")
	}
	dir, err := i.dir()
	if err != nil {
		return "", err
	}
	target, err := entryPath(dir, e)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return StatusMissing, nil
		}
		return "", errs.Wrap(errs.CodeDisk, err, "stat %s", target)
	}
	if !fi.IsDir() {
		return StatusModified, nil
	}
	d, err := TreeDigest(target)
	if err != nil {
		if errors.Is(err, errUnsupportedEntry) {
			return StatusModified, nil
		}
		return "", err
	}
	if d != e.TreeDigest {
		return StatusModified, nil
	}
	return StatusOK, nil
}

// TreeDigest 计算目录内容摘要（规则见包注释）。
func TreeDigest(dir string) (string, error) {
	return treeDigest(dir)
}

func (i *Installer) dir() (string, error) {
	if i.SkillsDir == "" {
		return "", errs.New(errs.CodeInternal, "skills dir not set")
	}
	abs, err := filepath.Abs(i.SkillsDir)
	if err != nil {
		return "", errs.Wrap(errs.CodeDisk, err, "resolve skills dir %s", i.SkillsDir)
	}
	return abs, nil
}

func (i *Installer) now() time.Time {
	if i.Now != nil {
		return i.Now()
	}
	return time.Now()
}
