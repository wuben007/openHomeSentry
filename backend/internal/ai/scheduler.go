package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"vms/internal/config"
	"vms/internal/model"
)

// Scheduler 定时从 ZLM 抽帧送 AI Worker 分析
type Scheduler struct {
	cfg       *config.Config
	db        *gorm.DB
	workerURL string
	http      *http.Client
	stop      chan struct{}

	// logLimiter 按「流:原因」限流，避免每 2 秒刷屏；同一 key 每分钟最多一条。
	logMu      sync.Mutex
	logLimiter map[string]time.Time
}

func NewScheduler(cfg *config.Config, db *gorm.DB) *Scheduler {
	return &Scheduler{
		cfg: cfg, db: db, workerURL: cfg.AI.WorkerURL,
		http:       &http.Client{Timeout: 15 * time.Second},
		stop:       make(chan struct{}),
		logLimiter: make(map[string]time.Time),
	}
}

// logLimited 限流日志：同一 key 一分钟内只输出一条。
func (s *Scheduler) logLimited(key, format string, args ...interface{}) {
	s.logMu.Lock()
	now := time.Now()
	if last, ok := s.logLimiter[key]; ok && now.Sub(last) < time.Minute {
		s.logMu.Unlock()
		return
	}
	s.logLimiter[key] = now
	s.logMu.Unlock()
	log.Printf(format, args...)
}

// Start 启动调度循环，每 2 秒扫描一次开启分析的流
// onEvent 回调额外接收当前帧 base64，供业务层上传告警截图
func (s *Scheduler) Start(onEvent func(ctx context.Context, streamID uuid.UUID, eventType, label, bbox, frameB64 string, confidence float64, eventTime time.Time) error) {
	if !s.cfg.AI.Enabled {
		return
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-ticker.C:
				s.tick(onEvent)
			}
		}
	}()
	log.Println("AI scheduler started")
}

func (s *Scheduler) Stop() { close(s.stop) }

type faceRef struct {
	Name      string    `json:"name"`
	Embedding []float64 `json:"embedding"`
}

type analyzeRequest struct {
	StreamID     string                   `json:"stream_id"`
	FrameB64     string                   `json:"frame_b64"`
	EventTime    string                   `json:"event_time"`
	Rules        []map[string]interface{} `json:"rules"`
	EnableMotion bool                     `json:"enable_motion"`
	EnableObject bool                     `json:"enable_object"`
	EnableFace   bool                     `json:"enable_face"`
	Faces        []faceRef                `json:"faces"`
}

type analyzeResponse struct {
	StreamID   string `json:"stream_id"`
	Detections []struct {
		Label string `json:"label"`
	} `json:"detections"`
	Events []struct {
		Type       string    `json:"type"`
		Label      string    `json:"label"`
		Confidence float64   `json:"confidence"`
		BBox       []float64 `json:"bbox"`
	} `json:"events"`
}

func (s *Scheduler) tick(onEvent func(context.Context, uuid.UUID, string, string, string, string, float64, time.Time) error) {
	ctx := context.Background()
	var streams []model.Stream
	if err := s.db.Where("status = 'online' AND analysis_enabled = true").Find(&streams).Error; err != nil {
		s.logLimited("query", "AI scheduler: 查询待分析流失败: %v", err)
		return
	}
	if len(streams) == 0 {
		s.logLimited("no-stream", "AI scheduler: 无 online 且开启分析的流，跳过本轮")
		return
	}
	for _, stream := range streams {
		// 从 ZLM 截图接口取帧
		frameB64, err := s.grabFrame(stream)
		if err != nil {
			s.logLimited(stream.StreamID+":grab", "AI scheduler: 抓帧失败 stream=%s: %v", stream.StreamID, err)
			continue
		}
		// 必须初始化为空切片而非 nil：nil 会被 JSON 序列化成 null，
		// AI worker 的 pydantic List 字段不接受 null，直接返回 422。
		rules := make([]map[string]interface{}, 0)
		s.db.Model(&model.DetectionRule{}).Where("stream_id = ? AND enabled = true", stream.ID).
			Select("id, name, type, points, classes, min_score").Find(&rules)

		// 人脸识别：加载启用的家人特征库（同样不能为 nil）
		faces := make([]faceRef, 0)
		if stream.FaceEnabled {
			var persons []model.FacePerson
			if err := s.db.Where("enabled = true AND embedding IS NOT NULL AND embedding <> ''").Find(&persons).Error; err == nil {
				for _, p := range persons {
					var emb []float64
					if json.Unmarshal([]byte(p.Embedding), &emb) == nil && len(emb) > 0 {
						faces = append(faces, faceRef{Name: p.Name, Embedding: emb})
					}
				}
			}
		}

		req := analyzeRequest{
			StreamID: stream.ID.String(), FrameB64: frameB64, EventTime: time.Now().Format(time.RFC3339),
			Rules: rules, EnableMotion: stream.MotionEnabled, EnableObject: stream.ObjectEnabled,
			EnableFace: stream.FaceEnabled, Faces: faces,
		}
		body, _ := json.Marshal(req)
		resp, err := s.http.Post(s.workerURL+"/analyze", "application/json", bytes.NewReader(body))
		if err != nil {
			s.logLimited(stream.StreamID+":post", "AI scheduler: 调用 AI worker 失败 stream=%s: %v", stream.StreamID, err)
			continue
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			s.logLimited(stream.StreamID+":status", "AI scheduler: AI worker 返回 %d stream=%s: %s", resp.StatusCode, stream.StreamID, string(data))
			continue
		}
		var out analyzeResponse
		if err := json.Unmarshal(data, &out); err != nil {
			s.logLimited(stream.StreamID+":parse", "AI scheduler: 解析 AI 响应失败 stream=%s: %v", stream.StreamID, err)
			continue
		}
		if len(out.Events) > 0 {
			s.logLimited(stream.StreamID+":ok", "AI scheduler: stream=%s 产出 %d 个事件 (motion=%v object=%v face=%v rules=%d)",
				stream.StreamID, len(out.Events), stream.MotionEnabled, stream.ObjectEnabled, stream.FaceEnabled, len(rules))
		}
		for _, ev := range out.Events {
			if ev.Type == "motion" && !stream.MotionEnabled {
				continue
			}
			b, _ := json.Marshal(ev.BBox)
			if err := onEvent(ctx, stream.ID, ev.Type, ev.Label, string(b), frameB64, ev.Confidence, time.Now()); err != nil {
				s.logLimited(stream.StreamID+":event", "AI scheduler: 事件入库失败 stream=%s type=%s: %v", stream.StreamID, ev.Type, err)
			}
		}
	}
}

// grabFrame 从 ZLM getSnap 接口取一帧并转 base64。
// 新版 ZLM(>=2024) 的 getSnap 只接受 url 参数（流的播放地址），不再接受 app/stream，
// 且成功时直接返回 JPEG 二进制（不是 JSON）。失败时返回 JSON {"code":...}。
func (s *Scheduler) grabFrame(stream model.Stream) (string, error) {
	// 服务端必须用容器内可解析的绝对地址（ZLM_API_URL），不能用 /zlm 相对路径。
	flvURL := fmt.Sprintf("%s/%s/%s.live.flv", strings.TrimRight(s.cfg.ZLM.APIURL, "/"), stream.App, stream.StreamID)
	q := url.Values{}
	q.Set("secret", s.cfg.ZLM.Secret)
	q.Set("url", flvURL)
	q.Set("timeout_sec", "5")
	q.Set("expire_sec", "3")
	u := s.cfg.ZLM.APIURL + "/index/api/getSnap?" + q.Encode()

	resp, err := s.http.Get(u)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(string(data))
	if strings.HasPrefix(trimmed, "{") {
		return "", fmt.Errorf("zlm getSnap error: %s", trimmed)
	}
	if len(data) < 100 {
		return "", fmt.Errorf("empty frame (%d bytes)", len(data))
	}
	return base64.StdEncoding.EncodeToString(data), nil
}
