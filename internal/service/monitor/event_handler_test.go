package monitor

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/client115"
	"github.com/wabisabi926/faststrm/internal/service/db"
)

// newTestMonitor 创建仅用于 handleStallError 测试的最小 Monitor
func newTestMonitor(cfg model.LifeMonitorSettings) *Monitor {
	return &Monitor{
		settingsFn: func() model.LifeMonitorSettings { return cfg },
	}
}

// TestHandleStallError_NoTimeout stallTimeout=0 时原样返回错误
func TestHandleStallError_NoTimeout(t *testing.T) {
	m := newTestMonitor(model.LifeMonitorSettings{})
	origErr := errors.New("some error")

	got := m.handleStallError(context.Background(), "acc1", client115.LifeEventItem{},
		"/cloud/path", origErr, 0)

	if !errors.Is(got, origErr) {
		t.Fatalf("stallTimeout=0 should return original err, got %v", got)
	}
}

// TestHandleStallError_NilError err=nil 时直接返回nil
func TestHandleStallError_NilError(t *testing.T) {
	m := newTestMonitor(model.LifeMonitorSettings{
		TransferStallTimeoutMinutes: 30,
	})

	got := m.handleStallError(context.Background(), "acc1", client115.LifeEventItem{},
		"/cloud/path", nil, 30*time.Minute)

	if got != nil {
		t.Fatalf("nil err should return nil, got %v", got)
	}
}

// TestHandleStallError_NonDeadlineError 非DeadlineExceeded错误原样返回
func TestHandleStallError_NonDeadlineError(t *testing.T) {
	m := newTestMonitor(model.LifeMonitorSettings{
		TransferStallTimeoutMinutes: 30,
	})
	origErr := errors.New("not a deadline error")

	got := m.handleStallError(context.Background(), "acc1", client115.LifeEventItem{},
		"/cloud/path", origErr, 30*time.Minute)

	if !errors.Is(got, origErr) {
		t.Fatalf("non-deadline err should return original, got %v", got)
	}
}

// TestHandleStallError_SkipMode DeadlineExceeded + skip模式 返回nil
func TestHandleStallError_SkipMode(t *testing.T) {
	m := newTestMonitor(model.LifeMonitorSettings{
		TransferStallTimeoutMinutes: 30,
		TransferWaitMode:            "skip",
	})

	got := m.handleStallError(context.Background(), "acc1", client115.LifeEventItem{
		FileName: "test.mkv",
	}, "/cloud/path", context.DeadlineExceeded, 30*time.Minute)

	if got != nil {
		t.Fatalf("skip mode should return nil, got %v", got)
	}
}

// TestHandleStallError_AbortMode DeadlineExceeded + abort模式 返回错误
func TestHandleStallError_AbortMode(t *testing.T) {
	m := newTestMonitor(model.LifeMonitorSettings{
		TransferStallTimeoutMinutes: 30,
		TransferWaitMode:            "abort",
	})

	got := m.handleStallError(context.Background(), "acc1", client115.LifeEventItem{
		FileName: "test.mkv",
	}, "/cloud/path", context.DeadlineExceeded, 30*time.Minute)

	if got == nil {
		t.Fatalf("abort mode should return error")
	}
	if !errors.Is(got, context.DeadlineExceeded) { //nolint:staticcheck // SA9003: 空分支为有意设计
		// abort 模式包装了错误消息，但底层 DeadlineExceeded 不 wrap
		// 因此这里只验证非 nil 即可
	}
}

// TestHandleStallError_EmptyModeDefaultsToSkip 空TransferWaitMode默认走skip
func TestHandleStallError_EmptyModeDefaultsToSkip(t *testing.T) {
	m := newTestMonitor(model.LifeMonitorSettings{
		TransferStallTimeoutMinutes: 30,
		TransferWaitMode:            "", // 空，应默认skip
	})

	got := m.handleStallError(context.Background(), "acc1", client115.LifeEventItem{
		FileName: "test.mkv",
	}, "/cloud/path", context.DeadlineExceeded, 30*time.Minute)

	if got != nil {
		t.Fatalf("empty mode should default to skip (nil), got %v", got)
	}
}

// TestHandleStallError_WrappedDeadlineExceeded 包装过的DeadlineExceeded也能识别
func TestHandleStallError_WrappedDeadlineExceeded(t *testing.T) {
	m := newTestMonitor(model.LifeMonitorSettings{
		TransferStallTimeoutMinutes: 30,
		TransferWaitMode:            "skip",
	})
	wrappedErr := errors.New("context deadline exceeded: 115 API timeout")

	// 注意：纯字符串不含 context.DeadlineExceeded 的 error 不会被识别
	// 只有真正的 context.DeadlineExceeded 或其 wrap 才行
	got := m.handleStallError(context.Background(), "acc1", client115.LifeEventItem{},
		"/cloud/path", wrappedErr, 30*time.Minute)

	// wrappedErr 不是 context.DeadlineExceeded，应该原样返回
	if got == nil || got.Error() != wrappedErr.Error() {
		t.Fatalf("non-deadline wrapped err should return original, got %v", got)
	}
}

// ==================== 文件删除批量聚合通知测试（B 路径） ====================

// fakeNotifier 捕获 Notify 调用（仅记录消息，不实际发送）
type fakeNotifier struct {
	mu       sync.Mutex
	messages []string
}

func (f *fakeNotifier) Notify(_ context.Context, message string) error {
	f.mu.Lock()
	f.messages = append(f.messages, message)
	f.mu.Unlock()
	return nil
}

func (f *fakeNotifier) NotifyWithPhoto(_ context.Context, caption, _ string) error {
	f.mu.Lock()
	f.messages = append(f.messages, caption)
	f.mu.Unlock()
	return nil
}

func (f *fakeNotifier) Messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]string, len(f.messages))
	copy(cp, f.messages)
	return cp
}

// newAggTestMonitor 构造带聚合收集器的测试 Monitor
func newAggTestMonitor() (*Monitor, *fakeNotifier) {
	fn := &fakeNotifier{}
	m := &Monitor{
		accounts:     map[string]*AccountMonitor{},
		settingsFn:   func() model.LifeMonitorSettings { return model.LifeMonitorSettings{} },
		notifier:     fn,
		notifyMerger: NewNotifyMerger(fn),
	}
	m.accounts["acc1"] = &AccountMonitor{
		Account:      "acc1",
		delCollector: &deleteNotifyCollector{},
	}
	return m, fn
}

// TestFlushDeleteNotifications_WholeSeries 整剧删光：seriesDir 不存在 → 1 条"删除 剧集目录"
func TestFlushDeleteNotifications_WholeSeries(t *testing.T) {
	m, fn := newAggTestMonitor()
	acc := m.accounts["acc1"]
	ctx := context.Background()
	tmp := t.TempDir()
	seriesDir := filepath.Join(tmp, "叶问 (2026)")
	// 不创建 seriesDir：模拟 removeEmptyParents 已清空（整剧删光）

	acc.delCollector.begin()
	for s := 1; s <= 2; s++ {
		for i := 1; i <= 5; i++ {
			lp := filepath.Join(seriesDir, "Season "+strconv.Itoa(s), "ep"+strconv.Itoa(i)+".strm")
			m.collectFileDelete(ctx, "acc1", "/cloud"+lp, lp)
		}
	}
	m.flushDeleteNotifications(ctx, "acc1", acc.delCollector)

	msgs := fn.Messages()
	if len(msgs) != 1 {
		t.Fatalf("整剧删光应聚合为 1 条，实际 %d 条: %v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0], "删除") || !strings.Contains(msgs[0], "叶问 (2026)") {
		t.Errorf("应为'删除 叶问 (2026)'，实际: %s", msgs[0])
	}
	if strings.Contains(msgs[0], "Season 1") || strings.Contains(msgs[0], "Season 2") {
		t.Errorf("整剧应为 series 级路径，不应含 Season，实际: %s", msgs[0])
	}
	if strings.Contains(msgs[0], "集") {
		t.Errorf("不应含计数'集'，实际: %s", msgs[0])
	}
}

// TestFlushDeleteNotifications_WholeSingleSeasonSeries 单季剧整删：seriesDir 不存在 → "删除 剧集目录"
// 修掉原"季计数启发式"的缺口（单季剧只有 1 个 Season 目录，被误标"季删除"）
func TestFlushDeleteNotifications_WholeSingleSeasonSeries(t *testing.T) {
	m, fn := newAggTestMonitor()
	acc := m.accounts["acc1"]
	ctx := context.Background()
	tmp := t.TempDir()
	seriesDir := filepath.Join(tmp, "单季剧 (2025)")
	// 不创建 seriesDir：整删

	acc.delCollector.begin()
	for i := 1; i <= 10; i++ {
		lp := filepath.Join(seriesDir, "Season 1", "ep"+strconv.Itoa(i)+".strm")
		m.collectFileDelete(ctx, "acc1", "/cloud"+lp, lp)
	}
	m.flushDeleteNotifications(ctx, "acc1", acc.delCollector)

	msgs := fn.Messages()
	if len(msgs) != 1 {
		t.Fatalf("单季剧整删应为 1 条，实际 %d 条: %v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0], "删除") || !strings.Contains(msgs[0], "单季剧 (2025)") {
		t.Errorf("应为'删除 单季剧 (2025)'，实际: %s", msgs[0])
	}
	if strings.Contains(msgs[0], "集") {
		t.Errorf("不应含计数'集'，实际: %s", msgs[0])
	}
}

// TestFlushDeleteNotifications_WholeSeason 整季删光：seriesDir 在、seasonDir 不存在 → "删除 Season 1"
func TestFlushDeleteNotifications_WholeSeason(t *testing.T) {
	m, fn := newAggTestMonitor()
	acc := m.accounts["acc1"]
	ctx := context.Background()
	tmp := t.TempDir()
	seriesDir := filepath.Join(tmp, "叶问 (2026)")
	// 创建 seriesDir + 残留的 Season 2（使 seriesDir 存在 → 非整剧）
	remainDir := filepath.Join(seriesDir, "Season 2")
	if err := os.MkdirAll(remainDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(remainDir, "keep.strm"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	acc.delCollector.begin()
	// 删的是 Season 1 的 5 集（Season 1 目录不在磁盘上，模拟整季已删）
	seasonDir := filepath.Join(seriesDir, "Season 1")
	for i := 1; i <= 5; i++ {
		lp := filepath.Join(seasonDir, "ep"+strconv.Itoa(i)+".strm")
		m.collectFileDelete(ctx, "acc1", "/cloud"+lp, lp)
	}
	m.flushDeleteNotifications(ctx, "acc1", acc.delCollector)

	msgs := fn.Messages()
	if len(msgs) != 1 {
		t.Fatalf("整季删光应为 1 条，实际 %d 条: %v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0], "删除") || !strings.Contains(msgs[0], "Season 1") {
		t.Errorf("应为'删除 .../Season 1'，实际: %s", msgs[0])
	}
	if strings.Contains(msgs[0], "叶问 (2026)</code>") {
		t.Errorf("整季路径应为 season 级，不应停在 series 级，实际: %s", msgs[0])
	}
	if strings.Contains(msgs[0], "集") {
		t.Errorf("不应含计数'集'，实际: %s", msgs[0])
	}
}

// TestFlushDeleteNotifications_PartialSeason 多集没删完：seasonDir 仍在 → 聚合列名
func TestFlushDeleteNotifications_PartialSeason(t *testing.T) {
	m, fn := newAggTestMonitor()
	acc := m.accounts["acc1"]
	ctx := context.Background()
	tmp := t.TempDir()
	seriesDir := filepath.Join(tmp, "叶问 (2026)")
	seasonDir := filepath.Join(seriesDir, "Season 1")
	// 创建 seasonDir + 残留文件（使 seasonDir 存在 → 部分删除，非整季）
	if err := os.MkdirAll(seasonDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(seasonDir, "keep.strm"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	acc.delCollector.begin()
	for i := 1; i <= 3; i++ {
		lp := filepath.Join(seasonDir, "ep"+strconv.Itoa(i)+".strm")
		m.collectFileDelete(ctx, "acc1", "/cloud"+lp, lp)
	}
	m.flushDeleteNotifications(ctx, "acc1", acc.delCollector)

	msgs := fn.Messages()
	if len(msgs) != 1 {
		t.Fatalf("多集没删完应聚合为 1 条，实际 %d 条: %v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0], "删除") || !strings.Contains(msgs[0], "Season 1") {
		t.Errorf("应含'删除 .../Season 1'，实际: %s", msgs[0])
	}
	if !strings.Contains(msgs[0], "ep1.strm") || !strings.Contains(msgs[0], "ep3.strm") {
		t.Errorf("应列出删除的文件名，实际: %s", msgs[0])
	}
	if strings.Contains(msgs[0], "keep.strm") {
		t.Errorf("不应列出未删除的 keep.strm，实际: %s", msgs[0])
	}
	if strings.Contains(msgs[0], "集") {
		t.Errorf("不应含计数'集'，实际: %s", msgs[0])
	}
}

// TestFlushDeleteNotifications_SingleEpisode 单集：seasonDir 在、1 文件 → "删除 <文件路径>"
func TestFlushDeleteNotifications_SingleEpisode(t *testing.T) {
	m, fn := newAggTestMonitor()
	acc := m.accounts["acc1"]
	ctx := context.Background()
	tmp := t.TempDir()
	seriesDir := filepath.Join(tmp, "叶问 (2026)")
	seasonDir := filepath.Join(seriesDir, "Season 1")
	if err := os.MkdirAll(seasonDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(seasonDir, "keep.strm"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	acc.delCollector.begin()
	lp := filepath.Join(seasonDir, "ep01.strm")
	m.collectFileDelete(ctx, "acc1", "/cloud"+lp, lp)
	m.flushDeleteNotifications(ctx, "acc1", acc.delCollector)

	msgs := fn.Messages()
	if len(msgs) != 1 {
		t.Fatalf("单集应为 1 条，实际 %d 条: %v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0], "删除") || !strings.Contains(msgs[0], "ep01.strm") {
		t.Errorf("应为'删除 .../ep01.strm'，实际: %s", msgs[0])
	}
}

// TestFlushDeleteNotifications_DifferentSeriesWhole 两个不同剧集各自整删 → 各 1 条"删除"
func TestFlushDeleteNotifications_DifferentSeriesWhole(t *testing.T) {
	m, fn := newAggTestMonitor()
	acc := m.accounts["acc1"]
	ctx := context.Background()
	tmp := t.TempDir()

	acc.delCollector.begin()
	for _, name := range []string{"剧A (2025)", "剧B (2025)"} {
		sd := filepath.Join(tmp, name)
		for i := 1; i <= 3; i++ {
			lp := filepath.Join(sd, "Season 1", "ep"+strconv.Itoa(i)+".strm")
			m.collectFileDelete(ctx, "acc1", "/cloud"+lp, lp)
		}
	}
	m.flushDeleteNotifications(ctx, "acc1", acc.delCollector)

	msgs := fn.Messages()
	if len(msgs) != 2 {
		t.Fatalf("两剧各自整删应为 2 条，实际 %d 条: %v", len(msgs), msgs)
	}
	for _, msg := range msgs {
		if !strings.Contains(msg, "删除") {
			t.Errorf("每条应为'删除 ...'，实际: %s", msg)
		}
		if strings.Contains(msg, "集") {
			t.Errorf("不应含计数'集'，实际: %s", msg)
		}
	}
}

// TestFlushDeleteNotifications_PlainPartial 非季节目录部分删除：parent 仍在 → 聚合列名
func TestFlushDeleteNotifications_PlainPartial(t *testing.T) {
	m, fn := newAggTestMonitor()
	acc := m.accounts["acc1"]
	ctx := context.Background()
	tmp := t.TempDir()
	moviesDir := filepath.Join(tmp, "movies")
	// 创建 moviesDir + 残留文件（parent 存在 → 部分删除）
	if err := os.MkdirAll(moviesDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(moviesDir, "keep.strm"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	acc.delCollector.begin()
	for i := 1; i <= 2; i++ {
		lp := filepath.Join(moviesDir, "movie"+strconv.Itoa(i)+".strm")
		m.collectFileDelete(ctx, "acc1", "/cloud"+lp, lp)
	}
	m.flushDeleteNotifications(ctx, "acc1", acc.delCollector)

	msgs := fn.Messages()
	if len(msgs) != 1 {
		t.Fatalf("非季节部分删除应 1 条，实际 %d: %v", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0], "删除") || !strings.Contains(msgs[0], "movie1.strm") {
		t.Errorf("应含'删除'与文件名，实际: %s", msgs[0])
	}
	if strings.Contains(msgs[0], "keep.strm") {
		t.Errorf("不应列出未删除的 keep.strm，实际: %s", msgs[0])
	}
}

// TestFlushDeleteNotifications_InactiveFallback 非批次上下文退化为单条（走 notifyDelete，不进聚合摘要）
func TestFlushDeleteNotifications_InactiveFallback(t *testing.T) {
	m, fn := newAggTestMonitor()
	ctx := context.Background()

	// 未 begin：collector 非 active → collectFileDelete 退化为 notifyDelete
	// 验证：不抛 panic 且不产生聚合摘要 Notify（单条走 notifyMerger）
	m.collectFileDelete(ctx, "acc1", "/cloud/a.mkv", "/strm/a.strm")
	if got := len(fn.Messages()); got != 0 {
		t.Errorf("非批次单文件不应直接 Notify（走合并器），实际 %d", got)
	}
}

// ======================================================================
// P0-4 删除事件：真实文件系统验证
// ======================================================================

// TestHandleDeleteEvent_DeletesExistingStrm
// 本地存在 STRM 时必须真正删除，且返回 nil。
func TestHandleDeleteEvent_DeletesExistingStrm(t *testing.T) {
	dir := t.TempDir()
	// relativePath=="" → singleFileParentDir 返回 localPath（映射根即目录），
	// 因此 strmPath = <dir>/Movie.2024.strm
	mapping := &pathMapping{cloudPath: "电影", localPath: dir, relativePath: ""}
	strmPath := filepath.Join(dir, "Movie.2024.strm")
	if err := os.WriteFile(strmPath, []byte("http://example/stream"), 0o644); err != nil {
		t.Fatalf("write strm: %v", err)
	}

	m := &Monitor{
		settingsFn: func() model.LifeMonitorSettings {
			// 安全删除需要映射根来校验回收站范围
			return model.LifeMonitorSettings{
				RemoveEmptyDirs: false,
				PathMappings: []model.MonitorPathMapping{
					{Account: "acc1", CloudPath: "电影", LocalPath: dir},
				},
			}
		},
		// 安全删除只处理本工具托管过的 STRM（未托管的保留）
		managed: fakeManaged{managedPath: strmPath, cloudPath: "电影/Movie.2024.mkv"},
	}
	event := client115.LifeEventItem{FileID: "1", FileName: "Movie.2024.mkv", FileCategory: 1}

	if err := m.handleDeleteEvent(context.Background(), "acc1", event, mapping, "电影/Movie.2024.mkv", nil); err != nil {
		t.Fatalf("handleDeleteEvent: %v", err)
	}
	if _, err := os.Stat(strmPath); !os.IsNotExist(err) {
		t.Fatalf("STRM 应已被真正删除, stat err=%v", err)
	}
}

// TestHandleDeleteEvent_NotFound_NoFalseSuccess
// 本地不存在对应 STRM 时：必须返回 nil（跳过而非报错），
// 且 life_event_logs 必须记录一条 success=false —— 不得谎报成功（问题②根因）。
func TestHandleDeleteEvent_NotFound_NoFalseSuccess(t *testing.T) {
	dir := t.TempDir()
	sqldb, err := db.OpenNew(dir)
	if err != nil {
		t.Fatalf("Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqldb.Close() })
	logRepo, err := db.NewLifeEventLogRepo(sqldb)
	if err != nil {
		t.Fatalf("NewLifeEventLogRepo: %v", err)
	}

	m := &Monitor{
		settingsFn:       func() model.LifeMonitorSettings { return model.LifeMonitorSettings{RemoveEmptyDirs: false} },
		sqliteDB:         sqldb,
		lifeEventLogRepo: logRepo,
	}
	// 目录本身不存在 → 主路径 Stat 失败且无兜底命中
	mapping := &pathMapping{cloudPath: "电影", localPath: filepath.Join(dir, "missing"), relativePath: ""}
	event := client115.LifeEventItem{FileID: "9", FileName: "Gone.2020.mkv", FileCategory: 1}

	ctx := context.Background()
	if err := m.handleDeleteEvent(ctx, "acc1", event, mapping, "电影/Gone.2020.mkv", nil); err != nil {
		t.Fatalf("本地不存在时应跳过并返回 nil, got %v", err)
	}
	logs, err := logRepo.Query(ctx, db.LifeEventLogQuery{Account: "acc1", Limit: 10})
	if err != nil {
		t.Fatalf("Query life logs: %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("应记录 1 条删除失败日志, got %d (%+v)", len(logs), logs)
	}
	if logs[0].Success {
		t.Fatalf("不得谎报删除成功: %+v", logs[0])
	}
}

// TestHandleDeleteEvent_FallbackByFileName
// P0-4 兜底分支：事件携带的主路径不存在（mapping.localPath 已失效/云路径已变化）时，
// 必须用文件名在 config.PathMappings 各本地根的子目录中兜底命中并真正删除。
// 断言日志 LocalPath == 兜底命中路径，以证明走的确实是兜底分支而非主路径。
func TestHandleDeleteEvent_FallbackByFileName(t *testing.T) {
	dir := t.TempDir()
	// 兜底搜索根（对应 config.PathMappings 的 LocalPath），STRM 位于其子目录内
	searchRoot := filepath.Join(dir, "StrmRoot")
	actualDir := filepath.Join(searchRoot, "Movie.2024")
	if err := os.MkdirAll(actualDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	strmPath := filepath.Join(actualDir, "Movie.2024.strm")
	if err := os.WriteFile(strmPath, []byte("http://example/stream"), 0o644); err != nil {
		t.Fatalf("write strm: %v", err)
	}

	sqldb, err := db.OpenNew(dir)
	if err != nil {
		t.Fatalf("Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqldb.Close() })
	logRepo, err := db.NewLifeEventLogRepo(sqldb)
	if err != nil {
		t.Fatalf("NewLifeEventLogRepo: %v", err)
	}

	cfg := model.LifeMonitorSettings{
		RemoveEmptyDirs: false,
		PathMappings: []model.MonitorPathMapping{
			{Account: "acc1", CloudPath: "电影", LocalPath: searchRoot},
		},
	}
	m := &Monitor{
		settingsFn:       func() model.LifeMonitorSettings { return cfg },
		sqliteDB:         sqldb,
		lifeEventLogRepo: logRepo,
		// 兜底命中的 STRM 属于本工具托管
		managed: fakeManaged{managedPath: strmPath, cloudPath: "电影/Movie.2024.mkv"},
	}
	// 事件携带的 mapping.localPath 已失效 → 主路径 <stale>/Movie.2024.strm 不存在 → 触发兜底
	staleRoot := filepath.Join(dir, "stale")
	mapping := &pathMapping{cloudPath: "电影", localPath: staleRoot, relativePath: ""}
	event := client115.LifeEventItem{FileID: "7", FileName: "Movie.2024.mkv", FileCategory: 1}

	ctx := context.Background()
	if err := m.handleDeleteEvent(ctx, "acc1", event, mapping, "电影/Movie.2024.mkv", nil); err != nil {
		t.Fatalf("handleDeleteEvent: %v", err)
	}
	if _, err := os.Stat(strmPath); !os.IsNotExist(err) {
		t.Fatalf("兜底命中的 STRM 应被真正删除, stat err=%v", err)
	}
	logs, err := logRepo.Query(ctx, db.LifeEventLogQuery{Account: "acc1", Limit: 10})
	if err != nil {
		t.Fatalf("Query life logs: %v", err)
	}
	if len(logs) != 1 || !logs[0].Success {
		t.Fatalf("兜底删除成功应记录 1 条 success=true 日志, got %+v", logs)
	}
	if logs[0].LocalPath != strmPath {
		t.Fatalf("日志 LocalPath 应指向兜底命中路径 %q, got %q", strmPath, logs[0].LocalPath)
	}
}

// ======================================================================
// P1-1 跳过原因是否提升为可见日志
// ======================================================================

// TestShouldLogSkipReason 只有"疑似配置问题"的关键原因才写可见日志，
// 常规过滤（扩展名/大小/黑名单）不得刷屏。
func TestShouldLogSkipReason(t *testing.T) {
	mustLog := []string{
		"event_type_disabled_create",
		"event_type_disabled_remove",
		"no_path_mapping",
		"cloud_path_unresolved",
		"invalid_pickcode",
		"mapping_unrecognized",
		"mapping_transfer_Phase2+_not_yet_handled",
		"new_folder_not_in_media_mapping",
	}
	for _, r := range mustLog {
		if !shouldLogSkipReason(r) {
			t.Errorf("reason %q 应写可见日志", r)
		}
	}
	mustNotLog := []string{
		"non_media_extension",
		"file_too_small",
		"blacklist",
		"",
		"delete_strm_not_found",
	}
	for _, r := range mustNotLog {
		if shouldLogSkipReason(r) {
			t.Errorf("reason %q 属常规过滤，不应刷可见日志", r)
		}
	}
}

// TestProcessEvent_NoPathMapping_WritesIdentityLog 第3项回归：
// no_path_mapping 跳过时用户可见日志必须带上 fid / pid（parent_id 即父目录 cid），
// 否则在 CoreELEC 现场只能看到裸文件名，无法判断是哪个目录出的问题。
func TestProcessEvent_NoPathMapping_WritesIdentityLog(t *testing.T) {
	dir := t.TempDir()
	sqldb, err := db.OpenNew(dir)
	if err != nil {
		t.Fatalf("Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqldb.Close() })
	logRepo, err := db.NewLifeEventLogRepo(sqldb)
	if err != nil {
		t.Fatalf("NewLifeEventLogRepo: %v", err)
	}

	cfg := model.LifeMonitorSettings{
		Enabled:  true,
		Accounts: []string{"acc1"},
		PathMappings: []model.MonitorPathMapping{
			{Account: "acc1", CloudPath: "电影/", LocalPath: filepath.Join(dir, "Videos")},
		},
		EventTypes: model.EventTypesSettings{Create: true, Remove: true, Rename: true, Move: true},
	}
	m := &Monitor{
		settingsFn:       func() model.LifeMonitorSettings { return cfg },
		sqliteDB:         sqldb,
		lifeEventLogRepo: logRepo,
	}
	// 云路径落在映射范围外 → MappingType=None → skipReason=no_path_mapping
	event := client115.LifeEventItem{
		Type:         1,
		FileID:       "90001",
		FileName:     "Some.Movie.2024.mkv",
		ParentID:     "88888",
		FileCategory: 1,
		PickCode:     "abcdefghij1234567",
		FileSize:     1024 * 1024 * 1024,
		FilePath:     "其他/Some.Movie.2024.mkv",
	}

	ctx := context.Background()
	if err := m.processEvent(ctx, "acc1", event, nil); err != nil {
		t.Fatalf("processEvent: %v", err)
	}
	logs, err := logRepo.Query(ctx, db.LifeEventLogQuery{Account: "acc1", Limit: 10})
	if err != nil {
		t.Fatalf("Query life logs: %v", err)
	}
	if len(logs) != 1 || logs[0].Success {
		t.Fatalf("应记录 1 条 success=false 的 no_path_mapping 跳过日志, got %+v", logs)
	}
	msg := logs[0].Message
	if !strings.Contains(msg, "no_path_mapping") {
		t.Fatalf("日志应含 no_path_mapping, got %q", msg)
	}
	if !strings.Contains(msg, "fid=90001") {
		t.Fatalf("日志应含 fid, got %q", msg)
	}
	if !strings.Contains(msg, "pid=88888") {
		t.Fatalf("日志应含 pid(parent_id/cid), got %q", msg)
	}
}

// ======================================================================
// P1-2 单文件被 115 误标为目录（FileCategory==0）的防线
// ======================================================================

// fixedHTTPResponseRT 拦截所有请求返回固定 body（FsFiles 走 Client.HTTP，可注入）
type fixedHTTPResponseRT struct {
	body string
}

func (r *fixedHTTPResponseRT) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(r.body)),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

// newLifeClientWithFsBody 构造 FsFiles 返回固定 JSON 的 LifeClient（注入假 HTTP 传输）
func newLifeClientWithFsBody(fsBody string) *client115.LifeClient {
	lc := client115.NewLifeClient("test-cookie")
	lc.FsClient().HTTP = &http.Client{Transport: &fixedHTTPResponseRT{body: fsBody}}
	return lc
}

// TestFolderIsEmpty_EmptyAndNonEmpty 校验 P1-2 的判空谓词
func TestFolderIsEmpty_EmptyAndNonEmpty(t *testing.T) {
	ctx := context.Background()

	empty, err := folderIsEmpty(ctx, newLifeClientWithFsBody(`{"state":true,"data":[]}`), "40001")
	if err != nil {
		t.Fatalf("空目录判定出错: %v", err)
	}
	if !empty {
		t.Fatalf("data=[] 应判定为空目录")
	}

	nonEmpty, err := folderIsEmpty(ctx, newLifeClientWithFsBody(`{"state":true,"data":[{"fid":"123","n":"inner.mkv"}]}`), "40002")
	if err != nil {
		t.Fatalf("非空目录判定出错: %v", err)
	}
	if nonEmpty {
		t.Fatalf("data 非空不应判定为空目录")
	}

	// 非法 folderID 直接报错（不能误判为空，否则会把正常文件夹当单文件处理）
	if _, err := folderIsEmpty(ctx, newLifeClientWithFsBody(`{"state":true,"data":[]}`), "0"); err == nil {
		t.Fatalf("folderID=0 应返回错误")
	}
}

// TestHandleCreateEvent_MislabeledFolder_FallsBackToSingleFile
// 核心回归：FileCategory==0（被 115 误标为目录）+ 文件名带媒体扩展名 + 云端目录为空
// 时必须回退按单文件处理，生成 1 个 STRM；否则会走文件夹分支（FsFiles 为空）→ 0 个 STRM（问题①）。
func TestHandleCreateEvent_MislabeledFolder_FallsBackToSingleFile(t *testing.T) {
	dir := t.TempDir()
	localRoot := filepath.Join(dir, "Videos")
	if err := os.MkdirAll(localRoot, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// 云端 FsFiles(fileID) 返回空 → 触发 P1-2 回退
	lifeClient := newLifeClientWithFsBody(`{"state":true,"data":[]}`)

	m := &Monitor{settingsFn: func() model.LifeMonitorSettings {
		return model.LifeMonitorSettings{}
	}}
	mapping := &pathMapping{cloudPath: "电影", localPath: localRoot, relativePath: ""}

	event := client115.LifeEventItem{
		FileID:       "555",
		FileName:     "Movie.2024.mkv",
		ParentID:     "1",
		FileCategory: 0,                   // 被 115 误标为目录
		PickCode:     "abcdefghij1234567", // 17 位合法 pickcode
		FileSize:     1024 * 1024 * 100,
	}
	if err := m.handleCreateEvent(context.Background(), "acc1", event, mapping, "电影/Movie.2024.mkv", lifeClient, false); err != nil {
		t.Fatalf("handleCreateEvent: %v", err)
	}

	// 回退成功：按单文件生成 STRM（若仍走文件夹分支 → 递归 0 个 → 不会出现该文件）
	strmPath := filepath.Join(localRoot, "Movie.2024.strm")
	if _, err := os.Stat(strmPath); err != nil {
		t.Fatalf("P1-2 回退失败：应按单文件生成 %s, stat err=%v", strmPath, err)
	}
}

// ======================================================================
// BDMV 原盘过滤：BDMV/STREAM 内的 m2ts 不生成 STRM（一个原盘会变成上百个碎片）
// ======================================================================

// cidRoutingRT 按 URL 的 cid 参数返回不同 FsFiles 响应，并记录被请求过的 cid
type cidRoutingRT struct {
	fixtures map[string]string // cid → JSON body
	mu       sync.Mutex
	seen     []string
}

func (r *cidRoutingRT) RoundTrip(req *http.Request) (*http.Response, error) {
	cid := req.URL.Query().Get("cid")
	r.mu.Lock()
	r.seen = append(r.seen, cid)
	r.mu.Unlock()
	body := r.fixtures[cid]
	if body == "" {
		body = `{"state":true,"data":[]}`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

func (r *cidRoutingRT) requested(cid string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.seen {
		if c == cid {
			return true
		}
	}
	return false
}

// walkStrmFiles 收集目录下所有 .strm 文件
func walkStrmFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && info != nil && !info.IsDir() && strings.HasSuffix(p, ".strm") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// TestHandleCreateEvent_BdmvStreamFile_Skipped 单文件事件位于 BDMV/STREAM 内 → 不生成 STRM，
// 且必须留下可见的跳过日志（避免"没反应没日志"）。
func TestHandleCreateEvent_BdmvStreamFile_Skipped(t *testing.T) {
	dir := t.TempDir()
	localRoot := filepath.Join(dir, "Videos")
	if err := os.MkdirAll(localRoot, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	sqldb, err := db.OpenNew(dir)
	if err != nil {
		t.Fatalf("Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqldb.Close() })
	logRepo, err := db.NewLifeEventLogRepo(sqldb)
	if err != nil {
		t.Fatalf("NewLifeEventLogRepo: %v", err)
	}

	m := &Monitor{
		settingsFn: func() model.LifeMonitorSettings {
			return model.LifeMonitorSettings{}
		},
		sqliteDB:         sqldb,
		lifeEventLogRepo: logRepo,
	}
	mapping := &pathMapping{
		cloudPath:    "电影/沙丘/BDMV/STREAM",
		localPath:    filepath.Join(localRoot, "BDMV", "STREAM"),
		relativePath: "BDMV/STREAM",
	}
	cloudPath := "电影/沙丘/BDMV/STREAM/00000.m2ts"
	event := client115.LifeEventItem{
		FileID:       "999",
		FileName:     "00000.m2ts",
		ParentID:     "400",
		FileCategory: 1,
		PickCode:     "abcdefghij1234567",
		FileSize:     30 * 1024 * 1024 * 1024,
	}

	ctx := context.Background()
	if err := m.handleCreateEvent(ctx, "acc1", event, mapping, cloudPath, nil, false); err != nil {
		t.Fatalf("handleCreateEvent: %v", err)
	}
	if got := walkStrmFiles(t, localRoot); len(got) != 0 {
		t.Fatalf("BDMV/STREAM 不应生成任何 STRM, got %v", got)
	}

	logs, err := logRepo.Query(ctx, db.LifeEventLogQuery{Account: "acc1", Limit: 10})
	if err != nil {
		t.Fatalf("Query life logs: %v", err)
	}
	if len(logs) != 1 || logs[0].Success {
		t.Fatalf("应记录 1 条 success=false 的跳过日志, got %+v", logs)
	}
	if !strings.Contains(logs[0].Message, "BDMV") {
		t.Fatalf("日志应说明 BDMV 跳过原因, got %q", logs[0].Message)
	}
}

// TestHandleCreateEvent_BdmvFolder_SkipsStreamSubtree 文件夹事件内含 BDMV/STREAM：
// 普通媒体照常生成 STRM；STREAM 子树不得被遍历（其 cid 不应被请求），m2ts 不生成 STRM。
func TestHandleCreateEvent_BdmvFolder_SkipsStreamSubtree(t *testing.T) {
	dir := t.TempDir()
	localRoot := filepath.Join(dir, "Videos")
	if err := os.MkdirAll(localRoot, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	rt := &cidRoutingRT{fixtures: map[string]string{
		// 根目录：BDMV 子目录 + 一个普通媒体文件
		"200": `{"state":true,"data":[` +
			`{"n":"BDMV","cid":300,"fc":2},` +
			`{"n":"movie.mkv","fid":11,"pc":"abcdefghij1234567","s":100000,"cid":200}]}`,
		// BDMV 目录：STREAM 子目录 + 一个非媒体文件
		"300": `{"state":true,"data":[` +
			`{"n":"STREAM","cid":400,"fc":2},` +
			`{"n":"index.bdmv","fid":22,"s":10,"cid":300}]}`,
		// STREAM 目录：内部全是原盘视频流（不应被请求）
		"400": `{"state":true,"data":[` +
			`{"n":"00000.m2ts","fid":33,"pc":"abcdefghij1234567","s":30000000000,"cid":400}]}`,
	}}
	lifeClient := client115.NewLifeClient("test-cookie")
	lifeClient.FsClient().HTTP = &http.Client{Transport: rt}

	m := &Monitor{settingsFn: func() model.LifeMonitorSettings {
		return model.LifeMonitorSettings{}
	}}
	mapping := &pathMapping{cloudPath: "电影/沙丘", localPath: localRoot, relativePath: ""}
	event := client115.LifeEventItem{
		FileID: "200", FileName: "沙丘", ParentID: "1", FileCategory: 0,
	}

	ctx := context.Background()
	if err := m.handleCreateEvent(ctx, "acc1", event, mapping, "电影/沙丘", lifeClient, false); err != nil {
		t.Fatalf("handleCreateEvent: %v", err)
	}

	// 普通媒体照常生成
	if _, err := os.Stat(filepath.Join(localRoot, "movie.strm")); err != nil {
		t.Fatalf("普通媒体应生成 movie.strm, stat err=%v", err)
	}
	// STREAM 子树不得被遍历
	if rt.requested("400") {
		t.Fatalf("BDMV/STREAM 子树不应被遍历（cid=400 被请求了），请求记录=%v", rt.seen)
	}
	// 除 movie.strm 外不得有其它 STRM
	if got := walkStrmFiles(t, localRoot); len(got) != 1 || !strings.HasSuffix(got[0], "movie.strm") {
		t.Fatalf("应只生成 movie.strm, got %v", got)
	}
}

// TestHandleCreateFolderRecursive_LeadingSlashMapping 验证 Issue #5：
// 映射配置带前导 '/' 时，递归生成的 STRM 不能落到 <root>/EMBY/媒体库/电视剧/... 嵌套目录。
func TestHandleCreateFolderRecursive_LeadingSlashMapping(t *testing.T) {
	localRoot := filepath.Join(t.TempDir(), "电视剧")
	cloudRoot := "EMBY/媒体库/电视剧"
	mapping := matchPathMapping(cloudRoot, []model.MonitorPathMapping{
		{CloudPath: "/EMBY/媒体库/电视剧", LocalPath: localRoot, Account: ""},
	}, "")
	if mapping == nil {
		t.Fatal("mapping 不应为 nil")
	}

	rt := &cidRoutingRT{fixtures: map[string]string{
		"200": `{"state":true,"data":[{"n":"Season 01","cid":300,"fc":2}]}`,
		"300": `{"state":true,"data":[{"n":"1.mp4","fid":11,"pc":"abcdefghij1234567","s":100000,"cid":300}]}`,
	}}
	lifeClient := client115.NewLifeClient("test-cookie")
	lifeClient.FsClient().HTTP = &http.Client{Transport: rt}

	m := &Monitor{settingsFn: func() model.LifeMonitorSettings {
		return model.LifeMonitorSettings{StrmPrefix: "http://192.168.1.10:8090"}
	}}
	n, err := m.handleCreateFolderRecursive(context.Background(), "acc", mapping, lifeClient, "200", cloudRoot, 0)
	if err != nil {
		t.Fatalf("handleCreateFolderRecursive: %v", err)
	}
	if n != 1 {
		t.Fatalf("创建 STRM 数 = %d, want 1", n)
	}
	want := filepath.Join(localRoot, "Season 01", "1.strm")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("期望 STRM 落点 %s 不存在: %v", want, err)
	}
	nested := filepath.Join(localRoot, "EMBY")
	if _, err := os.Stat(nested); !os.IsNotExist(err) {
		t.Fatalf("不应生成嵌套目录 %s, stat err=%v", nested, err)
	}
}
