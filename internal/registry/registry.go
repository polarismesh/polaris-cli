// Package registry 是对 polaris-go SkillAPI 的薄封装，向命令层暴露稳定接口。
//
// 契约（由 lead 定义，实现方不得修改导出签名；需要变更请联系 lead）：
//   - 所有方法返回的错误必须是 *errs.Error，并按下表映射 SDK 错误码：
//     ErrCodeUnauthorized                 -> AUTH_FAILED
//     ErrCodeSkillNotFound                -> NOT_FOUND
//     ErrCodeAPIInvalidArgument           -> INVALID_ARGUMENT
//     ErrCodeSkillPackageInvalid          -> PACKAGE_INVALID
//     ErrCodeNetworkError/ConnectError/
//     RpcError/RpcTimeout/APITimeoutError -> NETWORK_ERROR
//     ErrCodeDiskError                    -> DISK_ERROR
//     其它                                -> SERVER_ERROR
//     且 errs.Error.SDKCode 填 SDK 错误码名称。
//   - 实现不得在 cwd 写任何文件、不得监听端口（关闭 statReporter，重定向全部持久化目录）。
//   - 实现不得把 token 写入日志、错误信息或输出。
package registry

// SearchRequest 是搜索参数。
type SearchRequest struct {
	Namespace string
	Keyword   string
	Tag       string
	OrderBy   string // "" | "download_count" | "mtime"
	OrderType string // "" | "desc" | "asc"
	Offset    uint32
	Limit     uint32
}

// SkillSummary 是搜索结果条目（仅 published 且有 activeVersion 的 Skill）。
type SkillSummary struct {
	Namespace     string   `json:"namespace"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Tags          []string `json:"tags,omitempty"`
	ActiveVersion string   `json:"activeVersion"`
	LatestVersion string   `json:"latestVersion,omitempty"`
	Owner         string   `json:"owner,omitempty"`
	Scope         string   `json:"scope,omitempty"`
	DownloadCount int64    `json:"downloadCount"`
	ModifyTime    string   `json:"modifyTime,omitempty"`
}

// SearchResult 是搜索结果。Total 为服务端匹配总数（非当前页数量）。
type SearchResult struct {
	Total uint32         `json:"total"`
	Items []SkillSummary `json:"items"`
}

// SkillVersion 是解析后的某个具体 published 版本。
type SkillVersion struct {
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	ActiveVersion string `json:"activeVersion"`
	Description   string `json:"description,omitempty"`
	ContentDigest string `json:"contentDigest,omitempty"` // 服务端 StorageInfo.ContentDigest，可能为空
}

// Package 是 SDK 下载、校验、解压到 CLI 缓存后的 Skill。
// Dir 下的内容是 SDK 管理的不可变缓存，调用方只能读取/复制，不得修改。
type Package struct {
	Namespace string
	Name      string
	Version   string
	// RootDir 是包含 SKILL.md 的目录（SDK InstalledSkill.Dir + path.Dir(EntryFile)），绝对路径。
	RootDir string
	// Digest 是 SDK 计算的下载 ZIP 的 sha256（hex）。
	Digest   string
	CacheHit bool
}

// Client 是命令层使用的 Registry 接口。实现见 sdk.go；测试可用 registrytest.Fake。
type Client interface {
	// Ping 用最轻量的只读请求（GetSkillListResult limit=1）校验连通性与 token。
	Ping(namespace string) error
	// Search 搜索 published Skill。
	Search(req SearchRequest) (*SearchResult, error)
	// Resolve 解析版本：version 为空表示当前 activeVersion；非空则校验该版本存在且已发布。
	Resolve(namespace, name, version string) (*SkillVersion, error)
	// Fetch 通过 SDK SkillAPI.Install 下载并解压具体版本到 cacheDir（version 必须非空）。
	Fetch(namespace, name, version, cacheDir string) (*Package, error)
	// Close 释放 SDK 资源；可重复调用。
	Close()
}
