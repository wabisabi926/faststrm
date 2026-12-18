package handler

// 统一的本地路径守卫：fNOS 下所有接受本地路径的接口都必须经过这里。
// 目标：规范化路径、解析符号链接、按完整目录边界校验，拒绝宿主系统目录。

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// fnOSVolumeRootRe 只接受飞牛真实的存储卷路径，如 /vol1、/volume2。
// 不能只 startsWith("/vol")，否则 /volume-fake 也会被放行。
var fnOSVolumeRootRe = regexp.MustCompile(`^/(vol|volume)\d+(?:/|$)`)

// isSystemPath 判断是否为宿主系统目录。只拒绝精确系统目录和明确敏感前缀，
// 不拒绝 /var/apps、/tmp/<app-owned> 这类应用合法目录。
func isSystemPath(p string) bool {
	p = filepath.Clean(p)
	if filepath.Dir(p) == p {
		return true // "/" 或 "C:\" 等文件系统根
	}
	switch p {
	case "/", "/etc", "/tmp", "/proc", "/sys", "/dev", "/boot", "/root", "/home", "/var":
		return true
	}
	for _, prefix := range []string{"/etc/", "/proc/", "/sys/", "/dev/", "/root/"} {
		if strings.HasPrefix(filepath.ToSlash(p), prefix) {
			return true
		}
	}
	return false
}

// isAppOwnedPath 判断路径是否位于应用自有目录内。
func isAppOwnedPath(p string) bool {
	abs, err := filepath.Abs(p)
	if err != nil {
		return false
	}
	for _, base := range []string{
		os.Getenv("TRIM_PKGVAR"),
		os.Getenv("FNOS_APP_DATA_DIR"),
		os.Getenv("FNOS_APP_CONFIG_DIR"),
		os.Getenv("DATA_DIR"),
		os.Getenv("CONFIG_DIR"),
		"/app_data/faststrm",
	} {
		base = strings.TrimSpace(base)
		if base == "" {
			continue
		}
		absBase, err := filepath.Abs(base)
		if err != nil {
			continue
		}
		if pathWithinRoot(absBase, abs) {
			return true
		}
	}
	return false
}

// canonicalAllowedRoots 归一化允许根：
//   - 过滤系统目录；
//   - fNOS 下只保留 /vol* /volume* 存储卷或应用自有目录；
//   - 解析符号链接并要求目录真实存在。
func canonicalAllowedRoots(roots []string) []string {
	out := []string{}
	for _, raw := range roots {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if isSystemPath(raw) {
			continue
		}
		if detectFnOS() && !fnOSVolumeRootRe.MatchString(filepath.ToSlash(raw)) && !isAppOwnedPath(raw) {
			continue
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(abs)
		if err != nil || !isDir(real) {
			continue
		}
		out = appendUnique(out, real)
	}
	return out
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// validateLocalPath 校验用户传入的本地路径，返回规范化后的真实路径。
func validateLocalPath(raw string, allowedRoots []string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("路径不能为空")
	}
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("路径包含非法字符")
	}
	if hasDotDotSegment(raw) {
		return "", fmt.Errorf("路径包含 .. 目录穿越")
	}
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return "", fmt.Errorf("路径非法: %w", err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("路径不可访问: %w", err)
	}
	if isSystemPath(real) {
		return "", fmt.Errorf("系统目录不可访问")
	}
	for _, root := range canonicalAllowedRoots(allowedRoots) {
		if pathWithinRoot(root, real) {
			return real, nil
		}
	}
	return "", fmt.Errorf("路径不在允许范围内")
}

// validateWritablePath 校验写入目标：父目录必须在允许范围内，文件名本身不得穿越。
func validateWritablePath(raw string, allowedRoots []string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("路径不能为空")
	}
	if strings.ContainsRune(raw, 0) || hasDotDotSegment(raw) {
		return "", fmt.Errorf("路径非法")
	}
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return "", fmt.Errorf("路径非法: %w", err)
	}
	// 目录已存在时直接按完整路径校验（映射根通常属于这一类）。
	if real, err := filepath.EvalSymlinks(abs); err == nil && !isSystemPath(real) {
		for _, root := range canonicalAllowedRoots(allowedRoots) {
			if pathWithinRoot(root, real) {
				return real, nil
			}
		}
	}
	parent := filepath.Dir(abs)
	realParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return "", fmt.Errorf("父目录不可访问: %w", err)
	}
	if isSystemPath(realParent) {
		return "", fmt.Errorf("系统目录不可写入")
	}
	for _, root := range canonicalAllowedRoots(allowedRoots) {
		if pathWithinRoot(root, realParent) {
			return filepath.Join(realParent, filepath.Base(abs)), nil
		}
	}
	return "", fmt.Errorf("写入路径不在允许范围内")
}
