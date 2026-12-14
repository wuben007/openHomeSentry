package restore

import (
	"context"
	"fmt"
	"log"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"vms/internal/config"
	"vms/internal/model"
	"vms/internal/storage"
)

// Service 从联通云盘历史目录重建本地索引。
// 录像文件名的权威格式：{streamID}_YYYYMMDD_HHMMSS.mp4
// 兼容历史路径：{zone}/{streamID}/{date}/ 与 {streamID}/{date}/
// 兼容缩略图：{basename}_snap.jpg / {basename}_sprite.jpg
type Service struct {
	cfg     *config.Config
	db      *gorm.DB
	adapter storage.Adapter
	// adapterFn 动态取当前云盘适配器：扫码登录成功后无需重启即可恢复
	adapterFn func() storage.Adapter
	cache     *storage.LocalCache

	mu      sync.Mutex
	running bool
}

// SetAdapterProvider 注入动态适配器提供者（通常指向 storage.Factory.Current）
func (s *Service) SetAdapterProvider(fn func() storage.Adapter) { s.adapterFn = fn }

// cur 返回当前可用的存储适配器
func (s *Service) cur() storage.Adapter {
	if s.adapterFn != nil {
		if a := s.adapterFn(); a != nil {
			return a
		}
	}
	return s.adapter
}

func New(cfg *config.Config, db *gorm.DB, adapter storage.Adapter, cache *storage.LocalCache) *Service {
	return &Service{cfg: cfg, db: db, adapter: adapter, cache: cache}
}

// clipFileRe 匹配 {streamID}_{YYYYMMDD}_{HHMMSS}.mp4，streamID 允许包含下划线
var clipFileRe = regexp.MustCompile(`^(.+)_(\d{8})_(\d{6})\.mp4$`)

type clipKey struct {
	streamID  string
	startTime time.Time
}

type scanState struct {
	dirs     int
	files    int
	snaps    int
	sprites  int
	skipped  int
	errors   int
	clips    map[clipKey]*storage.ObjectInfo
	snapsBy  map[string]string // clip 文件名前缀 -> snap fileID
	spriteBy map[string]string // clip 文件名前缀 -> sprite fileID
}

// ScanAll 扫描整棵云盘目录树并重建索引；同一时刻只允许一次扫描
func (s *Service) ScanAll(ctx context.Context) (*model.RestoreRecord, error) {
	if s.cur() == nil {
		return nil, fmt.Errorf("存储适配器未配置（请设置 WOPAN_ACCESS_TOKEN）")
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil, fmt.Errorf("已有恢复任务正在运行")
	}
	s.running = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.running = false; s.mu.Unlock() }()

	state := &scanState{
		clips:   make(map[clipKey]*storage.ObjectInfo),
		snapsBy: make(map[string]string), spriteBy: make(map[string]string),
	}
	// 根目录由适配器解析（阿里云盘 root / 联通云盘空间根 / 上传目录），
	// 不再写死 WOPAN_ROOT_DIR_ID，否则阿里云盘会拿 "0" 去列目录直接 404。
	if err := s.walk(ctx, "", "", 0, state); err != nil {
		return nil, err
	}

	rec := s.apply(ctx, state, "full")
	log.Printf("restore finished: scanned %d dirs/%d files, created %d clips/%d streams, linked %d snaps/%d sprites, skipped %d, errors %d",
		state.dirs, state.files, rec.CreatedClips, rec.CreatedStreams, rec.LinkedSnaps, rec.LinkedSprites, rec.Skipped, rec.Errors)
	return rec, nil
}

// ScanStream 仅恢复指定流的录像（按文件名前缀匹配）
func (s *Service) ScanStream(ctx context.Context, streamID string) (*model.RestoreRecord, error) {
	if s.cur() == nil {
		return nil, fmt.Errorf("存储适配器未配置")
	}
	// 复用全量扫描后按流过滤写入：先取该流已有对象，避免全库重复建索引
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil, fmt.Errorf("已有恢复任务正在运行")
	}
	s.running = true
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.running = false; s.mu.Unlock() }()

	state := &scanState{clips: make(map[clipKey]*storage.ObjectInfo), snapsBy: make(map[string]string), spriteBy: make(map[string]string)}
	// 根目录由适配器解析（阿里云盘 root / 联通云盘空间根 / 上传目录），
	// 不再写死 WOPAN_ROOT_DIR_ID，否则阿里云盘会拿 "0" 去列目录直接 404。
	if err := s.walk(ctx, "", "", 0, state); err != nil {
		return nil, err
	}

	filtered := &scanState{clips: make(map[clipKey]*storage.ObjectInfo), snapsBy: make(map[string]string), spriteBy: make(map[string]string)}
	for k, v := range state.clips {
		if k.streamID == streamID {
			filtered.clips[k] = v
		}
	}
	for k, v := range state.snapsBy {
		if strings.HasPrefix(k, streamID+"_") {
			filtered.snapsBy[k] = v
		}
	}
	for k, v := range state.spriteBy {
		if strings.HasPrefix(k, streamID+"_") {
			filtered.spriteBy[k] = v
		}
	}
	return s.apply(ctx, filtered, "stream"), nil
}

// walk 递归遍历云盘目录树，最大深度 6 层防止异常循环
func (s *Service) walk(ctx context.Context, dirID, dirPath string, depth int, st *scanState) error {
	if depth > 6 {
		return nil
	}
	lister, ok := s.cur().(storage.DirLister)
	var items []storage.ObjectInfo
	var err error
	if dirID == "" {
		// 根目录：交给适配器解析（阿里云盘 root / 联通云盘空间根 / 上传目录）
		items, err = s.cur().List(ctx, "")
	} else if ok {
		items, err = lister.ListDirByID(ctx, dirID)
	} else {
		items, err = s.cur().List(ctx, dirPath)
	}
	if err != nil {
		st.errors++
		log.Printf("restore list dir %s: %v", dirPath, err)
		return nil // 单个目录失败不影响整体
	}
	for _, item := range items {
		if item.IsDir {
			st.dirs++
			if err := s.walk(ctx, item.FileID, path.Join(dirPath, item.Name), depth+1, st); err != nil {
				return err
			}
			continue
		}
		st.files++
		s.collect(item, st)
	}
	return nil
}

// collect 解析单个文件，归入切片或缩略图集合
func (s *Service) collect(obj storage.ObjectInfo, st *scanState) {
	name := obj.Name
	base := strings.TrimSuffix(name, path.Ext(name))
	switch {
	case strings.HasSuffix(base, "_snap"):
		prefix := strings.TrimSuffix(base, "_snap")
		st.snapsBy[prefix] = obj.FileID
		st.snaps++
	case strings.HasSuffix(base, "_sprite"):
		prefix := strings.TrimSuffix(base, "_sprite")
		st.spriteBy[prefix] = obj.FileID
		st.sprites++
	case strings.HasSuffix(strings.ToLower(name), ".mp4"):
		m := clipFileRe.FindStringSubmatch(name)
		if m == nil {
			st.skipped++
			return
		}
		streamID := m[1]
		t, err := time.ParseInLocation("20060102_150405", m[2]+"_"+m[3], time.Local)
		if err != nil {
			st.skipped++
			return
		}
		copyObj := obj
		st.clips[clipKey{streamID: streamID, startTime: t}] = &copyObj
	default:
		st.skipped++
	}
}

// apply 将扫描结果写入数据库，返回恢复记录
func (s *Service) apply(ctx context.Context, st *scanState, mode string) *model.RestoreRecord {
	rec := &model.RestoreRecord{
		ScannedFiles: st.files, LinkedSnaps: 0, LinkedSprites: 0,
		Mode: mode, FinishedAt: time.Now(),
	}
	// 流缓存：stream_id -> stream；缺失则自动补建
	streamCache := make(map[string]model.Stream)
	var allStreams []model.Stream
	if err := s.db.Find(&allStreams).Error; err != nil {
		rec.Errors++
		rec.Detail = err.Error()
		return rec
	}
	for _, stream := range allStreams {
		streamCache[stream.StreamID] = stream
	}

	// 按时间升序写入，便于日志阅读
	keys := make([]clipKey, 0, len(st.clips))
	for k := range st.clips {
		keys = append(keys, k)
	}
	sortKeys(keys)

	for _, k := range keys {
		obj := st.clips[k]
		stream, ok := streamCache[k.streamID]
		if !ok {
			// 新归档按「流名称」建目录/命名，历史数据用 streamID，两种都要能对上已有流
			for _, cand := range allStreams {
				if strings.EqualFold(cand.Name, k.streamID) {
					stream, ok = cand, true
					streamCache[k.streamID] = cand
					break
				}
			}
		}
		if !ok {
			stream = model.Stream{
				Name: k.streamID, App: "live", StreamID: k.streamID, Status: "offline",
				RecordEnabled: true, RetentionDays: 30, ClipDurationSec: s.cfg.Storage.ClipDurationSec,
				AlertRetentionDays: 90, AnalysisEnabled: false,
			}
			if stream.ClipDurationSec <= 0 {
				stream.ClipDurationSec = 120
			}
			if err := s.db.Create(&stream).Error; err != nil {
				rec.Errors++
				continue
			}
			streamCache[k.streamID] = stream
			rec.CreatedStreams++
		}

		// 去重：按云盘 fileId 或 流+开始时间
		var count int64
		s.db.Model(&model.Clip{}).Where("cloud_file_id = ? OR (stream_id = ? AND start_time = ?)",
			obj.FileID, stream.ID, k.startTime).Count(&count)
		if count > 0 {
			rec.Skipped++
			continue
		}

		duration := stream.ClipDurationSec
		if duration <= 0 {
			duration = s.cfg.Storage.ClipDurationSec
		}
		if duration <= 0 {
			duration = 120
		}
		retainDays := stream.RetentionDays
		if retainDays <= 0 {
			retainDays = 30
		}
		retainUntil := k.startTime.AddDate(0, 0, retainDays)
		if retainUntil.Before(time.Now()) {
			retainUntil = time.Now().AddDate(0, 0, retainDays)
		}

		prefix := strings.TrimSuffix(obj.Name, ".mp4")
		snapID := st.snapsBy[prefix]
		spriteID := st.spriteBy[prefix]
		if snapID != "" {
			rec.LinkedSnaps++
		}
		if spriteID != "" {
			rec.LinkedSprites++
		}

		clip := model.Clip{
			StreamID: stream.ID, StartTime: k.startTime,
			EndTime:     k.startTime.Add(time.Duration(duration) * time.Second),
			DurationSec: duration, CloudFileID: obj.FileID, CloudPath: obj.Path,
			SizeBytes: obj.Size, Status: "ready", RetainUntil: retainUntil,
			SnapURL: snapID, SpriteURL: spriteID,
			SpriteFrames: 20, SpriteCols: 5, SpriteFrameW: 160, SpriteFrameH: 90,
			SpriteInterval: float64(duration) / 20,
		}
		// 历史切片是 12 帧 4 列，新合成档案是 20 帧 5 列，按档案时长粗分
		if duration <= 300 {
			clip.SpriteFrames, clip.SpriteCols = 12, 4
			clip.SpriteInterval = float64(duration) / 12
		}
		if err := s.db.Create(&clip).Error; err != nil {
			rec.Errors++
			log.Printf("restore create clip %s failed: %v", obj.Name, err)
			continue
		}
		rec.CreatedClips++
	}
	rec.Skipped += st.skipped
	rec.Errors += st.errors
	if err := s.db.Create(rec).Error; err != nil {
		log.Printf("save restore record failed: %v", err)
	}
	return rec
}

func sortKeys(keys []clipKey) {
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0; j-- {
			if keys[j].startTime.Before(keys[j-1].startTime) {
				keys[j], keys[j-1] = keys[j-1], keys[j]
			} else {
				break
			}
		}
	}
}

// ListRecords 返回最近的恢复记录
func (s *Service) ListRecords(limit int) ([]model.RestoreRecord, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var records []model.RestoreRecord
	err := s.db.Order("created_at desc").Limit(limit).Find(&records).Error
	return records, err
}

// Preview 统计云盘中可恢复的切片数量（不写库）
func (s *Service) Preview(ctx context.Context) (map[string]interface{}, error) {
	if s.cur() == nil {
		return nil, fmt.Errorf("存储适配器未配置")
	}
	state := &scanState{clips: make(map[clipKey]*storage.ObjectInfo), snapsBy: make(map[string]string), spriteBy: make(map[string]string)}
	// 根目录由适配器解析（阿里云盘 root / 联通云盘空间根 / 上传目录），
	// 不再写死 WOPAN_ROOT_DIR_ID，否则阿里云盘会拿 "0" 去列目录直接 404。
	if err := s.walk(ctx, "", "", 0, state); err != nil {
		return nil, err
	}
	return map[string]interface{}{
		"dirs": state.dirs, "files": state.files, "clips": len(state.clips),
		"snaps": state.snaps, "sprites": state.sprites, "skipped": state.skipped, "errors": state.errors,
	}, nil
}

// ParseClipFileName 供测试/工具使用：解析切片文件名
func ParseClipFileName(name string) (streamID string, startTime time.Time, ok bool) {
	m := clipFileRe.FindStringSubmatch(name)
	if m == nil {
		return "", time.Time{}, false
	}
	t, err := time.ParseInLocation("20060102_150405", m[2]+"_"+m[3], time.Local)
	if err != nil {
		return "", time.Time{}, false
	}
	return m[1], t, true
}
