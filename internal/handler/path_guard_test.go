package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestValidateLocalPath_RejectsUnsafePaths 覆盖飞牛文档列出的常见绕过。
func TestValidateLocalPath_RejectsUnsafePaths(t *testing.T) {
	tmp := t.TempDir()
	allowed := filepath.Join(tmp, "allowed")
	if err := os.MkdirAll(allowed, 0o755); err != nil {
		t.Fatal(err)
	}
	roots := []string{allowed}

	bad := []string{
		"/etc/passwd",
		"/etc",
		"/",
		"/tmp",
		"../outside",
		filepath.Join(allowed, "..", "outside"),
		"%2e%2e%2fetc%2fpasswd",
	}
	for _, p := range bad {
		if _, err := validateLocalPath(p, roots); err == nil {
			t.Errorf("validateLocalPath(%q) 应拒绝，实际放行", p)
		}
	}

	good, err := validateLocalPath(allowed, roots)
	if err != nil {
		t.Fatalf("allow root 应通过: %v", err)
	}
	if good != allowed {
		t.Fatalf("canonical = %q, want %q", good, allowed)
	}
}

// TestValidateLocalPath_RejectsPrefixSpoof 验证 /vol1/share-other 不能借 /vol1/share 放行。
func TestValidateLocalPath_RejectsPrefixSpoof(t *testing.T) {
	tmp := t.TempDir()
	share := filepath.Join(tmp, "vol1", "share")
	other := filepath.Join(tmp, "vol1", "share-other")
	for _, d := range []string{share, other} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := validateLocalPath(other, []string{share}); err == nil {
		t.Fatal("share-other 不应被 share 授权放行")
	}
}

// TestValidateLocalPath_RejectsSymlinkEscape 验证符号链接指向授权目录外时被拒绝。
func TestValidateLocalPath_RejectsSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 符号链接需要额外权限，跳过")
	}
	tmp := t.TempDir()
	allowed := filepath.Join(tmp, "allowed")
	outside := filepath.Join(tmp, "outside")
	for _, d := range []string{allowed, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(allowed, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("无法创建符号链接: %v", err)
	}
	if _, err := validateLocalPath(link, []string{allowed}); err == nil {
		t.Fatal("指向授权目录外的符号链接应被拒绝")
	}
}

// TestValidateWritablePath 验证写入目标（任务目录、映射目录）的父目录边界。
func TestValidateWritablePath(t *testing.T) {
	tmp := t.TempDir()
	allowed := filepath.Join(tmp, "allowed")
	outside := filepath.Join(tmp, "outside")
	for _, d := range []string{allowed, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	good := filepath.Join(allowed, "new-dir")
	if _, err := validateWritablePath(good, []string{allowed}); err != nil {
		t.Fatalf("授权根下的新目录应通过: %v", err)
	}
	if _, err := validateWritablePath(filepath.Join(outside, "new-dir"), []string{allowed}); err == nil {
		t.Fatal("授权目录外的写入目标应被拒绝")
	}
}

// TestHandleLocalDirList_FnOSDefaultStrict_SystemDirs 验证 fNOS 默认严格模式下系统目录不可浏览。
func TestHandleLocalDirList_FnOSDefaultStrict_SystemDirs(t *testing.T) {
	t.Setenv("TRIM_DATA_ACCESSIBLE_PATHS", "")
	t.Setenv("TRIM_DATA_SHARE_PATHS", "")
	t.Setenv("FNOS_APP_DATA_DIR", t.TempDir())
	t.Setenv("FASTSTRM_FNOS_ALLOW_OUTSIDE_PATHS", "")

	for _, root := range []string{"/", "/etc", "/tmp"} {
		req := httptest.NewRequest(http.MethodGet, "/?root="+root, nil)
		w := httptest.NewRecorder()
		HandleLocalDirList(DirectoryDeps{})(w, req)
		var resp map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if resp["code"] != float64(403) {
			t.Errorf("root=%q code=%v, want 403 (body=%s)", root, resp["code"], w.Body.String())
		}
	}
}
