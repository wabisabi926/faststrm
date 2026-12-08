package strmutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// RemoveEmptyParentsUpTo 从 dir 开始向上逐级删除空目录，返回删除数量。
//
// 停止条件（任一命中即停）：
//  1. 当前目录命中 stopAt 中的任一边界目录
//  2. 当前目录已不在任何边界目录之下（防御：配置异常时宁可少删，也不删到盘根）
//  3. os.Remove 失败（目录非空 / 无权限）
//
// 为什么要有这个函数：此前 task、monitor、emby 各写一份「向上删空目录」，
// 三份的边界判定各不相同——task 用字符串前缀校验，emby 用 normalizePath 逐级比对，
// monitor 用 map 精确比对且**没有做 Windows 大小写归一化**（D:\Media 与 d:\media
// 判不出边界，可能一路删到盘根）。合并后统一按 filepath.Abs + Clean 归一，
// Windows 下大小写不敏感比较。
//
// 调用方无需改动：三个包各自保留同名 wrapper，仅把实现委托到这里。
func RemoveEmptyParentsUpTo(dir string, stopAt []string) int {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return 0
	}
	stops := normalizeStops(stopAt)
	// 没有可用边界时一律不删：宁可留下空目录，也不能在配置异常时递归删到盘根
	if len(stops) == 0 {
		return 0
	}

	cur := filepath.Clean(abs)
	removed := 0
	for {
		if isStopDir(cur, stops) {
			break
		}
		if !isUnderAnyStop(cur, stops) {
			break
		}
		if err := os.Remove(cur); err != nil {
			break
		}
		removed++
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return removed
}

// RemoveEmptyTreeUpTo 自底向上删除 dir 目录树内的空子目录，再尝试删除 dir 本身；
// 若 dir 已被删除，继续从父目录向上清理空目录，直到 stopAt 边界（边界本身保留）。
//
// 与 RemoveEmptyParentsUpTo 的区别：后者只沿父链向上，空子目录会让整条链提前停止。
// 典型场景：删除整剧目录后内部还残留空 Season 目录，剧目录本身因非空而无法被删除。
//
// 安全约束：
//   - 只删空目录（os.Remove 遇到非空目录必然失败），有未托管文件的目录自动保留；
//   - 无边界 / 目录不在任何边界之下时直接返回 0，不删到盘根；
//   - 跳过符号链接目录与回收站目录，边界目录本身永不删除。
func RemoveEmptyTreeUpTo(dir string, stopAt []string) int {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return 0
	}
	stops := normalizeStops(stopAt)
	if len(stops) == 0 {
		return 0
	}
	cur := filepath.Clean(abs)
	if isStopDir(cur, stops) || !isUnderAnyStop(cur, stops) {
		return 0
	}

	// 先收集目录再按深度降序删除：WalkDir 遍历过程中删除子目录会打断遍历。
	var dirs []string
	_ = filepath.WalkDir(cur, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return filepath.SkipDir
		}
		if p != cur && d.Name() == TrashDirName {
			return filepath.SkipDir
		}
		dirs = append(dirs, p)
		return nil
	})
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })

	removed := 0
	for _, d := range dirs {
		if isStopDir(d, stops) || !isUnderAnyStop(d, stops) {
			continue
		}
		if err := os.Remove(d); err == nil {
			removed++
		}
	}
	// 起点目录若已被删除，继续向上清理它留下的空父目录。
	if _, statErr := os.Stat(cur); os.IsNotExist(statErr) {
		removed += RemoveEmptyParentsUpTo(filepath.Dir(cur), stops)
	}
	return removed
}

// normalizeStops 归一化边界目录列表；空项与无法解析的项直接丢弃。
func normalizeStops(stopAt []string) []string {
	stops := make([]string, 0, len(stopAt))
	for _, s := range stopAt {
		if strings.TrimSpace(s) == "" {
			continue
		}
		if sa, aerr := filepath.Abs(s); aerr == nil {
			stops = append(stops, filepath.Clean(sa))
		}
	}
	return stops
}

// pathKey 归一化路径用于比较：Windows 下大小写不敏感
func pathKey(p string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

func isStopDir(cur string, stops []string) bool {
	k := pathKey(cur)
	for _, s := range stops {
		if k == pathKey(s) {
			return true
		}
	}
	return false
}

func isUnderAnyStop(cur string, stops []string) bool {
	k := pathKey(cur)
	sep := string(filepath.Separator)
	for _, s := range stops {
		if strings.HasPrefix(k, pathKey(s)+sep) {
			return true
		}
	}
	return false
}
