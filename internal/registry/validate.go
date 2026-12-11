package registry

import (
	"strings"

	"github.com/polarismesh/polaris-cli/internal/errs"
)

// ValidateSegment 校验 Skill 的 namespace/name/version 段，规则与 polaris-go
// validateSkillSegment 一致：非空、无首尾空白、不是 "." / ".."、不含 / \ : @ 和控制字符。
// field 用于错误信息（如 "name"）。不合法时返回 INVALID_ARGUMENT 的 *errs.Error。
func ValidateSegment(field, value string) error {
	if value == "" || strings.TrimSpace(value) != value {
		return errs.New(errs.CodeInvalidArgument,
			"skill %s must be non-empty and must not contain surrounding whitespace", field)
	}
	if value == "." || value == ".." || strings.ContainsAny(value, `/\:@`) {
		return errs.New(errs.CodeInvalidArgument,
			"skill %s %q is not a safe path segment (must not be '.'/'..' or contain '/', '\\', ':', '@')", field, value)
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return errs.New(errs.CodeInvalidArgument, "skill %s contains control characters", field)
		}
	}
	return nil
}
