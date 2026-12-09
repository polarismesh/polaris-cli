// Package manifest 维护 skills 目录下的本地安装清单。
//
// 契约（由 lead 定义，实现方不得修改导出签名；需要变更请联系 lead）：
//
//	文件：<skillsDir>/.airegistry-manifest.json，权限 0644（不含任何密钥）
//	写入：临时文件 + fsync + rename 原子替换
//	读取：文件不存在 -> 空清单；JSON 损坏 -> 备份为 .airegistry-manifest.json.corrupt-<unix秒> 并返回 DISK_ERROR，
//	      不自动重建（避免误认管理权）
//	主键：Skill 目录名（= Skill name）
//	并发：调用方须先持有 installer 的目录锁再 Load/Save
package manifest

import "time"

const (
	FileName      = ".airegistry-manifest.json"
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

// Load 读取清单。
func Load(skillsDir string) (*Manifest, error) {
	panic("TODO(agent: local-install)")
}

// Save 原子写清单。
func Save(skillsDir string, m *Manifest) error {
	panic("TODO(agent: local-install)")
}
