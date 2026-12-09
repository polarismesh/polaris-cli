// Package output 负责命令结果输出：人类可读文本或 --json 信封。
//
// 约定：
//   - --json 模式下 stdout 只输出一个 JSON 对象（Envelope），以换行结尾；
//   - 日志、进度、提示一律写 stderr；
//   - 任何输出都不得包含 token。
package output

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/polarismesh/airegistry-cli/internal/errs"
)

// Envelope 是 --json 输出的顶层结构。
type Envelope struct {
	OK      bool        `json:"ok"`
	Command string      `json:"command"`
	Data    interface{} `json:"data,omitempty"`
	Error   *ErrorBody  `json:"error,omitempty"`
}

// ErrorBody 是错误输出结构。
type ErrorBody struct {
	Code    errs.Code `json:"code"`
	Message string    `json:"message"`
	SDKCode string    `json:"sdkCode,omitempty"`
	Hint    string    `json:"hint,omitempty"`
}

// Printer 封装输出目标与模式。
type Printer struct {
	JSON bool
	Out  io.Writer // stdout
	Err  io.Writer // stderr
}

// Success 输出成功结果。human 为 nil 时人类模式下不输出任何内容。
// data 会原样作为 JSON 的 data 字段；human 用于人类可读输出（写到 p.Out）。
func (p *Printer) Success(command string, data interface{}, human func(w io.Writer)) error {
	if p.JSON {
		return p.writeJSON(Envelope{OK: true, Command: command, Data: data})
	}
	if human != nil {
		human(p.Out)
	}
	return nil
}

// Failure 输出失败结果。data 可选（如批量操作的逐项结果）。
func (p *Printer) Failure(command string, err error, data interface{}) {
	e := errs.From(err)
	if e == nil {
		return
	}
	if p.JSON {
		_ = p.writeJSON(Envelope{OK: false, Command: command, Data: data, Error: &ErrorBody{
			Code: e.Code, Message: e.Message, SDKCode: e.SDKCode, Hint: e.Hint,
		}})
		return
	}
	msg := e.Message
	if e.Cause != nil {
		msg = fmt.Sprintf("%s: %v", msg, e.Cause)
	}
	fmt.Fprintf(p.Err, "Error [%s]: %s\n", e.Code, msg)
	if e.Hint != "" {
		fmt.Fprintf(p.Err, "Hint: %s\n", e.Hint)
	}
}

// Infof 输出提示信息到 stderr（JSON 模式下同样写 stderr，不污染 stdout）。
func (p *Printer) Infof(format string, args ...interface{}) {
	fmt.Fprintf(p.Err, format+"\n", args...)
}

func (p *Printer) writeJSON(v interface{}) error {
	enc := json.NewEncoder(p.Out)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
