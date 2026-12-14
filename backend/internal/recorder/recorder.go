package recorder

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"vms/internal/config"
	"vms/internal/model"
	"vms/internal/storage"
	"vms/internal/zlm"
)

// Recorder 录像切片归档服务
// 流程：ZLM HTTP-FLV -> ffmpeg 按 clip_duration_sec 切片 -> 本地缓存 -> 上传云盘 -> 建立索引 -> 事件关联
type Recorder struct {
	cfg     *config.Config
	db      *gorm.DB
	adapter storage.Adapter
	// adapterFn 动态获取当前存储适配器。扫码登录云盘成功后 factory 会重建，
	// 录像器无需重启即可拿到新适配器开始录制。
	adapterFn func() storage.Adapter
	cache     *storage.LocalCache
	zlm       *zlm.Client

	mu    sync.Mutex
	procs map[uuid.UUID]*exec.Cmd
	// 文件稳定性检测：path -> {size, seenAt}
	stable map[string]fileState
	stop   chan struct{}
}

type fileState struct {
	size   int64
	seenAt time.Time
}

func New(cfg *config.Config, db *gorm.DB, adapter storage.Adapter, cache *storage.LocalCache, z *zlm.Client) *Recorder {
	return &Recorder{
		cfg: cfg, db: db, adapter: adapter, cache: cache, zlm: z,
		procs: make(map[uuid.UUID]*exec.Cmd), stable: make(map[string]fileState),
		stop: make(chan struct{}),
	}
}

// SetAdapterProvider 注入动态适配器提供者（通常指向 storage.Factory.Current）
func (r *Recorder) SetAdapterProvider(fn func() storage.Adapter) {
	r.adapterFn = fn
}

// currentAdapter 返回当前可用的存储适配器；未配置云盘时为 nil
func (r *Recorder) currentAdapter() storage.Adapter {
	if r.adapterFn != nil {
		if a := r.adapterFn(); a != nil {
			return a
		}
	}
	return r.adapter
}

// Start 启动录制同步与切片处理循环
func (r *Recorder) Start() {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		log.Printf("recorder disabled: ffmpeg not found in PATH")
		return
	}
	if r.currentAdapter() == nil {
		// 不再直接退出：云盘凭据可能在运行期才扫码登录，循环里会实时取适配器。
		log.Printf("recorder waiting: storage adapter not configured yet, will start after cloud login")
	}
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-ticker.C:
				r.syncRecordings()
			}
		}
	}()
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-ticker.C:
				r.processSegments(context.Background())
			}
		}
	}()
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.stop:
				return
			case <-ticker.C:
				r.associateEvents(context.Background())
				r.aggregateUsage(context.Background())
			}
		}
	}()
	log.Println("recorder started")
}

func (r *Recorder) Stop() {
	close(r.stop)
	r.mu.Lock()
	for _, cmd := range r.procs {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
	r.mu.Unlock()
}

// syncRecordings 根据流的录制策略和时段启停 ffmpeg
func (r *Recorder) syncRecordings() {
	var streams []model.Stream
	if err := r.db.Where("status = ? AND record_enabled = ?", "online", true).Find(&streams).Error; err != nil {
		return
	}
	// 没有云盘后端时不要起 ffmpeg：切片只会在本地堆积、无法归档。
	if r.currentAdapter() == nil {
		streams = nil
	}

	want := make(map[uuid.UUID]bool)
	for _, s := range streams {
		if !inSchedule(time.Now(), s.RecordSchedule) {
			continue
		}
		want[s.ID] = true
		r.mu.Lock()
		_, running := r.procs[s.ID]
		r.mu.Unlock()
		if !running {
			r.startRecording(s)
		}
	}

	// 停止不再需要的录制
	r.mu.Lock()
	for id, cmd := range r.procs {
		if !want[id] {
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			delete(r.procs, id)
		}
	}
	r.mu.Unlock()
}

// startRecording 启动 ffmpeg 切片录制
func (r *Recorder) startRecording(s model.Stream) {
	clipSec := s.ClipDurationSec
	if clipSec <= 0 {
		clipSec = r.cfg.Storage.ClipDurationSec
	}
	if clipSec <= 0 {
		clipSec = 120
	}

	dir := r.cache.EnsureDir(s.StreamID)
	// ffmpeg 跑在服务端，必须用容器内可解析的绝对地址；
	// 浏览器侧的 ZLM_PLAY_URL 可能是同源相对路径（/zlm），不能给它用。
	flvURL := r.zlm.PlayURLInternal(s.App, s.StreamID, "flv")
	// 文件名带时间戳，便于扁平云盘目录下识别归属
	pattern := filepath.Join(dir, fmt.Sprintf("%s_%%Y%%m%%d_%%H%%M%%S.mp4", s.StreamID))

	args := []string{
		"-y", "-loglevel", "error",
		"-i", flvURL,
		"-c", "copy",
		"-f", "segment",
		"-segment_time", fmt.Sprintf("%d", clipSec),
		"-reset_timestamps", "1",
		"-strftime", "1",
		pattern,
	}
	cmd := exec.Command("ffmpeg", args...)
	// 不让 ffmpeg 继承 stdout，避免 daemon 卡住
	cmd.Stdout = nil
	cmd.Stderr = nil

	r.mu.Lock()
	r.procs[s.ID] = cmd
	r.mu.Unlock()

	if err := cmd.Start(); err != nil {
		log.Printf("start recording %s failed: %v", s.StreamID, err)
		r.mu.Lock()
		delete(r.procs, s.ID)
		r.mu.Unlock()
		return
	}
	log.Printf("recording started: %s/%s (clip=%ds)", s.App, s.StreamID, clipSec)

	go func() {
		_ = cmd.Wait()
		r.mu.Lock()
		delete(r.procs, s.ID)
		r.mu.Unlock()
		log.Printf("recording stopped: %s", s.StreamID)
	}()
}

// processSegments 扫描本地缓存中的 mp4 切片，稳定后上传云盘并建索引
func (r *Recorder) processSegments(ctx context.Context) {
	if r.currentAdapter() == nil {
		return
	}
	root := r.cache.Root
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(path))
		if ext != ".mp4" {
			return nil
		}

		// 文件稳定性：连续两轮大小不变才处理
		st, ok := r.stable[path]
		if !ok || st.size != info.Size() {
			r.stable[path] = fileState{size: info.Size(), seenAt: time.Now()}
			return nil
		}
		if time.Since(st.seenAt) < 8*time.Second {
			return nil
		}

		// 已索引的切片跳过
		var count int64
		r.db.Model(&model.Clip{}).Where("local_path = ?", path).Count(&count)
		if count > 0 {
			return nil
		}

		if err := r.indexSegment(ctx, path, info); err != nil {
			log.Printf("index segment %s failed: %v", path, err)
		}
		delete(r.stable, path)
		return nil
	})
}

// indexSegment 上传单个切片并创建索引
func (r *Recorder) indexSegment(ctx context.Context, path string, info os.FileInfo) error {
	// 从文件名解析流 ID 与时间：{streamID}_YYYYMMDD_HHMMSS.mp4
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	parts := strings.Split(name, "_")
	if len(parts) < 3 {
		return fmt.Errorf("unexpected segment name: %s", name)
	}
	streamKey := strings.Join(parts[:len(parts)-2], "_")
	timeStr := strings.Join(parts[len(parts)-2:], "_")
	startTime, err := time.ParseInLocation("20060102_150405", timeStr, time.Local)
	if err != nil {
		return fmt.Errorf("parse segment time: %w", err)
	}

	var stream model.Stream
	if err := r.db.Where("stream_id = ?", streamKey).First(&stream).Error; err != nil {
		return fmt.Errorf("stream not found: %s", streamKey)
	}

	remoteDir := fmt.Sprintf("%s/%s", stream.StreamID, startTime.Format("20060102"))
	ad := r.currentAdapter()
	if ad == nil {
		return fmt.Errorf("storage adapter not ready")
	}
	obj, err := ad.Upload(ctx, path, remoteDir)
	if err != nil {
		return fmt.Errorf("upload segment: %w", err)
	}

	duration := stream.ClipDurationSec
	if duration <= 0 {
		duration = r.cfg.Storage.ClipDurationSec
	}
	endTime := startTime.Add(time.Duration(duration) * time.Second)

	// 生成并上传缩略帧 + 逐帧雪碧图
	snapURL := r.makeSnapshot(ctx, path, stream, startTime)
	sprite := r.makeSprite(ctx, path, stream, startTime, duration)

	retain := int64(stream.RetentionDays)
	if retain <= 0 {
		retain = 30
	}

	clip := model.Clip{
		StreamID: stream.ID, StartTime: startTime, EndTime: endTime,
		DurationSec: duration, CloudFileID: obj.FileID, CloudPath: obj.Path,
		LocalPath: path, SizeBytes: info.Size(), Status: "ready",
		RetainUntil: time.Now().AddDate(0, 0, int(retain)), SnapURL: snapURL,
		SpriteURL: sprite.FileID, SpriteFrames: sprite.Frames, SpriteCols: sprite.Cols,
		SpriteFrameW: sprite.FrameW, SpriteFrameH: sprite.FrameH, SpriteInterval: sprite.Interval,
	}
	if err := r.db.Create(&clip).Error; err != nil {
		return err
	}
	log.Printf("clip indexed: %s %s -> %s", stream.Name, startTime.Format("15:04:05"), obj.FileID)
	return nil
}

// makeSnapshot 从切片第一秒抽帧并上传云盘
func (r *Recorder) makeSnapshot(ctx context.Context, clipPath string, stream model.Stream, at time.Time) string {
	dir := r.cache.EnsureDir(stream.StreamID)
	snapPath := filepath.Join(dir, strings.TrimSuffix(filepath.Base(clipPath), ".mp4")+"_snap.jpg")
	cmd := exec.Command("ffmpeg", "-y", "-loglevel", "error", "-ss", "1", "-i", clipPath, "-frames:v", "1", snapPath)
	if err := cmd.Run(); err != nil {
		return ""
	}
	ad := r.currentAdapter()
	if ad == nil {
		return ""
	}
	obj, err := ad.Upload(ctx, snapPath, fmt.Sprintf("%s/%s/snap", stream.StreamID, at.Format("20060102")))
	if err != nil {
		return ""
	}
	return obj.FileID
}

// spriteInfo 雪碧图参数（前端据此计算 background-position）
type spriteInfo struct {
	FileID   string
	Frames   int     // 实际帧数
	Cols     int     // 列数
	FrameW   int     // 单帧宽 px
	FrameH   int     // 单帧高 px
	Interval float64 // 每帧间隔秒
}

// makeSprite 生成逐帧雪碧图：把切片均分为 12 帧，缩放到 160x90，拼成 4x3 网格。
// 前端根据 hover 时间点 t：frameIndex = floor(t / interval)，col = idx % 4，row = idx / 4，
// 用 background-position: -(col*160)px -(row*90)px 裁出对应帧。
func (r *Recorder) makeSprite(ctx context.Context, clipPath string, stream model.Stream, at time.Time, duration int) spriteInfo {
	const cols, rows, frameW, frameH = 4, 3, 160, 90
	frames := cols * rows // 12
	info := spriteInfo{Cols: cols, FrameW: frameW, FrameH: frameH, Frames: frames}
	if duration <= 0 {
		duration = 120
	}
	info.Interval = float64(duration) / float64(frames)

	dir := r.cache.EnsureDir(stream.StreamID)
	spritePath := filepath.Join(dir, strings.TrimSuffix(filepath.Base(clipPath), ".mp4")+"_sprite.jpg")
	// fps=1/interval 按间隔抽帧；scale 保持比例缩放到框内；tile 拼网格
	vf := fmt.Sprintf("fps=1/%.4f,scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2,tile=%dx%d",
		info.Interval, frameW, frameH, frameW, frameH, cols, rows)
	cmd := exec.Command("ffmpeg", "-y", "-loglevel", "error", "-i", clipPath,
		"-vf", vf, "-frames:v", "1", "-q:v", "5", spritePath)
	if err := cmd.Run(); err != nil {
		log.Printf("make sprite failed for %s: %v", clipPath, err)
		return info
	}
	ad := r.currentAdapter()
	if ad == nil {
		return info
	}
	obj, err := ad.Upload(ctx, spritePath, fmt.Sprintf("%s/%s/sprite", stream.StreamID, at.Format("20060102")))
	if err != nil {
		log.Printf("upload sprite failed: %v", err)
		return info
	}
	info.FileID = obj.FileID
	return info
}

// associateEvents 将未关联的 AI 事件按时间落到对应切片
func (r *Recorder) associateEvents(ctx context.Context) {
	var events []model.AIEvent
	if err := r.db.Where("clip_id = ? OR clip_id = ?", uuid.Nil, "00000000-0000-0000-0000-000000000000").Limit(500).Find(&events).Error; err != nil {
		return
	}
	for _, ev := range events {
		var clip model.Clip
		err := r.db.Where("stream_id = ? AND start_time <= ? AND end_time >= ? AND status = ?", ev.StreamID, ev.EventTime, ev.EventTime, "ready").
			Order("start_time asc").First(&clip).Error
		if err != nil {
			continue
		}
		offset := ev.EventTime.Sub(clip.StartTime).Seconds()
		r.db.Model(&model.AIEvent{}).Where("id = ?", ev.ID).Updates(map[string]interface{}{
			"clip_id": clip.ID, "clip_offset": offset,
		})
		r.db.Model(&model.Alert{}).Where("event_id = ?", ev.ID).Updates(map[string]interface{}{
			"clip_id": clip.ID, "clip_offset": offset,
		})
		// 告警切片标记并延长保留期（独立策略，不受普通录像天数限制）
		var stream model.Stream
		if r.db.Where("id = ?", ev.StreamID).First(&stream).Error == nil {
			alertRetain := int64(stream.AlertRetentionDays)
			if alertRetain <= 0 {
				alertRetain = 90
			}
			r.db.Model(&clip).Updates(map[string]interface{}{
				"is_alert":     true,
				"retain_until": time.Now().AddDate(0, 0, int(alertRetain)),
			})
		}
	}
}

// aggregateUsage 按流按天聚合存储用量
func (r *Recorder) aggregateUsage(ctx context.Context) {
	day := time.Now().Truncate(24 * time.Hour)
	var rows []struct {
		StreamID uuid.UUID
		Bytes    int64
		Cnt      int64
	}
	r.db.Model(&model.Clip{}).
		Select("stream_id, sum(size_bytes) as bytes, count(*) as cnt").
		Where("status = ? AND created_at >= ?", "ready", day).
		Group("stream_id").Scan(&rows)
	for _, row := range rows {
		var u model.StorageUsage
		err := r.db.Where("stream_id = ? AND date = ?", row.StreamID, day).First(&u).Error
		if err != nil {
			u = model.StorageUsage{StreamID: row.StreamID, Date: day, Bytes: row.Bytes, ClipCount: int(row.Cnt)}
			r.db.Create(&u)
		} else {
			r.db.Model(&u).Updates(map[string]interface{}{"bytes": row.Bytes, "clip_count": row.Cnt})
		}
	}
}

// inSchedule 解析 "00:00-24:00" 或 "08:00-18:00,20:00-22:00"
func inSchedule(now time.Time, schedule string) bool {
	if schedule == "" {
		return true
	}
	minute := now.Hour()*60 + now.Minute()
	for _, seg := range strings.Split(schedule, ",") {
		seg = strings.TrimSpace(seg)
		parts := strings.Split(seg, "-")
		if len(parts) != 2 {
			continue
		}
		start, err1 := parseHM(parts[0])
		end, err2 := parseHM(parts[1])
		if err1 != nil || err2 != nil {
			continue
		}
		if end == 0 {
			end = 1440
		}
		if minute >= start && minute < end {
			return true
		}
	}
	return false
}

func parseHM(s string) (int, error) {
	var h, m int
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil {
		return 0, err
	}
	return h*60 + m, nil
}

// SortObjectInfos 按时间排序云盘对象（供回源检索使用）
func SortObjectInfos(items []storage.ObjectInfo) {
	sort.Slice(items, func(i, j int) bool { return items[i].ModTime.Before(items[j].ModTime) })
}
