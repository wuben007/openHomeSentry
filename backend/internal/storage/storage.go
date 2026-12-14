package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ObjectInfo 云盘文件信息
type ObjectInfo struct {
	FileID    string
	Name      string
	Path      string
	Size      int64
	ModTime   time.Time
	IsDir     bool   // 是否为目录（恢复扫描时用于递归）
	DirectURL string // 302 直链（若可获取）
}

// Adapter 存储适配器：录像写入、读取、目录扫描（统一单实例）
type Adapter interface {
	Upload(ctx context.Context, localPath, remoteDir string) (*ObjectInfo, error)
	Download(ctx context.Context, fileID, localPath string) error
	Delete(ctx context.Context, fileID string) error
	List(ctx context.Context, remoteDir string) ([]ObjectInfo, error)
	GetDirectURL(ctx context.Context, fileID string) (string, error)
	Stat(ctx context.Context, fileID string) (*ObjectInfo, error)
}

// DirLister 可选能力：按目录 ID 列出内容（历史数据恢复递归遍历用）
type DirLister interface {
	ListDirByID(ctx context.Context, dirID string) ([]ObjectInfo, error)
}

// ProbeResult 接口探测结果
type ProbeResult struct {
	RangeSupported     bool
	DeleteSupported    bool
	ListSupported      bool
	DirectURLSupported bool
	Details            map[string]string
}

// Prober 接口能力探测（由 cmd/probe 调用）
type Prober interface {
	Probe(ctx context.Context) (*ProbeResult, error)
}

// LocalCache 本地切片缓存
type LocalCache struct {
	Root  string
	MaxGB int
}

func NewLocalCache(root string, maxGB int) *LocalCache {
	_ = os.MkdirAll(root, 0755)
	return &LocalCache{Root: root, MaxGB: maxGB}
}

// Path 返回本地缓存文件路径：{root}/{streamID}/{filename}
// 兼容旧版：若调用方传入 zone 前缀，仍按两段处理不影响历史缓存文件读取。
func (l *LocalCache) Path(streamID, filename string) string {
	dir := filepath.Join(l.Root, streamID)
	_ = os.MkdirAll(dir, 0755)
	return filepath.Join(dir, filename)
}

// EnsureDir 确保流缓存目录存在，返回绝对路径
func (l *LocalCache) EnsureDir(streamID string) string {
	dir := filepath.Join(l.Root, streamID)
	_ = os.MkdirAll(dir, 0755)
	return dir
}

func (l *LocalCache) CopyToCache(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	n, err := io.Copy(out, in)
	return n, err
}

// Evict 按 LRU 清理超过上限的缓存
func (l *LocalCache) Evict() error {
	entries, err := os.ReadDir(l.Root)
	if err != nil {
		return err
	}
	var files []struct {
		path string
		mod  time.Time
		size int64
	}
	_ = filepath.Walk(l.Root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			files = append(files, struct {
				path string
				mod  time.Time
				size int64
			}{path, info.ModTime(), info.Size()})
		}
		return nil
	})
	_ = entries
	var total int64
	for _, f := range files {
		total += f.size
	}
	limit := int64(l.MaxGB) * 1024 * 1024 * 1024
	if total <= limit {
		return nil
	}
	// 简单按修改时间升序删除
	for i := 0; i < len(files)-1 && total > limit; i++ {
		for j := i + 1; j < len(files); j++ {
			if files[j].mod.Before(files[i].mod) {
				files[i], files[j] = files[j], files[i]
			}
		}
		_ = os.Remove(files[i].path)
		total -= files[i].size
	}
	return nil
}

func FileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

var ErrNotFound = fmt.Errorf("object not found")

// NormalizeUploadDir 归一化上传目录：统一用 / 分隔，去掉首尾斜杠；
// 空值时返回 fallback（默认 HomeSentry），保证录像不会散落在云盘根目录。
func NormalizeUploadDir(dir, fallback string) string {
	d := strings.TrimSpace(strings.ReplaceAll(dir, "\\", "/"))
	d = strings.Trim(d, "/")
	// 折叠重复斜杠
	for strings.Contains(d, "//") {
		d = strings.ReplaceAll(d, "//", "/")
	}
	if d == "" {
		return strings.Trim(fallback, "/")
	}
	return d
}

// joinCloudPath 用 / 拼接云盘路径，忽略空段
func joinCloudPath(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.Trim(strings.ReplaceAll(p, "\\", "/"), "/")
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "/")
}

// SafeCloudName 把流名称转成云盘/本地都安全的目录名（各云盘禁止的字符统一替换为 -）
func SafeCloudName(name, fallback string) string {
	r := strings.NewReplacer("/", "-", "\\", "-", ":", "-", "*", "-", "?", "-",
		"\"", "-", "<", "-", ">", "-", "|", "-", "\n", " ", "\r", " ", "\t", " ")
	out := strings.TrimSpace(r.Replace(name))
	for strings.Contains(out, "  ") {
		out = strings.ReplaceAll(out, "  ", " ")
	}
	if out == "" || out == "." || out == ".." {
		return fallback
	}
	return out
}
