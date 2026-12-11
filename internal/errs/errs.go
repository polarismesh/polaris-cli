// Package errs 定义 CLI 统一错误码、退出码与错误类型。
//
// 所有命令返回给 cli 层的错误都应是 *Error；非 *Error 的错误会被视为 INTERNAL。
package errs

import (
	"errors"
	"fmt"
)

// Code 是对外稳定的错误码（出现在 --json 输出的 error.code 中）。
type Code string

const (
	CodeInvalidArgument Code = "INVALID_ARGUMENT" // 参数错误
	CodeNotLoggedIn     Code = "NOT_LOGGED_IN"    // 未执行 login / 缺少 server 或 token
	CodeAuthFailed      Code = "AUTH_FAILED"      // token 无效或无权限
	CodeNotFound        Code = "NOT_FOUND"        // Skill/版本不存在、未发布、或本地未安装
	CodeNetwork         Code = "NETWORK_ERROR"    // 连接失败、超时
	CodeServer          Code = "SERVER_ERROR"     // 服务端返回其它错误
	CodePackageInvalid  Code = "PACKAGE_INVALID"  // 包不合法（SDK 校验失败、无 SKILL.md 等）
	CodeConflict        Code = "CONFLICT"         // 目标目录被非本 CLI 管理的内容占用、跨 namespace 同名等
	CodeLocked          Code = "LOCKED"           // 另一个 CLI 进程持有 skills 目录锁
	CodeDisk            Code = "DISK_ERROR"       // 本地文件读写失败
	CodePartialFailure  Code = "PARTIAL_FAILURE"  // 批量操作（update --all）部分失败
	CodeInternal        Code = "INTERNAL"         // 未分类错误
)

// ExitCode 返回错误码对应的进程退出码。
func (c Code) ExitCode() int {
	switch c {
	case CodeInvalidArgument:
		return 2
	case CodeNotLoggedIn, CodeAuthFailed:
		return 3
	case CodeNotFound:
		return 4
	case CodeNetwork:
		return 5
	case CodePackageInvalid:
		return 6
	case CodeConflict, CodeLocked, CodeDisk:
		return 7
	default:
		return 1
	}
}

// Error 是 CLI 统一错误类型。
type Error struct {
	Code    Code
	Message string
	// SDKCode 是 polaris-go 的数字错误码字符串（如 "2007" 即 ErrCodeUnauthorized），无则为空。
	SDKCode string
	// Hint 是给用户的下一步建议（可选）。
	Hint  string
	Cause error
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.Cause }

// New 创建错误。
func New(code Code, format string, args ...interface{}) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// Wrap 包装底层错误。
func Wrap(code Code, cause error, format string, args ...interface{}) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Cause: cause}
}

// WithHint 设置提示并返回自身。
func (e *Error) WithHint(hint string) *Error {
	e.Hint = hint
	return e
}

// From 把任意错误转成 *Error；nil 返回 nil，非 *Error 归为 INTERNAL。
func From(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: CodeInternal, Message: err.Error(), Cause: err}
}

// CodeOf 返回错误码；nil 返回空串。
func CodeOf(err error) Code {
	if e := From(err); e != nil {
		return e.Code
	}
	return ""
}
