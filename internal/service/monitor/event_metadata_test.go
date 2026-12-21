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
			Download:           model.DownloadSettings{AutoDownloadMetadata: true},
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
// 2 个 worker 忙时批量投递 6 个辅助文件，不能再静默丢弃后 4 个。
func TestEnqueueMetadataSync_QueueFullDoesNotDrop(t *testing.T) {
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
		if !m.enqueueMetadataSync("acc", client115.LifeEventItem{FileName: "x.srt"}, localDir, nil) {
			t.Fatalf("第 %d 个任务不应被拒绝", i+1)
		}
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

// TestEnqueueMetadataSync_NonBlockingBurst 事件循环只入队：worker 全忙时
// 连续投递 100 个任务也必须立即返回，不能像旧实现那样等 15 秒再同步下载。
func TestEnqueueMetadataSync_NonBlockingBurst(t *testing.T) {
	m := &Monitor{}
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	var calls atomic.Int32
	m.metadataSyncFn = func(_ context.Context, _ string, _ client115.LifeEventItem, localDir string, _ *client115.LifeClient) (string, error) {
		n := calls.Add(1)
		if n <= 2 {
			started <- struct{}{}
			<-release
		}
		return localDir, nil
	}

	localDir := t.TempDir()
	for i := 0; i < 2; i++ {
		if !m.enqueueMetadataSync("acc", client115.LifeEventItem{FileName: "first.srt"}, localDir, nil) {
			t.Fatal("first enqueue rejected")
		}
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("worker 未启动")
		}
	}

	start := time.Now()
	for i := 0; i < 100; i++ {
		if !m.enqueueMetadataSync("acc", client115.LifeEventItem{FileName: "burst.srt"}, localDir, nil) {
			t.Fatalf("burst 第 %d 个任务不应被拒绝", i+1)
		}
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("100 个任务入队耗时 %v，疑似仍被阻塞", elapsed)
	}
	close(release)

	deadline := time.Now().Add(5 * time.Second)
	for calls.Load() < 102 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := calls.Load(); got != 102 {
		t.Fatalf("辅助文件同步次数 = %d, want 102", got)
	}
}

// TestEnqueueMetadataSync_BacklogFullReturnsFalse 队列 + backlog 都满时必须
// 明确返回 false，让上层事件重试，而不是静默丢弃。
func TestEnqueueMetadataSync_BacklogFullReturnsFalse(t *testing.T) {
	oldQueue, oldBacklog := metadataQueueSize, metadataBacklogLimit
	metadataQueueSize, metadataBacklogLimit = 2, 1
	defer func() {
		metadataQueueSize, metadataBacklogLimit = oldQueue, oldBacklog
	}()

	m := &Monitor{}
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	m.metadataSyncFn = func(_ context.Context, _ string, _ client115.LifeEventItem, localDir string, _ *client115.LifeClient) (string, error) {
		started <- struct{}{}
		<-release
		return localDir, nil
	}
	localDir := t.TempDir()

	for i := 0; i < 2; i++ {
		if !m.enqueueMetadataSync("acc", client115.LifeEventItem{FileName: "busy.srt"}, localDir, nil) {
			t.Fatalf("第 %d 个任务应入队", i+1)
		}
	}
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("worker 未启动")
		}
	}
	if !m.enqueueMetadataSync("acc", client115.LifeEventItem{FileName: "c.srt"}, localDir, nil) {
		t.Fatal("第三个任务应进 jobs 通道")
	}
	if !m.enqueueMetadataSync("acc", client115.LifeEventItem{FileName: "d.srt"}, localDir, nil) {
		t.Fatal("第四个任务应进 jobs 通道")
	}
	if !m.enqueueMetadataSync("acc", client115.LifeEventItem{FileName: "e.srt"}, localDir, nil) {
		t.Fatal("第五个任务应进 backlog")
	}
	if m.enqueueMetadataSync("acc", client115.LifeEventItem{FileName: "f.srt"}, localDir, nil) {
		t.Fatalf("队列 + backlog 都满时应返回 false (jobs=%d/%d backlog=%d)", len(m.metadataJobs), cap(m.metadataJobs), len(m.metadataBacklog))
	}
	close(release)
}

func TestResolveAuxSyncConfig(t *testing.T) {
	m := &Monitor{}
	m.SetAppSettingsFn(func() *model.Settings {
		return &model.Settings{
			StrmExtensions:     []string{"mkv"},
			DownloadExtensions: []string{"srt"},
			Download:           model.DownloadSettings{AutoDownloadMetadata: true},
		}
	})

	enabled, exts := m.resolveAuxSyncConfig(model.LifeMonitorSettings{
		AutoDownloadMetadata: true,
		DownloadExtensions:   []string{"ass"},
	})
	if !enabled || len(exts) != 1 || exts[0] != "ass" {
		t.Fatalf("lifeMonitor 配置应优先: enabled=%v exts=%v", enabled, exts)
	}

	enabled, exts = m.resolveAuxSyncConfig(model.LifeMonitorSettings{AutoDownloadMetadata: true})
	if !enabled || len(exts) != 1 || exts[0] != "srt" {
		t.Fatalf("空扩展名应继承全局: enabled=%v exts=%v", enabled, exts)
	}

	m.SetAppSettingsFn(func() *model.Settings {
		return &model.Settings{
			DownloadExtensions: []string{"srt"},
			Download:           model.DownloadSettings{AutoDownloadMetadata: false},
		}
	})
	if enabled, _ := m.resolveAuxSyncConfig(model.LifeMonitorSettings{AutoDownloadMetadata: true}); enabled {
		t.Fatal("全局开关关闭时应禁用")
	}

	m.SetAppSettingsFn(nil)
	if enabled, _ := m.resolveAuxSyncConfig(model.LifeMonitorSettings{AutoDownloadMetadata: true}); enabled {
		t.Fatal("未注入全局设置时应禁用")
	}
}

func TestIsAuxSyncFile(t *testing.T) {
	m := newMetadataTestMonitor(
		[]string{"srt", "ass", "nfo", "jpg"},
		[]string{"mkv", "mp4"},
	)
	cfg := model.LifeMonitorSettings{AutoDownloadMetadata: true}
	cases := []struct {
		name string
		want bool
	}{
		{"剧集.S01E01.zh.srt", true},
		{"剧集.S01E01.ass", true},
		{"剧集.S01E01.nfo", true},
		{"poster.jpg", true},
		{"剧集.S01E01.mkv", false},
		{"说明.txt", false},
		{"", false},
	}
	for _, c := range cases {
		if got := m.isAuxSyncFile(c.name, cfg); got != c.want {
			t.Fatalf("isAuxSyncFile(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestEnqueueMetadataSync_BurstNoLostWakeup 回归：backlog 溢出后释放 worker，
// 反复多轮不得出现任务滞留在 backlog（早期实现存在丢失唤醒，约 2-3% 概率卡 1 个任务）。
func TestEnqueueMetadataSync_BurstNoLostWakeup(t *testing.T) {
	const rounds = 40
	for round := 0; round < rounds; round++ {
		m := &Monitor{}
		release := make(chan struct{})
		started := make(chan struct{}, 2)
		var calls atomic.Int32
		m.metadataSyncFn = func(_ context.Context, _ string, _ client115.LifeEventItem, localDir string, _ *client115.LifeClient) (string, error) {
			if calls.Add(1) <= 2 {
				started <- struct{}{}
				<-release
			}
			return localDir, nil
		}
		localDir := t.TempDir()
		for i := 0; i < 2; i++ {
			if !m.enqueueMetadataSync("acc", client115.LifeEventItem{FileName: "first.srt"}, localDir, nil) {
				t.Fatalf("round %d: first enqueue rejected", round)
			}
		}
		for i := 0; i < 2; i++ {
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatalf("round %d: worker 未启动", round)
			}
		}
		for i := 0; i < 100; i++ {
			if !m.enqueueMetadataSync("acc", client115.LifeEventItem{FileName: "burst.srt"}, localDir, nil) {
				t.Fatalf("round %d: burst 第 %d 个任务不应被拒绝", round, i+1)
			}
		}
		close(release)
		deadline := time.Now().Add(2 * time.Second)
		for calls.Load() < 102 && time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
		}
		if got := calls.Load(); got != 102 {
			m.metadataBacklogMu.Lock()
			bl := len(m.metadataBacklog)
			m.metadataBacklogMu.Unlock()
			t.Fatalf("round %d: 辅助文件同步次数 = %d, want 102 (backlog=%d, chan=%d)", round, got, bl, len(m.metadataJobs))
		}
	}
}
