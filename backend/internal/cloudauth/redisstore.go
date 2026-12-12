package cloudauth

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

// redisAdapter 把 go-redis.Client 适配为 RedisStore 接口
type redisAdapter struct {
	client *redis.Client
}

func NewRedisAdapter(client *redis.Client) RedisStore {
	return &redisAdapter{client: client}
}

func (a *redisAdapter) Set(ctx context.Context, key string, value interface{}, ttl time.Duration) error {
	return a.client.Set(ctx, key, value, ttl).Err()
}

func (a *redisAdapter) Get(ctx context.Context, key string) (string, error) {
	return a.client.Get(ctx, key).Result()
}

func (a *redisAdapter) Del(ctx context.Context, key string) error {
	return a.client.Del(ctx, key).Err()
}
