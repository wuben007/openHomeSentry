package storage

import (
	"context"
	"log"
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
type Factory struct {
	cfg         *config.Config
	db          *gorm.DB
	credential  CredentialProvider
	tokenSaver  TokenSaver
	current     Adapter
	currentName string
}

func NewFactory(cfg *config.Config, db *gorm.DB, credential CredentialProvider, tokenSaver TokenSaver) *Factory {
	return &Factory{cfg: cfg, db: db, credential: credential, tokenSaver: tokenSaver}
}

// Build 构建当前激活的适配器
// 优先级：数据库激活凭据 > 环境变量（兼容旧部署）
func (f *Factory) Build(ctx context.Context) (Adapter, string) {
	if f.credential != nil {
		for _, provider := range []string{"aliyun", "wopan"} {
			cred, err := f.credential(provider)
			if err != nil || cred == nil || !cred.Active || cred.AccessToken == "" {
				continue
			}
			switch provider {
			case "aliyun":
				adapter := NewAliyunAdapter(cred.AccessToken, cred.RefreshToken, cred.DriveID, cred.RootDirID)
				adapter.SetTokenCallback(func(access, refresh, driveID string, expires time.Time) {
					if f.tokenSaver != nil {
						f.tokenSaver("aliyun", access, refresh, driveID, expires)
					}
				})
				// 启动时若 token 过期，主动刷新一次
				if !cred.TokenExpires.IsZero() && time.Now().After(cred.TokenExpires) && cred.RefreshToken != "" {
					if err := adapter.RefreshAccessToken(ctx); err != nil {
						log.Printf("aliyun token auto-refresh failed: %v", err)
					}
				}
				f.current, f.currentName = adapter, "aliyun"
				return adapter, "aliyun"
			case "wopan":
				adapter := NewWoPanAdapter(cred.AccessToken, cred.RefreshToken, "", cred.RootDirID)
				f.current, f.currentName = adapter, "wopan"
				return adapter, "wopan"
			}
		}
	}
	// 回退环境变量
	if f.cfg.Storage.Driver == "aliyun" && f.cfg.Aliyun.AccessToken != "" {
		adapter := NewAliyunAdapter(f.cfg.Aliyun.AccessToken, f.cfg.Aliyun.RefreshToken, f.cfg.Aliyun.DriveID, f.cfg.Aliyun.RootDirID)
		f.current, f.currentName = adapter, "aliyun"
		return adapter, "aliyun"
	}
	if f.cfg.Storage.Driver == "wopan" && f.cfg.WoPan.AccessToken != "" {
		adapter := NewWoPanAdapter(f.cfg.WoPan.AccessToken, f.cfg.WoPan.RefreshToken, f.cfg.WoPan.FamilyID, f.cfg.WoPan.RootDirID)
		f.current, f.currentName = adapter, "wopan"
		return adapter, "wopan"
	}
	f.current, f.currentName = nil, "local"
	return nil, "local"
}

// Current 返回当前适配器
func (f *Factory) Current() Adapter { return f.current }

// CurrentName 返回当前后端名称
func (f *Factory) CurrentName() string { return f.currentName }
