package monitor

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/client115"
	"github.com/wabisabi926/faststrm/internal/service/db"
	"github.com/wabisabi926/faststrm/internal/service/strm"
	"github.com/wabisabi926/faststrm/pkg/concurrency"
	"github.com/wabisabi926/faststrm/pkg/logger"
	"github.com/wabisabi926/faststrm/pkg/strmutil"
)

// ==================== 辅助函数 ====================

// matchPathMapping 为云端路径匹配最佳路径映射
// 对齐 TS matchPathMapping
func matchPathMapping(cloudPath string, mappings []model.MonitorPathMapping, account string) *pathMapping {
	normalizedCloud := normalizeCloudPath(cloudPath)
	if normalizedCloud == "" {
		return nil
	}
	// 过滤账号并按规范化后的 cloudPath 长度降序排序（最长匹配优先）。
	// 配置里可能写成 "/电影" 或 "电影"，事件路径统一无前导斜杠，两侧都必须 normalize。
	type candidate struct {
		mapping model.MonitorPathMapping
		prefix  string
	}
	candidates := make([]candidate, 0, len(mappings))
	for _, mp := range mappings {
		mappedAccount := strings.TrimSpace(mp.Account)
		if mappedAccount != "" && mappedAccount != account {
			continue
		}
		prefix := normalizeCloudPath(mp.CloudPath)
		if prefix == "" {
			continue
		}
		candidates = append(candidates, candidate{mapping: mp, prefix: prefix})
	}
	sort.Slice(candidates, func(i, j int) bool {
		return len(candidates[i].prefix) > len(candidates[j].prefix)
	})
	for _, c := range candidates {
		mp := c.mapping
		// 精确匹配
		if normalizedCloud == c.prefix {
			return &pathMapping{
				cloudPath:    c.prefix,
				localPath:    mp.LocalPath,
				relativePath: "",
			}
		}
		// 前缀匹配
		if strings.HasPrefix(normalizedCloud, c.prefix+"/") {
			relativePath := normalizedCloud[len(c.prefix)+1:]
			localPath := filepath.Join(mp.LocalPath, sanitizePathParts(relativePath))
			return &pathMapping{
				cloudPath:    c.prefix,
				localPath:    localPath,
				relativePath: relativePath,
			}
		}
	}
	return nil
}

// singleFileParentDir 单文件事件下，把匹配到的本地路径回收一级到父目录。
// 对齐参考项目 p115strmhelper client.py：先拼完整相对路径再取 file_path.parent。
// 前缀匹配时 relativePath 末段就是文件名（如 "叶问.iso"），会被当成目录多拼一层，
// 这里截去最后一级，STRM 才落在正确父目录（电影本地/叶问.iso.strm，
// 而非 电影本地/叶问.iso/叶问.iso.strm）。精确匹配（relativePath==""）返回映射根 localPath。
func singleFileParentDir(m *pathMapping) string {
	if m == nil {
		return ""
	}
	if m.relativePath == "" {
		return m.localPath
	}
	return filepath.Dir(m.localPath)
}

// cleanupOldStrmForOtherToMedia 在 OTHER_TO_MEDIA 象限清理旧 STRM
// 场景：文件从非媒体目录移动/重命名到媒体目录
// 旧 STRM 可能存在于以下位置：
//  1. 旧云路径映射的本地目录（如 oldCloudPath="小王子" → 本地旧目录）
//  2. 通过文件名在映射本地目录中查找
func (m *Monitor) cleanupOldStrmForOtherToMedia(
	ctx context.Context,
	account string,
	event client115.LifeEventItem,
	oldCloudPath string,
	config model.LifeMonitorSettings,
) {
	if config.MoveMediaKeepOldStrm {
		return // 配置了保留旧 STRM
	}

	// 方式1：尝试通过 oldCloudPath 反查旧本地路径
	oldLocalPath, _ := resolveOldLocalPath(oldCloudPath, config.PathMappings, account)
	if oldLocalPath != "" {
		m.deleteOldStrmAssetsAtPath(ctx, account, event, oldCloudPath, oldLocalPath, config)
		return
	}

	// 方式2：通过文件名在映射目录中查找旧 STRM
	// 先尝试从 oldCloudPath 提取旧文件名
	var searchName string
	if oldCloudPath != "" {
		searchName = filepath.Base(oldCloudPath)
	}
	if searchName == "" || searchName == "." || searchName == "/" {
		searchName = event.FileName
	}
	if searchName == "" {
		return
	}

	foundPath := m.findLocalStrmByFileName(account, searchName, event.FileCategory, config.PathMappings)
	if foundPath == "" && searchName != event.FileName {
		// 备用：用事件当前文件名查找
		foundPath = m.findLocalStrmByFileName(account, event.FileName, event.FileCategory, config.PathMappings)
	}

	if foundPath != "" {
		logger.S().Infof("[Monitor] OTHER_TO_MEDIA 清理旧STRM: 找到路径=%s (searchName=%s)", foundPath, searchName)
		delResult, delErr := m.trashManagedStrmFile(ctx, account, foundPath, oldCloudPath)
		if delErr != nil {
			logger.S().Warnf("[Monitor] OTHER_TO_MEDIA 移入回收站失败 %s: %v", foundPath, delErr)
		} else if delResult.Moved {
			logger.S().Infof("[Monitor] OTHER_TO_MEDIA 旧STRM已移入回收站 %s (关联 %d)", foundPath, delResult.RelatedMoved)
			if config.RemoveEmptyDirs {
				removeEmptyParents(filepath.Dir(foundPath), config.PathMappings)
			}
			if m.sqliteDB != nil {
				if derr := db.RemoveFilePathEntry(m.sqliteDB, account, event.FileID); derr != nil {
					logger.S().Warnf("[Monitor] OTHER_TO_MEDIA 清理DB失败 %s: %v", event.FileID, derr)
				}
			}
		} else {
			logger.S().Infof("[Monitor] OTHER_TO_MEDIA 保留旧STRM %s: %s", foundPath, delResult.SkipReason)
		}
	}
}

// deleteOldStrmAssetsAtPath 在指定路径删除旧 STRM 及其关联资源
func (m *Monitor) deleteOldStrmAssetsAtPath(
	ctx context.Context,
	account string,
	event client115.LifeEventItem,
	oldCloudPath string,
	oldLocalPath string,
	config model.LifeMonitorSettings,
) {
	if event.FileCategory == 0 {
		// 文件夹：只处理目录内已托管的 STRM（递归），全部移入回收站
		oldDir := oldLocalPath
		if _, err := os.Stat(oldDir); os.IsNotExist(err) {
			return
		}
		if _, err := m.deleteManagedStrmTree(ctx, account, oldDir); err != nil {
			logger.S().Warnf("[Monitor] OTHER_TO_MEDIA 安全清理目录失败 %s: %v", oldDir, err)
		}
		if config.RemoveEmptyDirs {
			removeEmptyTree(oldDir, config.PathMappings)
		}
	} else {
		// 单文件：只处理已托管且指纹未变的 STRM，移入回收站
		oldDir := filepath.Dir(oldLocalPath)
		oldFileName := filepath.Base(oldLocalPath)
		oldStrmPath := filepath.Join(oldDir, getStrmFileName(oldFileName))
		delResult, delErr := m.trashManagedStrmFile(ctx, account, oldStrmPath, oldCloudPath)
		if delErr != nil {
			logger.S().Warnf("[Monitor] OTHER_TO_MEDIA 移入回收站失败 %s: %v", oldStrmPath, delErr)
		} else if !delResult.Moved {
			logger.S().Infof("[Monitor] OTHER_TO_MEDIA 保留旧STRM %s: %s", oldStrmPath, delResult.SkipReason)
		}
		if config.RemoveEmptyDirs {
			removeEmptyParents(oldDir, config.PathMappings)
		}
	}
	// 清理 DB
	if m.sqliteDB != nil {
		if derr := db.RemoveFilePathEntry(m.sqliteDB, account, event.FileID); derr != nil {
			logger.S().Warnf("[Monitor] 清理DB失败 %s: %v", event.FileID, derr)
		}
	}
	logger.S().Infof("[Monitor] OTHER_TO_MEDIA 旧STRM已清理 path=%s", oldLocalPath)
}

// localNameMatches 判断本地目录/文件名是否对应云端名字。
//
// 本地落盘名经过 SanitizeFileName（'/'→'_'、':'→'：' 等），云端原始名可能含这些字符，
// 直接字符串比较会永远不命中；两侧统一用同一套清理规则后再比较。
// 云端名为空 / "." / "/"（filepath.Base 对空路径的产物）时直接判否，避免误匹配 "_"。
func localNameMatches(localName, cloudName string) bool {
	if cloudName == "" || cloudName == "." || cloudName == "/" {
		return false
	}
	return localName == strmutil.SanitizeFileName(cloudName)
}

// cleanupOldStrmByFileID 清理同 file_id 的旧 STRM 文件
// 对齐参考项目 create() L1590-1626：DB 中存在同 file_id 但不同路径的旧记录时，删除旧 STRM
// 搜索策略：
//  1. 通过旧 cloudPath 在当前映射中查找旧 localPath
//  2. 如果找不到，在 MediaMountPath 扩展目录中按文件名搜索
//  3. 如果还找不到，在当前映射目录中按文件名搜索
func (m *Monitor) cleanupOldStrmByFileID(
	ctx context.Context,
	account string,
	fileID string,
	oldCloudPath string,
	oldFileName string,
	newFileName string,
	config model.LifeMonitorSettings,
) {
	logger.S().Infof("[Monitor] cleanupOldStrmByFileID: fileID=%s oldPath=%s oldName=%s newName=%s",
		fileID, oldCloudPath, oldFileName, newFileName)

	// 方式1：通过旧 cloudPath 在当前映射中查找旧 localPath
	oldLocalPath, _ := resolveOldLocalPath(oldCloudPath, config.PathMappings, account)
	if oldLocalPath != "" {
		logger.S().Infof("[Monitor] cleanupOldStrm: 方式1命中 oldLocalPath=%s", oldLocalPath)
		m.deleteOldStrmAtLocalPath(ctx, account, fileID, oldLocalPath, config)
		return
	}

	// 方式2：在 MediaMountPath 扩展目录中按文件名搜索
	for _, mountDir := range config.MediaMountPath {
		if mountDir == "" {
			continue
		}
		// 搜索目录下的子目录
		if info, err := os.Stat(mountDir); err == nil && info.IsDir() {
			entries, err := os.ReadDir(mountDir)
			if err != nil {
				continue
			}
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				// 目录名匹配旧文件名
				// 本地目录名是落盘形态（'/'→'_' 等），比较前必须用同一套清理规则，
				// 否则云端原始名含 '/' 时永远匹配不到
				if localNameMatches(entry.Name(), oldFileName) || localNameMatches(entry.Name(), newFileName) {
					candidate := filepath.Join(mountDir, entry.Name())
					// 检查目录下是否有 .strm 文件
					strmFiles, _ := filepath.Glob(filepath.Join(candidate, "*.strm"))
					if len(strmFiles) > 0 {
						logger.S().Infof("[Monitor] cleanupOldStrm: 方式2命中 MediaMountPath=%s candidate=%s", mountDir, candidate)
						m.deleteOldStrmAtLocalPath(ctx, account, fileID, candidate, config)
						return
					}
				}
			}
		}
	}

	// 方式3：在当前映射目录 + 扩展目录中按文件名搜索
	foundPath := m.findLocalStrmByFileName(account, oldFileName, 1, config.PathMappings, config.MediaMountPath...)
	if foundPath != "" {
		logger.S().Infof("[Monitor] cleanupOldStrm: 方式3命中 foundPath=%s", foundPath)
		// foundPath 是 .strm 文件路径，取其父目录
		m.deleteOldStrmAtLocalPath(ctx, account, fileID, filepath.Dir(foundPath), config)
		return
	}

	logger.S().Infof("[Monitor] cleanupOldStrm: 未找到旧STRM fileID=%s", fileID)
}

// deleteOldStrmAtLocalPath 在指定本地路径删除旧 STRM 及其关联资源
func (m *Monitor) deleteOldStrmAtLocalPath(
	ctx context.Context,
	account string,
	fileID string,
	oldLocalPath string,
	config model.LifeMonitorSettings,
) {
	// 检查路径是否存在；DB 反推的 oldLocalPath 通常是源文件（.mkv），
	// 实际 STRM 是同目录下的 .strm，需要在原始路径不存在时回退检查它。
	info, err := os.Stat(oldLocalPath)
	if err != nil {
		candidate := filepath.Join(filepath.Dir(oldLocalPath), getStrmFileName(filepath.Base(oldLocalPath)))
		if _, serr := os.Stat(candidate); serr == nil {
			oldLocalPath = candidate
			info, err = os.Stat(oldLocalPath)
		}
	}
	if err != nil {
		logger.S().Infof("[Monitor] deleteOldStrmAtLocalPath: 路径不存在 %s: %v", oldLocalPath, err)
		return
	}

	if info.IsDir() {
		// 文件夹：只处理目录内已托管的 STRM（递归），全部移入回收站
		if _, delErr := m.deleteManagedStrmTree(ctx, account, oldLocalPath); delErr != nil {
			logger.S().Warnf("[Monitor] deleteOldStrmAtLocalPath: 安全清理目录失败 %s: %v", oldLocalPath, delErr)
		}
		// 清理空目录
		if config.RemoveEmptyDirs {
			removeEmptyTree(oldLocalPath, config.PathMappings)
		}
	} else {
		// 单文件：oldLocalPath 是从云端路径反推的本地文件路径，真正的 STRM 是
		// 同目录下的 {stem}.strm（.iso 保留双扩展名），不能直接对 oldLocalPath 操作。
		oldStrmPath := filepath.Join(filepath.Dir(oldLocalPath), getStrmFileName(filepath.Base(oldLocalPath)))
		delResult, delErr := m.trashManagedStrmFile(ctx, account, oldStrmPath, "")
		if delErr != nil {
			logger.S().Warnf("[Monitor] deleteOldStrmAtLocalPath: 移入回收站失败 %s: %v", oldStrmPath, delErr)
		} else if !delResult.Moved {
			logger.S().Infof("[Monitor] deleteOldStrmAtLocalPath: 保留 %s: %s", oldStrmPath, delResult.SkipReason)
		}
	}

	// 清理 DB 记录
	if m.sqliteDB != nil {
		if derr := db.RemoveFilePathEntry(m.sqliteDB, account, fileID); derr != nil {
			logger.S().Warnf("[Monitor] deleteOldStrmAtLocalPath: 清理DB失败 fileID=%s: %v", fileID, derr)
		}
	}

	logger.S().Infof("[Monitor] deleteOldStrmAtLocalPath: 完成 %s", oldLocalPath)
}

// migrateManagedPaths 在文件/目录 rename/move 后同步托管索引的本地与云端路径。
// 失败时文件已移动，无法回滚；记录事件日志提示，下一次启动纳管会按本地文件修复。
func (m *Monitor) migrateManagedPaths(ctx context.Context, account, eventType, oldLocal, newLocal, oldCloud, newCloud string) {
	if m.sqliteDB == nil || oldLocal == "" || newLocal == "" || oldLocal == newLocal {
		return
	}
	n, err := db.UpdateManagedPathPrefix(m.sqliteDB, oldLocal, newLocal, oldCloud, newCloud)
	if err != nil {
		logger.S().Warnf("[Monitor] 托管索引路径迁移失败 %s → %s: %v", oldLocal, newLocal, err)
		m.appendLog(ctx, account, eventType, false, newCloud, newLocal,
			fmt.Sprintf("托管索引迁移失败（文件已移动，下次启动纳管会修复）: %v", err))
		return
	}
	if n > 0 {
		logger.S().Infof("[Monitor] 托管索引路径迁移完成: %s → %s (%d条)", oldLocal, newLocal, n)
	}
}

// getStrmFileName / isValidPickcode / shouldGenerateStrm 的实现在 pkg/strmutil，
// 与 task 侧共用同一份（此前两个包各写了一遍，逐行相同）。

func getStrmFileName(fileName string) string { return strmutil.StrmFileName(fileName) }

func isValidPickcode(pc string) bool { return strmutil.IsValidPickcode(pc) }

func shouldGenerateStrm(fileName string, fileSize, minFileSize int64, blacklist []string, matcher ...*concurrency.StringMatcher) (string, bool) {
	return strmutil.ShouldGenerateStrm(fileName, fileSize, minFileSize, blacklist, matcher...)
}

// isMediaFile 检查文件名是否为媒体文件扩展名
// extensions 可带或不带前导 "."
func isMediaFile(fileName string, extensions []string) bool {
	ext := strings.ToLower(filepath.Ext(fileName))
	if ext == "" {
		return false
	}
	ext = strings.TrimPrefix(ext, ".")
	for _, e := range extensions {
		if strings.ToLower(strings.TrimPrefix(e, ".")) == ext {
			return true
		}
	}
	return false
}

// cloudRelativePath 计算 entry 相对映射云前缀的路径；两侧统一 normalize，
// 避免配置带前导 '/' 时裸 TrimPrefix 不命中，导致整段云端路径被拼到本地根（Issue #5）。
func cloudRelativePath(entryCloudPath, mappingCloudPath string) string {
	entry := normalizeCloudPath(entryCloudPath)
	prefix := normalizeCloudPath(mappingCloudPath)
	if prefix == "" {
		return entry
	}
	if entry == prefix {
		return ""
	}
	if strings.HasPrefix(entry, prefix+"/") {
		return strings.TrimPrefix(entry, prefix+"/")
	}
	return entry // 兜底：保持旧行为，不 panic
}

// sanitizePathParts 清理路径中的非法字符（Windows 平台）
// 实现已统一到 pkg/strmutil.SanitizeRelPath，与 task 全量生成共用同一套规则；
// 否则同一个文件会被事件侧与全量侧写到两个不同路径。
func sanitizePathParts(relativePath string) string {
	return strmutil.SanitizeRelPath(relativePath)
}

// generateStrmContent 生成 .strm 文件内容（URL 到 115 文件）。
//
// 内容规则全部由 strm.BuildContent 统一实现（与全量任务、清理补建同一份代码）；
// 本函数只负责生活事件侧特有的两件事：
//  1. 前缀兜底：监控只拿得到全局前缀，不可用时用本机内网 IP 兜底并告警
//  2. 失败日志：pickcode 非法 / 前缀不可用时记录可定位的 Warn，并返回空串让调用方跳过
//
// encodePath=false 时参数值原样写入（对应设置页「URL 编码」关闭）。
func generateStrmContent(cloudPath, strmPrefix, account, pickcode, fileName, fileID string, encodePath bool, customTemplate ...string) string {
	tmpl := ""
	if len(customTemplate) > 0 {
		tmpl = customTemplate[0]
	}

	prefix := strings.TrimRight(strmPrefix, "/")
	// 前缀不可用（空 / 回环 / 0.0.0.0）时先用本机内网 IP 兜底。
	// 历史实现直接回落到 http://127.0.0.1:8090，结果只有本机能播，用户很难定位原因。
	if strm.IsUnusablePrefix(prefix) {
		if p, source := strm.ResolveStrmPrefix([]string{prefix}, 0); p != "" {
			logger.S().Warnf("[Monitor] STRM 前缀不可用(%q)，已改用本机内网地址 %s（source=%s）cloudPath=%s",
				prefix, p, source, cloudPath)
			prefix = p
		} else if tmpl == "" {
			// 模板可能不引用 {prefix}（例如指向外部网关），此时无需前缀，交给模板分支渲染
			logger.S().Warnf("[Monitor] STRM 前缀不可用(%q) 且无法探测内网地址，跳过生成 cloudPath=%s；请在设置中配置可访问的 STRM 前缀",
				prefix, cloudPath)
			return ""
		}
	}

	content, err := strm.BuildContent(strm.ContentInput{
		Template:      tmpl,
		Prefix:        prefix,
		Account:       account,
		PickCode:      pickcode,
		FileName:      fileName,
		CloudPath:     cloudPath,
		FileID:        fileID,
		DisableEncode: !encodePath,
	})
	if err != nil {
		logger.S().Warnf("[Monitor] 生成 STRM 内容失败: %v cloudPath=%s account=%s", err, cloudPath, account)
		return ""
	}
	return content
}

// writeStrmFile 原子写入 STRM 文件（先写 tmp 再 rename），并登记托管归属。
// P2-10: 读-比较-写，仅在内容变化时覆盖（对齐参考项目 _sync_strm_text_with_event）
func (m *Monitor) writeStrmFile(strmPath, content string) error {
	_, err := strmutil.WriteStrmFile(strmPath, content)
	if err == nil {
		m.recordManagedFromContent(context.Background(), strmPath, content, "monitor")
	}
	return err
}

// recordManagedStrm 写入后登记完整元数据（账号/云端路径/pickcode/file_id）。
func (m *Monitor) recordManagedStrm(ctx context.Context, localPath, content, account, cloudPath, pickcode, fileID, source string) {
	if m.managed == nil || localPath == "" || pickcode == "" {
		return
	}
	if err := m.managed.Record(ctx, strm.ManagedInput{
		LocalPath: localPath, Account: account, CloudPath: cloudPath,
		Pickcode: pickcode, FileID: fileID, Content: content, Source: source,
	}); err != nil {
		logger.S().Debugf("[Monitor] 托管登记失败 path=%s: %v", localPath, err)
	}
}

// recordManagedFromContent 从默认 URL 解析账号/pickcode 后登记；自定义模板无法解析时跳过。
func (m *Monitor) recordManagedFromContent(ctx context.Context, localPath, content, source string) {
	if m.managed == nil {
		return
	}
	account, pickcode := strm.ParseManagedContent(content)
	if account == "" || pickcode == "" {
		return
	}
	m.recordManagedStrm(ctx, localPath, content, account, "", pickcode, "", source)
}

// removeEmptyParents 向上递归删除空目录，直到遇到任一映射根目录或非空目录。
// 实现统一在 pkg/strmutil（与 task / emby 同一份），这里只做映射 → 边界目录的转换。
func removeEmptyParents(startDir string, mappings []model.MonitorPathMapping) {
	rootDirs := getRootDirs(mappings)
	if len(rootDirs) == 0 {
		return
	}
	if n := strmutil.RemoveEmptyParentsUpTo(startDir, rootDirs); n > 0 {
		logger.S().Debugf("[Monitor] 清理空目录 %d 个，起点=%s", n, startDir)
	}
}

// removeEmptyTree 自底向上清理目录树内的空目录（含起点目录自身），再继续向上清理空父目录。
// 与 removeEmptyParents 的区别：可处理“内部空子目录导致父目录无法删除”的场景。
func removeEmptyTree(startDir string, mappings []model.MonitorPathMapping) {
	rootDirs := getRootDirs(mappings)
	if len(rootDirs) == 0 {
		return
	}
	if n := strmutil.RemoveEmptyTreeUpTo(startDir, rootDirs); n > 0 {
		logger.S().Debugf("[Monitor] 自底向上清理空目录 %d 个，起点=%s", n, startDir)
	}
}

// getRootDirs 从路径映射中提取根目录列表（绝对路径）
func getRootDirs(mappings []model.MonitorPathMapping) []string {
	roots := make([]string, 0, len(mappings))
	for _, m := range mappings {
		if abs, err := filepath.Abs(m.LocalPath); err == nil {
			roots = append(roots, abs)
		}
	}
	return roots
}

// resolvedStrmExtensions 返回生活监控生效的 STRM 视频扩展名列表。
//
// 优先使用 LifeMonitor.StrmExtensions（由 server 层从全局 settings.StrmExtensions 继承），
// 为空时回落内置默认值。历史实现直接硬编码 model.DefaultStrmExtensions，
// 导致用户自定义扩展名对生活事件完全无效。
func resolvedStrmExtensions(config model.LifeMonitorSettings) []string {
	if len(config.StrmExtensions) > 0 {
		return config.StrmExtensions
	}
	return model.DefaultStrmExtensions
}

// buildDownloadExtSet 规范化 DownloadExtensions 为带 "." 前缀、小写的扩展名集合。
// 空列表表示不下载附带文件；继承/默认由调用方先决定。
func buildDownloadExtSet(extensions []string) map[string]struct{} {
	exts := extensions
	set := make(map[string]struct{}, len(exts))
	for _, e := range exts {
		if e == "" {
			continue
		}
		e = strings.ToLower(e)
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		set[e] = struct{}{}
	}
	return set
}

// isDownloadRelatedFile 判断扩展名是否属于关联资源扩展名集合
// 对齐全量生成 listAllFilesRecursive：仅视频生成 STRM，DownloadExtensions 匹配的关联文件真实下载
func isDownloadRelatedFile(fileName string, downloadExts map[string]struct{}) bool {
	if len(downloadExts) == 0 {
		return false
	}
	ext := strings.ToLower(filepath.Ext(fileName))
	if ext == "" {
		return false
	}
	_, ok := downloadExts[ext]
	return ok
}

// downloadRelatedFile 真实下载 115 云端关联资源文件（.srt/.ass/.nfo/.jpg/.png 等）到 savePath
// 对齐全量生成 runDownloads：只下载云端真实存在的文件，不再创建空占位符。
// 先写 .tmp 再原子 rename，保证不残留半截文件；已存在的文件会被覆盖为真实内容。
func (m *Monitor) downloadRelatedFile(
	ctx context.Context,
	lifeClient *client115.LifeClient,
	pickcode, cloudPath, savePath string,
) error {
	if m.downloadRelatedFileFn != nil {
		return m.downloadRelatedFileFn(ctx, lifeClient, pickcode, cloudPath, savePath)
	}
	if !isValidPickcode(pickcode) {
		return fmt.Errorf("关联资源 pickcode 无效(需17位字母数字): %q cloud=%s", pickcode, cloudPath)
	}
	fs := lifeClient.FsClient()
	if fs == nil {
		return fmt.Errorf("fsClient 未初始化")
	}
	meta, err := fs.GetDownloadUrlWebFull(ctx, pickcode, lifeClient.Cookie(), client115.DefaultUA)
	if err != nil {
		return fmt.Errorf("解析直链失败 %s: %w", cloudPath, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, meta.URL, nil)
	if err != nil {
		return fmt.Errorf("构造下载请求失败 %s: %w", cloudPath, err)
	}
	req.Header.Set("User-Agent", client115.DefaultUA)
	req.Header.Set("Referer", "https://115.com/")
	req.Header.Set("Origin", "https://115.com")
	if cookie := lifeClient.Cookie(); cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("下载失败 %s: %w", cloudPath, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("下载失败 %s: http status %d", cloudPath, resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(savePath), 0o755); err != nil {
		return fmt.Errorf("创建目录失败 %s: %w", filepath.Dir(savePath), err)
	}
	tmpPath := savePath + ".tmp"
	fp, err := os.Create(tmpPath)
	if err != nil {
		return fmt.Errorf("创建临时文件失败 %s: %w", tmpPath, err)
	}
	defer func() {
		fp.Close()
		_ = os.Remove(tmpPath)
	}()
	if _, err := io.Copy(fp, resp.Body); err != nil {
		return fmt.Errorf("写入失败 %s: %w", tmpPath, err)
	}
	if err := fp.Close(); err != nil {
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, savePath); err != nil {
		return fmt.Errorf("落盘失败 %s: %w", savePath, err)
	}
	return nil
}

// appendLog 追加事件处理日志
func (m *Monitor) appendLog(ctx context.Context, account, eventType string, success bool, filePath, localPath, message string) {
	if m.lifeEventLogRepo == nil {
		return
	}
	_, _ = m.lifeEventLogRepo.AppendLog(ctx, db.LifeEventLog{
		Timestamp: time.Now().UnixMilli(),
		Account:   account,
		EventType: eventType,
		Success:   success,
		FilePath:  filePath,
		LocalPath: localPath,
		Message:   message,
	})
}
