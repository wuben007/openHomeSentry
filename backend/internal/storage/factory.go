package storage

import (
	"context"
	"log"
	"sync"
	"time"

	"gorm.io/gorm"

	"vms/internal/config"
	"vms/internal/model"
)

// CredentialProvider 从数据库读取激活凭据（避免与 model 循环依赖，用回调注入）
type CredentialProvider func(provider string) (*model.StorageCredential, error)

// TokenSaver token 刷新后持久化回调
type TokenSaver func(provider, access, refresh, driveID string, expires time.Time)

// Factory 存储适配器工厂：根据配置/数据库凭据创建适配器
//
// 注意：recorder/service/restore 等组件持有的是本实例的 Current 方法值，
// 因此云盘状态变化时必须原地重建（Rebuild），不能 new 一个新 Factory 替换，
// 否则那些组件会一直盯着旧实例的 nil 适配器。
type Factory struct {
	cfg        *config.Config
	db         *gorm.DB
	credential CredentialProvider
	tokenSaver TokenSaver

	mu          sync.RWMutex
	current     Adapter
	currentName string
}

func NewFactory(cfg *config.Config, db *gorm.DB, credential CredentialProvider, tokenSaver TokenSaver) *Factory {
	return &Factory{cfg: cfg, db: db, credential: credential, tokenSaver: tokenSaver}
}

// Build 构建当前激活的适配器
// 优先级：数据库激活凭据 > 环境变量（兼容旧部署）
func (f *Factory) Build(ctx context.Context) (Adapter, string) {
	adapter, name := f.build(ctx)
	f.mu.Lock()
	f.current, f.currentName = adapter, name
	f.mu.Unlock()
	return adapter, name
}

// Rebuild 原地重建适配器：供扫码登录 / 切换存储后调用。
// 之所以不 new 新 Factory，是因为其它组件持有的是本实例的 Current 方法值。
func (f *Factory) Rebuild(ctx context.Context) (Adapter, string) {
	adapter, name := f.Build(ctx)
	log.Printf("storage adapter rebuilt: driver=%s adapter=%v", name, adapter != nil)
	return adapter, name
}

func (f *Factory) build(ctx context.Context) (Adapter, string) {
	if f.credential != nil {
		for _, provider := range []string{"aliyun", "wopan"} {
			cred, err := f.credential(provider)
			if err != nil || cred == nil || !cred.Active || cred.AccessToken == "" {
				continue
			}
			switch provider {
			case "aliyun":
				adapter := NewAliyunAdapter(cred.AccessToken, cred.RefreshToken, cred.DriveID, cred.RootDirID)
				adapter.SetUploadDir(cred.UploadDir)
				adapter.SetTokenCallback(func(access, refresh, driveID string, expires time.Time) {
					if f.tokenSaver != nil {
						f.tokenSaver("aliyun", access, refresh, driveID, expires)
					}
				})
				adapter.SetStatusCallback(func(status, msg string) {
					if f.db != nil {
						f.db.Model(&model.StorageCredential{}).Where("provider = ?", "aliyun").
							Updates(map[string]interface{}{"status": status, "status_msg": msg})
					}
				})
				// 启动时若 token 过期，主动刷新一次
				if !cred.TokenExpires.IsZero() && time.Now().After(cred.TokenExpires) && cred.RefreshToken != "" {
					if err := adapter.RefreshAccessToken(ctx); err != nil {
						log.Printf("aliyun token auto-refresh failed: %v", err)
					}
				}
				return adapter, "aliyun"
			case "wopan":
				return NewWoPanAdapter(cred.AccessToken, cred.RefreshToken, "", cred.RootDirID).SetUploadDir(cred.UploadDir), "wopan"
			}
		}
	}
	// 回退环境变量
	if f.cfg.Storage.Driver == "aliyun" && f.cfg.Aliyun.AccessToken != "" {
		return NewAliyunAdapter(f.cfg.Aliyun.AccessToken, f.cfg.Aliyun.RefreshToken, f.cfg.Aliyun.DriveID, f.cfg.Aliyun.RootDirID).
			SetUploadDir(f.cfg.Aliyun.UploadDir), "aliyun"
	}
	if f.cfg.Storage.Driver == "wopan" && f.cfg.WoPan.AccessToken != "" {
		return NewWoPanAdapter(f.cfg.WoPan.AccessToken, f.cfg.WoPan.RefreshToken, f.cfg.WoPan.FamilyID, f.cfg.WoPan.RootDirID).
			SetUploadDir(f.cfg.WoPan.UploadDir), "wopan"
	}
	return nil, "local"
}

// Current 返回当前适配器
func (f *Factory) Current() Adapter {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.current
}

// CurrentName 返回当前后端名称
func (f *Factory) CurrentName() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.currentName
}
