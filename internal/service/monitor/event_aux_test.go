package monitor

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/client115"
)

func newAuxTestMonitor(t *testing.T, cfg model.LifeMonitorSettings, global *model.Settings) *Monitor {
	t.Helper()
	m := &Monitor{settingsFn: func() model.LifeMonitorSettings { return cfg }}
	if global != nil {
		m.SetAppSettingsFn(func() *model.Settings { return global })
	}
	return m
}

func auxTestGlobalSettings() *model.Settings {
	return &model.Settings{
		StrmExtensions:     []string{"mkv", "mp4"},
		DownloadExtensions: []string{"srt", "ass", "nfo", "jpg"},
		Download:           model.DownloadSettings{AutoDownloadMetadata: true},
	}
}

func auxTestConfig(t *testing.T) model.LifeMonitorSettings {
	t.Helper()
	return model.LifeMonitorSettings{
		Enabled:              true,
		AutoDownloadMetadata: true,
		DownloadExtensions:   []string{"srt", "ass", "nfo", "jpg"},
		StrmExtensions:       []string{"mkv", "mp4"},
		PathMappings: []model.MonitorPathMapping{
			{Account: "acc", CloudPath: "/剧集", LocalPath: t.TempDir()},
		},
		EventTypes: model.EventTypesSettings{Create: true, Remove: true, Rename: true, Move: true},
	}
}

func auxSubtitleEvent() client115.LifeEventItem {
	return client115.LifeEventItem{
		Type:         1,
		FileID:       "100",
		ParentID:     "200",
		FileName:     "剧集.S01E01.zh.srt",
		FileCategory: 1,
		PickCode:     "",
		FileSize:     1024,
		FilePath:     "剧集/剧集.S01E01.zh.srt",
	}
}

func TestPreProcessEvent_AuxFileMetadataSync(t *testing.T) {
	cfg := auxTestConfig(t)
	m := newAuxTestMonitor(t, cfg, auxTestGlobalSettings())

	decision, handled := m.preProcessEvent(context.Background(), "acc", auxSubtitleEvent(),
		"剧集/剧集.S01E01.zh.srt", cfg)
	if handled {
		t.Fatal("辅助文件 create 不应被 preProcessEvent 消化")
	}
	if decision.SkipReason != "" {
		t.Fatalf("辅助文件不应被跳过: %q", decision.SkipReason)
	}
	if decision.Action != ActionMetadataSync {
		t.Fatalf("Action = %q, want %q", decision.Action, ActionMetadataSync)
	}
	if !decision.ShouldAct() {
		t.Fatalf("辅助文件 action 应允许执行: %s", decision.String())
	}
	// 无 pickcode 也要放行：同步阶段会反查/重试
	if decision.IsValidPickcode {
		t.Fatal("测试事件不应带有效 pickcode")
	}
}

func TestPreProcessEvent_AuxFileSyncDisabled(t *testing.T) {
	cfg := auxTestConfig(t)
	cfg.AutoDownloadMetadata = false
	m := newAuxTestMonitor(t, cfg, auxTestGlobalSettings())

	decision, _ := m.preProcessEvent(context.Background(), "acc", auxSubtitleEvent(),
		"剧集/剧集.S01E01.zh.srt", cfg)
	if decision.SkipReason != "aux_sync_disabled" {
		t.Fatalf("SkipReason = %q, want aux_sync_disabled", decision.SkipReason)
	}
	if decision.Action == ActionMetadataSync {
		t.Fatal("关闭自动下载后不应设置 metadata_sync 动作")
	}
}

func TestPreProcessEvent_TextFileStillSkipped(t *testing.T) {
	cfg := auxTestConfig(t)
	m := newAuxTestMonitor(t, cfg, auxTestGlobalSettings())

	event := auxSubtitleEvent()
	event.FileName = "说明.txt"
	event.FilePath = "剧集/说明.txt"
	event.PickCode = "abcdefghij1234567"
	decision, _ := m.preProcessEvent(context.Background(), "acc", event,
		event.FilePath, cfg)
	if decision.SkipReason != "not_media_extension_txt" {
		t.Fatalf("SkipReason = %q, want not_media_extension_txt", decision.SkipReason)
	}
}

// TestProcessEvent_AuxFileEnqueuesSync 端到端走 processEvent：
// 单独 create 的 .zh.srt 必须入队同步，且不能生成 .strm。
func TestProcessEvent_AuxFileEnqueuesSync(t *testing.T) {
	cfg := auxTestConfig(t)
	m := newAuxTestMonitor(t, cfg, auxTestGlobalSettings())

	called := make(chan string, 1)
	m.metadataSyncFn = func(_ context.Context, _ string, event client115.LifeEventItem, localDir string, _ *client115.LifeClient) (string, error) {
		called <- filepath.Join(localDir, event.FileName)
		return localDir, nil
	}

	if err := m.processEvent(context.Background(), "acc", auxSubtitleEvent(), nil); err != nil {
		t.Fatalf("processEvent: %v", err)
	}

	var syncedPath string
	select {
	case syncedPath = <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("辅助文件未进入同步队列")
	}
	want := filepath.Join(cfg.PathMappings[0].LocalPath, "剧集.S01E01.zh.srt")
	if syncedPath != want {
		t.Fatalf("同步目标 = %q, want %q", syncedPath, want)
	}
	strms, err := filepath.Glob(filepath.Join(cfg.PathMappings[0].LocalPath, "*.strm"))
	if err != nil {
		t.Fatal(err)
	}
	if len(strms) != 0 {
		t.Fatalf("辅助文件不应生成 STRM: %v", strms)
	}
	if _, err := os.Stat(filepath.Join(cfg.PathMappings[0].LocalPath, "剧集.S01E01.zh.srt")); err == nil {
		t.Fatal("测试注入的 syncFn 不应真正写文件")
	}
}

// TestHandleCreateEvent_AuxMislabeledFolder 115 偶发把单文件标成目录：
// 辅助扩展名也要走一次空目录校验，校验为空则按文件同步，不能 mkdir 出 "xxx.zh.srt/"。
func TestHandleCreateEvent_AuxMislabeledFolder(t *testing.T) {
	cfg := auxTestConfig(t)
	m := newAuxTestMonitor(t, cfg, auxTestGlobalSettings())

	called := make(chan string, 1)
	m.metadataSyncFn = func(_ context.Context, _ string, event client115.LifeEventItem, localDir string, _ *client115.LifeClient) (string, error) {
		called <- filepath.Join(localDir, event.FileName)
		return localDir, nil
	}

	rt := &cidRoutingRT{fixtures: map[string]string{
		"555": `{"state":true,"data":[]}`,
	}}
	lifeClient := client115.NewLifeClient("test-cookie")
	lifeClient.FsClient().HTTP = &http.Client{Transport: rt}

	localRoot := cfg.PathMappings[0].LocalPath
	mapping := &pathMapping{cloudPath: "剧集", localPath: localRoot, relativePath: "剧集.S01E01.zh.srt"}
	event := auxSubtitleEvent()
	event.FileID = "555"
	event.FileCategory = 0

	if err := m.handleCreateEvent(context.Background(), "acc", event, mapping,
		"剧集/剧集.S01E01.zh.srt", lifeClient, false); err != nil {
		t.Fatalf("handleCreateEvent: %v", err)
	}
	select {
	case <-called:
	case <-time.After(2 * time.Second):
		t.Fatal("误标为目录的辅助文件未进入同步队列")
	}
	if _, err := os.Stat(filepath.Join(localRoot, "剧集.S01E01.zh.srt")); !os.IsNotExist(err) {
		t.Fatalf("不应 mkdir 出同名目录, stat err=%v", err)
	}
}

// TestHandleCreateFolderRecursive_AuxMarksIntent 递归下载辅助文件后要标记 intent，
// 抑制随后到达的同文件独立 create，避免重复下载/覆盖出 .bak。
func TestHandleCreateFolderRecursive_AuxMarksIntent(t *testing.T) {
	localRoot := t.TempDir()
	cfg := model.LifeMonitorSettings{
		StrmPrefix:           "http://192.168.1.10:8090",
		AutoDownloadMetadata: true,
		DownloadExtensions:   []string{"srt"},
		StrmExtensions:       []string{"mp4"},
	}
	m := &Monitor{settingsFn: func() model.LifeMonitorSettings { return cfg }}
	m.SetAppSettingsFn(func() *model.Settings { return auxTestGlobalSettings() })
	m.intent = newIntentSuppressor(time.Hour)

	var downloads []string
	m.downloadRelatedFileFn = func(_ context.Context, _ *client115.LifeClient, _ string, _ string, savePath string) error {
		downloads = append(downloads, savePath)
		if err := os.MkdirAll(filepath.Dir(savePath), 0o755); err != nil {
			return err
		}
		return os.WriteFile(savePath, []byte("subtitle"), 0o644)
	}

	rt := &cidRoutingRT{fixtures: map[string]string{
		"200": `{"state":true,"data":[{"n":"Season 01","cid":300,"fc":2}]}`,
		"300": `{"state":true,"data":[` +
			`{"n":"1.mp4","fid":11,"pc":"abcdefghij1234567","s":100000,"cid":300},` +
			`{"n":"1.zh.srt","fid":22,"pc":"abcdefghij1234567","s":100,"cid":300}]}`,
	}}
	lifeClient := client115.NewLifeClient("test-cookie")
	lifeClient.FsClient().HTTP = &http.Client{Transport: rt}

	mapping := &pathMapping{cloudPath: "剧集", localPath: localRoot, relativePath: ""}
	n, err := m.handleCreateFolderRecursive(context.Background(), "acc", mapping, lifeClient, "200", "剧集", 0)
	if err != nil {
		t.Fatalf("handleCreateFolderRecursive: %v", err)
	}
	if n != 1 {
		t.Fatalf("STRM 数 = %d, want 1", n)
	}
	if len(downloads) != 1 || !strings.HasSuffix(downloads[0], "1.zh.srt") {
		t.Fatalf("辅助文件下载 = %v, want 1.zh.srt", downloads)
	}
	if !m.intent.Consume("22") {
		t.Fatal("递归下载后应为辅助文件 FID=22 标记 intent")
	}
}
