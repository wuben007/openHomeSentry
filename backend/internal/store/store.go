package store

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"vms/internal/config"
	"vms/internal/model"
)

type Store struct {
	DB    *gorm.DB
	Redis *redis.Client
}

func New(c *config.Config) (*Store, error) {
	db, err := gorm.Open(postgres.Open(c.DB.DSN()), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Warn),
	})
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := autoMigrate(db); err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	rdb := redis.NewClient(&redis.Options{
		Addr: c.Redis.Addr, Password: c.Redis.Password, DB: c.Redis.DB,
	})
	return &Store{DB: db, Redis: rdb}, nil
}

func autoMigrate(db *gorm.DB) error {
	return db.AutoMigrate(
		&model.User{}, &model.Stream{}, &model.DetectionRule{}, &model.Clip{},
		&model.AIEvent{}, &model.Alert{}, &model.OperationLog{}, &model.StorageUsage{},
		&model.FacePerson{},
	)
}

// AcquireLock 分布式锁（Redis SETNX），返回 unlock 函数
func (s *Store) AcquireLock(key string, ttl time.Duration) (bool, func(), error) {
	ctx := context.Background()
	ok, err := s.Redis.SetNX(ctx, "lock:"+key, "1", ttl).Result()
	if err != nil || !ok {
		return false, nil, err
	}
	return true, func() { s.Redis.Del(ctx, "lock:"+key) }, nil
}
