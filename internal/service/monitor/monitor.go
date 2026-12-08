// Package monitor 生活事件监控与 STRM 同步
// monitor.go 监控编排器（对齐 frontend/src/lib/eventMonitor.ts + eventMonitorState.ts）
package monitor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/client115"
	"github.com/wabisabi926/faststrm/internal/service/db"
	"github.com/wabisabi926/faststrm/internal/service/emby"
	"github.com/wabisabi926/faststrm/internal/service/journal"
	"github.com/wabisabi926/faststrm/internal/service/runtime"
	"github.com/wabisabi926/faststrm/internal/service/strm"
	"github.com/wabisabi926/faststrm/pkg/logger"
)

// ==================== 接口定义 ====================

// Notifier 通知接口（避免直接依赖 notify 包）
// 对齐 TS telegram.sendTelegramNotification
type Notifier interface {
	// Notify 发送文本通知
	Notify(ctx context.Context, message string) error
	// NotifyWithPhoto 发送带图片的通知
	NotifyWithPhoto(ctx context.Context, caption, photoURL string) error
}

// AccountReader 账号读取接口（由 store.AccountStore 实现）
type AccountReader interface {
	Get(name string) *model.AccountInfo
	// SetCookieStatus 写入三态状态（valid/invalid/unknown）；unknown 不覆盖已有明确状态。
	SetCookieStatus(name, status string, errno int, source string) error
}

// ==================== 类型定义 ====================

// AccountMonitor 单账号监控状态
type AccountMonitor struct {
	Account      string
	Timer        *time.Timer
	Running      bool
	LastPollTime int64
	EventCount   int
	// 非导出字段
	fromTime            int64                     // 游标：上次处理的最大 update_time
	fromID              int64                     // 游标：上次处理的最大 event id
	cancel              context.CancelFunc        // 停止 pollLoop
	lastErr             string                    // 最近一次错误
	consecutiveFailures int                       // 连续认证失败次数（仅 isAuthError 累加，成功清零）
	cookieMarkedInvalid bool                      // 是否已标记 cookie 失效
	rateLimiter         *client115.APIRateLimiter // API 冷却限流器
	// 异常处理：失败指数退避 + 通知去重/节流
	consecutiveErrors  int   // 连续轮询失败次数（任意错误累加，成功清零；驱动指数退避，并由 Status 暴露）
	backoffUntil       int64 // 退避截止时间（UnixMilli，0 表示不处于退避中）
	lastPollErrNotify  int64 // 上次轮询错误通知时间（毫秒），用于节流去重
	lastBatchErrNotify int64 // 上次批量事件错误通知时间（毫秒），用于节流去重
	// 风控/限流识别（P0-3）：与 cookie 失效区分，触发更长的冷却降温
	rateLimitHits       int   // 连续风控/限流次数（成功清零），驱动冷却时长
	lastRateLimitNotify int64 // 上次风控告警时间（毫秒），独立节流
	// 文件删除批量聚合（oncePoll 串行，每轮 reset，批次结束按父目录合并发送）
	delCollector *deleteNotifyCollector
	// 事件级失败计数：同一事件连续失败超过上限后转死信并推进游标，
	// 避免一个永久失败事件阻塞该账号后续所有事件。
	eventFailures map[string]int
}

// AccountMonitorStatus 账号监控状态（对外暴露）
type AccountMonitorStatus struct {
	Account             string `json:"account"`
	Running             bool   `json:"running"`
	LastPollTime        int64  `json:"lastPollTime"`
	EventCount          int    `json:"eventCount"`
	Error               string `json:"error,omitempty"`
	FromID              int64  `json:"fromId"`
	FromTime            int64  `json:"fromTime"`
	BackoffUntil        int64  `json:"backoffUntil,omitempty"`
	ConsecutiveErrors   int    `json:"consecutiveErrors,omitempty"`
	ConsecutiveFailures int    `json:"consecutiveFailures,omitempty"`
	CookieMarkedInvalid bool   `json:"cookieMarkedInvalid,omitempty"`
}

// Monitor 生活事件监控编排器
// 对齐 TS eventMonitor + eventMonitorState
type Monitor struct {
	config           model.LifeMonitorSettings
	accounts         map[string]*AccountMonitor
	settingsFn       func() model.LifeMonitorSettings
	lifeEventRepo    *db.LifeEventRepo
	lifeEventLogRepo *db.LifeEventLogRepo
	sqliteDB         *sql.DB // 可选，用于写回 filePathDb（302 模式反查 pickcode）
	runtime          *runtime.StateManager
	notifier         Notifier
	accountReader    AccountReader
	dedup            *EventDeduplicator       // 事件去重器
	intent           *intentSuppressor        // P3-4 文件夹递归意图互斥（防重复 create）
	embyRefresh      *emby.MediaServerRefresh // Emby 媒体库刷库服务
	notifyMerger     *NotifyMerger            // P2-8 通知合并器
	managed          strm.ManagedRecorder     // STRM 托管登记（可为 nil）
	// appSettingsFn 全局设置读取器（读取 DownloadExtensions 等），可为 nil
	appSettingsFn func() *model.Settings
	// 字幕/元数据同步用有界队列 + 固定 worker：事件循环只入队，不阻塞。
	metadataJobs      chan metadataJob
	metadataJobsOnce  sync.Once
	metadataBacklogMu sync.Mutex
	metadataBacklog   []metadataJob
	// metadataSyncFn / downloadRelatedFileFn 仅用于测试注入；生产为 nil，走真实实现。
	metadataSyncFn        func(context.Context, string, client115.LifeEventItem, string, *client115.LifeClient) (string, error)
	downloadRelatedFileFn func(context.Context, *client115.LifeClient, string, string, string) error
	mu                    sync.RWMutex

	// prefixCIDCache 映射云端前缀 → cid 缓存（P0-2 前缀反查用，避免每个事件都打 /files/getid）
	prefixCIDMu    sync.Mutex
	prefixCIDCache map[string]prefixCIDEntry

	// folderVerifyCache 目录路径缓存校验结果：move/rename 事件不能盲信 folders 表，
	// 必须用 API 确认 path 仍对应同一个 cid。正/负结果都短 TTL 缓存。
	folderVerifyMu    sync.Mutex
	folderVerifyCache map[string]folderVerifyEntry
}

// ==================== 构造函数 ====================

// NewMonitor 创建监控器
// settingsFn: 热重载配置函数（每次调用返回最新配置）
// accountReader: 账号读取器（用于获取 cookie）
// embyRefresh: Emby 媒体库刷库服务（可为 nil）
// sqliteDB: 可选，用于写回 pickcode 到 filePathDb（302 模式需要）
func NewMonitor(
	settingsFn func() model.LifeMonitorSettings,
	lifeEventRepo *db.LifeEventRepo,
	lifeEventLogRepo *db.LifeEventLogRepo,
	stateMgr *runtime.StateManager,
	notifier Notifier,
	accountReader AccountReader,
	embyRefresh *emby.MediaServerRefresh,
	sqliteDB ...*sql.DB,
) *Monitor {
	config := model.LifeMonitorSettings{}
	if settingsFn != nil {
		config = settingsFn()
	}

	// 初始化去重器
	var dedup *EventDeduplicator
	if config.EnableDedup {
		dedup = NewEventDeduplicator(config.DedupWindow())
	}

	var dbPtr *sql.DB
	if len(sqliteDB) > 0 {
		dbPtr = sqliteDB[0]
	}

	return &Monitor{
		config:           config,
		accounts:         make(map[string]*AccountMonitor),
		settingsFn:       settingsFn,
		lifeEventRepo:    lifeEventRepo,
		lifeEventLogRepo: lifeEventLogRepo,
		sqliteDB:         dbPtr,
		runtime:          stateMgr,
		notifier:         notifier,
		accountReader:    accountReader,
		dedup:            dedup,
		intent:           newIntentSuppressor(6 * time.Hour),
		embyRefresh:      embyRefresh,
		notifyMerger:     NewNotifyMerger(notifier),
	}
}

// SetManagedRecorder 注入 STRM 托管登记器（服务启动/测试用）。
func (m *Monitor) SetManagedRecorder(rec strm.ManagedRecorder) {
	m.managed = rec
}

// ==================== 生命周期管理 ====================

// Start 启动单个账号的监控轮询
func (m *Monitor) Start(ctx context.Context, account string) error {
	config := m.settingsFn()
	if !config.Enabled {
		return fmt.Errorf("请先启用监控并保存配置")
	}

	// 检查账号是否在监控列表中
	found := false
	for _, acc := range config.Accounts {
		if acc == account {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("账号 %s 不在监控列表中", account)
	}

	m.mu.Lock()
	if accMon, ok := m.accounts[account]; ok && accMon.Running {
		m.mu.Unlock()
		return fmt.Errorf("账号 %s 的监控已在运行中", account)
	}

	// 创建独立 context 用于停止 goroutine（不继承请求 ctx，避免 HTTP 请求结束后 context 被取消）
	accCtx, cancel := context.WithCancel(context.Background())

	// 初始化 API 限流器
	var rateLimiter *client115.APIRateLimiter
	if config.EnableRateLimit {
		rateLimiter = client115.NewAPIRateLimiter(config.RateLimit())
	}

	accMon := &AccountMonitor{
		Account:             account,
		Running:             true,
		cancel:              cancel,
		consecutiveFailures: 0,
		rateLimiter:         rateLimiter,
		delCollector:        &deleteNotifyCollector{},
		eventFailures:       make(map[string]int),
	}

	// P2-9: 从 DB 恢复事件游标（对齐参考项目重启后恢复 fromID/fromTime）
	if m.lifeEventRepo != nil {
		if fromID, fromTime, err := m.lifeEventRepo.LoadCursor(context.Background(), account); err != nil {
			logger.S().Warnf("[Monitor] 恢复游标失败 account=%s: %v", account, err)
		} else if fromID > 0 || fromTime > 0 {
			accMon.fromID = fromID
			accMon.fromTime = fromTime
			logger.S().Infof("[Monitor] 恢复游标 account=%s fromID=%d fromTime=%d", account, fromID, fromTime)
		}
	}

	m.accounts[account] = accMon
	m.mu.Unlock()

	logger.S().Infof("[Monitor] 启动监控: account=%s, 轮询间隔=%v", account, config.PollIntervalDur())

	go m.pollLoop(accCtx, account)

	return nil
}

// Stop 停止单个账号的监控
func (m *Monitor) Stop(account string) {
	m.mu.Lock()
	accMon, ok := m.accounts[account]
	if !ok {
		m.mu.Unlock()
		return
	}

	accMon.Running = false
	if accMon.cancel != nil {
		accMon.cancel()
		accMon.cancel = nil
	}
	if accMon.Timer != nil {
		accMon.Timer.Stop()
	}
	m.mu.Unlock()

	logger.S().Infof("[Monitor] 停止监控: account=%s", account)
}

// StartAll 启动所有配置账号的监控
func (m *Monitor) StartAll(ctx context.Context) error {
	config := m.settingsFn()
	if !config.Enabled {
		return fmt.Errorf("监控未启用")
	}

	for _, account := range config.Accounts {
		if err := m.Start(ctx, account); err != nil {
			logger.S().Warnf("[Monitor] 启动账号 %s 失败: %v", account, err)
		}
	}
	return nil
}

// StopAll 停止所有监控
func (m *Monitor) StopAll() {
	m.mu.RLock()
	var toStop []string
	for account, accMon := range m.accounts {
		if accMon.Running {
			toStop = append(toStop, account)
		}
	}
	m.mu.RUnlock()

	for _, account := range toStop {
		m.Stop(account)
	}
}

// Refresh 热重载配置，按需启停监控
func (m *Monitor) Refresh() {
	config := m.settingsFn()

	m.mu.Lock()
	m.config = config

	// 更新去重器配置
	if config.EnableDedup && m.dedup == nil {
		m.dedup = NewEventDeduplicator(config.DedupWindow())
	} else if !config.EnableDedup {
		if m.dedup != nil {
			m.dedup.Close()
		}
		m.dedup = nil
	}

	m.mu.Unlock()

	if !config.Enabled {
		m.StopAll()
		return
	}

	// 构建配置中的账号集合
	configuredSet := make(map[string]bool, len(config.Accounts))
	for _, acc := range config.Accounts {
		configuredSet[acc] = true
	}

	// 停止不在配置中的账号
	m.mu.RLock()
	var toStop []string
	for account, accMon := range m.accounts {
		if !configuredSet[account] && accMon.Running {
			toStop = append(toStop, account)
		}
	}
	m.mu.RUnlock()
	for _, acc := range toStop {
		m.Stop(acc)
	}

	// 启动新加入的账号
	ctx := context.Background()
	for _, account := range config.Accounts {
		m.mu.RLock()
		accMon, ok := m.accounts[account]
		running := ok && accMon.Running
		m.mu.RUnlock()
		if !running {
			if err := m.Start(ctx, account); err != nil {
				logger.S().Warnf("[Monitor] Refresh 启动账号 %s 失败: %v", account, err)
			}
		}
	}
}

// RecentEvents 返回最近 n 条生活事件日志（时间倒序）；repo 不可用时返回 nil。
// 供 TG /status 展示「最近事件」。
func (m *Monitor) RecentEvents(ctx context.Context, n int) []db.LifeEventLog {
	if m.lifeEventLogRepo == nil || n <= 0 {
		return nil
	}
	logs, err := m.lifeEventLogRepo.Query(ctx, db.LifeEventLogQuery{Limit: n})
	if err != nil {
		return nil
	}
	return logs
}

// Status 返回所有配置账号的监控状态
func (m *Monitor) Status() map[string]AccountMonitorStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	config := m.settingsFn()
	result := make(map[string]AccountMonitorStatus, len(config.Accounts))

	for _, account := range config.Accounts {
		if accMon, ok := m.accounts[account]; ok {
			result[account] = AccountMonitorStatus{
				Account:             account,
				Running:             accMon.Running,
				LastPollTime:        accMon.LastPollTime,
				EventCount:          accMon.EventCount,
				Error:               accMon.lastErr,
				FromID:              accMon.fromID,
				FromTime:            accMon.fromTime,
				BackoffUntil:        accMon.backoffUntil,
				ConsecutiveErrors:   accMon.consecutiveErrors,
				ConsecutiveFailures: accMon.consecutiveFailures,
				CookieMarkedInvalid: accMon.cookieMarkedInvalid,
			}
		} else {
			result[account] = AccountMonitorStatus{
				Account: account,
				Running: false,
			}
		}
	}

	return result
}

// VerifyAccount 验证账号的 115 API 连通性
func (m *Monitor) VerifyAccount(ctx context.Context, account string) error {
	cookie, err := m.getCookie(account)
	if err != nil {
		return err
	}

	lifeClient := client115.NewLifeClientWithRateLimit(cookie)

	// 测试生活事件开关
	if err := lifeClient.LifeShow(ctx); err != nil {
		m.markCookiePotentiallyInvalid(account, err)
		return fmt.Errorf("生活事件未开启或 cookie 失效: %w", err)
	}

	// 测试拉取事件：限制近1小时窗口，避免移除分页上限后拉取全部历史
	events, err := lifeClient.PullEvents(ctx, account, time.Now().Unix()-3600, 0)
	if err != nil {
		m.markCookiePotentiallyInvalid(account, err)
		return fmt.Errorf("拉取事件失败: %w", err)
	}

	// 验证成功，重置连续失败计数
	m.resetConsecutiveFailures(account)

	// 生活事件可用不等于下载直链可用，故以权威探测结果回写账号状态：
	// 探测有效 → valid（清除此前的失效标记）；探测失败 → 按类型判定。
	if m.accountReader != nil {
		oldStatus := ""
		if acc := m.accountReader.Get(account); acc != nil {
			oldStatus = acc.EffectiveCookieStatus()
		}
		status := model.CookieStatusUnknown
		errno := 0
		switch perr := client115.ProbeAccount(ctx, cookie); {
		case perr == nil:
			status = model.CookieStatusValid
		case client115.IsAuthError(perr):
			status = model.CookieStatusInvalid
			errno = client115.ErrnoOf(perr)
		}
		if serr := m.accountReader.SetCookieStatus(account, status, errno, model.CookieSourceMonitor); serr != nil {
			logger.S().Warnf("[Monitor] 回写账号状态失败 account=%s: %v", account, serr)
		}
		if status == model.CookieStatusValid && oldStatus == model.CookieStatusInvalid && m.accountAlertEnabled(false) && m.notifier != nil {
			msg := fmt.Sprintf("账号 %s Cookie 已恢复有效", account)
			_ = m.notifier.Notify(ctx, msg)
		}
	}

	logger.S().Infof("[Monitor] 账号 %s 验证成功，最近事件数: %d", account, len(events))
	return nil
}

// ==================== 轮询循环 ====================

// pollLoop 单账号轮询循环
// 使用 time.Timer 而非 time.Ticker，以支持动态调整轮询间隔
func (m *Monitor) pollLoop(ctx context.Context, account string) {
	var interval time.Duration
	var config model.LifeMonitorSettings

	// 首次立即触发
	timer := time.NewTimer(0)

	// 存储 timer 到 AccountMonitor（允许 Stop 时提前停止）
	m.mu.Lock()
	if accMon, ok := m.accounts[account]; ok {
		accMon.Timer = timer
	} else {
		m.mu.Unlock()
		timer.Stop()
		return
	}
	m.mu.Unlock()

	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			// 检查运行状态
			m.mu.RLock()
			accMon, ok := m.accounts[account]
			running := ok && accMon.Running
			m.mu.RUnlock()
			if !running {
				return
			}

			// 执行轮询
			if err := m.oncePoll(ctx, account); err != nil {
				logger.S().Errorf("[Monitor] 轮询失败 account=%s: %v", account, err)
			}

			// 重置 timer（读取最新间隔，支持热重载）
			config = m.settingsFn()
			interval = pollIntervalDur(config)
			// P0-2：若账号处于失败退避窗口内，本轮等待退避剩余时间（不小于配置间隔）
			m.mu.RLock()
			if accMon, ok := m.accounts[account]; ok && accMon.backoffUntil > 0 {
				remain := time.Until(time.UnixMilli(accMon.backoffUntil))
				if remain <= 0 {
					accMon.backoffUntil = 0
				} else if remain > interval {
					logger.S().Infof("[Monitor] 账号 %s 处于退避窗口，本轮等待 %v", account, remain)
					interval = remain
				}
			}
			m.mu.RUnlock()
			timer.Reset(interval)
		}
	}
}

// oncePoll 单次轮询周期
// 1. 检查全量扫描挂起
// 2. 拉取事件（含重试）
// 3. 逐个处理事件（含去重）
// 4. 更新账号状态
// 5. 错误时记录日志
func (m *Monitor) oncePoll(ctx context.Context, account string) error { //nolint:cyclop // complexity: 27
	// 1. 检查全量扫描挂起
	if m.runtime != nil {
		ok, suspendedUntil := m.runtime.TryPollMonitor(account)
		if !ok {
			logger.S().Infof("[Monitor] account=%s 被挂起（全量扫描中），跳过本次轮询, 恢复时间: %s",
				account, time.UnixMilli(suspendedUntil).Format(time.RFC3339))
			return nil
		}
	}

	// 2. 获取账号 cookie
	cookie, err := m.getCookie(account)
	if err != nil {
		m.handlePollError(account, err)
		m.appendLog(ctx, account, "poll", false, "", "", fmt.Sprintf("获取 cookie 失败: %v", err))
		return err
	}

	// 3. 创建 LifeClient（用于拉取事件和路径解析）
	lifeClient := client115.NewLifeClientWithRateLimit(cookie)

	// 4. 拉取事件（含重试和 API 冷却）
	config := m.settingsFn()
	events, err := m.pullEventsWithRetry(ctx, account, lifeClient, config)
	if err != nil {
		m.handlePollError(account, err)
		m.appendLog(ctx, account, "poll", false, "", "", fmt.Sprintf("拉取事件失败: %v", err))
		return err
	}

	// 5. 逐个处理事件（游标过滤，不需要 in-memory dedup）
	var counts PollCounts
	ctx2 := WithPollCounts(ctx, &counts)
	// 开启删除批次收集器：本批次内文件删除按父目录聚合，避免整季每集一条
	m.mu.Lock()
	var delCol *deleteNotifyCollector
	if accMon, ok := m.accounts[account]; ok {
		delCol = accMon.delCollector
		delCol.begin()
	}
	m.mu.Unlock()
	cursorID := int64(0)
	cursorTime := int64(0)
	// P1-4: 逆序处理（对齐参考项目 reversed(events_batch)）
	// 115 API 返回的事件按时间倒序（最新在前），逆序后最早事件先处理
	// 保证同一文件的多个事件按时间顺序执行（如先创建再重命名）
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}

	for _, event := range events {
		if ctx2.Err() != nil {
			break
		}

		counts.AddEntered()
		if err := m.processEvent(ctx2, account, event, lifeClient); err != nil {
			counts.AddError(err)
			key := monitorEventKey(event)
			attempts := m.bumpEventFailure(account, key)
			logger.S().Warnf("[Monitor] 处理事件失败 account=%s type=%d file=%s attempts=%d: %v",
				account, event.Type, event.FileName, attempts, err)
			if attempts < monitorMaxEventAttempts {
				// 游标不能越过失败事件：下一轮从同一位置重新拉取，避免事件永久丢失。
				break
			}
			// 连续失败达到上限：转入死信，推进游标并继续处理后续事件，
			// 否则一个永久失败事件会让整个账号的事件管道永久停摆。
			m.clearEventFailure(account, key)
			m.markDedupProcessed(event)
			msg := fmt.Sprintf("事件连续失败 %d 次，已转入死信并跳过: %s (%v)", attempts, event.FileName, err)
			logger.S().Errorf("[Monitor] %s account=%s event=%s", msg, account, key)
			m.appendLog(ctx2, account, "dead-letter", false, event.FilePath, "", msg)
			if eid, _ := strconv.ParseInt(event.ID, 10, 64); eid > 0 {
				cursorID = eid
				cursorTime = event.UpdateTime
			} else if event.UpdateTime > 0 {
				// 没有 event id 时至少推进时间游标，避免同一死信事件无限重现。
				cursorTime = event.UpdateTime + 1
			}
			continue
		}
		m.clearEventFailure(account, monitorEventKey(event))

		// P1-5: 游标成对推进（对齐参考项目 once_pull 的 return_from_id/return_from_time）
		// 逆序后按时间正序处理，最后成功处理的事件即本批次最新事件。
		// 游标始终取自同一事件的 (id, update_time)，避免独立取 max(id)/max(time) 拼出虚拟游标。
		if eid, _ := strconv.ParseInt(event.ID, 10, 64); eid > 0 {
			cursorID = eid
			cursorTime = event.UpdateTime
		}
	}

	// 批次结束：按父目录聚合发送收集到的文件删除通知
	m.flushDeleteNotifications(ctx2, account, delCol)

	// 6. 更新账号状态和游标
	m.mu.Lock()
	if accMon, ok := m.accounts[account]; ok {
		// 游标推进：有事件时使用本批次最新事件的 (id, update_time) 成对更新
		if cursorID > 0 {
			accMon.fromID = cursorID
			accMon.fromTime = cursorTime
		} else if len(events) == 0 && accMon.fromTime == 0 && accMon.fromID == 0 {
			// 首次无事件：用 pullEventsWithRetry 使用的 fromTime 回写游标
			// pullEventsWithRetry 内部在 fromTime=0 时设为 now()-300，这里同步
			accMon.fromTime = time.Now().Unix() - 300
		}
		accMon.LastPollTime = time.Now().UnixMilli()
		accMon.EventCount += counts.Effective
		accMon.consecutiveFailures = 0
		// cookieMarkedInvalid 不在此清零：cookie 失效通知只发一次，
		// 直到 VerifyAccount 成功（resetConsecutiveFailures）才允许重发，避免间歇性恢复导致循环刷屏
		// 轮询成功：清零退避状态，恢复正常轮询节奏
		accMon.consecutiveErrors = 0
		accMon.rateLimitHits = 0
		accMon.backoffUntil = 0
		if counts.LastError != nil {
			accMon.lastErr = counts.LastError.Error()
		} else if counts.Errors > 0 {
			accMon.lastErr = fmt.Sprintf("%d/%d 事件处理失败", counts.Errors, counts.Entered)
		} else {
			accMon.lastErr = ""
		}
	}
	m.mu.Unlock()

	// P2-9: 持久化游标到 DB（对齐参考项目 db_helper.upsert_batch）
	if m.lifeEventRepo != nil {
		finalFromID := cursorID
		finalFromTime := cursorTime
		if finalFromID == 0 {
			// 无事件时也要保存当前 fromTime（首次启动后）
			if accMon, ok := m.accounts[account]; ok {
				finalFromID = accMon.fromID
				finalFromTime = accMon.fromTime
			}
		}
		if finalFromID > 0 || finalFromTime > 0 {
			if err := m.lifeEventRepo.SaveCursor(context.Background(), account, finalFromID, finalFromTime); err != nil {
				logger.S().Warnf("[Monitor] 保存游标失败 account=%s: %v", account, err)
			}
		}
	}

	if len(events) > 0 || counts.Entered > 0 {
		logger.S().Infof("[Monitor] account=%s poll summary: pulled=%d %s from_id=%d from_time=%d",
			account, len(events), counts.Summary(), cursorID, cursorTime)
	}

	// 事件处理错误摘要通知：批量事件中有失败时主动推送
	if counts.Errors > 0 && m.notifier != nil {
		m.notifyEventBatchError(account, events, &counts)
	}

	return nil
}

// monitorMaxEventAttempts 同一事件在内存中连续失败的最大次数，超过后转死信。
const monitorMaxEventAttempts = 3

func monitorEventKey(event client115.LifeEventItem) string {
	if event.ID != "" {
		return event.ID
	}
	return event.FileID + ":" + strconv.Itoa(event.Type)
}

func (m *Monitor) bumpEventFailure(account, key string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	accMon, ok := m.accounts[account]
	if !ok {
		return 1
	}
	if accMon.eventFailures == nil {
		accMon.eventFailures = make(map[string]int)
	}
	accMon.eventFailures[key]++
	return accMon.eventFailures[key]
}

func (m *Monitor) clearEventFailure(account, key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if accMon, ok := m.accounts[account]; ok && accMon.eventFailures != nil {
		delete(accMon.eventFailures, key)
	}
}

// pullEventsWithRetry 带重试的事件拉取（游标模式：from_time + from_id）
func (m *Monitor) pullEventsWithRetry(
	ctx context.Context,
	account string,
	lifeClient *client115.LifeClient,
	config model.LifeMonitorSettings,
) ([]client115.LifeEventItem, error) {
	m.mu.RLock()
	accMon, ok := m.accounts[account]
	fromTime := int64(0)
	fromID := int64(0)
	if ok {
		fromTime = accMon.fromTime
		fromID = accMon.fromID
	}
	m.mu.RUnlock()

	// 首次启动（无持久化游标）：按用户选择的首次拉取模式决定起点。
	if fromTime == 0 && fromID == 0 {
		switch config.FirstPullMode {
		case "all":
			// 拉取全部历史事件；用户明确选择，可能产生较多事件。
			fromTime = 1
			logger.S().Infof("[Monitor] 首次启动 fromTime=1 (all history)")
		case "last":
			// 无游标时退回最近 5 分钟，避免把“继续”误解为拉全量。
			fromTime = time.Now().Unix() - 300
			logger.S().Infof("[Monitor] 首次启动无游标，fromTime=%d (now-300)", fromTime)
		default:
			fromTime = time.Now().Unix() - 300
			logger.S().Infof("[Monitor] 首次启动 fromTime=%d (now-300)", fromTime)
		}
	}

	maxRetries := config.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}
	retryDelay := config.RetryDelay()

	var lastErr error
	for attempt := maxRetries; attempt >= 0; attempt-- {
		// API 冷却等待
		m.mu.RLock()
		if accMon, ok := m.accounts[account]; ok && accMon.rateLimiter != nil {
			accMon.rateLimiter.Wait()
		}
		m.mu.RUnlock()

		events, err := lifeClient.PullEvents(ctx, account, fromTime, fromID)
		if err == nil {
			return events, nil
		}

		lastErr = err
		// 请求层已耗尽重试，轮询层再叠加只会放大 599/连接拒绝。
		if errors.Is(err, client115.ErrRequestRetried) {
			return nil, err
		}
		// 认证/限流错误不应在轮询内继续重试；交给 handlePollError 进入更长冷却。
		if client115.IsAuthError(client115.ClassifyError(err)) ||
			client115.IsRateLimitError(client115.ClassifyError(err)) {
			return nil, err
		}
		if attempt == 0 {
			break
		}

		// 指数退避：retryDelay ×2^step，上限 retryDelayMax，附加 [0, d/2) 抖动
		step := maxRetries - attempt
		delay := retryDelay
		for i := 0; i < step && delay < retryDelayMax; i++ {
			delay *= 2
		}
		if delay > retryDelayMax {
			delay = retryDelayMax
		}
		if half := delay / 2; half > 0 {
			delay += time.Duration(rand.Int63n(int64(half))) //nolint:gosec // G404 — 退避抖动，非安全用途，仅用于打散多账号重试峰值
		}
		logger.S().Warnf("[Monitor] 拉取事件失败 account=%s, 剩余重试=%d, 等待=%v: %v",
			account, attempt, delay, err)

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}

	return nil, fmt.Errorf("拉取事件失败（重试%d次）: %w", maxRetries, lastErr)
}

// ==================== Cookie 有效性自动检测 ====================

// 异常处理策略：失败指数退避 + 通知去重 + 通知节流
// 目标：账号异常时避免 TG 刷屏，同时避免对已异常账号高频轮询放大风控。
// 退避：连续失败按 30s ×2^n 递增、上限 10min，成功即清零（P0-2）。
// cookie 失效：通知每个账号只发一次，直到 VerifyAccount 成功才允许重发。
const (
	cookieInvalidStage = "cookie 可能已失效" // 标识 cookie 失效通知（绕过节流，因已由 cookieMarkedInvalid 去重）
	rateLimitStage     = "疑似触发 115 风控/限流"

	notifyCooldown          = 10 * time.Minute // 同一账号同类错误通知节流窗口
	rateLimitNotifyCooldown = 30 * time.Minute // 风控告警独立节流窗口（更长，避免刷屏）

	backoffBaseDelay = 30 * time.Second // 首次失败退避基数
	backoffMaxDelay  = 10 * time.Minute // 单次退避上限
	retryDelayMax    = 30 * time.Second // 单次轮询内重试退避上限

	rateLimitBaseDelay = 2 * time.Minute  // 风控/限流首次冷却基数（比普通退避更激进）
	rateLimitMaxDelay  = 30 * time.Minute // 风控/限流冷却上限
)

// isRateLimitError 判断错误是否为 115 风控/限流：
// 需先于 isAuthError 判定，避免把限流误判为 cookie 失效。
// 统一委托 client115.ClassifyError：先看类型化 errno，再按文案兜底。
func isRateLimitError(err error) bool {
	return client115.IsRateLimitError(client115.ClassifyError(err))
}

// isAuthError 判断错误是否为认证/授权错误（Cookie 失效）。
func isAuthError(err error) bool {
	return client115.IsAuthError(client115.ClassifyError(err))
}

// handlePollError 处理轮询错误：
//  1. 识别风控/限流（P0-3），触发更长冷却降温并发送独立告警，不误判 cookie 失效；
//  2. 识别 cookie 失效，达阈值后去重告警一次；
//  3. 其他错误按普通指数退避处理并节流告警。
func (m *Monitor) handlePollError(account string, err error) {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return
	}

	// 先判定风控/限流，避免被 isAuthError 中 "invalid"/"auth" 等宽泛模式误判为 cookie 失效
	isRateLimit := isRateLimitError(err)
	isAuth := isAuthError(err)

	m.mu.Lock()
	accMon, ok := m.accounts[account]
	if ok {
		accMon.lastErr = err.Error()
		accMon.consecutiveErrors++
		if isRateLimit {
			// 风控/限流：申请更长的冷却退避，且不标记 cookie 失效（避免误判）
			accMon.rateLimitHits++
			accMon.consecutiveFailures = 0
			m.applyRateLimitCooldownLocked(accMon)
			// 只记首次命中，后续同一次风控由冷却退避拉长间隔，避免日志集中刷屏
			if accMon.rateLimitHits == 1 {
				journal.Warn("rate", fmt.Sprintf("账号 %s 触发 115 风控/限流，已进入冷却退避", account), nil)
			}
		} else {
			accMon.rateLimitHits = 0
			m.applyBackoffLocked(accMon)
			if isAuth {
				accMon.consecutiveFailures++
				if accMon.consecutiveFailures >= 3 && !accMon.cookieMarkedInvalid {
					accMon.cookieMarkedInvalid = true
					// cookie 失效：申请更长的冷却退避，降低对失效账号的高频轮询；
					// cookie 失效通知只发一次（由 cookieMarkedInvalid 去重），避免 TG 刷屏
					m.applyBackoffLocked(accMon)
					m.mu.Unlock()
					m.markCookiePotentiallyInvalid(account, err)
					m.notifyPollError(account, cookieInvalidStage, err)
					return
				}
			} else {
				accMon.consecutiveFailures = 0
			}
		}
	}
	m.mu.Unlock()

	switch {
	case isRateLimit:
		m.notifyPollError(account, rateLimitStage, err)
	case !isAuth:
		m.notifyPollError(account, "轮询异常", err)
	}
}

// applyBackoffLocked 依据连续失败次数计算并设置账号退避截止时间（P0-2）
//
//	策略：base=30s，指数 ×2^n，上限 10min，附加 [0, d/2) 抖动打散多账号重试尖峰。
//	成功轮询（oncePoll）或验证成功（resetConsecutiveFailures）会清零 backoffUntil。
//	调用方需持有 m.mu 写锁。
func (m *Monitor) applyBackoffLocked(accMon *AccountMonitor) {
	if accMon.consecutiveErrors <= 0 {
		return
	}
	d := backoffBaseDelay
	for i := 1; i < accMon.consecutiveErrors && d < backoffMaxDelay; i++ {
		d *= 2
	}
	if d > backoffMaxDelay {
		d = backoffMaxDelay
	}
	// 抖动 [0, d/2)，避免多账号在同一时刻集中重试
	if half := d / 2; half > 0 {
		d += time.Duration(rand.Int63n(int64(half))) //nolint:gosec // G404 — 退避抖动，非安全用途，仅用于打散多账号重试峰值
	}
	accMon.backoffUntil = time.Now().Add(d).UnixMilli()
}

// applyRateLimitCooldownLocked 风控/限流冷却降温（P0-3）
//
//	策略：base=2min（比普通退避更激进），指数 ×2^n，上限 30min，附加 [0, d/2) 抖动。
//	目的：被 115 风控命中后主动降温、降低后续请求频率，避免触发更严厉的限制。
//	调用方需持有 m.mu 写锁。
func (m *Monitor) applyRateLimitCooldownLocked(accMon *AccountMonitor) {
	if accMon.rateLimitHits <= 0 {
		return
	}
	d := rateLimitBaseDelay
	for i := 1; i < accMon.rateLimitHits && d < rateLimitMaxDelay; i++ {
		d *= 2
	}
	if d > rateLimitMaxDelay {
		d = rateLimitMaxDelay
	}
	if half := d / 2; half > 0 {
		d += time.Duration(rand.Int63n(int64(half))) //nolint:gosec // G404 — 退避抖动，非安全用途，仅用于打散多账号重试峰值
	}
	accMon.backoffUntil = time.Now().Add(d).UnixMilli()
}

// markCookiePotentiallyInvalid 标记账号 cookie 失效（认证类错误，来源 monitor）
func (m *Monitor) markCookiePotentiallyInvalid(account string, err error) {
	if m.accountReader == nil {
		return
	}
	classified := client115.ClassifyError(err)
	if !client115.IsAuthError(classified) {
		// 网络/限流/TLS 等临时故障不能改写账号状态，否则一次抖动就会让有效 Cookie 变红。
		logger.S().Warnf("[Monitor] 账号 %s 验证失败但非认证错误，保持原账号状态: %v", account, err)
		return
	}
	errno := client115.ErrnoOf(classified)
	if serr := m.accountReader.SetCookieStatus(account, model.CookieStatusInvalid, errno, model.CookieSourceMonitor); serr != nil {
		logger.S().Warnf("[Monitor] 标记 cookie 失效失败 account=%s: %v", account, serr)
	}
	logger.S().Warnf("[Monitor] 账号 %s cookie 可能已失效: %v", account, err)
}

// accountAlertsConfig 返回账号状态通知配置；未配置时返回 nil。
func (m *Monitor) accountAlertsConfig() *model.AccountAlertsSettings {
	if m.appSettingsFn == nil {
		return nil
	}
	s := m.appSettingsFn()
	if s == nil {
		return nil
	}
	return s.Telegram.AccountAlerts
}

func (m *Monitor) accountAlertEnabled(onError bool) bool {
	alerts := m.accountAlertsConfig()
	if alerts == nil || !alerts.Enabled {
		return false
	}
	if onError {
		return alerts.OnError
	}
	return alerts.OnRecover
}

// notifyPollError 主动推送轮询错误到 TG（参考项目 post_message 通知策略）
// 节流：普通错误同一账号 10 分钟内最多 1 条；风控告警独立 30 分钟节流；
// cookie 失效通知绕过节流（已由 cookieMarkedInvalid 去重，且受账号告警开关控制）。
func (m *Monitor) notifyPollError(account, stage string, err error) {
	if m.notifier == nil {
		return
	}
	if stage == cookieInvalidStage && !m.accountAlertEnabled(true) {
		return
	}
	// cookie 失效通知绕过节流（关键告警，且已去重）
	if stage != cookieInvalidStage {
		m.mu.Lock()
		if accMon, ok := m.accounts[account]; ok {
			now := time.Now().UnixMilli()
			if stage == rateLimitStage {
				// 风控告警独立以更长窗口节流，避免刷屏
				if accMon.lastRateLimitNotify > 0 && now-accMon.lastRateLimitNotify < int64(rateLimitNotifyCooldown) {
					m.mu.Unlock()
					logger.S().Infof("[Monitor] 账号 %s 风控告警节流中，跳过 (stage=%s)", account, stage)
					return
				}
				accMon.lastRateLimitNotify = now
			} else {
				if accMon.lastPollErrNotify > 0 && now-accMon.lastPollErrNotify < int64(notifyCooldown) {
					m.mu.Unlock()
					logger.S().Infof("[Monitor] 账号 %s 轮询错误通知节流中，跳过 (stage=%s)", account, stage)
					return
				}
				accMon.lastPollErrNotify = now
			}
		}
		m.mu.Unlock()
	}
	hint := "请检查 Cookie 状态或网络连接"
	if stage == rateLimitStage {
		hint = "疑似触发 115 风控/限流，已自动降温（延长轮询间隔）。请降低轮询频率或稍后重试"
	}
	msg := fmt.Sprintf("⚠️ <b>115 生活监控异常</b>\n\n账号: <code>%s</code>\n阶段: %s\n错误: %s\n\n%s",
		account, stage, err.Error(), hint)
	if err := m.notifier.Notify(context.Background(), msg); err != nil {
		logger.S().Warnf("[Monitor] 错误通知推送失败 account=%s: %v", account, err)
	}
}

// notifyEventBatchError 推送事件批量处理错误摘要到 TG
// 节流：同一账号 10 分钟内最多 1 条批量错误通知
func (m *Monitor) notifyEventBatchError(account string, events []client115.LifeEventItem, counts *PollCounts) {
	if m.notifier == nil || counts.Errors == 0 {
		return
	}
	// 节流去重：避免事件持续失败时刷屏
	m.mu.Lock()
	if accMon, ok := m.accounts[account]; ok {
		now := time.Now().UnixMilli()
		if accMon.lastBatchErrNotify > 0 && now-accMon.lastBatchErrNotify < int64(notifyCooldown) {
			m.mu.Unlock()
			logger.S().Infof("[Monitor] 账号 %s 批量错误通知节流中，跳过", account)
			return
		}
		accMon.lastBatchErrNotify = now
	}
	m.mu.Unlock()
	// 收集失败的事件（最多 5 条，避免消息过长）
	var failedItems []string
	for i, e := range events {
		if i >= 5 {
			break
		}
		failedItems = append(failedItems, fmt.Sprintf("  · [%d] %s (file_id=%s)", e.Type, e.FileName, e.FileID))
	}
	truncated := ""
	if len(events) > 5 {
		truncated = fmt.Sprintf("\n  ... 以及其他 %d 条", len(events)-5)
	}
	msg := fmt.Sprintf("⚠️ <b>115 生活监控事件处理异常</b>\n\n账号: <code>%s</code>\n总数: %d / 成功: %d / 失败: %d\n\n%s%s",
		account, counts.Entered, counts.Effective, counts.Errors,
		strings.Join(failedItems, "\n"), truncated)
	if err := m.notifier.Notify(context.Background(), msg); err != nil {
		logger.S().Warnf("[Monitor] 批量错误通知推送失败 account=%s: %v", account, err)
	}
}

// resetConsecutiveFailures 重置连续失败计数
func (m *Monitor) resetConsecutiveFailures(account string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if accMon, ok := m.accounts[account]; ok {
		accMon.consecutiveFailures = 0
		accMon.cookieMarkedInvalid = false
		// 同时清零退避状态（Start 验证成功调用）
		accMon.consecutiveErrors = 0
		accMon.rateLimitHits = 0
		accMon.backoffUntil = 0
	}
}

// ==================== 辅助方法 ====================

// getCookie 获取账号 cookie
func (m *Monitor) getCookie(account string) (string, error) {
	if m.accountReader == nil {
		return "", fmt.Errorf("accountReader 未设置")
	}
	acc := m.accountReader.Get(account)
	if acc == nil {
		return "", fmt.Errorf("账号 %s 不存在", account)
	}
	if acc.Cookie == "" {
		return "", fmt.Errorf("账号 %s 无 cookie", account)
	}
	return acc.Cookie, nil
}

// pollIntervalDur 计算轮询间隔（最小 5s，低于 5 兜底到 30s 防止配置打错打崩 115 API）
func pollIntervalDur(s model.LifeMonitorSettings) time.Duration {
	if s.PollInterval < 5 {
		return 30 * time.Second
	}
	return s.PollIntervalDur()
}

// GetDedupStats 获取去重器统计信息
func (m *Monitor) GetDedupStats() int {
	if m.dedup == nil {
		return 0
	}
	return m.dedup.Stats()
}

// SetAppSettingsFn 注入全局设置读取器（用于读取 DownloadExtensions 等）。
// 未注入时「字幕/元数据自动同步」功能自动关闭（不影响其他逻辑）。
func (m *Monitor) SetAppSettingsFn(fn func() *model.Settings) {
	m.appSettingsFn = fn
}
