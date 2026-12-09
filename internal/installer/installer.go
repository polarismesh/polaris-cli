// Package installer 把 SDK 缓存中的 Skill 落到 Agent 的 skills 目录，并维护清单。
//
// 契约（由 lead 定义，实现方不得修改导出签名；需要变更请联系 lead）：
//
//	布局：<skillsDir>/<name>/SKILL.md ...  （Agent 直接读取）
//	锁：  <skillsDir>/.airegistry.lock（gofrs/flock），等待上限 LockTimeout，超时返回 LOCKED
//	安装（Install）：
//	  1. 加锁；Load 清单
//	  2. 冲突检查：<skillsDir>/<name> 已存在但清单无记录 -> CONFLICT（Force 时覆盖）；
//	     清单有同名但 namespace 不同 -> CONFLICT（Force 时覆盖）
//	  3. 复制 pkg.RootDir 全部常规文件到 <skillsDir>/.airegistry-staging-<随机>/（排除 .polaris-skill.json；
//	     拒绝符号链接；保留可执行位；目录 0755、文件 0644/0755）
//	  4. 校验 staging 中存在 SKILL.md；计算 TreeDigest
//	  5. 原子替换：旧目录 rename 为 .airegistry-backup-<随机>，staging rename 为 <name>；
//	     任一步失败则回滚（backup rename 回原位）并清理 staging；成功后删除 backup
//	  6. 更新清单并 Save；Save 失败要回滚目录替换
//	  7. 任何失败都不得留下 staging/backup 残留，旧版本保持可用
//	卸载（Uninstall）：只删除清单中有记录的目录（先 rename 为 .airegistry-trash-<随机> 再 RemoveAll），再更新清单；
//	  无记录 -> NOT_FOUND
//	完整性（Check）：重新计算 TreeDigest 与清单比对：ok / modified / missing
//	TreeDigest：sha256，按相对路径（/ 分隔）排序，逐文件写入 path、mode&0111!=0、size、sha256(content)；
//	  排除以 ".airegistry-" 开头的条目
package installer

import (
	"time"

	"github.com/polarismesh/airegistry-cli/internal/manifest"
	"github.com/polarismesh/airegistry-cli/internal/registry"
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
	panic("TODO(agent: local-install)")
}

// Uninstall 卸载清单中的 Skill，返回被删除的记录。
func (i *Installer) Uninstall(name string) (*manifest.Entry, error) {
	panic("TODO(agent: local-install)")
}

// List 返回清单全部记录（按 name 排序）。只读，不加锁。
func (i *Installer) List() ([]*manifest.Entry, error) {
	panic("TODO(agent: local-install)")
}

// Check 返回某条记录的完整性状态。
func (i *Installer) Check(e *manifest.Entry) (Status, error) {
	panic("TODO(agent: local-install)")
}

// TreeDigest 计算目录内容摘要（规则见包注释）。
func TreeDigest(dir string) (string, error) {
	panic("TODO(agent: local-install)")
}
