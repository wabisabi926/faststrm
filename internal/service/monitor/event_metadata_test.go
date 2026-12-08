package monitor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/client115"
)

func newMetadataTestMonitor(downloadExts, strmExts []string) *Monitor {
	m := &Monitor{}
	m.SetAppSettingsFn(func() *model.Settings {
		return &model.Settings{
			StrmExtensions:     strmExts,
			DownloadExtensions: downloadExts,
		}
	})
	return m
}

func TestIsDownloadExtFile(t *testing.T) {
	m := newMetadataTestMonitor(
		[]string{"srt", "ass", "nfo", "jpg"},
		[]string{"mkv", "mp4", "iso", "m2ts"},
	)
	cases := []struct {
		name string
		want bool
	}{
		{"电影.srt", true},
		{"电影.ass", true},
		{"电影.nfo", true},
		{"海报.jpg", true},
		{"电影.mkv", false},  // STRM 扩展名优先
		{"电影.iso", false},  // ISO 生成 STRM
		{"电影.m2ts", false}, // 原盘流生成 STRM
		{"无扩展名", false},
		{"", false},
	}
	for _, c := range cases {
		if got := m.isDownloadExtFile(c.name); got != c.want {
			t.Fatalf("isDownloadExtFile(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestIsDownloadExtFile_StrmPriority(t *testing.T) {
	// 同时出现在两个列表：按 STRM 处理
	m := newMetadataTestMonitor([]string{"srt", "mkv"}, []string{"mkv"})
	if m.isDownloadExtFile("电影.mkv") {
		t.Fatal("扩展名同时命中时应优先按 STRM 处理")
	}
}

func TestIsDownloadExtFile_NoSettingsFn(t *testing.T) {
	m := &Monitor{}
	if m.isDownloadExtFile("电影.srt") {
		t.Fatal("未注入设置时应返回 false（功能关闭）")
	}
}

func TestDownloadMetadataFile_ValidatesLength(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("abc"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	localPath := filepath.Join(dir, "movie.srt")
	if _, err := downloadMetadataFile(context.Background(), srv.URL, "", dir, localPath, 4); err == nil {
		t.Fatal("length mismatch should fail")
	}
	if _, err := os.Stat(localPath); !os.IsNotExist(err) {
		t.Fatalf("failed download must not leave file, err=%v", err)
	}

	if err := os.WriteFile(localPath, []byte("user-edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	written, err := downloadMetadataFile(context.Background(), srv.URL, "", dir, localPath, 3)
	if err != nil {
		t.Fatal(err)
	}
	if written != 3 {
		t.Fatalf("written=%d, want 3", written)
	}
	data, err := os.ReadFile(localPath)
	if err != nil || string(data) != "abc" {
		t.Fatalf("downloaded content=%q err=%v", data, err)
	}
	backup, err := os.ReadFile(localPath + ".bak")
	if err != nil || string(backup) != "user-edit" {
		t.Fatalf("original file should be backed up, got %q err=%v", backup, err)
	}
}

// TestEnqueueMetadataSync_QueueFullDoesNotDrop 验证 Issue #5：
// 队列只剩 2 个 worker 时批量投递 6 个辅助文件，不能再静默丢弃后 4 个。
func TestEnqueueMetadataSync_QueueFullDoesNotDrop(t *testing.T) {
	oldTimeout := metadataEnqueueTimeout
	metadataEnqueueTimeout = 100 * time.Millisecond
	defer func() { metadataEnqueueTimeout = oldTimeout }()

	m := &Monitor{}
	var calls atomic.Int32
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	m.metadataSyncFn = func(_ context.Context, _ string, _ client115.LifeEventItem, localDir string, _ *client115.LifeClient) (string, error) {
		n := calls.Add(1)
		if n <= 2 {
			started <- struct{}{}
			<-release
		}
		return localDir, nil
	}

	localDir := t.TempDir()
	for i := 0; i < 6; i++ {
		m.enqueueMetadataSync(context.Background(), "acc",
			client115.LifeEventItem{FileName: "x.srt"}, localDir, nil)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("前两个异步 worker 未启动")
		}
	}
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() < 6 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := calls.Load(); got != 6 {
		t.Fatalf("辅助文件同步次数 = %d, want 6（队列满不得静默丢弃）", got)
	}
}
