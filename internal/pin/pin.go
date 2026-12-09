//go:build pin

// Package pin 仅用于在骨架阶段把依赖版本锁定在 go.mod 中（兼容 Go 1.24）。
// 业务代码引用这些依赖后可删除本文件。
package pin

import (
	_ "github.com/gofrs/flock"
	_ "github.com/polarismesh/polaris-go/api"
	_ "github.com/polarismesh/specification/source/go/api/v1/skill_manage"
	_ "google.golang.org/grpc"
	_ "gopkg.in/yaml.v3"
)
