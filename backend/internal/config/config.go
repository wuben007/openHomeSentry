package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	Instance InstanceConfig
	Server   ServerConfig
	DB       DBConfig
	Redis    RedisConfig
	ZLM      ZLMConfig
	Storage  StorageConfig
	WoPan    WoPanConfig
	AI       AIConfig
}

type InstanceConfig struct {
	ID   string
	Zone string // "internal" | "external"
}

func (c InstanceConfig) IsInternal() bool { return c.Zone == "internal" }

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
	APIURL       string
	PlayURL      string // 浏览器可达的对外播放基址（容器部署时与 APIURL 不同）
	Secret       string
	HookToken    string
	WebhookPort  string
}

type StorageConfig struct {
	Driver          string // "wopan" | "local"
	LocalCache      string
	CacheMaxGB      int
	ClipDurationSec int
}

type WoPanConfig struct {
	AccessToken  string
	RefreshToken string
	FamilyID     string
	RootDirID    string
}

type AIConfig struct {
	WorkerURL string
	Enabled   bool
}

func Load() (*Config, error) {
	_ = godotenv.Load()
	c := &Config{
		Instance: InstanceConfig{
			ID:   env("INSTANCE_ID", "internal-01"),
			Zone: env("INSTANCE_ZONE", "internal"),
		},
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
			APIURL: env("ZLM_API_URL", "http://127.0.0.1:80"),
			PlayURL: env("ZLM_PLAY_URL", ""), // 留空则回退到 APIURL
			Secret: env("ZLM_SECRET", ""),
			HookToken: env("ZLM_HOOK_TOKEN", ""), WebhookPort: env("ZLM_WEBHOOK_PORT", "8081"),
		},
		Storage: StorageConfig{
			Driver: env("STORAGE_DRIVER", "wopan"), LocalCache: env("STORAGE_LOCAL_CACHE", "./data/cache"),
			CacheMaxGB: envInt("STORAGE_CACHE_MAX_GB", 20), ClipDurationSec: envInt("CLIP_DURATION_SECONDS", 120),
		},
		WoPan: WoPanConfig{
			AccessToken: env("WOPAN_ACCESS_TOKEN", ""), RefreshToken: env("WOPAN_REFRESH_TOKEN", ""),
			FamilyID: env("WOPAN_FAMILY_ID", ""), RootDirID: env("WOPAN_ROOT_DIR_ID", "0"),
		},
		AI: AIConfig{
			WorkerURL: env("AI_WORKER_URL", "http://127.0.0.1:8000"), Enabled: envBool("AI_ENABLED", true),
		},
	}
	return c, nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" { return v }
	return fallback
}
func envInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" { if n, err := strconv.Atoi(v); err == nil { return n } }
	return fallback
}
func envBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" { if b, err := strconv.ParseBool(v); err == nil { return b } }
	return fallback
}

var _ = time.Second
