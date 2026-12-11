// Package manifest 维护 skills 目录下的本地安装清单。
//
// 契约（由 lead 定义，实现方不得修改导出签名；需要变更请联系 lead）：
//
//	文件：<skillsDir>/.polaris-cli-manifest.json，权限 0644（不含任何密钥）
//	写入：临时文件 + fsync + rename 原子替换
//	读取：文件不存在 -> 空清单；JSON 损坏 -> 备份为 .polaris-cli-manifest.json.corrupt-<unix秒> 并返回 DISK_ERROR，
//	      不自动重建（避免误认管理权）
//	主键：Skill 目录名（= Skill name）
//	并发：调用方须先持有 installer 的目录锁再 Load/Save
package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/polarismesh/polaris-cli/internal/errs"
)

const (
	FileName      = ".polaris-cli-manifest.json"
	SchemaVersion = 1
)

// Manifest 是清单文件结构。
type Manifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	Skills        map[string]*Entry `json:"skills"` // key: 目录名（= Name）
}

// Entry 是一条安装记录。
type Entry struct {
	Namespace     string    `json:"namespace"`
	Name          string    `json:"name"`
	Version       string    `json:"version"`
	Dir           string    `json:"dir"`           // 相对 skillsDir 的目录名，等于 Name
	PackageDigest string    `json:"packageDigest"` // registry.Package.Digest
	TreeDigest    string    `json:"treeDigest"`    // installer.TreeDigest(目标目录)
	SkillAddress  string    `json:"skillAddress"`  // 安装来源 Skill gRPC 地址（不含 token）
	InstalledAt   time.Time `json:"installedAt"`
	CLIVersion    string    `json:"cliVersion"`
}

// now 便于测试固定损坏备份的时间戳。
var now = time.Now

// Load 读取清单。
func Load(skillsDir string) (*Manifest, error) {
	path := filepath.Join(skillsDir, FileName)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &Manifest{SchemaVersion: SchemaVersion, Skills: map[string]*Entry{}}, nil
		}
		return nil, errs.Wrap(errs.CodeDisk, err, "read manifest %s", path)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		backup, berr := backupCorrupt(path)
		if berr != nil {
			return nil, errs.Wrap(errs.CodeDisk, err, "manifest %s is corrupt (backup failed: %v)", path, berr).
				WithHint("fix or remove the manifest file manually")
		}
		return nil, errs.Wrap(errs.CodeDisk, err, "manifest %s is corrupt, moved to %s", path, backup).
			WithHint("restore the backup or reinstall skills with --force")
	}
	if m.SchemaVersion > SchemaVersion {
		return nil, errs.New(errs.CodeDisk, "manifest %s has schema version %d, newer than supported %d",
			path, m.SchemaVersion, SchemaVersion).WithHint("upgrade polaris-cli CLI")
	}
	if m.SchemaVersion == 0 {
		m.SchemaVersion = SchemaVersion
	}
	if m.Skills == nil {
		m.Skills = map[string]*Entry{}
	}
	for k, e := range m.Skills {
		if e == nil {
			delete(m.Skills, k)
		}
	}
	return &m, nil
}

// backupCorrupt 把损坏的清单改名为 <path>.corrupt-<unix秒>（已存在则追加序号），返回备份路径。
func backupCorrupt(path string) (string, error) {
	base := fmt.Sprintf("%s.corrupt-%d", path, now().Unix())
	dst := base
	for n := 1; ; n++ {
		if _, err := os.Lstat(dst); errors.Is(err, fs.ErrNotExist) {
			break
		}
		if n > 100 {
			return "", fmt.Errorf("too many corrupt backups for %s", path)
		}
		dst = fmt.Sprintf("%s-%d", base, n)
	}
	if err := os.Rename(path, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// Save 原子写清单。
func Save(skillsDir string, m *Manifest) error {
	if m == nil {
		return errs.New(errs.CodeInternal, "nil manifest")
	}
	out := Manifest{SchemaVersion: m.SchemaVersion, Skills: m.Skills}
	if out.SchemaVersion == 0 {
		out.SchemaVersion = SchemaVersion
	}
	if out.Skills == nil {
		out.Skills = map[string]*Entry{}
	}
	data, err := json.MarshalIndent(&out, "", "  ")
	if err != nil {
		return errs.Wrap(errs.CodeInternal, err, "encode manifest")
	}
	data = append(data, '\n')

	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		return errs.Wrap(errs.CodeDisk, err, "create skills dir %s", skillsDir)
	}
	path := filepath.Join(skillsDir, FileName)
	tmp, err := os.CreateTemp(skillsDir, FileName+".tmp-*")
	if err != nil {
		return errs.Wrap(errs.CodeDisk, err, "create temp manifest")
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return errs.Wrap(errs.CodeDisk, err, "write temp manifest")
	}
	if err := tmp.Chmod(0o644); err != nil && runtime.GOOS != "windows" {
		return errs.Wrap(errs.CodeDisk, err, "chmod temp manifest")
	}
	if err := tmp.Sync(); err != nil {
		return errs.Wrap(errs.CodeDisk, err, "sync temp manifest")
	}
	if err := tmp.Close(); err != nil {
		return errs.Wrap(errs.CodeDisk, err, "close temp manifest")
	}
	if err := os.Rename(tmpName, path); err != nil {
		return errs.Wrap(errs.CodeDisk, err, "replace manifest %s", path)
	}
	ok = true
	syncDir(skillsDir)
	return nil
}

// syncDir 尽力 fsync 目录，使 rename 持久化（Windows 不支持，忽略错误）。
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
