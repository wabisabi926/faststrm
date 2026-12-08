package strmutil

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestRemoveEmptyParentsUpTo_DeletesUntilBoundary 从最深处向上删空目录，边界目录本身保留
func TestRemoveEmptyParentsUpTo_DeletesUntilBoundary(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}

	n := RemoveEmptyParentsUpTo(deep, []string{root})
	if n != 3 {
		t.Fatalf("应删除 3 层空目录，got %d", n)
	}
	if _, err := os.Stat(deep); !os.IsNotExist(err) {
		t.Fatalf("最深层应已删除")
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("边界目录不应被删除: %v", err)
	}
}

// TestRemoveEmptyParentsUpTo_StopsAtNonEmpty 遇到非空目录停止，且不删除该目录
func TestRemoveEmptyParentsUpTo_StopsAtNonEmpty(t *testing.T) {
	root := t.TempDir()
	keep := filepath.Join(root, "keep")
	deep := filepath.Join(keep, "x", "y")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	// keep 目录里放一个文件，阻止向上删除
	if err := os.WriteFile(filepath.Join(keep, "poster.jpg"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	n := RemoveEmptyParentsUpTo(deep, []string{root})
	if n != 2 {
		t.Fatalf("应只删除 x/y 两层，got %d", n)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("非空目录不应被删除: %v", err)
	}
}

// TestRemoveEmptyParentsUpTo_NoBoundaryNoDelete 没有可用边界时一律不删（防误删到盘根）
func TestRemoveEmptyParentsUpTo_NoBoundaryNoDelete(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if n := RemoveEmptyParentsUpTo(deep, nil); n != 0 {
		t.Fatalf("无边界不应删除任何目录，got %d", n)
	}
	if n := RemoveEmptyParentsUpTo(deep, []string{"", "  "}); n != 0 {
		t.Fatalf("空边界不应删除任何目录，got %d", n)
	}
	if _, err := os.Stat(deep); err != nil {
		t.Fatalf("目录应保留: %v", err)
	}
}

// TestRemoveEmptyParentsUpTo_OutsideBoundaryNoDelete 目录不在边界之下时不删（配置异常保护）
func TestRemoveEmptyParentsUpTo_OutsideBoundaryNoDelete(t *testing.T) {
	base := t.TempDir()
	other := filepath.Join(base, "other")
	deep := filepath.Join(other, "a")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(base, "unrelated")
	if err := os.MkdirAll(unrelated, 0o755); err != nil {
		t.Fatal(err)
	}

	if n := RemoveEmptyParentsUpTo(deep, []string{unrelated}); n != 0 {
		t.Fatalf("越界时不应删除，got %d", n)
	}
	if _, err := os.Stat(deep); err != nil {
		t.Fatalf("目录应保留: %v", err)
	}
}

// TestRemoveEmptyParentsUpTo_MultipleBoundaries 多个边界时，命中任一即停
func TestRemoveEmptyParentsUpTo_MultipleBoundaries(t *testing.T) {
	base := t.TempDir()
	rootA := filepath.Join(base, "mediaA")
	rootB := filepath.Join(base, "mediaB")
	deep := filepath.Join(rootB, "剧集", "S01")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rootA, 0o755); err != nil {
		t.Fatal(err)
	}

	n := RemoveEmptyParentsUpTo(deep, []string{rootA, rootB})
	if n != 2 {
		t.Fatalf("应删除 S01/剧集 两层，got %d", n)
	}
	if _, err := os.Stat(rootB); err != nil {
		t.Fatalf("命中的边界目录应保留: %v", err)
	}
}

// TestNormalizeExt 扩展名规范化（此前 handler 与 task 各一份，现统一）
func TestNormalizeExt(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{".mkv", ".mkv"},
		{"mkv", ".mkv"},
		{"MKV", ".MKV"}, // 只补点，不改大小写（调用方自行 ToLower）
		{"file.mkv", ".file.mkv"},
	}
	for _, c := range cases {
		if got := NormalizeExt(c.in); got != c.want {
			t.Fatalf("NormalizeExt(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestRemoveEmptyTreeUpTo_DeletesTreeAndStopsAtNonEmptyParent 自底向上删空子目录与自身，向上遇到非空父目录停止
func TestRemoveEmptyTreeUpTo_DeletesTreeAndStopsAtNonEmptyParent(t *testing.T) {
	root := t.TempDir()
	library := filepath.Join(root, "Library")
	series := filepath.Join(library, "Series")
	if err := os.MkdirAll(filepath.Join(series, "Season 01"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(series, "Season 02"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(library, "keep.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if n := RemoveEmptyTreeUpTo(series, []string{root}); n != 3 {
		t.Fatalf("应删除 2 个空季目录 + 剧目录，got %d", n)
	}
	for _, p := range []string{filepath.Join(series, "Season 01"), filepath.Join(series, "Season 02"), series} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("空目录应已删除: %s", p)
		}
	}
	for _, p := range []string{library, filepath.Join(library, "keep.txt"), root} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("非空父目录/边界不应被删除: %s err=%v", p, err)
		}
	}
}

// TestRemoveEmptyTreeUpTo_ContinuesUpwardWhenParentsEmpty 起点被删后继续向上清理空父目录至边界
func TestRemoveEmptyTreeUpTo_ContinuesUpwardWhenParentsEmpty(t *testing.T) {
	root := t.TempDir()
	series := filepath.Join(root, "Library", "Series")
	if err := os.MkdirAll(filepath.Join(series, "Season 01"), 0o755); err != nil {
		t.Fatal(err)
	}

	if n := RemoveEmptyTreeUpTo(series, []string{root}); n != 3 {
		t.Fatalf("应删除 Season 01 / Series / Library 三层，got %d", n)
	}
	if _, err := os.Stat(filepath.Join(root, "Library")); !os.IsNotExist(err) {
		t.Fatalf("空父目录 Library 应已删除")
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("边界目录不应被删除: %v", err)
	}
}

// TestRemoveEmptyTreeUpTo_KeepsUnmanagedFiles 含未托管文件的目录与父目录必须保留
func TestRemoveEmptyTreeUpTo_KeepsUnmanagedFiles(t *testing.T) {
	root := t.TempDir()
	series := filepath.Join(root, "Series")
	season := filepath.Join(series, "Season 01")
	if err := os.MkdirAll(season, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(series, "Season 02"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(season, "poster.jpg"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	if n := RemoveEmptyTreeUpTo(series, []string{root}); n != 1 {
		t.Fatalf("只应删除空的 Season 02，got %d", n)
	}
	for _, p := range []string{series, season, filepath.Join(season, "poster.jpg")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("含未托管文件的目录不应被删除: %s err=%v", p, err)
		}
	}
}

// TestRemoveEmptyTreeUpTo_BoundaryAndNoBoundary 边界目录本身不删；无边界时一律不删
func TestRemoveEmptyTreeUpTo_BoundaryAndNoBoundary(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if n := RemoveEmptyTreeUpTo(root, []string{root}); n != 0 {
		t.Fatalf("边界目录不应被删除，got %d", n)
	}
	if n := RemoveEmptyTreeUpTo(deep, nil); n != 0 {
		t.Fatalf("无边界不应删除，got %d", n)
	}
	if n := RemoveEmptyTreeUpTo(deep, []string{"", "  "}); n != 0 {
		t.Fatalf("空边界不应删除，got %d", n)
	}
	if _, err := os.Stat(deep); err != nil {
		t.Fatalf("目录应保留: %v", err)
	}
}

// TestRemoveEmptyTreeUpTo_SkipsTrashAndSymlink 回收站目录与符号链接目录不参与清理
func TestRemoveEmptyTreeUpTo_SkipsTrashAndSymlink(t *testing.T) {
	root := t.TempDir()
	series := filepath.Join(root, "Series")
	trash := filepath.Join(series, TrashDirName)
	if err := os.MkdirAll(trash, 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(root, filepath.Join(series, "linked")); err != nil {
			t.Fatal(err)
		}
	}

	if n := RemoveEmptyTreeUpTo(series, []string{root}); n != 0 {
		t.Fatalf("回收站/符号链接场景不应删除任何目录，got %d", n)
	}
	for _, p := range []string{series, trash} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("目录应保留: %s err=%v", p, err)
		}
	}
}
