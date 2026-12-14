package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"vms/internal/config"
	"vms/internal/hub"
	"vms/internal/model"
	"vms/internal/notify"
	"vms/internal/storage"
	"vms/internal/store"
)

type Service struct {
	cfg      *config.Config
	db       *gorm.DB
	store    *store.Store
	adapter  storage.Adapter
	adapterFn func() storage.Adapter // 动态取当前云盘适配器（扫码登录后生效）
	cache    *storage.LocalCache
	hub      *hub.Hub
	notifier *notify.Notifier
	rangeOK  bool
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

func New(cfg *config.Config, s *store.Store, adapter storage.Adapter, cache *storage.LocalCache, h *hub.Hub) *Service {
	svc := &Service{cfg: cfg, db: s.DB, store: s, adapter: adapter, cache: cache, hub: h,
		notifier: notify.New(s.DB, s.Redis)}
	svc.rangeOK = detectRangeSupport()
	return svc
}

// detectRangeSupport 从环境变量读取探测结果（cmd/probe 写入）
func detectRangeSupport() bool {
	return os.Getenv("WOPAN_RANGE_SUPPORTED") == "true"
}

func (s *Service) PlaybackMode() string {
	if s.rangeOK {
		return "direct"
	}
	return "prefetch"
}

// ClipCalendar 按日期返回录像覆盖与事件密度
func (s *Service) ClipCalendar(ctx context.Context, streamID string, days int) ([]map[string]interface{}, error) {
	if days <= 0 || days > 365 {
		days = 30
	}
	start := time.Now().AddDate(0, 0, -days).Truncate(24 * time.Hour)
	query := s.db.Model(&model.Clip{}).Select(`date(start_time) AS date, count(*) AS clips, sum(size_bytes) AS bytes`).Where("start_time >= ? AND status = 'ready'", start).Group("date(start_time)").Order("date desc")
	if streamID != "" {
		query = query.Where("stream_id = ?", streamID)
	}
	var rows []struct {
		Date  string
		Clips int64
		Bytes int64
	}
	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]map[string]interface{}, 0, len(rows))
	for _, r := range rows {
		var events int64
		eq := s.db.Model(&model.AIEvent{}).Where("event_time >= ? AND event_time < ?", parseDate(r.Date), parseDate(r.Date).AddDate(0, 0, 1))
		if streamID != "" {
			eq = eq.Where("stream_id = ?", streamID)
		}
		eq.Count(&events)
		out = append(out, map[string]interface{}{"date": r.Date, "clips": r.Clips, "bytes": r.Bytes, "events": events})
	}
	return out, nil
}

// ListClips 支持按事件类型筛选
// ClipFilter 录像档案查询条件
type ClipFilter struct {
	StreamID  string
	EventType string
	Start     time.Time
	End       time.Time
	OnlyAlert bool
	Page      int
	Size      int
}

func (s *Service) ListClips(ctx context.Context, f ClipFilter) ([]model.Clip, int64, error) {
	q := s.db.Model(&model.Clip{}).Where("status = 'ready'")
	if f.StreamID != "" {
		q = q.Where("stream_id = ?", f.StreamID)
	}
	if !f.Start.IsZero() {
		q = q.Where("start_time >= ?", f.Start)
	}
	if !f.End.IsZero() {
		q = q.Where("start_time <= ?", f.End)
	}
	if f.OnlyAlert {
		q = q.Where("is_alert = ?", true)
	}
	if f.EventType != "" {
		q = q.Where("id IN (?)", s.db.Model(&model.AIEvent{}).Select("clip_id").Where("type = ?", f.EventType))
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	page, size := f.Page, f.Size
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 50
	}
	var clips []model.Clip
	if err := q.Order("start_time desc").Offset((page - 1) * size).Limit(size).Find(&clips).Error; err != nil {
		return nil, 0, err
	}
	return clips, total, nil
}

// PlayClipURL 返回可播放地址
func (s *Service) PlayClipURL(ctx context.Context, clipID string) (string, error) {
	var clip model.Clip
	if err := s.db.Where("id = ?", clipID).First(&clip).Error; err != nil {
		return "", err
	}
	// 本地缓存命中
	if clip.LocalPath != "" && storage.FileExists(clip.LocalPath) {
		return "/api/v1/clips/file/" + clip.ID.String(), nil
	}
	if s.cur() == nil {
		return "", fmt.Errorf("storage adapter not configured; set WOPAN_ACCESS_TOKEN in .env")
	}
	// 秒开模式：走后端流式代理，后端对云盘直链发 Range 请求，前端只访问本地接口
	// 这样避免跨域、token 暴露，同时保留拖动能力
	return "/api/v1/clips/stream/" + clip.ID.String(), nil
}

// ListAlerts 告警查询
func (s *Service) ListAlerts(ctx context.Context, streamID, status, level string, page, size int) ([]model.Alert, int64, error) {
	q := s.db.Model(&model.Alert{})
	if streamID != "" {
		q = q.Where("stream_id = ?", streamID)
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if level != "" {
		q = q.Where("level = ?", level)
	}
	var total int64
	q.Count(&total)
	var alerts []model.Alert
	if err := q.Order("created_at desc").Offset((page - 1) * size).Limit(size).Find(&alerts).Error; err != nil {
		return nil, 0, err
	}
	return alerts, total, nil
}

// UploadSnapshot 将 base64 帧保存为本地 jpg 并上传云盘，返回云盘 fileId
func (s *Service) UploadSnapshot(ctx context.Context, streamID uuid.UUID, frameB64 string) string {
	if frameB64 == "" || s.cur() == nil {
		return ""
	}
	data, err := base64.StdEncoding.DecodeString(frameB64)
	if err != nil || len(data) < 100 {
		return ""
	}
	dir := s.cache.EnsureDir(streamID.String())
	name := fmt.Sprintf("snap_%d.jpg", time.Now().UnixNano())
	local := filepath.Join(dir, name)
	if err := os.WriteFile(local, data, 0644); err != nil {
		return ""
	}
	remoteDir := fmt.Sprintf("%s/%s/snap", streamID.String(), time.Now().Format("20060102"))
	obj, err := s.cur().Upload(ctx, local, remoteDir)
	if err != nil {
		return ""
	}
	return obj.FileID
}

// ExtractFaceEmbedding 调用 AI Worker 从照片提取人脸特征向量
func (s *Service) ExtractFaceEmbedding(ctx context.Context, frameB64 string) ([]float64, error) {
	body, _ := json.Marshal(map[string]interface{}{"frame_b64": frameB64})
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Post(s.cfg.AI.WorkerURL+"/face/embed", "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("ai worker: %w", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("ai worker status %d: %s", resp.StatusCode, string(data))
	}
	var out struct {
		Embedding []float64 `json:"embedding"`
		HasModel  bool      `json:"has_model"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if len(out.Embedding) == 0 {
		return nil, fmt.Errorf("no face detected in photo")
	}
	return out.Embedding, nil
}

// UploadFacePhoto 将注册照片存本地并上传云盘，返回 fileId
func (s *Service) UploadFacePhoto(ctx context.Context, userID uuid.UUID, frameB64 string) string {
	if frameB64 == "" || s.cur() == nil {
		return ""
	}
	data, err := base64.StdEncoding.DecodeString(frameB64)
	if err != nil || len(data) < 100 {
		return ""
	}
	dir := s.cache.EnsureDir("faces")
	name := fmt.Sprintf("face_%s_%d.jpg", userID.String(), time.Now().UnixNano())
	local := filepath.Join(dir, name)
	if err := os.WriteFile(local, data, 0644); err != nil {
		return ""
	}
	obj, err := s.cur().Upload(ctx, local, fmt.Sprintf("faces/%s", userID.String()))
	if err != nil {
		return ""
	}
	return obj.FileID
}

// StreamResult 流式响应结果
type StreamResult struct {
	Reader     io.ReadCloser
	StatusCode int               // 200 或 206（部分内容）
	Headers    map[string]string // Content-Range / Content-Length / Accept-Ranges
}

// OpenClipStream 打开录像流（本地文件或云盘直链），透传 Range 请求
// 调用方负责关闭 Reader
func (s *Service) OpenClipStream(ctx context.Context, clipID, rangeHeader string) (*StreamResult, error) {
	var clip model.Clip
	if err := s.db.Where("id = ?", clipID).First(&clip).Error; err != nil {
		return nil, err
	}

	// 本地缓存文件：用 http.ServeContent 更合适，这里返回文件与元信息
	if clip.LocalPath != "" && storage.FileExists(clip.LocalPath) {
		f, err := os.Open(clip.LocalPath)
		if err != nil {
			return nil, err
		}
		stat, _ := f.Stat()
		h := map[string]string{
			"Accept-Ranges":  "bytes",
			"Content-Length": fmt.Sprintf("%d", stat.Size()),
			"X-Local-Path":   clip.LocalPath,
		}
		return &StreamResult{Reader: f, StatusCode: 200, Headers: h}, nil
	}

	// 云盘直链：透传 Range
	if s.cur() == nil {
		return nil, fmt.Errorf("no storage adapter")
	}
	url, err := s.cur().GetDirectURL(ctx, clip.CloudFileID)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		return nil, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	h := map[string]string{
		"Accept-Ranges":  "bytes",
		"Content-Length": fmt.Sprintf("%d", resp.ContentLength),
	}
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		h["Content-Range"] = cr
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		h["Content-Type"] = ct
	}
	return &StreamResult{Reader: resp.Body, StatusCode: resp.StatusCode, Headers: h}, nil
}

// FetchSnapshot 从云盘回源截图字节（供 HTTP 代理）
func (s *Service) FetchSnapshot(ctx context.Context, fileID string) ([]byte, error) {
	if s.cur() == nil {
		return nil, fmt.Errorf("no storage adapter")
	}
	dir := s.cache.EnsureDir("_snapshots")
	local := filepath.Join(dir, fileID+".jpg")
	if storage.FileExists(local) {
		return os.ReadFile(local)
	}
	if err := s.cur().Download(ctx, fileID, local); err != nil {
		return nil, err
	}
	return os.ReadFile(local)
}

// IngestEvent 接收 AI Worker 事件，写入事件表并按需生成告警
func (s *Service) IngestEvent(ctx context.Context, streamID uuid.UUID, eventType, label string, confidence float64, bbox string, eventTime time.Time, clipID uuid.UUID, clipOffset float64, snapshotURL string) (*model.AIEvent, error) {
	ev := model.AIEvent{
		StreamID: streamID, ClipID: clipID, ClipOffset: clipOffset, Type: eventType,
		Label: label, Confidence: confidence, BBox: bbox, EventTime: eventTime, SnapshotURL: snapshotURL,
	}
	if err := s.db.Create(&ev).Error; err != nil {
		return nil, err
	}

	// 生成告警的级别规则
	level := "info"
	switch eventType {
	case "region", "line", "face_known", "face_unknown":
		level = "warning"
	case "continuous":
		level = "critical"
	}
	if confidence >= 0.9 {
		level = "warning"
	}

	alert := model.Alert{
		StreamID: streamID, EventID: ev.ID, ClipID: clipID, ClipOffset: clipOffset,
		Title: fmt.Sprintf("%s  detected", eventType), Level: level, Status: "pending",
		Content:     fmt.Sprintf("%s confidence=%.2f", label, confidence),
		SnapshotURL: snapshotURL, EventTime: eventTime,
	}
	if err := s.db.Create(&alert).Error; err != nil {
		return &ev, err
	}

	// 广播到所有在线客户端
	_ = s.hub.Publish(ctx, hub.Event{Type: "alert", Payload: alert})

	// 邮件通知（按用户配置异步发送）
	s.notifier.Dispatch(ev, alert)
	return &ev, nil
}

func parseDate(s string) time.Time {
	t, _ := time.Parse("2006-01-02", s)
	return t
}

// LifecycleCleanup 生命周期清理（带锁，避免并发重复执行）
func (s *Service) LifecycleCleanup(ctx context.Context) error {
	ok, unlock, err := s.store.AcquireLock("lifecycle", 10*time.Minute)
	if err != nil || !ok {
		return err
	}
	defer unlock()

	var expired []model.Clip
	if err := s.db.Where("status = 'ready' AND retain_until < ?", time.Now()).Limit(500).Find(&expired).Error; err != nil {
		return err
	}
	for _, clip := range expired {
		if clip.CloudFileID != "" {
			if err := s.cur().Delete(ctx, clip.CloudFileID); err != nil {
				continue
			}
		}
		if clip.LocalPath != "" {
			_ = os.Remove(clip.LocalPath)
		}
		s.db.Model(&clip).Update("status", "deleted")
	}
	_ = s.cache.Evict()
	return nil
}
