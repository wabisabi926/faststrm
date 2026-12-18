package handler

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/zeromicro/go-zero/rest/httpx"

	"github.com/wabisabi926/faststrm/internal/service/client115"
	"github.com/wabisabi926/faststrm/internal/service/store"
)

// DirectoryDeps 目录 API 依赖
type DirectoryDeps struct {
	Client115    *client115.Client
	AccountStore *store.AccountStore
}

// DirTreeNode 统一目录节点（remote 与 local 共用）
type DirTreeNode struct {
	Key       int           `json:"key"`
	Name      string        `json:"name"`
	Depth     int           `json:"depth"`
	ParentKey int           `json:"parent_key"`
	IsDir     bool          `json:"is_dir,omitempty"`
	Size      int64         `json:"size,omitempty"`
	PickCode  string        `json:"pick_code,omitempty"`
	Children  []DirTreeNode `json:"children,omitempty"`
}

// HandleRemoteDirList GET /api/directory/remote/list
// query: account, path (optional), cid (optional), refresh
// 优先使用 cid 直接导航（对齐 qmediasync 方式），path 作为后备方案
func HandleRemoteDirList(deps DirectoryDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		accountName := q.Get("account")
		path := q.Get("path")
		cidParam := q.Get("cid")
		if accountName == "" {
			httpx.WriteJson(w, http.StatusBadRequest, map[string]string{"error": "account required"})
			return
		}
		account := deps.AccountStore.Get(accountName)
		if account == nil {
			httpx.WriteJson(w, http.StatusNotFound, map[string]string{"error": "account not found"})
			return
		}

		if account.Cookie == "" {
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    401,
				"message": "Cookie未设置，请先登录115账号",
				"data":    []map[string]any{},
			})
			return
		}

		// 确定 CID：优先使用 cid 参数，其次用 path 转换
		var cid int64
		if cidParam != "" {
			// 直接用 CID（对齐 qmediasync 的 parentId 方式）
			cidVal, err := strconvAtoi64(cidParam)
			if err != nil {
				// 尝试作为字符串 "0" 处理
				cid = 0
			} else {
				cid = cidVal
			}
		} else if path == "" || path == "/" || path == "0" || path == "." {
			// 根目录直接用 cid=0
			cid = 0
		} else {
			// 清理路径，确保格式正确
			// 115 API 的 getid 需要路径以 / 开头
			cleanedPath := strings.TrimPrefix(path, "/")
			cleanedPath = strings.TrimSuffix(cleanedPath, "/")
			if cleanedPath == "" {
				cid = 0
			} else {
				if !strings.HasPrefix(cleanedPath, "/") {
					cleanedPath = "/" + cleanedPath
				}
				var err error
				cid, err = deps.Client115.FsDirGetID(r.Context(), cleanedPath, account.Cookie)
				if err != nil {
					httpx.WriteJson(w, http.StatusOK, map[string]any{
						"code":    500,
						"message": "获取目录ID失败: " + err.Error(),
						"data":    []map[string]any{},
					})
					return
				}
			}
		}

		entries, err := deps.Client115.FsFiles(r.Context(), itoa64(cid), 1000, 0, account.Cookie)
		if err != nil {
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    500,
				"message": "获取文件列表失败: " + err.Error(),
				"data":    []map[string]any{},
			})
			return
		}
		if !entries.State {
			errMsg := "115 API返回错误，请检查Cookie是否有效"
			if entries.ErrMsg != "" {
				errMsg = entries.ErrMsg
			}
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    500,
				"message": errMsg,
				"data":    []map[string]any{},
			})
			return
		}

		// 如果是根目录，且返回为空，可能Cookie无效
		if cid == 0 && len(entries.Data) == 0 {
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    200,
				"message": "",
				"data":    []map[string]any{},
			})
			return
		}

		frontendNodes := make([]map[string]any, 0, len(entries.Data))
		for i, e := range entries.Data {
			// 直接使用 client115.FsFiles 里已正确判断的 IsDir 字段
			// 判断规则：有 fid → 文件；无 fid 但有 cid → 目录；都无 → 用 fc 兜底
			isDir := e.IsDir
			cidVal, _ := strconvAtoi64(anyToString(e.CID))
			fidVal, _ := strconvAtoi64(anyToString(e.FID))
			fcVal, _ := strconvAtoi64(anyToString(e.FC))
			uniqueID := int64(i + 1)
			if isDir {
				if cidVal > 0 {
					uniqueID = cidVal
				} else if fcVal > 0 {
					uniqueID = fcVal
				}
			} else {
				if fidVal > 0 {
					uniqueID = fidVal
				}
			}
			// id / cid / fid 都用字符串输出，避免 JS Number 超过 MAX_SAFE_INTEGER 时精度丢失
			node := map[string]any{
				"id":       strconvInt64(uniqueID),
				"name":     e.Name,
				"isDir":    isDir,
				"size":     e.Size,
				"pickCode": e.PickCode,
			}
			// 只有真实 CID/FID 才输出，否则前端会把 0 当有效值请求根目录
			if cidVal > 0 {
				node["cid"] = strconvInt64(cidVal)
			}
			if fidVal > 0 {
				node["fid"] = strconvInt64(fidVal)
			}
			frontendNodes = append(frontendNodes, node)
		}
		httpx.WriteJson(w, http.StatusOK, map[string]any{
			"code":    200,
			"message": "",
			"data":    frontendNodes,
		})
	}
}

// HandleLocalDirList POST /api/directory/local/list
// Body: { basePath: string } - basePath 为空时返回默认根路径列表
// 也兼容 GET ?root=xxx 查询参数
// 参考 qmediasync 实现：
//
//	Windows: 使用 gopsutil/disk 枚举盘符
//	fNOS环境: 使用 TRIM_DATA_ACCESSIBLE_PATHS + TRIM_DATA_SHARE_PATHS 白名单
//	其他Linux: 返回 / 根目录及常见挂载点
func HandleLocalDirList(deps DirectoryDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var root string

		if r.Method == http.MethodPost {
			var body struct {
				BasePath string `json:"basePath"`
				Root     string `json:"root"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
				root = body.BasePath
				if root == "" {
					root = body.Root
				}
			}
		}

		if root == "" {
			root = r.URL.Query().Get("root")
		}

		isFnOS := detectFnOS()

		if root == "" {
			// 根路径 - 返回可用的根目录列表
			roots := defaultRoots(isFnOS)
			frontendNodes := make([]map[string]any, 0, len(roots))
			for _, rt := range roots {
				frontendNodes = append(frontendNodes, map[string]any{
					"id":    rt,
					"name":  rt,
					"isDir": true,
				})
			}
			msg := ""
			if len(frontendNodes) == 0 && isFnOS {
				msg = "未检测到授权的存储卷，请在飞牛应用设置中勾选「存储卷」权限"
			}
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    200,
				"message": msg,
				"data":    frontendNodes,
			})
			return
		}

		// fNOS 环境下校验路径白名单，并使用解析符号链接后的真实路径
		if isFnOS {
			validated, err := validateLocalPath(root, getAllowedPaths())
			if err != nil {
				httpx.WriteJson(w, http.StatusOK, map[string]any{
					"code":    403,
					"message": "无权限访问该目录，路径必须在允许的范围内",
					"data":    []map[string]any{},
				})
				return
			}
			root = validated
		}

		cleaned := filepath.Clean(root)
		if !filepath.IsAbs(cleaned) {
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    500,
				"message": "path must be absolute",
				"data":    []map[string]any{},
			})
			return
		}

		info, err := os.Stat(cleaned)
		if err != nil || !info.IsDir() {
			errMsg := "path not accessible"
			if err != nil {
				errMsg += ": " + err.Error()
			}
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    500,
				"message": errMsg,
				"data":    []map[string]any{},
			})
			return
		}

		entries, err := os.ReadDir(cleaned)
		if err != nil {
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    500,
				"message": "read dir failed: " + err.Error(),
				"data":    []map[string]any{},
			})
			return
		}

		type localNode struct {
			name  string
			isDir bool
			size  int64
		}
		var nodes []localNode
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			node := localNode{name: name, isDir: e.IsDir()}
			if !e.IsDir() {
				if finfo, err := e.Info(); err == nil {
					node.size = finfo.Size()
				}
			}
			nodes = append(nodes, node)
		}

		sort.Slice(nodes, func(i, j int) bool {
			if nodes[i].isDir != nodes[j].isDir {
				return nodes[i].isDir
			}
			return strings.ToLower(nodes[i].name) < strings.ToLower(nodes[j].name)
		})

		frontendNodes := make([]map[string]any, 0, len(nodes))
		for _, n := range nodes {
			fullPath := filepath.Join(cleaned, n.name)
			frontendNodes = append(frontendNodes, map[string]any{
				"id":    fullPath,
				"name":  n.name,
				"isDir": n.isDir,
				"size":  n.size,
			})
		}
		httpx.WriteJson(w, http.StatusOK, map[string]any{
			"code":    200,
			"message": "",
			"data":    frontendNodes,
		})
	}
}

// HandleLocalDirListChildren POST /api/directory/local/listChildren
// 验证指定路径是否存在并获取其内容（用于手动输入路径时的验证）
// Body: { basePath: string, targetPath: string }
func HandleLocalDirListChildren(deps DirectoryDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			BasePath   string `json:"basePath"`
			TargetPath string `json:"targetPath"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    400,
				"message": "请求格式错误",
				"data":    []map[string]any{},
			})
			return
		}

		if req.TargetPath == "" {
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    400,
				"message": "targetPath is required",
				"data":    []map[string]any{},
			})
			return
		}

		// fNOS 环境下校验路径白名单，并使用解析符号链接后的真实路径
		if detectFnOS() {
			validated, err := validateLocalPath(req.TargetPath, getAllowedPaths())
			if err != nil {
				httpx.WriteJson(w, http.StatusOK, map[string]any{
					"code":    403,
					"message": "无权限访问该目录",
					"data":    []map[string]any{},
				})
				return
			}
			req.TargetPath = validated
		}

		// 检查路径是否存在
		cleaned := filepath.Clean(req.TargetPath)
		info, err := os.Stat(cleaned)
		if err != nil {
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    404,
				"message": fmt.Sprintf("路径不存在或不可访问: %v", err),
				"data":    []map[string]any{},
			})
			return
		}
		if !info.IsDir() {
			httpx.WriteJson(w, http.StatusOK, map[string]any{
				"code":    400,
				"message": "路径不是目录",
				"data":    []map[string]any{},
			})
			return
		}

		// 列出子项
		var children []map[string]any
		if info.IsDir() {
			entries, err := os.ReadDir(cleaned)
			if err != nil {
				httpx.WriteJson(w, http.StatusOK, map[string]any{
					"code":    500,
					"message": fmt.Sprintf("读取目录失败: %v", err),
					"data":    []map[string]any{},
				})
				return
			}
			for _, e := range entries {
				if !e.IsDir() {
					continue // 只返回目录
				}
				children = append(children, map[string]any{
					"id":    filepath.Join(cleaned, e.Name()),
					"name":  e.Name(),
					"isDir": true,
				})
			}
		}

		// 路径存在且可访问
		httpx.WriteJson(w, http.StatusOK, map[string]any{
			"code":    200,
			"message": "",
			"data":    children,
		})
	}
}

// detectFnOS 检测是否为飞牛 fNOS 环境
// 参考 qmediasync: 通过 TRIM_DATA_ACCESSIBLE_PATHS 环境变量判断
func detectFnOS() bool {
	return os.Getenv("TRIM_DATA_ACCESSIBLE_PATHS") != "" ||
		os.Getenv("TRIM_DATA_SHARE_PATHS") != "" ||
		os.Getenv("FNOS_APP_DATA_DIR") != "" ||
		os.Getenv("FNOS_APP_CONFIG_DIR") != ""
}

// getAllowedPaths 返回 fNOS 环境下允许访问的路径列表
func getAllowedPaths() []string {
	var paths []string
	accessiblePaths := os.Getenv("TRIM_DATA_ACCESSIBLE_PATHS")
	sharePaths := os.Getenv("TRIM_DATA_SHARE_PATHS")
	for _, p := range strings.Split(accessiblePaths+":"+sharePaths, ":") {
		p = strings.TrimSpace(p)
		if p != "" {
			paths = append(paths, p)
		}
	}
	// 应用自有目录也属于允许范围：用户未授权共享卷时，至少能浏览自己的配置/数据目录。
	if detectFnOS() {
		paths = append(paths,
			os.Getenv("FNOS_APP_DATA_DIR"),
			os.Getenv("FNOS_APP_CONFIG_DIR"),
			os.Getenv("TRIM_PKGVAR"),
			"/app_data/faststrm",
		)
	}
	return canonicalAllowedRoots(paths)
}

// isPathAllowed 检查路径是否在允许的白名单目录内。
// fNOS 下默认严格拦截；仅在显式设置 FASTSTRM_FNOS_ALLOW_OUTSIDE_PATHS=1
// 时放宽（仅供排障，不应在生产使用）。非 fNOS 环境保留原有宽松行为。
func isPathAllowed(targetPath string, allowedPaths []string) bool {
	if !detectFnOS() {
		return true
	}
	if os.Getenv("FASTSTRM_FNOS_ALLOW_OUTSIDE_PATHS") == "1" {
		return true
	}
	if _, err := validateLocalPath(targetPath, allowedPaths); err != nil {
		fmt.Printf("[WARN] fNOS strict path denied: %q err=%v allowed=%v\n", targetPath, err, allowedPaths)
		return false
	}
	return true
}

// defaultRoots 返回可用根路径列表
// 优先级（从高到低）：
//  1. FASTSTRM_LOCAL_DIR_ROOTS 环境变量（英文逗号分隔，用户/管理员可完全覆盖）
//  2. fNOS  : 仅返回用户授权的 TRIM_DATA_* 白名单路径（对齐 qmediasync）
//  3. Windows: 枚举逻辑盘符
//  4. Linux  : 读 /proc/mounts 获取真实挂载点 + 硬编码常见目录兜底
func defaultRoots(isFnOS bool) []string {
	// ---- 1) 最高优先级：用户显式覆盖 ----
	if custom := os.Getenv("FASTSTRM_LOCAL_DIR_ROOTS"); custom != "" {
		var out []string
		for _, p := range strings.Split(custom, ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if info, err := os.Stat(p); err == nil && info.IsDir() {
				out = appendUnique(out, p)
			}
		}
		if len(out) > 0 {
			return out
		}
	}

	// ---- 2) fNOS：仅返回用户在飞牛应用设置中授权的存储卷路径 ----
	// 不再枚举系统挂载点，避免暴露 /boot、/fs、/vol00 等系统目录
	if isFnOS {
		var roots []string
		for _, p := range getAllowedPaths() {
			if info, err := os.Stat(p); err == nil && info.IsDir() {
				roots = appendUnique(roots, p)
			}
		}
		return roots
	}

	// ---- 3) Windows：盘符 ----
	if os.PathSeparator == '\\' {
		roots := getWindowsDrives()
		if len(roots) == 0 {
			roots = []string{"C:\\"}
		}
		return roots
	}

	// ---- 4) 普通 Linux：真实挂载点 + 硬编码常见目录兜底 ----
	var roots []string
	for _, mp := range readRealMountpoints() {
		if info, err := os.Stat(mp); err == nil && info.IsDir() {
			roots = appendUnique(roots, mp)
		}
	}
	commonDirs := []string{
		"/", "/mnt", "/media", "/home", "/opt", "/srv",
		"/data", "/app", "/root", "/tmp", "/storage",
	}
	for _, d := range commonDirs {
		if info, err := os.Stat(d); err == nil && info.IsDir() {
			roots = appendUnique(roots, d)
		}
	}
	if len(roots) == 0 {
		roots = []string{"/"}
	}
	return roots
}

// readRealMountpoints 读取 Linux /proc/mounts，返回真实的块设备挂载点
// 过滤掉 tmpfs / proc / sys / devpts / cgroup / overlay 等虚拟/容器文件系统
// 非 Linux 环境直接返回 nil
func readRealMountpoints() []string {
	if runtime.GOOS != "linux" {
		return nil
	}
	f, err := os.Open("/proc/mounts")
	if err != nil {
		return nil
	}
	defer f.Close()

	virtualPrefixes := []string{
		"/proc/", "/sys/", "/dev/", "/run/", "/tmp/",
		"/var/lib/", "/var/run/", "/sys/fs/",
	}
	virtualFSTypes := map[string]struct{}{
		"proc": {}, "sysfs": {}, "devtmpfs": {}, "devpts": {},
		"tmpfs": {}, "cgroup": {}, "cgroup2": {}, "pstore": {},
		"securityfs": {}, "debugfs": {}, "tracefs": {},
		"bpf": {}, "mqueue": {}, "hugetlbfs": {}, "fusectl": {},
		"configfs": {}, "binfmt_misc": {}, "autofs": {},
		"overlay": {}, "squashfs": {}, "ramfs": {},
		"nfsd": {}, "selinuxfs": {},
	}

	var mounts []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 {
			continue
		}
		// fields: device mountpoint fstype options freq passno
		mp := fields[1]
		fsType := fields[2]
		// 跳过虚拟 FS 类型
		if _, ok := virtualFSTypes[fsType]; ok {
			continue
		}
		// 跳过 /proc /sys /dev 等前缀
		skip := false
		for _, vp := range virtualPrefixes {
			if mp == vp[:len(vp)-1] || strings.HasPrefix(mp, vp) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		// 跳过容器 / 启动相关的特定挂载点
		if mp == "/" || mp == "/etc/resolv.conf" || mp == "/etc/hostname" || mp == "/etc/hosts" {
			if mp == "/" {
				// 根单独追加
			} else {
				continue
			}
		}
		mounts = appendUnique(mounts, mp)
	}
	return mounts
}

// diskPartition 模拟 gopsutil/disk.Partition 结构
type diskPartition struct {
	Mountpoint string
}

// diskPartitions 获取磁盘分区列表
// 在没有 gopsutil 依赖时返回空列表，回退到盘符扫描
func diskPartitions(all bool) ([]diskPartition, error) {
	// 简单实现：直接扫描 Windows 盘符
	// 如果未来需要更详细的分区信息，可以引入 gopsutil
	if runtime.GOOS != "windows" {
		return nil, nil
	}
	var partitions []diskPartition
	for _, drive := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ" {
		d := string(drive) + ":\\"
		if _, err := os.Stat(d); err == nil {
			partitions = append(partitions, diskPartition{Mountpoint: d})
		}
	}
	return partitions, nil
}

// getWindowsDrives 获取 Windows 盘符列表
// 参考 qmediasync: 使用 gopsutil/disk 枚举盘符
func getWindowsDrives() []string {
	partitions, err := diskPartitions(false)
	if err == nil && len(partitions) > 0 {
		roots := make([]string, 0, len(partitions))
		for _, p := range partitions {
			if _, err := os.Stat(p.Mountpoint); err == nil {
				roots = appendUnique(roots, p.Mountpoint)
			}
		}
		if len(roots) > 0 {
			return roots
		}
	}

	// 回退：扫描所有盘符
	roots := []string{}
	for _, drive := range "CDEFGHIJKLMNOPQRSTUVWXYZ" {
		d := string(drive) + ":\\"
		if _, err := os.Stat(d); err == nil {
			roots = append(roots, d)
		}
	}
	return roots
}

func appendUnique(roots []string, newPath string) []string {
	for _, r := range roots {
		if r == newPath {
			return roots
		}
	}
	return append(roots, newPath)
}

func itoa64(v int64) string { return strconvInt64(v) }
func anyToString(v any) string {
	switch x := v.(type) {
	case int64:
		return strconvInt64(x)
	case int:
		return strconvInt64(int64(x))
	case float64:
		return strconvInt64(int64(x))
	case string:
		return x
	}
	return "0"
}
func strconvAtoi64(s string) (int64, error) { return parseInt64(s) }
func parseInt64(s string) (int64, error) {
	n := int64(0)
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, nil
		}
		n = n*10 + int64(c-'0')
	}
	return n, nil
}
func strconvInt64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
