// Package version 保存构建信息，由 goreleaser 通过 -ldflags -X 注入。
package version

var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)
