package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// ObjectInfo 云盘文件信息
type ObjectInfo struct {
	FileID   string
	Name     string
	Path     string
	Size     int64
	ModTime  time.Time
	DirectURL string // 302 直链（若可获取）
}

// Adapter 存储适配器：内网写，公网读
type Adapter interface {
	Upload(ctx context.Context, localPath, remoteDir string) (*ObjectInfo, error)
	Download(ctx context.Context, fileID, localPath string) error
	Delete(ctx context.Context, fileID string) error
	List(ctx context.Context, remoteDir string) ([]ObjectInfo, error)
	GetDirectURL(ctx context.Context, fileID string) (string, error)
	Stat(ctx context.Context, fileID string) (*ObjectInfo, error)
}

// ProbeResult 接口探测结果
type ProbeResult struct {
	RangeSupported bool
	DeleteSupported bool
	ListSupported bool
	DirectURLSupported bool
	Details map[string]string
}

// Prober 接口能力探测（由 cmd/probe 调用）
type Prober interface {
	Probe(ctx context.Context) (*ProbeResult, error)
}

// LocalCache 本地切片缓存
type LocalCache struct {
	Root string
	MaxGB int
}

func NewLocalCache(root string, maxGB int) *LocalCache {
	_ = os.MkdirAll(root, 0755)
	return &LocalCache{Root: root, MaxGB: maxGB}
}

func (l *LocalCache) Path(zone, streamID, filename string) string {
	dir := filepath.Join(l.Root, zone, streamID)
	_ = os.MkdirAll(dir, 0755)
	return filepath.Join(dir, filename)
}

func (l *LocalCache) EnsureDir(zone, streamID string) string {
	dir := filepath.Join(l.Root, zone, streamID)
	_ = os.MkdirAll(dir, 0755)
	return dir
}

func (l *LocalCache) CopyToCache(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil { return 0, err }
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil { return 0, err }
	defer out.Close()
	n, err := io.Copy(out, in)
	return n, err
}

// Evict 按 LRU 清理超过上限的缓存
func (l *LocalCache) Evict() error {
	entries, err := os.ReadDir(l.Root)
	if err != nil { return err }
	var files []struct{ path string; mod time.Time; size int64 }
	_ = filepath.Walk(l.Root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() { files = append(files, struct{path string; mod time.Time; size int64}{path, info.ModTime(), info.Size()}) }
		return nil
	})
	_ = entries
	var total int64
	for _, f := range files { total += f.size }
	limit := int64(l.MaxGB) * 1024 * 1024 * 1024
	if total <= limit { return nil }
	// 简单按修改时间升序删除
	for i := 0; i < len(files)-1 && total > limit; i++ {
		for j := i+1; j < len(files); j++ {
			if files[j].mod.Before(files[i].mod) { files[i], files[j] = files[j], files[i] }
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
