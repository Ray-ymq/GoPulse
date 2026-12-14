// Package redis 负责 Redis 客户端的初始化与存活探测。
package redis

import (
	"context"
	"fmt"

	"github.com/redis/go-redis/v9"

	"gopulse/internal/config"
)

// Open 创建 Redis 客户端并完成一次 PING 检查。
func Open(ctx context.Context, cfg config.RedisConfig) (*redis.Client, error) {
	client := redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		Password:     cfg.Password,
		DB:           cfg.DB,
		DialTimeout:  cfg.DialTimeout,
		ReadTimeout:  cfg.DialTimeout,
		WriteTimeout: cfg.DialTimeout,
		// 让命令与 pipeline 的 context 截止时间限制网络读写；
		// 仅传入 context 而不启用该选项时，阻塞读写仍要等 socket 超时。
		ContextTimeoutEnabled: true,
	})

	pingCtx, cancel := context.WithTimeout(ctx, cfg.PingTimeout)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("连接 Redis %s: %w", cfg.Addr, err)
	}
	return client, nil
}

// Prober 将客户端适配为健康探测项。
type Prober struct {
	client *redis.Client
}

// NewProber 创建 Redis 健康探测项。
func NewProber(client *redis.Client) *Prober {
	return &Prober{client: client}
}

// Name 返回探测项名称。
func (p *Prober) Name() string { return "redis" }

// Probe 检查 Redis 是否可响应。
func (p *Prober) Probe(ctx context.Context) error {
	return p.client.Ping(ctx).Err()
}
