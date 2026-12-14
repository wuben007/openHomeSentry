package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/robfig/cron/v3"

	"gorm.io/gorm"
	"vms/internal/ai"
	"vms/internal/auth"
	"vms/internal/cloudauth"
	"vms/internal/config"
	"vms/internal/handler"
	"vms/internal/hub"
	"vms/internal/model"
	"vms/internal/recorder"
	"vms/internal/restore"
	"vms/internal/service"
	"vms/internal/storage"
	"vms/internal/store"
	"vms/internal/zlm"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	log.Println("starting HomeSentry")

	s, err := store.New(cfg)
	if err != nil {
		log.Fatal(err)
	}

	// 创建默认管理员
	createDefaultAdmin(s.DB)

	authMgr := auth.New(cfg.Server.JWTSecret)
	h := hub.New(s.Redis)
	h.StartSubscriber(context.Background())

	// 云盘扫码登录管理 + 动态存储适配器工厂
	cloudAuth := cloudauth.NewManager(s.DB, cloudauth.NewRedisAdapter(s.Redis))
	credentialProvider := func(provider string) (*model.StorageCredential, error) {
		return cloudAuth.GetCredential(context.Background(), provider)
	}
	tokenSaver := func(provider, access, refresh, driveID string, expires time.Time) {
		cred, err := cloudAuth.GetCredential(context.Background(), provider)
		if err != nil {
			return
		}
		cred.AccessToken = access
		cred.RefreshToken = refresh
		cred.DriveID = driveID
		cred.TokenExpires = expires
		cred.LastSyncAt = time.Now()
		if err := s.DB.Save(cred).Error; err != nil {
			log.Printf("save refreshed token for %s failed: %v", provider, err)
		}
	}
	factory := storage.NewFactory(cfg, s.DB, credentialProvider, tokenSaver)
	adapter, activeDriver := factory.Build(context.Background())
	log.Printf("storage driver: %s", activeDriver)

	cache := storage.NewLocalCache(cfg.Storage.LocalCache, cfg.Storage.CacheMaxGB)
	z := zlm.New(cfg.ZLM.APIURL, cfg.ZLM.PlayURL, cfg.ZLM.Secret)
	svc := service.New(cfg, s, adapter, cache, h)
	svc.SetAdapterProvider(factory.Current)

	// AI 分析调度器（事件回写 service）
	// 截图节流：同一流同一类型事件 30 秒内只上传一张
	lastSnap := make(map[string]time.Time)
	var snapMu sync.Mutex
	scheduler := ai.NewScheduler(cfg, s.DB)
	scheduler.Start(func(ctx context.Context, streamID uuid.UUID, eventType, label, bbox, frameB64 string, confidence float64, eventTime time.Time) error {
		snapURL := ""
		// 移动侦测太频繁，只在其它事件类型或高置信度移动时留证
		if eventType != "motion" || confidence >= 0.8 {
			key := streamID.String() + ":" + eventType
			snapMu.Lock()
			if time.Since(lastSnap[key]) > 30*time.Second {
				snapURL = svc.UploadSnapshot(ctx, streamID, frameB64)
				lastSnap[key] = time.Now()
			}
			snapMu.Unlock()
		}
		_, err := svc.IngestEvent(ctx, streamID, eventType, label, confidence, bbox, eventTime, uuid.Nil, 0, snapURL)
		return err
	})
	defer scheduler.Stop()

	// 录像切片归档（ffmpeg 切片 -> 云盘 -> 索引）
	// 适配器走 factory 动态取：扫码登录云盘成功后无需重启即可开始录像。
	rec := recorder.New(cfg, s.DB, adapter, cache, z)
	rec.SetAdapterProvider(factory.Current)
	rec.Start()
	defer rec.Stop()

	// 历史数据恢复：从联通云盘目录重建本地索引（启动自动 + API 手动）
	restoreSvc := restore.New(cfg, s.DB, adapter, cache)
	restoreSvc.SetAdapterProvider(factory.Current)
	hdlr := handler.New(cfg, s, authMgr, z, h, svc, restoreSvc, cloudAuth, factory)
	if cfg.Restore.OnStart && adapter != nil {
		go func() {
			if _, err := restoreSvc.ScanAll(context.Background()); err != nil {
				log.Printf("startup restore failed: %v", err)
			}
		}()
	}

	// 定时任务
	c := cron.New()
	c.AddFunc("0 3 * * *", func() { _ = svc.LifecycleCleanup(context.Background()) })
	c.Start()
	defer c.Stop()

	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(cors.New(cors.Config{
		AllowOrigins: cfg.Server.CORSOrigins, AllowMethods: []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowHeaders: []string{"Origin", "Content-Type", "Authorization"}, AllowCredentials: true,
	}))
	hdlr.Routes(r)

	// Hook 服务（独立端口）
	go func() {
		hookRouter := gin.New()
		hookRouter.Use(gin.Recovery())
		hdlr.Routes(hookRouter) // 简化：同路由
		log.Printf("hook server on :%s", cfg.ZLM.WebhookPort)
		_ = http.ListenAndServe(":"+cfg.ZLM.WebhookPort, hookRouter)
	}()

	srv := &http.Server{Addr: cfg.Server.Addr, Handler: r}
	go func() {
		log.Printf("api server on %s", cfg.Server.Addr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func createDefaultAdmin(db *gorm.DB) {
	var count int64
	db.Model(&model.User{}).Count(&count)
	if count > 0 {
		return
	}
	pw, _ := auth.HashPassword("admin123")
	// jsonb 字段必须填合法 JSON，空字符串会被 PostgreSQL 拒绝（22P02）
	admin := model.User{
		Username: "admin", Password: pw, RealName: "系统管理员", Role: "admin", Status: 1,
		MailRecipients: "[]", MailEventTypes: "[]",
	}
	if err := db.Create(&admin).Error; err != nil {
		log.Printf("create default admin failed: %v", err)
		return
	}
	log.Println("created default admin / admin123")
}
