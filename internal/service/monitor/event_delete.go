package monitor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/client115"
	"github.com/wabisabi926/faststrm/internal/service/db"
	"github.com/wabisabi926/faststrm/pkg/logger"
)

// ==================== handleDeleteEvent：删除 STRM ====================

// handleDeleteEvent 删除 STRM 文件及相关文件
// P0-3: 删除前校验网盘文件是否仍存在（对齐参考项目 remove() 中的 storagechain.get_file_item 检查）
func (m *Monitor) handleDeleteEvent(
	ctx context.Context,
	account string,
	event client115.LifeEventItem,
	mapping *pathMapping,
	cloudPath string,
	lifeClient *client115.LifeClient,
) error {
	config := m.settingsFn()

	// P0-4: DB 记录仅用于辅助定位，不再作为硬性前置条件。
	// 原因：全量任务历史上未把 file_id 写入 files 表，若仍"DB 无记录即跳过"，
	// 会导致大量删除被挡（用户反馈的"删除有日志但 STRM 没删"）。
	if m.sqliteDB != nil && event.FileID != "" && event.FileID != "0" {
		if entry, err := db.GetFileOrFolderEntry(m.sqliteDB, account, event.FileID); err == nil && entry != nil && entry.Path != "" {
			logger.S().Infof("[Monitor] delete: DB命中 fid=%s dbPath=%s", event.FileID, entry.Path)
		} else {
			logger.S().Infof("[Monitor] delete: DB无路径记录 fid=%s name=%s（继续本地定位+兜底，不再直接跳过）",
				event.FileID, event.FileName)
		}
	}

	// 文件夹事件：递归删除目录
	if event.FileCategory == 0 {
		targetDir := mapping.localPath
		if info, err := os.Stat(targetDir); err != nil || !info.IsDir() {
			// 兜底：用文件夹名在映射目录中找同名目录
			if found := m.findLocalStrmByFileName(account, event.FileName, 0, config.PathMappings, config.MediaMountPath...); found != "" {
				logger.S().Infof("[Monitor] delete: 目录主路径不存在，文件名兜底命中 %s → %s", targetDir, found)
				targetDir = found
			}
		}
		if info, err := os.Stat(targetDir); err != nil || !info.IsDir() {
			m.appendLog(ctx, account, "delete", false, cloudPath, targetDir,
				"未找到对应本地目录（可能已删除或路径已变化）")
			logger.S().Warnf("[Monitor] delete: 本地目录不存在，跳过 target=%s file=%s", targetDir, event.FileName)
			pollCountsAddSkipped(ctx, "delete_local_dir_not_found")
			return nil
		}
		deleted, delErr := m.deleteManagedStrmTree(ctx, account, targetDir)
		if delErr != nil {
			m.appendLog(ctx, account, "delete", false, cloudPath, targetDir,
				fmt.Sprintf("安全清理目录失败: %v", delErr))
			return fmt.Errorf("安全清理目录失败: %w", delErr)
		}
		if config.RemoveEmptyDirs {
			// 从 targetDir 自身向上清理：它可能因内部空子目录而残留，且父目录非空时不能跳过它。
			removeEmptyTree(targetDir, config.PathMappings)
		}
		m.appendLog(ctx, account, "delete", true, cloudPath, targetDir,
			fmt.Sprintf("目录已安全清理（仅托管 STRM，%d 项移入回收站）", deleted))
		m.notifyDelete(ctx, account, cloudPath, "目录", targetDir)
		logger.S().Infof("[Monitor] 文件夹安全清理完成: %s moved=%d", targetDir, deleted)
		return nil
	}

	// 文件事件：定位 STRM（主路径 → 文件名兜底），再删除
	strmFileName := getStrmFileName(event.FileName)
	// 关键：单文件事件下 mapping.localPath 末段是文件名，需回收一级到父目录（对齐参考项目）
	strmPath := filepath.Join(singleFileParentDir(mapping), strmFileName)

	// 主路径不存在 → 用文件名在映射目录中兜底（复用 move/rename 的 findLocalStrmByFileName）
	if _, err := os.Stat(strmPath); os.IsNotExist(err) {
		if found := m.findLocalStrmByFileName(account, event.FileName, 1, config.PathMappings, config.MediaMountPath...); found != "" {
			logger.S().Infof("[Monitor] delete: STRM 主路径不存在，文件名兜底命中 %s → %s", strmPath, found)
			strmPath = found
		}
	}

	// 如实报告：本地确实不存在时不谎报成功（对齐参考项目"本地不存在仅 warn"）
	if _, err := os.Stat(strmPath); err != nil {
		m.appendLog(ctx, account, "delete", false, cloudPath, strmPath,
			"未找到对应 STRM（可能已删除或路径已变化）")
		logger.S().Warnf("[Monitor] delete: 未找到 STRM，跳过 path=%s file=%s", strmPath, event.FileName)
		pollCountsAddSkipped(ctx, "delete_strm_not_found")
		return nil
	}

	// 删除 STRM 文件：只处理已托管且指纹未变的文件，移入回收站而不是硬删除
	delResult, delErr := m.trashManagedStrmFile(ctx, account, strmPath, cloudPath)
	if delErr != nil {
		m.appendLog(ctx, account, "delete", false, cloudPath, strmPath,
			fmt.Sprintf("移入回收站失败: %v", delErr))
		return fmt.Errorf("移入回收站失败: %w", delErr)
	}
	if !delResult.Moved {
		m.appendLog(ctx, account, "delete", true, cloudPath, strmPath,
			"保留未托管/已变化的 STRM: "+delResult.SkipReason)
		pollCountsAddSkipped(ctx, "delete_strm_unmanaged_or_changed")
		return nil
	}
	deletedRelated := delResult.RelatedMoved

	// 清理空父目录
	if config.RemoveEmptyDirs {
		removeEmptyParents(filepath.Dir(strmPath), config.PathMappings)
	}

	m.appendLog(ctx, account, "delete", true, cloudPath, strmPath,
		fmt.Sprintf("STRM 已删除: %s (关联文件 %d 个)", strmPath, deletedRelated))
	// 收集到批次收集器，oncePoll 结束时按父目录聚合发送（避免整季每集一条）
	m.collectFileDelete(ctx, account, cloudPath, strmPath)
	logger.S().Infof("[Monitor] STRM 已删除: %s (关联 %d)", strmPath, deletedRelated)

	// 通知 Emby 刷库
	if m.embyRefresh != nil {
		if err := m.embyRefresh.RefreshOnDelete(ctx, strmPath); err != nil {
			logger.S().Warnf("[Monitor] Emby 刷库安排失败 path=%s: %v", strmPath, err)
		}
	}

	return nil
}

// handleMoveRenameQuadrant 对齐参考项目 MoviePilot MonitorLife.move() 的四象限决策矩阵
// 按 old_is_media × new_is_media 路由到对应 handler：
//   - 其他→媒体: create STRM (handleMoveEvent/handleRenameEvent with create fallback)
//   - 媒体→媒体: move/recreate (handleMoveEvent/handleRenameEvent)
//   - 媒体→其他: remove old STRM (handleMoveOutEvent)
//   - 其他→其他: 尝试本地文件名兜底，无则跳过
//
// 返回 handled=true 表示已处理（caller 直接返回），handled=false 表示未处理（caller 走 generic skip）
func (m *Monitor) handleMoveRenameQuadrant(
	ctx context.Context,
	account string,
	event client115.LifeEventItem,
	newRawCloudPath string,
	cloudPathSource string,
	config model.LifeMonitorSettings,
	lifeClient *client115.LifeClient,
) (handled bool, err error) {
	// 路径解析失败/只剩裸文件名时不能可靠判断“移出媒体库”：
	// 若继续走 MEDIA_TO_OTHER 会删除仍然有效的旧 STRM，必须直接跳过等待下一轮解析。
	if strings.TrimSpace(newRawCloudPath) == "" || cloudPathSource == srcFallback {
		logger.S().Warnf("[Monitor] move/rename 路径未完整解析，跳过四象限决策: fid=%s name=%s newCloudPath=%q source=%s",
			event.FileID, event.FileName, newRawCloudPath, cloudPathSource)
		return true, nil
	}

	// 1. 获取旧路径（DB 反查，对齐参考项目 client.py L1094-1098 get_by_id(file_id)）
	// 关键：必须在写新路径到 DB 之前反查，否则反查到的是新路径，handler 无法定位旧 STRM
	oldCloudPath := m.resolveOldCloudPathByFileID(account, event.FileID)

	// 2. 判定 old_is_media / new_is_media
	newCloudPath := normalizeCloudPath(newRawCloudPath)
	oldIsMedia := isCloudPathInMediaMapping(oldCloudPath, config.PathMappings, account)
	newIsMedia := isCloudPathInMediaMapping(newCloudPath, config.PathMappings, account)

	// 3. Write-Ahead DB：⚠️ 此处不能提前写新路径！
	// 对齐参考项目 client.py L1118-1124 _sync_rename_path_records：DB 同步必须在反查旧路径之后、
	// 由 handler 内部按场景调用（文件夹 rename/move 成功后 UpdatePathPrefixBatch，文件成功后 UpsertFilePathEntry）。
	// 若此处提前 writeAheadFilePath，handleRenameEvent/handleMoveEvent 内部 resolveOldCloudPathByFileID
	// 反查到的将是新路径，导致 oldLocalPath==mapping.localPath，走"本地无旧 STRM"分支，
	// 只 create 新 STRM 不删旧 STRM（用户反馈的 rename 后旧 strm 残留 bug 根因）。

	// 4. 四象限分类
	var quadrant string
	switch {
	case !oldIsMedia && newIsMedia:
		quadrant = "OTHER_TO_MEDIA"
	case oldIsMedia && newIsMedia:
		quadrant = "MEDIA_TO_MEDIA"
	case oldIsMedia && !newIsMedia:
		quadrant = "MEDIA_TO_OTHER"
	default:
		quadrant = "OTHER_TO_OTHER"
	}

	logger.S().Infof("[Monitor] EVENT_DECIDE quadrant=%s kind=%s type=%d fid=%s pid=%s name=%q oldCloudPath=%q newCloudPath=%q oldIsMedia=%v newIsMedia=%v",
		quadrant, eventKindLabel(event.Type), event.Type, event.FileID, event.ParentID, event.FileName,
		oldCloudPath, newCloudPath, oldIsMedia, newIsMedia)

	// 5. 四象限路由
	switch quadrant {
	case "OTHER_TO_MEDIA":
		// 其他→媒体: 生成 STRM（对齐参考项目 move() L966-975 + rename() 中 OTHER_TO_MEDIA 走 create 路径）
		// 关键：旧路径不在媒体映射 → 没有旧 STRM 可 rename，直接走 create 路径在新位置生成 STRM
		// 对齐参考项目: old_file_path=None 时不扫描本地旧文件，直接 _create()
		mapping := matchPathMapping(newCloudPath, config.PathMappings, account)
		if mapping == nil {
			return true, fmt.Errorf("OTHER_TO_MEDIA: mapping=nil unexpected")
		}
		logger.S().Infof("[Monitor] OTHER_TO_MEDIA path match: cloudPath=%s → localPath=%s relativePath=%q account=%s",
			newCloudPath, mapping.localPath, mapping.relativePath, account)

		// —— 先清理旧 STRM：重命名前可能有旧 STRM 在别的位置 ——
		m.cleanupOldStrmForOtherToMedia(ctx, account, event, oldCloudPath, config)

		start := time.Now()
		// OTHER_TO_MEDIA 始终走 create（新路径首次进入媒体目录）
		histKind := db.StrmHistoryKindMonitor
		err = m.handleCreateEvent(ctx, account, event, mapping, newCloudPath, lifeClient, false)
		m.recordMonitorHistory(account, event.ID, histKind, err, time.Since(start))
		if err == nil {
			pollCountsAddEffective(ctx)
			m.markDedupProcessed(event)
		}
		return true, err

	case "MEDIA_TO_MEDIA":
		// 媒体→媒体: move/recreate
		mapping := matchPathMapping(newCloudPath, config.PathMappings, account)
		if mapping == nil {
			return true, fmt.Errorf("MEDIA_TO_MEDIA: mapping=nil unexpected")
		}
		start := time.Now()
		var histKind db.StrmHistoryKind
		if client115.MoveEventTypes[event.Type] {
			histKind = db.StrmHistoryKindMove
			err = m.handleMoveEvent(ctx, account, event, mapping, newCloudPath, lifeClient)
		} else {
			histKind = db.StrmHistoryKindRename
			err = m.handleRenameEvent(ctx, account, event, mapping, newCloudPath, lifeClient)
		}
		m.recordMonitorHistory(account, event.ID, histKind, err, time.Since(start))
		if err == nil {
			pollCountsAddEffective(ctx)
			m.markDedupProcessed(event)
		}
		return true, err

	case "MEDIA_TO_OTHER":
		// 媒体→其他: 删除旧 STRM
		start := time.Now()
		err = m.handleMoveOutEvent(ctx, account, event, newCloudPath)
		kind := db.StrmHistoryKindMove
		if client115.RenameEventTypes[event.Type] {
			kind = db.StrmHistoryKindRename
		}
		m.recordMonitorHistory(account, event.ID, kind, err, time.Since(start))
		if err == nil {
			pollCountsAddEffective(ctx)
			m.markDedupProcessed(event)
		}
		return true, err

	default:
		// 其他→其他: 尝试本地文件名兜底
		// 对齐参考项目: DB无旧路径时检查本地是否有匹配的STRM
		if config.MoveOutRemoveLocalStrm {
			localPath := m.findLocalStrmByFileName(account, event.FileName, event.FileCategory, config.PathMappings)
			if localPath != "" {
				logger.S().Infof("[Monitor] OTHER_TO_OTHER 本地兜底命中: file=%s localPath=%s → 按移出处理",
					event.FileName, localPath)
				start := time.Now()
				err = m.handleMoveOutEvent(ctx, account, event, newCloudPath)
				m.recordMonitorHistory(account, event.ID, db.StrmHistoryKindMove, err, time.Since(start))
				if err == nil {
					pollCountsAddEffective(ctx)
					m.markDedupProcessed(event)
				}
				return true, err
			}
		}
		// 无本地兜底命中：跳过
		pollCountsAddSkipped(ctx, "quadrant_OTHER_TO_OTHER_skip")
		m.markDedupProcessed(event)
		return true, nil
	}
}
