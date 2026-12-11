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
}

func NewScheduler(cfg *config.Config, db *gorm.DB) *Scheduler {
	return &Scheduler{
		cfg: cfg, db: db, workerURL: cfg.AI.WorkerURL,
		http: &http.Client{Timeout: 15 * time.Second},
		stop: make(chan struct{}),
	}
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
		return
	}
	for _, stream := range streams {
		// 从 ZLM 截图接口取帧
		frameB64, err := s.grabFrame(stream)
		if err != nil {
			continue
		}
		var rules []map[string]interface{}
		s.db.Model(&model.DetectionRule{}).Where("stream_id = ? AND enabled = true", stream.ID).
			Select("id, name, type, points, classes, min_score").Find(&rules)

		// 人脸识别：加载启用的家人特征库
		var faces []faceRef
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
			continue
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var out analyzeResponse
		if err := json.Unmarshal(data, &out); err != nil {
			continue
		}
		for _, ev := range out.Events {
			if ev.Type == "motion" && !stream.MotionEnabled {
				continue
			}
			b, _ := json.Marshal(ev.BBox)
			_ = onEvent(ctx, stream.ID, ev.Type, ev.Label, string(b), frameB64, ev.Confidence, time.Now())
		}
	}
}

// grabFrame 从 ZLM getSnap 接口取一帧并转 base64
func (s *Scheduler) grabFrame(stream model.Stream) (string, error) {
	u := fmt.Sprintf("%s/index/api/getSnap?secret=%s&app=%s&stream=%s&timeout_sec=5",
		s.cfg.ZLM.APIURL, s.cfg.ZLM.Secret, stream.App, stream.StreamID)
	resp, err := s.http.Get(u)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if len(data) < 100 {
		return "", fmt.Errorf("empty frame")
	}
	return base64.StdEncoding.EncodeToString(data), nil
}
