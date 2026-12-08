package monitor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/wabisabi926/faststrm/internal/model"
	"github.com/wabisabi926/faststrm/internal/service/client115"
	"github.com/wabisabi926/faststrm/internal/service/strm"
)

type fakeManaged struct {
	managedPath  string
	managedPaths []string
	// cloudPath 托管记录里的云端路径；空则用默认值（兼容既有测试）
	cloudPath string
}

func (f fakeManaged) isManaged(localPath string) bool {
	if f.managedPath != "" && localPath == f.managedPath {
		return true
	}
	for _, p := range f.managedPaths {
		if p == localPath {
			return true
		}
	}
	return false
}

func (f fakeManaged) Record(context.Context, strm.ManagedInput) error { return nil }
func (f fakeManaged) VerifyFile(context.Context, string, string) (bool, error) {
	return true, nil
}
func (f fakeManaged) OwnedBy(context.Context, string, string) (bool, error) {
	return true, nil
}
func (f fakeManaged) MarkDeleted(context.Context, string) error { return nil }
func (f fakeManaged) Bootstrap(context.Context, []string, []string) (int, int, error) {
	return 0, 0, nil
}
func (f fakeManaged) CloudRef(_ context.Context, localPath string) (*strm.ManagedCloudRef, error) {
	if f.isManaged(localPath) {
		cp := f.cloudPath
		if cp == "" {
			cp = "/电影/movie.mkv"
		}
		return &strm.ManagedCloudRef{Account: "alice", CloudPath: cp, Pickcode: "d18nbyd6w552vx2zs"}, nil
	}
	return nil, nil
}

func TestDeleteManagedStrmTreeOnlyMovesManagedStrm(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "电影")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	managedStrm := filepath.Join(dir, "managed.strm")
	unmanagedStrm := filepath.Join(dir, "unmanaged.strm")
	media := filepath.Join(dir, "movie.mkv")
	for _, p := range []string{managedStrm, unmanagedStrm, media} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	m := &Monitor{
		managed: fakeManaged{managedPath: managedStrm},
		settingsFn: func() model.LifeMonitorSettings {
			return model.LifeMonitorSettings{
				PathMappings: []model.MonitorPathMapping{{Account: "alice", CloudPath: "/电影", LocalPath: root}},
			}
		},
	}

	moved, err := m.deleteManagedStrmTree(context.Background(), "alice", dir)
	if err != nil {
		t.Fatal(err)
	}
	if moved != 1 {
		t.Fatalf("want 1 managed strm moved, got %d", moved)
	}
	if _, err := os.Stat(managedStrm); !os.IsNotExist(err) {
		t.Fatalf("managed strm should be moved, err=%v", err)
	}
	if _, err := os.Stat(unmanagedStrm); err != nil {
		t.Fatalf("unmanaged strm must be kept: %v", err)
	}
	if _, err := os.Stat(media); err != nil {
		t.Fatalf("real media must be kept: %v", err)
	}
}

// newFolderDeleteTestMonitor 构造只依赖内存字段的删除事件测试 Monitor
func newFolderDeleteTestMonitor(root, managedPath string, removeEmpty bool) *Monitor {
	return &Monitor{
		managed: fakeManaged{managedPath: managedPath},
		settingsFn: func() model.LifeMonitorSettings {
			return model.LifeMonitorSettings{
				RemoveEmptyDirs: removeEmpty,
				PathMappings: []model.MonitorPathMapping{
					{Account: "alice", CloudPath: "/电影", LocalPath: root},
				},
			}
		},
	}
}

// TestHandleDeleteEvent_EmptyFolderRemovedWithoutStrm 目录已空（moved=0）时仍应删除本地目录
func TestHandleDeleteEvent_EmptyFolderRemovedWithoutStrm(t *testing.T) {
	root := t.TempDir()
	staging := filepath.Join(root, "staging-01")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatal(err)
	}
	m := newFolderDeleteTestMonitor(root, "", true)

	event := client115.LifeEventItem{FileCategory: 0, FileName: "staging-01"}
	if err := m.handleDeleteEvent(context.Background(), "alice", event,
		&pathMapping{cloudPath: "/电影/staging-01", localPath: staging}, "/电影/staging-01", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Fatalf("moved=0 的空目录应被删除，err=%v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("映射根目录不应被删除: %v", err)
	}
}

// TestHandleDeleteEvent_FolderWithEmptySubdirsRemoved 整剧目录含空季目录时，自底向上删空子目录并删剧目录本身
func TestHandleDeleteEvent_FolderWithEmptySubdirsRemoved(t *testing.T) {
	root := t.TempDir()
	library := filepath.Join(root, "Library")
	series := filepath.Join(library, "剧集")
	emptySeason := filepath.Join(series, "Season 01")
	strmSeason := filepath.Join(series, "Season 02")
	otherSeries := filepath.Join(library, "Other")
	for _, p := range []string{emptySeason, strmSeason, otherSeries} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	managedStrm := filepath.Join(strmSeason, "ep01.strm")
	if err := os.WriteFile(managedStrm, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 父目录保留其他有效剧集，验证 targetDir 不会因为"向上清理在父目录停止"而被跳过。
	if err := os.WriteFile(filepath.Join(otherSeries, "poster.jpg"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newFolderDeleteTestMonitor(root, managedStrm, true)

	event := client115.LifeEventItem{FileCategory: 0, FileName: "剧集"}
	if err := m.handleDeleteEvent(context.Background(), "alice", event,
		&pathMapping{cloudPath: "/电影/剧集", localPath: series}, "/电影/剧集", nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{emptySeason, strmSeason, series} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("整剧目录树应已清理: %s err=%v", p, err)
		}
	}
	for _, p := range []string{library, otherSeries, filepath.Join(otherSeries, "poster.jpg")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("含其他有效剧集的父目录不应被删除: %s err=%v", p, err)
		}
	}
}

// TestHandleDeleteEvent_KeepsUnmanagedFiles 目录树内有未托管文件时保留目录，仅清理空子目录
func TestHandleDeleteEvent_KeepsUnmanagedFiles(t *testing.T) {
	root := t.TempDir()
	series := filepath.Join(root, "剧集")
	season := filepath.Join(series, "Season 01")
	if err := os.MkdirAll(season, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(series, "Season 02"), 0o755); err != nil {
		t.Fatal(err)
	}
	unmanaged := filepath.Join(season, "unmanaged.strm")
	if err := os.WriteFile(unmanaged, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newFolderDeleteTestMonitor(root, "", true)

	event := client115.LifeEventItem{FileCategory: 0, FileName: "剧集"}
	if err := m.handleDeleteEvent(context.Background(), "alice", event,
		&pathMapping{cloudPath: "/电影/剧集", localPath: series}, "/电影/剧集", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unmanaged); err != nil {
		t.Fatalf("未托管 STRM 必须保留: %v", err)
	}
	if _, err := os.Stat(series); err != nil {
		t.Fatalf("含未托管文件的剧目录必须保留: %v", err)
	}
	if _, err := os.Stat(filepath.Join(series, "Season 02")); !os.IsNotExist(err) {
		t.Fatalf("空季目录仍应被清理，err=%v", err)
	}
}
