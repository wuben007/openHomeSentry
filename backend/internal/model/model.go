package model

import (
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type Base struct {
	ID        uuid.UUID      `gorm:"type:uuid;primaryKey" json:"id"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

func (b *Base) BeforeCreate(tx *gorm.DB) error {
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	return nil
}

// User 用户
type User struct {
	Base
	Username string `gorm:"size:64;uniqueIndex;not null" json:"username"`
	Password string `gorm:"size:255;not null" json:"-"`
	RealName string `gorm:"size:64" json:"real_name"`
	Role     string `gorm:"size:32;not null;default:viewer" json:"role"` // admin | operator | viewer
	Status   int    `gorm:"default:1" json:"status"`
	// 邮件通知配置（按用户）
	MailEnabled     bool   `gorm:"default:false" json:"mail_enabled"`
	SMTPHost        string `gorm:"size:128" json:"smtp_host"`
	SMTPPort        int    `gorm:"default:465" json:"smtp_port"`
	SMTPUser        string `gorm:"size:128" json:"smtp_user"`
	SMTPPassword    string `gorm:"size:255" json:"-"` // 密码不对外暴露
	SMTPFrom        string `gorm:"size:128" json:"smtp_from"`
	MailUseTLS      bool   `gorm:"default:true" json:"mail_use_tls"`     // true=SMTPS(465), false=STARTTLS(587)/明文
	MailRecipients  string `gorm:"type:jsonb" json:"mail_recipients"`    // JSON 数组 ["a@x.com"]
	MailEventTypes  string `gorm:"type:jsonb" json:"mail_event_types"`   // JSON 数组 ["person","face_known",...]
	MailThrottleSec int    `gorm:"default:300" json:"mail_throttle_sec"` // 同一流同一类型最小间隔（秒）
}

// MaskedSMTPPassword 返回脱敏后的 SMTP 密码，供界面回显
func (u *User) MaskedSMTPPassword() string {
	if u.SMTPPassword == "" {
		return ""
	}
	return "********"
}

// Stream 视频流配置（每条流独立存储策略）
type Stream struct {
	Base
	Zone      string `gorm:"size:16;default:''" json:"-"` // 兼容历史数据，不再区分内外网
	Name      string `gorm:"size:128;not null" json:"name"`
	App       string `gorm:"size:64;not null;default:live" json:"app"`
	StreamID  string `gorm:"size:128;not null;index" json:"stream_id"`
	OriginURL string `gorm:"size:512" json:"origin_url"`            // 拉流代理源（可选）
	Status    string `gorm:"size:16;default:offline" json:"status"` // online | offline
	// 录制与存储策略
	RecordEnabled      bool   `gorm:"default:false" json:"record_enabled"`
	RetentionDays      int    `gorm:"default:30" json:"retention_days"`
	RecordSchedule     string `gorm:"size:256;default:00:00-24:00" json:"record_schedule"`
	ClipDurationSec    int    `gorm:"default:120" json:"clip_duration_sec"`
	AlertRetentionDays int    `gorm:"default:90" json:"alert_retention_days"`
	StoragePriority    int    `gorm:"default:0" json:"storage_priority"`
	// 分析策略
	AnalysisEnabled bool `gorm:"default:false" json:"analysis_enabled"`
	MotionEnabled   bool `gorm:"default:true" json:"motion_enabled"`
	ObjectEnabled   bool `gorm:"default:true" json:"object_enabled"`
	FaceEnabled     bool `gorm:"default:false" json:"face_enabled"` // 人脸识别（家人/陌生人）
}

// FacePerson 家人档案（人脸识别库，按用户隔离）
type FacePerson struct {
	Base
	UserID      uuid.UUID `gorm:"type:uuid;not null;index" json:"user_id"`
	Name        string    `gorm:"size:64;not null" json:"name"`
	Description string    `gorm:"size:256" json:"description"`
	PhotoFileID string    `gorm:"size:256" json:"photo_file_id"` // 注册照片云盘 fileId
	PhotoURL    string    `gorm:"size:512" json:"photo_url"`
	Embedding   string    `gorm:"type:jsonb" json:"-"` // 人脸特征向量 JSON（不对外暴露）
	Enabled     bool      `gorm:"default:true" json:"enabled"`
}

// DetectionRule 区域规则
type DetectionRule struct {
	Base
	StreamID uuid.UUID `gorm:"type:uuid;not null;index" json:"stream_id"`
	Name     string    `gorm:"size:128;not null" json:"name"`
	Type     string    `gorm:"size:32;not null" json:"type"`      // region | line
	Points   string    `gorm:"type:jsonb;not null" json:"points"` // JSON array of {x,y} normalized 0-1
	Classes  string    `gorm:"size:256;default:person,car" json:"classes"`
	MinScore float64   `gorm:"default:0.5" json:"min_score"`
	Schedule string    `gorm:"size:256;default:00:00-24:00" json:"schedule"`
	Enabled  bool      `gorm:"default:true" json:"enabled"`
}

// Clip 录像切片索引（权威存储指向云盘）
type Clip struct {
	Base
	StreamID    uuid.UUID `gorm:"type:uuid;not null;index" json:"stream_id"`
	Zone        string    `gorm:"size:16;default:''" json:"-"` // 兼容历史数据
	StartTime   time.Time `gorm:"not null;index" json:"start_time"`
	EndTime     time.Time `gorm:"not null" json:"end_time"`
	DurationSec int       `json:"duration_sec"`
	CloudFileID string    `gorm:"size:256" json:"cloud_file_id"`
	CloudPath   string    `gorm:"size:512" json:"cloud_path"`
	LocalPath   string    `gorm:"size:512" json:"-"`
	SizeBytes   int64     `json:"size_bytes"`
	Status      string    `gorm:"size:16;default:uploading" json:"status"` // uploading | ready | expired | deleted
	IsAlert     bool      `gorm:"default:false;index" json:"is_alert"`
	// SegmentCount 该档案由多少个本地切片合成（切片仅作录制缓冲，云盘只存合成后的整段）
	SegmentCount int       `gorm:"default:1" json:"segment_count"`
	Title        string    `gorm:"size:256" json:"title"` // 档案标题（如「前门 2026-12-14 16:00」）
	RetainUntil  time.Time `gorm:"index" json:"retain_until"`
	SnapURL     string    `gorm:"size:512" json:"snap_url"` // 单帧缩略图云盘路径
	// 逐帧缩略图（雪碧图）：把切片均分为 N 帧拼成网格，供时间条拖动时预览
	SpriteURL      string  `gorm:"size:512" json:"sprite_url"`      // 雪碧图云盘 fileId
	SpriteFrames   int     `gorm:"default:0" json:"sprite_frames"`  // 帧数
	SpriteCols     int     `gorm:"default:0" json:"sprite_cols"`    // 列数
	SpriteFrameW   int     `gorm:"default:0" json:"sprite_frame_w"` // 单帧宽度(px)
	SpriteFrameH   int     `gorm:"default:0" json:"sprite_frame_h"` // 单帧高度(px)
	SpriteInterval float64 `json:"sprite_interval"`                 // 每帧间隔(秒)
}

// AIEvent AI 分析事件
type AIEvent struct {
	Base
	StreamID    uuid.UUID `gorm:"type:uuid;not null;index" json:"stream_id"`
	ClipID      uuid.UUID `gorm:"type:uuid;index" json:"clip_id"`
	ClipOffset  float64   `json:"clip_offset"`                        // 事件在切片内的秒数
	Type        string    `gorm:"size:32;not null;index" json:"type"` // motion | person | vehicle | region | line | face_known | face_unknown | continuous
	Label       string    `gorm:"size:128" json:"label"`
	Confidence  float64   `json:"confidence"`
	BBox        string    `gorm:"size:256" json:"bbox"` // JSON {x,y,w,h}
	SnapshotURL string    `gorm:"size:512" json:"snapshot_url"`
	EventTime   time.Time `gorm:"not null;index" json:"event_time"`
}

// Alert 告警
type Alert struct {
	Base
	StreamID    uuid.UUID  `gorm:"type:uuid;not null;index" json:"stream_id"`
	EventID     uuid.UUID  `gorm:"type:uuid;index" json:"event_id"`
	Title       string     `gorm:"size:256;not null" json:"title"`
	Level       string     `gorm:"size:16;default:info" json:"level"`     // info | warning | critical
	Status      string     `gorm:"size:16;default:pending" json:"status"` // pending | confirmed | resolved | ignored
	Content     string     `gorm:"type:text" json:"content"`
	SnapshotURL string     `gorm:"size:512" json:"snapshot_url"`
	ClipID      uuid.UUID  `gorm:"type:uuid" json:"clip_id"`
	ClipOffset  float64    `json:"clip_offset"`
	EventTime   time.Time  `gorm:"index" json:"event_time"`
	HandledBy   string     `gorm:"size:64" json:"handled_by"`
	HandledAt   *time.Time `json:"handled_at"`
	Zone        string     `gorm:"size:16;default:''" json:"-"` // 兼容历史数据
}

// RestoreRecord 云盘历史数据恢复记录
type RestoreRecord struct {
	Base
	ScannedDirs    int       `json:"scanned_dirs"`
	ScannedFiles   int       `json:"scanned_files"`
	CreatedClips   int       `json:"created_clips"`
	CreatedStreams int       `json:"created_streams"`
	LinkedSnaps    int       `json:"linked_snaps"`
	LinkedSprites  int       `json:"linked_sprites"`
	Skipped        int       `json:"skipped"`
	Errors         int       `json:"errors"`
	Mode           string    `gorm:"size:16" json:"mode"` // full | stream | date
	Detail         string    `gorm:"type:text" json:"detail"`
	FinishedAt     time.Time `json:"finished_at"`
}

// StorageCredential 云盘存储凭据（后台扫码登录写入）
// Provider: aliyun | wopan；同一 provider 只保留一条（唯一索引 provider）
type StorageCredential struct {
	Base
	Provider     string    `gorm:"size:16;not null;uniqueIndex" json:"provider"` // aliyun | wopan
	DisplayName  string    `gorm:"size:128" json:"display_name"`                 // 账号昵称
	AccessToken  string    `gorm:"size:2048;not null" json:"-"`                  // access_token（不对外暴露）
	RefreshToken string    `gorm:"size:2048" json:"-"`                           // refresh_token（不对外暴露）
	DriveID      string    `gorm:"size:128" json:"drive_id"`                     // 阿里云盘 driveId
	RootDirID    string    `gorm:"size:128" json:"root_dir_id"`                  // 根目录 fileId
	UploadDir    string    `gorm:"size:512;default:''" json:"upload_dir"`        // 上传目录（相对根，如 HomeSentry）
	Extra        string    `gorm:"type:jsonb" json:"-"`                          // 扩展信息 JSON
	Active       bool      `gorm:"default:false;index" json:"active"`            // 当前激活的后端
	TokenExpires time.Time `json:"token_expires"`                                // access_token 过期时间
	LastSyncAt   time.Time `json:"last_sync_at"`                                 // 最近刷新时间
	Status       string    `gorm:"size:16;default:ok" json:"status"`             // ok | expired | error
	StatusMsg    string    `gorm:"size:512" json:"status_msg"`
}

// BeforeSave 保证 jsonb 列不会写入空字符串。
// Extra 的零值是 ""，直接落库会被 PostgreSQL 判为非法 JSON（22P02:
// invalid input syntax for type json），扫码登录保存凭据时就会失败。
func (c *StorageCredential) BeforeSave(tx *gorm.DB) error {
	if strings.TrimSpace(c.Extra) == "" {
		c.Extra = "{}"
	}
	return nil
}

// MaskedAccessToken 返回脱敏令牌，供界面回显
func (c *StorageCredential) MaskedAccessToken() string {
	if c.AccessToken == "" {
		return ""
	}
	if len(c.AccessToken) <= 8 {
		return "****"
	}
	return c.AccessToken[:4] + "****" + c.AccessToken[len(c.AccessToken)-4:]
}

// OperationLog 操作日志
type OperationLog struct {
	Base
	Username string `gorm:"size:64;index" json:"username"`
	Action   string `gorm:"size:128;not null" json:"action"`
	Target   string `gorm:"size:256" json:"target"`
	IP       string `gorm:"size:64" json:"ip"`
	Detail   string `gorm:"type:text" json:"detail"`
}

// StorageUsage 存储用量（按流按天聚合，定时任务维护）
type StorageUsage struct {
	ID        uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	StreamID  uuid.UUID `gorm:"type:uuid;not null;index:idx_stream_day" json:"stream_id"`
	Date      time.Time `gorm:"type:date;not null;index:idx_stream_day" json:"date"`
	Bytes     int64     `json:"bytes"`
	ClipCount int       `json:"clip_count"`
}
