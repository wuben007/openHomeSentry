package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type Config struct {
	Server  ServerConfig
	DB      DBConfig
	Redis   RedisConfig
	ZLM     ZLMConfig
	Storage StorageConfig
	WoPan   WoPanConfig
	Aliyun  AliyunConfig
	AI      AIConfig
	Restore RestoreConfig
}

// RestoreConfig 从联通云盘历史目录恢复索引的配置
type RestoreConfig struct {
	OnStart bool // 启动时自动扫描云盘恢复历史数据
}

type ServerConfig struct {
	Addr        string
	JWTSecret   string
	CORSOrigins []string
}

type DBConfig struct {
	Host, Port, User, Password, Name, SSLMode string
}

func (d DBConfig) DSN() string {
	return fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s TimeZone=Asia/Shanghai",
		d.Host, d.Port, d.User, d.Password, d.Name, d.SSLMode)
}

type RedisConfig struct {
	Addr, Password string
	DB             int
}

type ZLMConfig struct {
	APIURL      string
	PlayURL     string // 浏览器可达的对外播放基址（容器部署时与 APIURL 不同）
	Secret      string
	HookToken   string
	WebhookPort string
}

type StorageConfig struct {
	Driver          string // "aliyun" | "wopan" | "local"
	LocalCache      string
	CacheMaxGB      int
	ClipDurationSec int
	// ArchiveSegments 合成一个云盘档案需要多少个切片（默认 5：120s × 5 = 10 分钟一段）
	ArchiveSegments int
	// BurnTimestamp 是否在录像画面左上角烧录时间戳（重新编码，CPU 占用略增）
	BurnTimestamp bool
	// EncodePreset x264 预设：ultrafast 最省 CPU，veryfast 体积更小
	EncodePreset string
	// RecordFPS 恒定帧率（源流是 ~5-8fps 的 VFR，强制 CFR 可避免时间戳跳变
	// 导致的解码错乱；0 表示保持 passthrough）
	RecordFPS int
	// ArchiveMinSec 合成档案的最短时长（秒），不足时按「流已停止」逻辑尽快归档
	ArchiveMinSec int
}

type WoPanConfig struct {
	AccessToken  string
	RefreshToken string
	FamilyID     string
	RootDirID    string
	UploadDir    string
}

type AliyunConfig struct {
	AccessToken  string
	RefreshToken string
	DriveID      string
	RootDirID    string
	UploadDir    string
}

type AIConfig struct {
	WorkerURL string
	Enabled   bool
}

func Load() (*Config, error) {
	_ = godotenv.Load()
	c := &Config{
		Server: ServerConfig{
			Addr:        env("SERVER_ADDR", ":8080"),
			JWTSecret:   env("JWT_SECRET", "change-me"),
			CORSOrigins: strings.Split(env("CORS_ORIGINS", "http://localhost:5173"), ","),
		},
		DB: DBConfig{
			Host: env("DB_HOST", "localhost"), Port: env("DB_PORT", "5432"),
			User: env("DB_USER", "vms"), Password: env("DB_PASSWORD", "vms123"),
			Name: env("DB_NAME", "vms"), SSLMode: env("DB_SSLMODE", "disable"),
		},
		Redis: RedisConfig{
			Addr: env("REDIS_ADDR", "localhost:6379"), Password: env("REDIS_PASSWORD", ""),
			DB: envInt("REDIS_DB", 0),
		},
		ZLM: ZLMConfig{
			APIURL:    env("ZLM_API_URL", "http://127.0.0.1:80"),
			PlayURL:   env("ZLM_PLAY_URL", ""), // 留空则回退到 APIURL
			Secret:    env("ZLM_SECRET", ""),
			HookToken: env("ZLM_HOOK_TOKEN", ""), WebhookPort: env("ZLM_WEBHOOK_PORT", "8081"),
		},
		Storage: StorageConfig{
			Driver: env("STORAGE_DRIVER", "wopan"), LocalCache: env("STORAGE_LOCAL_CACHE", "./data/cache"),
			CacheMaxGB: envInt("STORAGE_CACHE_MAX_GB", 20), ClipDurationSec: envInt("CLIP_DURATION_SECONDS", 120),
			ArchiveSegments: envInt("RECORD_ARCHIVE_SEGMENTS", 5),
			BurnTimestamp:   envBool("RECORD_BURN_TIMESTAMP", true),
			EncodePreset:    env("RECORD_ENCODE_PRESET", "veryfast"),
			RecordFPS:       envInt("RECORD_FPS", 8),
			ArchiveMinSec:   envInt("RECORD_ARCHIVE_MIN_SECONDS", 600),
		},
		WoPan: WoPanConfig{
			AccessToken: env("WOPAN_ACCESS_TOKEN", ""), RefreshToken: env("WOPAN_REFRESH_TOKEN", ""),
			FamilyID: env("WOPAN_FAMILY_ID", ""), RootDirID: env("WOPAN_ROOT_DIR_ID", "0"),
			UploadDir: env("WOPAN_UPLOAD_DIR", "HomeSentry"),
		},
		Aliyun: AliyunConfig{
			AccessToken: env("ALIYUN_ACCESS_TOKEN", ""), RefreshToken: env("ALIYUN_REFRESH_TOKEN", ""),
			DriveID: env("ALIYUN_DRIVE_ID", ""), RootDirID: env("ALIYUN_ROOT_DIR_ID", "root"),
			UploadDir: env("ALIYUN_UPLOAD_DIR", "HomeSentry"),
		},
		AI: AIConfig{
			WorkerURL: env("AI_WORKER_URL", "http://127.0.0.1:8000"), Enabled: envBool("AI_ENABLED", true),
		},
		Restore: RestoreConfig{
			OnStart: envBool("RESTORE_ON_START", true),
		},
	}
	return c, nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}
func envBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}
