package redis

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	mredis "github.com/alicebob/miniredis/v2/server"
	goredis "github.com/redis/go-redis/v9"

	"gopulse/internal/config"
)

// TestOpenHonorsContextDeadline 使用生产初始化函数构造客户端。
// 服务端收到命令后阻塞响应，验证普通命令、Lua 与 pipeline 都按 context 期限返回，
// 而不是等待更长的 socket 超时。
func TestOpenHonorsContextDeadline(t *testing.T) {
	cases := []struct {
		name string
		run  func(ctx context.Context, client *goredis.Client) error
	}{
		{
			name: "普通命令",
			run: func(ctx context.Context, client *goredis.Client) error {
				return client.Get(ctx, "missing").Err()
			},
		},
		{
			name: "Lua",
			run: func(ctx context.Context, client *goredis.Client) error {
				return client.Eval(ctx, "return 1", nil).Err()
			},
		},
		{
			name: "pipeline",
			run: func(ctx context.Context, client *goredis.Client) error {
				_, err := client.Pipelined(ctx, func(pipe goredis.Pipeliner) error {
					pipe.Ping(ctx)
					return nil
				})
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := miniredis.RunT(t)
			cfg := config.RedisConfig{
				Addr:        server.Addr(),
				DialTimeout: 2 * time.Second,
				PingTimeout: time.Second,
			}
			client, err := Open(context.Background(), cfg)
			if err != nil {
				t.Fatalf("Open 失败: %v", err)
			}
			t.Cleanup(func() { _ = client.Close() })

			block := make(chan struct{})
			var once sync.Once
			release := func() { once.Do(func() { close(block) }) }
			t.Cleanup(release)
			server.Server().SetPreHook(func(*mredis.Peer, string, ...string) bool {
				<-block
				return false
			})

			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()

			start := time.Now()
			err = tc.run(ctx, client)
			elapsed := time.Since(start)
			release()
			if err == nil {
				t.Fatal("期望 context 超时返回错误")
			}
			if elapsed > 500*time.Millisecond {
				t.Fatalf("命令耗时 %s，未按 context 期限返回（socket 超时 %s）", elapsed, cfg.DialTimeout)
			}
		})
	}
}
