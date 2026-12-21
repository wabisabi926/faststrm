package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/client115"
	"github.com/wabisabi926/faststrm/internal/service/db"
	"github.com/wabisabi926/faststrm/internal/service/sse"
	"github.com/wabisabi926/faststrm/internal/service/strm"
	"github.com/wabisabi926/faststrm/pkg/concurrency"
	"github.com/wabisabi926/faststrm/pkg/logger"
	"github.com/wabisabi926/faststrm/pkg/strmutil"
)

// scanRetryWait 列目录失败后的重试等待窗口（给 115 侧恢复时间）。
// 包级变量以便测试注入短等待。
var scanRetryWait = 20 * time.Second

// resolvedStrm 合并 settings + 任务覆盖后的最终 STRM 配置
type resolvedStrm struct {
	StrmPrefix         string
	StrmPrefixSource   string // 前缀来源：configured / auto_lan_ip / unresolved（用于日志与报错）
	StrmExtensions     map[string]struct{}
	DownloadExtensions map[string]struct{}
	// DisableEncode 对应全局「URL 编码」开关关闭：true 时参数值原样写入 URL。
	// 零值 false = 编码（安全默认）。
	DisableEncode bool
}

// resolveStrmSettings 合并全局 settings + 任务级自定义
// 对齐 TS resolveStrmSettings
func resolveStrmSettings(task *Task, s *model.Settings, baseURL, publicBaseURL string) resolvedStrm {
	r := resolvedStrm{
		StrmExtensions:     make(map[string]struct{}),
		DownloadExtensions: make(map[string]struct{}),
	}

	// 继承全局
	for _, ext := range s.StrmExtensions {
		r.StrmExtensions[normalizeExt(strings.ToLower(ext))] = struct{}{}
	}
	for _, ext := range s.DownloadExtensions {
		r.DownloadExtensions[normalizeExt(strings.ToLower(ext))] = struct{}{}
	}
	if len(r.StrmExtensions) == 0 {
		for _, ext := range model.DefaultStrmExtensions {
			r.StrmExtensions[normalizeExt(strings.ToLower(ext))] = struct{}{}
		}
	}

	// strmPrefix：任务覆盖 > 全局 > publicBaseURL > baseURL > 本机内网 IP 兜底
	//
	// 关键：回环地址（0.0.0.0 / 127.0.0.1 / localhost）会被跳过。
	// 历史行为是直接把 baseURL（默认 http://0.0.0.0:8090）写进 STRM，
	// 导致除本机外的设备全部无法播放，且用户很难定位原因。
	prefix, source := strm.ResolveStrmPrefixWithIPv6([]string{
		task.StrmPrefix,
		s.StrmPrefix,
		publicBaseURL,
		baseURL,
	}, strm.PortFromBaseURL(baseURL), s.Network.AllowWebIPv6)
	r.StrmPrefix = prefix
	r.StrmPrefixSource = source

	// URL 参数编码开关（全局设置，默认 true）。关闭后 file_name 等参数原样写入 URL，
	// 文件名含 '#'/'&'/'?' 等字符会破坏 URL，仅在确有需要时关闭。
	r.DisableEncode = !s.EnablePathEncoding

	return r
}

// isValidPickcode / shouldGenerateStrm / getStrmFileName 的实现在 pkg/strmutil，
// monitor 侧共用同一份（此前两个包各写了一遍，逐行相同）。

func isValidPickcode(pc string) bool { return strmutil.IsValidPickcode(pc) }

func shouldGenerateStrm(fileName string, fileSize, minFileSize int64, blacklist []string, matcher ...*concurrency.StringMatcher) (string, bool) {
	return strmutil.ShouldGenerateStrm(fileName, fileSize, minFileSize, blacklist, matcher...)
}

func getStrmFileName(fileName string) string { return strmutil.StrmFileName(fileName) }

// getRelPathStrmSuffix 基于相对路径（含扩展名）生成对应的 .strm 相对路径
// 等价于替换文件名为 getStrmFileName(name)
//
// 入参是「云端相对路径」，返回是「本地相对路径」：目录段与文件名都会做非法字符清理，
// 保证写入、增量判定、路径级清理三处拿到完全一致的本地路径。
func replaceRelPathExtToStrm(relPath string) string {
	return model.RenderStrmRelPath("", "", relPath)
}

// resolveStrmRelPath 计算 STRM 文件的相对路径（P1-4 文件名模板优先，否则默认替换扩展名）。
// 抽成公共函数，保证「增量跳过判定」与「实际写入」使用完全一致的路径，
// 否则判定路径与实际路径不一致会导致漏补生成。
func resolveStrmRelPath(template, account string, f *fileItem) string {
	// 实现统一在 model 包：清理侧（handler/strm_cleanup）也要用同一份，
	// 否则配了文件名模板的用户两边对账键不一致，清理会把全库判成残留。
	return model.RenderStrmRelPath(template, account, f.RelPath)
}

// anyToInt64 把 115 返回的 any 型 id（可能是 string / float64 / int）安全转成 int64。
// 115 大 cid（19 位）可能超出 float64 精度：一旦被解码成 float64，%v 会输出
// 科学计数法（如 3.49e+18），再 ParseInt 必然失败并把 cid 当成 0，
// 导致整棵子树被静默丢弃（表现为大库漏生成）。因此字符串优先、按原样解析。
func anyToInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case nil:
		return 0, false
	case int64:
		return x, true
	case int:
		return int64(x), true
	case int32:
		return int64(x), true
	case float64:
		return int64(x), true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil
	default:
		s := strings.TrimSpace(fmt.Sprintf("%v", x))
		if s == "" {
			return 0, false
		}
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil
	}
}

// idString 把 any 型 id 规范化为十进制字符串（避免科学计数法写进 DB）。
// 无法解析时回退 %v，保持与旧行为兼容。
func idString(v any) string {
	if n, ok := anyToInt64(v); ok {
		return strconv.FormatInt(n, 10)
	}
	return fmt.Sprintf("%v", v)
}

// writeStrmFile 原子写入 STRM 文件（先写 tmp 再 rename）。
// 读-比较-写：磁盘内容与待写内容一致时跳过写入，unchanged=true。
// 调用方应据此跳过下游刷库等动作——否则 mtime 变化会让 Emby
// 文件监视器把未变更的 STRM 当作更新，触发媒体库假重扫。
// 注意：跳过写入≠跳过生成，调用方的清理对账清单仍需包含该文件。
func writeStrmFile(strmPath, content string) (unchanged bool, err error) {
	return strmutil.WriteStrmFile(strmPath, content)
}

// buildStrmContent 生成 .strm 文件内容。
// 规则（模板优先 / pickcode 校验 / 前缀判定 / 标准格式 / 编码开关 / 结尾换行）
// 全部收敛在 strm.BuildContent，本函数只做 fileItem → ContentInput 的字段映射，
// 保证任务侧与生活事件侧、清理补建侧产出逐字节相同的内容。
func buildStrmContent(task *Task, f *fileItem, r resolvedStrm, urlTemplate ...string) (string, error) {
	tmpl := ""
	if len(urlTemplate) > 0 {
		tmpl = urlTemplate[0]
	}
	content, err := strm.BuildContent(strm.ContentInput{
		Template:      tmpl,
		Prefix:        r.StrmPrefix,
		Account:       task.Account,
		PickCode:      f.PickCode,
		FileName:      f.Name,
		CloudPath:     f.CloudPath,
		FileID:        f.FID,
		DisableEncode: r.DisableEncode,
	})
	if err != nil {
		return "", fmt.Errorf("%w file=%q", err, f.Name)
	}
	return content, nil
}

// ScanStats 扫描阶段统计信息（供任务日志/结果展示）
type ScanStats struct {
	// Dirs 遍历的目录数
	Dirs int
	// Files 见到的文件数
	Files int
	// Matched 命中 STRM/下载扩展名的文件数
	Matched int
	// BdmvSkipped 因位于 BDMV/STREAM 而跳过的视频流数量
	BdmvSkipped int
	// FailedDirs 列目录最终失败（含重试）的目录相对路径。
	// 这些目录的内容未知，调用方必须：
	//  1) 在清理对账时跳过其前缀下的本地 STRM（防止误判孤儿而清库）
	//  2) 在任务结果中告知用户，建议重跑
	FailedDirs []string
}

// listAllFilesRecursive 递归遍历目录，返回所有需要处理的文件（带 Kind 分类）
// minFileSize：仅对 STRM 文件生效；0 表示不限制。
// blacklist：STRM 文件名黑名单关键词列表（空 = 不启用）。
// 对齐 MoviePilot StrmGenerater.should_generate_strm + not_blacklist_key。
// pickcode 校验：STRM 文件必须是 17 位字母数字的有效 pickcode
// 新增：taskID/rt/sseServer 用于扫描阶段的进度心跳广播（大库场景下避免 UI 显示 0% 卡死）
// 新增：sqliteDB/account 用于顺手维护 folders 表（目录 → cid），供生活事件按 parent_id 离线反查
func listAllFilesRecursive( //nolint:cyclop // complexity: 56（缺口 2 失败容忍+重试轮后）
	ctx context.Context,
	c115 *client115.Client,
	cookie string,
	rootCID int64,
	originPath string,
	strmExts map[string]struct{},
	downloadExts map[string]struct{},
	minFileSize int64,
	blacklist []string,
	taskID string,
	rt *Runtime,
	sseServer *sse.Server,
	sqliteDB *sql.DB,
	account string,
	stats *ScanStats,
) ([]*fileItem, error) {
	type stackEntry struct {
		cid       int64
		relPath   string // 相对 originPath 的前缀路径（为空表示在 originPath 下）
		parentCID int64  // 父目录 cid（0 表示未知）
	}
	var out []*fileItem
	stk := []stackEntry{{cid: rootCID, relPath: "", parentCID: 0}}

	// P2-2：黑名单条目数 ≥ 阈值时构建一次 AC 自动机复用，避免 per-file 重构建
	var blMatcher *concurrency.StringMatcher
	if concurrency.ShouldUseAC(blacklist) {
		blMatcher = concurrency.NewStringMatcher(blacklist)
	}

	cidSeen := make(map[int64]struct{})
	var dirCount, fileCount, matchCount atomic.Int64
	bdmvSkipped := 0
	logger.S().Infof("[listAllFilesRecursive] start cid=%d originPath=%s", rootCID, originPath)

	// ---- 扫描进度心跳：每 3 秒广播一次（让 UI 知道后台还活着） ----
	heartbeatStop := make(chan struct{})
	defer close(heartbeatStop)
	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		lastDir, lastFile, lastMatch := int64(-1), int64(-1), int64(-1)
		for {
			select {
			case <-heartbeatStop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				dirs, files, matched := dirCount.Load(), fileCount.Load(), matchCount.Load()
				// 只有数字有变化时才广播，减少无意义流量
				if dirs == lastDir && files == lastFile && matched == lastMatch {
					continue
				}
				lastDir, lastFile, lastMatch = dirs, files, matched
				detail := fmt.Sprintf("已扫描 %d 个目录, %d 个文件 (命中 %d 个媒体)", dirs, files, matched)
				if taskID != "" && rt != nil {
					rt.SetState(taskID, func(s *RuntimeState) {
						s.Stage = StageScanning
						s.StageDetail = detail
					})
				}
				if sseServer != nil && taskID != "" {
					sseServer.EmitProgress(sse.ProgressPayload{
						TaskID:         taskID,
						OverallPercent: "0.00",
						Stage:          StageScanning,
						StageDetail:    detail,
					})
				}
				logger.S().Debugf("[listAllFilesRecursive] heartbeat task=%s: %s", taskID, detail)
			}
		}
	}()

	// ---- 失败容忍（缺口 2）----
	// 列目录失败不再中断整个任务：记入 pendingRetry 继续扫，
	// 全部扫完后等待恢复窗口统一重试一轮；仍失败的进 failedDirs，
	// 由调用方做清理保护（防误判孤儿清库）。根目录失败仍是致命错误。
	pendingRetry := make([]stackEntry, 0, 8)
	failedDirs := make([]string, 0, 4)
	consecutiveFailures := 0

	defer func() {
		logger.S().Infof("[listAllFilesRecursive] done dirs=%d files=%d matched=%d totalOut=%d failedDirs=%d", dirCount.Load(), fileCount.Load(), matchCount.Load(), len(out), len(failedDirs))
		if bdmvSkipped > 0 {
			logger.S().Infof("[listAllFilesRecursive] 跳过 %d 个 BDMV/STREAM 原盘视频流（不生成 STRM）", bdmvSkipped)
		}
		if len(failedDirs) > 0 {
			logger.S().Warnf("[listAllFilesRecursive] %d 个目录列目录最终失败（其下 STRM 本次不参与清理对账）: %v", len(failedDirs), failedDirs)
		}
		if stats != nil {
			stats.Dirs = int(dirCount.Load())
			stats.Files = int(fileCount.Load())
			stats.Matched = int(matchCount.Load())
			stats.BdmvSkipped = bdmvSkipped
			stats.FailedDirs = failedDirs
		}
	}()

	const retryRounds = 1
	// 包级变量便于测试注入短等待
	retryWait := scanRetryWait

	for round := 0; ; round++ {
		for len(stk) > 0 {
			if cerr := ctx.Err(); cerr != nil {
				return nil, cerr
			}
			top := stk[len(stk)-1]
			stk = stk[:len(stk)-1]
			if _, seen := cidSeen[top.cid]; seen {
				continue
			}
			cidSeen[top.cid] = struct{}{}

			// P1-1：全量扫描顺手维护 folders 表（目录 cid → 云端路径），对齐参考项目 parent_id_paths 目录路径库。
			// 生活事件的 parent_id 就是父目录自身的 cid，该表命中后事件路径反查可完全离线完成（零 115 接口）。
			if sqliteDB != nil && account != "" {
				dirPath := strings.TrimRight(originPath, "/")
				if top.relPath != "" {
					dirPath = strings.TrimRight(originPath, "/") + "/" + top.relPath
				}
				if dirPath != "" {
					parentID := ""
					if top.parentCID > 0 {
						parentID = strconv.FormatInt(top.parentCID, 10)
					}
					if ferr := db.UpsertFolderEntry(sqliteDB, account, db.FilePathEntry{
						FileID:     strconv.FormatInt(top.cid, 10),
						Path:       dirPath,
						FileName:   filepath.Base(dirPath),
						ParentID:   parentID,
						UpdateTime: time.Now().Unix(),
					}); ferr != nil {
						logger.S().Warnf("[listAllFilesRecursive] 写 folders 表失败 cid=%d path=%s: %v", top.cid, dirPath, ferr)
					}
				}
			}

			var offset int
			expectedCount := 0
			pageMatched := 0
			for page := 0; ; page++ {
				resp, err := c115.FsFiles(ctx, strconv.FormatInt(top.cid, 10), 1000, offset, cookie)
				if err != nil || !resp.State {
					isRoot := top.cid == rootCID && top.relPath == ""
					kind := "err"
					detail := ""
					if err != nil {
						detail = err.Error()
					} else {
						kind = "state=false"
					}
					if isRoot {
						// 根目录失败无法定位扫描范围，保持致命错误
						logger.S().Errorf("[listAllFilesRecursive] 根目录列目录失败(kind=%s) cid=%d relPath=%s: %s", kind, top.cid, top.relPath, detail)
						return nil, fmt.Errorf("fs_files root list failed (kind=%s): %s", kind, detail)
					}
					// 认证/限流/请求层重试耗尽：继续遍历其余目录只会放大风控和耗时。
					if err != nil && isFatalScanError(err) {
						return nil, fmt.Errorf("列目录遇到不可恢复错误，已中止扫描: %w", err)
					}
					if err == nil {
						err = fmt.Errorf("state=false cid=%d", top.cid)
					}
					consecutiveFailures++
					if consecutiveFailures >= 5 {
						return nil, fmt.Errorf("连续 %d 个目录列目录失败，已中止扫描: %w", consecutiveFailures, err)
					}
					// 非根目录：容忍失败，稍后重试（从 cidSeen 摘除以便重试入队）
					logger.S().Warnf("[listAllFilesRecursive] 目录列目录失败(kind=%s, round=%d) cid=%d relPath=%s: %s，稍后重试", kind, round, top.cid, top.relPath, detail)
					delete(cidSeen, top.cid)
					pendingRetry = append(pendingRetry, top)
					break
				}
				consecutiveFailures = 0
				if len(resp.Data) == 0 {
					break
				}
				if resp.Count > 0 {
					expectedCount = resp.Count
				}
				logger.S().Debugf("[listAllFilesRecursive] cid=%d relPath=%q page=%d offset=%d returned=%d count=%d", top.cid, top.relPath, page, offset, len(resp.Data), resp.Count)
				for _, e := range resp.Data {
					logger.S().Debugf("[listAllFilesRecursive] entry name=%q cid=%v fid=%v fc=%v size=%d pickcode=%q isDir=%v", e.Name, e.CID, e.FID, e.FC, e.Size, e.PickCode, e.IsDir)
					// 115 文件名本身可含 '/'，拼入路径后会被误当目录分隔符；
					// 统一走 JoinCloudPath（内部做结构转义），避免一个文件被拆成多级目录。
					relName := strmutil.JoinCloudPath(top.relPath, e.Name)
					cloudPath := originPath
					if relName != "" {
						cloudPath = strings.TrimRight(originPath, "/") + "/" + relName
					}
					// BDMV 原盘：跳过 BDMV/STREAM 层级（含其目录本身，不再向下遍历），
					// 避免一个蓝光原盘被拆成上百个 m2ts STRM。ISO 原盘不受影响。
					if model.IsBdmvStreamPath(cloudPath) {
						bdmvSkipped++
						continue
					}
					// isDir 判断：FsFiles 已经基于 cid/fid 做了可靠判定，这里直接复用，不再用 fc 覆盖。
					isDir := e.IsDir
					if isDir {
						cid, ok := anyToInt64(e.CID)
						if !ok || cid <= 0 {
							// 解析失败不能再静默 cid=0：那会把整棵子树悄悄丢掉（大库漏生成的直接原因之一）。
							logger.S().Warnf("[listAllFilesRecursive] 目录 cid 解析失败，跳过整棵子树: cid=%v name=%q relPath=%q", e.CID, e.Name, relName)
							continue
						}
						stk = append(stk, stackEntry{cid: cid, relPath: relName, parentCID: top.cid})
						dirCount.Add(1)
						continue
					}
					fileCount.Add(1)
					ext := strings.ToLower(filepath.Ext(e.Name))
					kind := kindSkip
					if _, ok := strmExts[ext]; ok {
						// STRM：pickcode 必须有效（17位字母数字），并通过 shouldGenerateStrm（黑名单 + 最小文件大小）
						if !isValidPickcode(e.PickCode) {
							logger.S().Warnf("[listAllFilesRecursive] 跳过无效pickcode的媒体文件: %q pickcode=%q", e.Name, e.PickCode)
							continue
						}
						if reason, pass := shouldGenerateStrm(e.Name, e.Size, minFileSize, blacklist, blMatcher); !pass {
							logger.S().Warnf("[listAllFilesRecursive] 跳过%s的媒体文件: %q", reason, e.Name)
							continue
						}
						kind = kindStrm
					} else if _, ok := downloadExts[ext]; ok {
						kind = kindDownload
					}
					if kind == kindSkip {
						continue
					}
					pageMatched++
					matchCount.Add(1)
					out = append(out, &fileItem{
						CloudPath: cloudPath,
						RelPath:   relName,
						Name:      e.Name,
						PickCode:  e.PickCode,
						Size:      e.Size,
						Ext:       ext,
						Kind:      kind,
						FID:       idString(e.FID),
						ParentID:  strconv.FormatInt(top.cid, 10),
					})
				}
				// 翻页：优先用 count 判定是否还有下一页。
				// 仅靠 len<limit 判定，会在 115 未按 limit 返回（单页封顶小于 1000）时提前退出，导致大库漏生成。
				offset += len(resp.Data)
				if resp.Count > 0 {
					if offset >= resp.Count {
						break
					}
					continue
				}
				if len(resp.Data) < 1000 {
					break
				}
			}
			// 每目录对账：累计返回条目数与 API 的 count 不一致时，不能只告警后继续清理。
			// 根目录不完整直接失败；子目录记入 FailedDirs，清理对账会跳过整个子树。
			if expectedCount > 0 && offset < expectedCount {
				msg := fmt.Sprintf("cid=%d relPath=%q 分页未取全: returned=%d count=%d", top.cid, top.relPath, offset, expectedCount)
				if top.relPath == "" {
					return nil, fmt.Errorf("根目录分页不完整，已中止本次扫描: %s", msg)
				}
				logger.S().Warnf("[listAllFilesRecursive] %s（其下 STRM 本次不参与清理对账）", msg)
				failedDirs = append(failedDirs, failedDirLocalRel(top.relPath))
			}
			logger.S().Infof("[listAllFilesRecursive] cid=%d relPath=%q pageMatched=%d returned=%d count=%d", top.cid, top.relPath, pageMatched, offset, expectedCount)
		}

		// ---- 重试轮控制：扫完全量后，对失败目录统一重试 ----
		if len(pendingRetry) == 0 {
			return out, nil
		}
		if round >= retryRounds {
			for _, e := range pendingRetry {
				failedDirs = append(failedDirs, failedDirLocalRel(e.relPath))
			}
			return out, nil
		}
		logger.S().Infof("[listAllFilesRecursive] %d 个目录列目录失败，等待 %s 后重试一轮", len(pendingRetry), retryWait)
		select {
		case <-ctx.Done():
			for _, e := range pendingRetry {
				failedDirs = append(failedDirs, failedDirLocalRel(e.relPath))
			}
			return out, nil
		case <-time.After(retryWait):
		}
		stk = append(stk, pendingRetry...)
		pendingRetry = pendingRetry[:0]
	}
	// unreachable：for round 循环只在内部 return
}

// validateLocalPathCollisions 检测清理后的本地路径冲突。
// SanitizeFileName 是多对一映射（? * | 等都会变 _），若不提前拦截，
// 两个云端文件会写同一个 .strm，最终只剩一个 pickcode。
func validateLocalPathCollisions(items []*fileItem, template, account string) error {
	seen := make(map[string]string, len(items))
	for _, f := range items {
		var rel string
		if f.Kind == kindStrm {
			rel = resolveStrmRelPath(template, account, f)
		} else {
			rel = strmutil.SanitizeRelPath(f.RelPath)
		}
		key := filepath.Clean(rel)
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if prev, ok := seen[key]; ok && prev != f.CloudPath {
			return fmt.Errorf("本地路径冲突: %q 与 %q 都映射到 %q", prev, f.CloudPath, rel)
		}
		seen[key] = f.CloudPath
	}
	return nil
}

// failedDirLocalRel 把云端相对路径转成清理侧使用的本地相对路径，
// 保证 FailedDirs 保护前缀与本地落盘名（':'→'：'、'?'→'_' 等）一致。
func failedDirLocalRel(cloudRel string) string {
	if cloudRel == "" {
		return ""
	}
	return filepath.ToSlash(strmutil.SanitizeRelPath(cloudRel))
}

// isFatalScanError 判断扫描错误是否应立即中止整轮扫描。
// 认证失效、限流、请求层重试耗尽都不能按“单目录失败”继续遍历。
func isFatalScanError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, client115.ErrCookieExpired) ||
		errors.Is(err, client115.ErrRateLimited) ||
		errors.Is(err, client115.ErrRequestRetried)
}

// runDownloads 真实下载文件：并发 + 进度上报 + SSE 广播
func runDownloads(
	ctx context.Context,
	taskID string,
	files []*fileItem,
	saveDir string,
	account string,
	cookie string,
	c115 *client115.Client,
	workers int,
	perFile *perFilePercent,
	downloaded *int64,
	total int,
	rt *Runtime,
	sseServer *sse.Server,
) (failed int) {
	// P2-1：统一用 WorkerPool，不再每处手写 sem+wg 模板
	failedN := new(int64)
	pool := concurrency.NewPool(workers)
	for _, f := range files {
		f := f
		pool.Submit(func() error {
			select {
			case <-ctx.Done():
				return nil
			default:
			}
			savePath := filepath.Join(saveDir, strmutil.SanitizeRelPath(f.RelPath))
			if serr := strmutil.EnsureNoSymlinkComponents(saveDir, savePath); serr != nil {
				atomic.AddInt64(failedN, 1)
				sseServer.EmitLog(taskID, "error", "symlink check "+savePath+": "+serr.Error())
				return nil
			}
			if err := ensureDir(filepath.Dir(savePath)); err != nil {
				atomic.AddInt64(failedN, 1)
				sseServer.EmitLog(taskID, "error", "mkdir "+filepath.Dir(savePath)+": "+err.Error())
				return nil
			}
			// 幂等：本地已存在且大小一致 → 跳过（同时省掉一次取直链请求）。
			// 这是删除"增量模式"的前提：否则每轮任务都会重下全部 nfo/字幕/海报。
			if f.Size > 0 {
				if fi, serr := os.Stat(savePath); serr == nil && !fi.IsDir() && fi.Size() == f.Size {
					perFile.Mark(f.CloudPath, 100)
					atomic.AddInt64(downloaded, 1)
					_, overall := perFile.Overall(total)
					sseServer.EmitProgress(sse.ProgressPayload{
						TaskID: taskID, FilePath: f.RelPath, Percent: 100, OverallPercent: overall,
					})
					rt.AppendLog(taskID, jsonLine(sse.ProgressPayload{
						TaskID: taskID, FilePath: f.RelPath, Percent: 100, OverallPercent: overall,
					}))
					return nil
				}
			}
			ua := c115.UA()
			meta, err := c115.GetDownloadUrlWebFull(ctx, f.PickCode, cookie, ua)
			if err != nil {
				atomic.AddInt64(failedN, 1)
				sseServer.EmitLog(taskID, "error", fmt.Sprintf("resolve dl url %s: %v", f.RelPath, err))
				return nil
			}
			if err := downloadFileWithProgress(ctx, meta.URL, savePath, taskID, f, cookie, ua,
				perFile, rt, sseServer, downloaded, total); err != nil {
				atomic.AddInt64(failedN, 1)
				sseServer.EmitLog(taskID, "error", fmt.Sprintf("download %s: %v", f.RelPath, err))
			}
			return nil
		})
	}
	pool.Wait()
	return int(atomic.LoadInt64(failedN))
}

// downloadHTTPClient 关联文件/元数据下载使用，避免网络卡死无限占用任务。
var downloadHTTPClient = &http.Client{Timeout: 30 * time.Minute}

// downloadFileWithProgress 下载单个文件并广播进度
func downloadFileWithProgress(
	ctx context.Context,
	urlStr string,
	savePath string,
	taskID string,
	f *fileItem,
	cookie string,
	userAgent string,
	perFile *perFilePercent,
	rt *Runtime,
	sseServer *sse.Server,
	downloaded *int64,
	total int,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Referer", "https://115.com/")
	req.Header.Set("Origin", "https://115.com")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := downloadHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("http status %d", resp.StatusCode)
	}

	tmpPath := savePath + ".tmp"
	fp, err := os.Create(tmpPath)
	if err != nil {
		return err
	}
	defer func() {
		fp.Close()
		_ = os.Remove(tmpPath)
	}()

	totalLen := f.Size
	if totalLen <= 0 && resp.ContentLength > 0 {
		totalLen = resp.ContentLength
	}
	var (
		written int64
		buf     = make([]byte, 64*1024)
		lastPct = -1
	)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		nr, rerr := resp.Body.Read(buf)
		if nr > 0 {
			nw, werr := fp.Write(buf[:nr])
			if nw > 0 {
				written += int64(nw)
				if totalLen > 0 {
					pct := int(written * 100 / totalLen)
					if pct != lastPct {
						lastPct = pct
						perFile.Update(f.CloudPath, pct)
						_, overall := perFile.Overall(total)
						sseServer.EmitProgress(sse.ProgressPayload{
							TaskID: taskID, FilePath: f.RelPath, Percent: pct, OverallPercent: overall,
						})
						rt.AppendLog(taskID, jsonLine(sse.ProgressPayload{
							TaskID: taskID, FilePath: f.RelPath, Percent: pct, OverallPercent: overall,
						}))
					}
				}
			}
			if werr != nil {
				return werr
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if err := fp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, savePath); err != nil {
		return err
	}
	perFile.Mark(f.CloudPath, 100)
	atomic.AddInt64(downloaded, 1)
	_, overall := perFile.Overall(total)
	sseServer.EmitProgress(sse.ProgressPayload{
		TaskID: taskID, FilePath: f.RelPath, Percent: 100, OverallPercent: overall,
	})
	rt.AppendLog(taskID, jsonLine(sse.ProgressPayload{
		TaskID: taskID, FilePath: f.RelPath, Percent: 100, OverallPercent: overall,
	}))
	return nil
}

// normalizeExt 确保扩展名前有 "."（实现在 pkg/strmutil，handler 侧共用同一份）
func normalizeExt(ext string) string { return strmutil.NormalizeExt(ext) }

// ==================== P0-1/P0-2 孤儿 STRM 对账清理 ====================
//
// 共享逻辑：扫描 targetPath 下所有 .strm 文件，提取内容中 pickcode 与
// cloudPickcodes 比对，孤儿 STRM（pickcode 不在云端集合中）按 mode 处理。
//   - P0-1 增量对账：增量同步结束后调用，cloudPickcodes 来自本次 fileEntries
//   - P0-2 全量预扫：全量任务开始前调用，cloudPickcodes 来自 DB 快照 + 本次 fileEntries
// 对齐参考项目 increment_sync_remove_unless_strm / full_sync_remove_unless_strm
//
// mode: "off"(跳过) / "mark_only"(仅日志) / "auto_clean"(软删 + 超阈值二次确认)
// 返回：(孤儿数, 延迟批次ID, error)。延迟批次ID 非空表示已入队待二次确认。

const trashPurgeInterval = time.Hour

var (
	trashPurgeMu   sync.Mutex
	trashPurgeLast = make(map[string]time.Time)
)

// shouldPurgeTrash 限制回收站过期清理频率：7 天保留期内每小时扫一次足够，
// 避免每次自动对账都对超大媒体根做一次全树遍历。
func shouldPurgeTrash(root string, now time.Time) bool {
	trashPurgeMu.Lock()
	defer trashPurgeMu.Unlock()
	if last, ok := trashPurgeLast[root]; ok && now.Sub(last) < trashPurgeInterval {
		return false
	}
	trashPurgeLast[root] = now
	return true
}

func cleanupOrphanStrms( //nolint:cyclop // complexity: 83（失败目录保护 + 路径不符判定 + 云端复核 + 连带删关联文件/空目录）
	ctx context.Context,
	submitter CleanupBatchSubmitter,
	sseServer *sse.Server,
	taskID, targetPath string,
	cloudCurrent map[string]string,
	cloudSnapshot map[string]struct{},
	failedDirPrefixes []string,
	mode string,
	cleanup model.CleanupSettings,
	embyRefresh StrmRefresher,
	managed strm.ManagedRecorder,
	cloudChecker CloudAbsenceChecker,
) (candidates, deleted int, requestID string, err error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" || mode == "off" {
		return 0, 0, "", nil
	}
	if len(cloudCurrent) == 0 && len(cloudSnapshot) == 0 {
		// 云端集合为空时不做对账：避免在 fileEntries 还未填充阶段误删全部本地 STRM
		return 0, 0, "", nil
	}
	if mode == "auto_clean" && shouldPurgeTrash(targetPath, time.Now()) {
		if n := strmutil.PurgeTrashTree(targetPath, 7*24*time.Hour); n > 0 && sseServer != nil {
			sseServer.EmitLog(taskID, "info", fmt.Sprintf("对账清理：回收站已清理 %d 个过期批次", n))
		}
	}

	// 第一遍扫描：收集孤儿 STRM 路径（同时统计本地 STRM 总数，供比例阈值判定）
	var orphans []string
	strmTotal := 0
	failedSkipped := 0
	unmanagedSkipped := 0
	staleDup := 0
	werr := filepath.Walk(targetPath, func(p string, info os.FileInfo, werr error) error {
		if werr != nil {
			return werr
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		if info.IsDir() {
			if info.Name() == strmutil.TrashDirName {
				return filepath.SkipDir
			}
			return nil
		}
		// 跳过非 .strm 文件
		if !strings.EqualFold(filepath.Ext(p), ".strm") {
			return nil
		}
		// 跳过软删备份
		if strmutil.IsDeletedBak(p) {
			return nil
		}
		// 跳过隐藏文件
		if strings.HasPrefix(filepath.Base(p), ".") {
			return nil
		}
		strmTotal++
		// 失败目录保护（缺口 2）：位于列目录失败目录（及其子目录）下的 STRM，
		// 其云端内容未知（pickcode 集合不含它们），按孤儿删除有误判风险，
		// 本次对账跳过，等下次扫描成功后再对账。
		if len(failedDirPrefixes) > 0 {
			relDir := filepath.ToSlash(filepath.Dir(p))
			if rel, rerr := filepath.Rel(targetPath, relDir); rerr == nil && rel != "." {
				relSlash := filepath.ToSlash(rel)
				for _, pfx := range failedDirPrefixes {
					pfx = strings.Trim(pfx, "/")
					if pfx != "" && (relSlash == pfx || strings.HasPrefix(relSlash, pfx+"/")) {
						failedSkipped++
						logger.S().Debugf("[cleanupOrphanStrms] 跳过失败目录下的 STRM（本次不对账）: %s", p)
						return nil
					}
				}
			}
		}
		// 提取 pickcode
		pc, perr := strmutil.ExtractPickcode(p)
		if perr != nil {
			logger.S().Debugf("[cleanupOrphanStrms] 提取 pickcode 失败 %s: %v", p, perr)
			return nil
		}
		if pc == "" {
			// 非 faststrm 生成的 STRM，跳过（避免误删手动创建的 STRM）
			return nil
		}
		if managed != nil {
			ok, verr := managed.VerifyFile(ctx, p, pc)
			if verr != nil {
				logger.S().Debugf("[cleanupOrphanStrms] 托管复核失败 %s: %v", p, verr)
				unmanagedSkipped++
				return nil
			}
			if !ok {
				// 未登记 / 内容被用户改过 / 指纹不一致：一律不自动删除
				unmanagedSkipped++
				return nil
			}
		}
		expectedRel, inCurrent := cloudCurrent[pc]
		if !inCurrent {
			// 仅 DB 快照知道这个 pickcode：路径未知，保守保留（快照存在的意义就是防误删）
			if _, inSnapshot := cloudSnapshot[pc]; inSnapshot {
				return nil
			}
			orphans = append(orphans, p)
			return nil
		}
		// pickcode 仍在云端、但本地路径与本次期望不一致 → 云端改名/移动留下的旧 STRM。
		// 之前只有路径级清理能处理这种情况，现在按 pickcode + 路径一起判。
		if rel, rerr := filepath.Rel(targetPath, p); rerr == nil && !sameLocalPath(rel, expectedRel) {
			staleDup++
			orphans = append(orphans, p)
		}
		return nil
	})
	if werr != nil {
		return 0, 0, "", werr
	}

	if len(orphans) == 0 {
		if failedSkipped > 0 && sseServer != nil {
			sseServer.EmitLog(taskID, "info", fmt.Sprintf(
				"对账清理：%d 个 STRM 位于列目录失败的目录下，本次跳过对账（防止误删）", failedSkipped))
		}
		return 0, 0, "", nil
	}
	if failedSkipped > 0 && sseServer != nil {
		sseServer.EmitLog(taskID, "info", fmt.Sprintf(
			"对账清理：%d 个 STRM 位于列目录失败的目录下，本次跳过对账（防止误删）", failedSkipped))
	}
	if staleDup > 0 && sseServer != nil {
		sseServer.EmitLog(taskID, "info", fmt.Sprintf(
			"对账清理：%d 个 STRM 的 pickcode 仍有效但路径与云端不一致（改名/移动残留），一并清理", staleDup))
	}
	if unmanagedSkipped > 0 && sseServer != nil {
		sseServer.EmitLog(taskID, "info", fmt.Sprintf(
			"对账清理：%d 个 STRM 未托管或指纹已变化，已跳过（不自动删除）", unmanagedSkipped))
	}

	// 三重保护判定（比例 + 绝对 + 目录数）
	confirmMode := cleanup.ConfirmMode
	if confirmMode == "" {
		confirmMode = "none"
	}
	verdict, reason := EvaluateCleanup(CleanupInput{
		Candidates: len(orphans),
		TotalLocal: strmTotal,
		Dirs:       countUniqueDirs(orphans),
		Cfg:        cleanup,
	})

	if sseServer != nil {
		sseServer.EmitLog(taskID, "info", fmt.Sprintf(
			"对账清理：检测到 %d 个孤儿 STRM（本地共 %d 个，mode=%s，confirm=%s）判定=%s %s",
			len(orphans), strmTotal, mode, confirmMode, verdict, reason))
	}

	// 保护态：只停删除，不停生成（原实现静默返回，用户无从判断为什么没清理）
	if verdict == CleanupProtected {
		msg := fmt.Sprintf("孤儿 STRM 清理进入保护态，本次不删除任何文件：%s (taskID=%s)", reason, taskID)
		logger.S().Warnf("[cleanupOrphanStrms] %s", msg)
		if sseServer != nil {
			sseServer.EmitLog(taskID, "warn", msg)
			sseServer.EmitLog(taskID, "info", "如需强制清理，请到 Web UI 清理页手动执行")
		}
		// 即使拒绝也返回孤儿数（供调用方统计）
		return len(orphans), 0, "", nil
	}

	// mark_only 模式：仅日志
	if mode == "mark_only" {
		for _, p := range orphans {
			logger.S().Infof("[cleanupOrphanStrms] 孤儿 STRM (mark_only) %s", p)
			if sseServer != nil {
				sseServer.EmitLog(taskID, "info", "  孤儿STRM: "+p)
			}
		}
		return len(orphans), 0, "", nil
	}

	// auto_clean 模式：需二次确认且 ConfirmMode != "none" → 入队
	if mode == "auto_clean" && verdict == CleanupConfirm && confirmMode != "none" {
		if submitter == nil {
			msg := "对账清理需要二次确认，但延迟清理队列不可用；为安全起见本次不删除任何文件"
			logger.S().Errorf("[cleanupOrphanStrms] %s (taskID=%s)", msg, taskID)
			if sseServer != nil {
				sseServer.EmitLog(taskID, "error", msg)
			}
			return len(orphans), 0, "", fmt.Errorf("%s", msg)
		}
		batch := DeferredCleanupBatch{
			RequestID:       GenerateCleanupRequestID(),
			TaskID:          taskID,
			TargetPath:      targetPath,
			Paths:           orphans,
			RemoveStrm:      cleanup.RemoveStrm,
			RemoveRelated:   cleanup.RemoveRelatedFiles,
			RemoveEmptyDirs: cleanup.RemoveEmptyDirs,
			ConfirmMode:     confirmMode,
			CreatedAt:       time.Now(),
		}
		reqID, serr := submitter.SubmitDeferredBatch(ctx, batch)
		if serr != nil {
			msg := "对账清理入队失败，为安全起见本次不删除任何文件: " + serr.Error()
			logger.S().Errorf("[cleanupOrphanStrms] %s (taskID=%s)", msg, taskID)
			if sseServer != nil {
				sseServer.EmitLog(taskID, "error", msg)
			}
			return len(orphans), 0, "", fmt.Errorf("%s", msg)
		}
		logger.S().Infof("[cleanupOrphanStrms] 已入队待确认: %s (requestID=%s taskID=%s)",
			reason, reqID, taskID)
		if sseServer != nil {
			sseServer.EmitLog(taskID, "warn", fmt.Sprintf(
				"对账清理：孤儿 %d 个超稳定阈值，已入队待二次确认 (requestID=%s)", len(orphans), reqID))
		}
		return len(orphans), 0, reqID, nil
	}

	// auto_clean 移入回收站（可恢复；不再硬删）
	if mode == "auto_clean" {
		deleted := 0
		relatedDeleted := 0
		skippedAtDelete := 0
		cloudRestored := 0
		cloudUnverified := 0
		trashDir := strmutil.TrashSessionDir(targetPath)
		for _, p := range orphans {
			if cerr := ctx.Err(); cerr != nil {
				return len(orphans), deleted, "", cerr
			}
			if managed != nil {
				pc, _ := strmutil.ExtractPickcode(p)
				ok, verr := managed.VerifyFile(ctx, p, pc)
				if verr != nil || !ok {
					skippedAtDelete++
					logger.S().Warnf("[cleanupOrphanStrms] 删除前复核未通过，保留 %s", p)
					continue
				}
				if cloudChecker == nil {
					cloudUnverified++
					continue
				}
				ref, rerr := managed.CloudRef(ctx, p)
				if rerr != nil || ref == nil || ref.CloudPath == "" {
					cloudUnverified++
					logger.S().Warnf("[cleanupOrphanStrms] 缺少云端路径，保留 %s: %v", p, rerr)
					continue
				}
				absent, cerr := cloudChecker.StillAbsent(ctx, ref.Account, ref.CloudPath, ref.Pickcode)
				if cerr != nil {
					cloudUnverified++
					logger.S().Warnf("[cleanupOrphanStrms] 云端复核失败，保留 %s: %v", p, cerr)
					continue
				}
				if !absent {
					cloudRestored++
					logger.S().Infof("[cleanupOrphanStrms] 云端文件已恢复，保留 %s (%s)", p, ref.CloudPath)
					continue
				}
			}
			dest, terr := strmutil.MoveToTrash(p, targetPath, trashDir)
			if terr != nil {
				logger.S().Warnf("[cleanupOrphanStrms] 移入回收站失败 %s: %v", p, terr)
				if sseServer != nil {
					sseServer.EmitLog(taskID, "warn", fmt.Sprintf("移入回收站失败 %s: %v", p, terr))
				}
				continue
			}
			deleted++
			if managed != nil {
				_ = managed.MarkDeleted(ctx, p)
			}
			logger.S().Infof("[cleanupOrphanStrms] 孤儿 STRM 已移入回收站 %s -> %s", p, dest)
			// 连带清理关联文件（默认关闭）：只移动白名单扩展名，绝不碰视频文件
			if cleanup.RemoveRelatedFiles {
				relatedDeleted += len(strmutil.MoveRelatedFilesToTrash(p, targetPath, trashDir, strmutil.DefaultRelatedExts))
			}
			if cleanup.RemoveEmptyDirs {
				removeEmptyParentsUpTo(filepath.Dir(p), targetPath)
			}
		}
		if skippedAtDelete > 0 && sseServer != nil {
			sseServer.EmitLog(taskID, "info", fmt.Sprintf(
				"对账清理：%d 个 STRM 在删除前复核时发现变化，已保留", skippedAtDelete))
		}
		if cloudRestored > 0 && sseServer != nil {
			sseServer.EmitLog(taskID, "info", fmt.Sprintf(
				"对账清理：%d 个 STRM 对应的云端文件已恢复，已保留", cloudRestored))
		}
		if cloudUnverified > 0 && sseServer != nil {
			sseServer.EmitLog(taskID, "warn", fmt.Sprintf(
				"对账清理：%d 个 STRM 因云端路径缺失或复核失败保留（未删除）", cloudUnverified))
		}
		if relatedDeleted > 0 && sseServer != nil {
			sseServer.EmitLog(taskID, "info", fmt.Sprintf("对账清理：连带移入回收站 %d 个关联文件（nfo/海报/字幕）", relatedDeleted))
		}
		if sseServer != nil {
			sseServer.EmitLog(taskID, "info", fmt.Sprintf("对账清理：已移入回收站 %d/%d 个孤儿 STRM", deleted, len(orphans)))
		}
		// Emby 刷库（删除后刷新整个目标目录，对齐 MoviePilot full_sync_media_server_refresh）
		if embyRefresh != nil && deleted > 0 {
			if rerr := embyRefresh.RefreshOnDelete(ctx, targetPath); rerr != nil {
				logger.S().Debugf("[cleanupOrphanStrms] Emby 刷库失败 path=%s: %v", targetPath, rerr)
			}
		}
		return len(orphans), deleted, "", nil
	}

	return 0, 0, "", nil
}

// buildCloudPickcodeSetFromSnapshot 从 DB 快照构建云端 pickcode 集合
func buildCloudPickcodeSetFromSnapshot(snap map[string]db.SnapshotEntry) map[string]struct{} {
	set := make(map[string]struct{}, len(snap))
	for _, se := range snap {
		if isValidPickcode(se.PickCode) {
			set[se.PickCode] = struct{}{}
		}
	}
	return set
}

// sameLocalPath 比较两个本地相对路径是否指向同一文件。
// Windows 文件系统大小写不敏感，Linux/NAS 敏感。
func sameLocalPath(a, b string) bool {
	a = filepath.Clean(a)
	b = filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// removeEmptyParentsUpTo 从 dir 开始向上删除空目录，直到 targetPath（不含）。
// 实现统一在 pkg/strmutil：非空目录会因 os.Remove 失败而停止，
// 且不会越过 targetPath 删到用户其它目录。
func removeEmptyParentsUpTo(dir, targetPath string) {
	strmutil.RemoveEmptyParentsUpTo(dir, []string{targetPath})
}
