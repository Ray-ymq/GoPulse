// Package mysql 负责 MySQL 连接池的初始化与存活探测。
package mysql

import (
	"context"
	"database/sql"
	"fmt"

	_ "github.com/go-sql-driver/mysql"

	"gopulse/internal/config"
)

// Open 创建连接池并完成一次连通性检查。
func Open(ctx context.Context, cfg config.MySQLConfig) (*sql.DB, error) {
	db, err := sql.Open("mysql", cfg.DSN(false))
	if err != nil {
		return nil, fmt.Errorf("初始化 MySQL 连接池: %w", err)
	}
	db.SetMaxOpenConns(cfg.MaxOpenConns)
	db.SetMaxIdleConns(cfg.MaxIdleConns)
	db.SetConnMaxLifetime(cfg.ConnMaxLifetime)

	pingCtx, cancel := context.WithTimeout(ctx, cfg.PingTimeout)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("连接 MySQL %s:%d: %w", cfg.Host, cfg.Port, err)
	}
	return db, nil
}

// Prober 将连接池适配为健康探测项。
type Prober struct {
	db *sql.DB
}

// NewProber 创建 MySQL 健康探测项。
func NewProber(db *sql.DB) *Prober {
	return &Prober{db: db}
}

// Name 返回探测项名称。
func (p *Prober) Name() string { return "mysql" }

// Probe 检查 MySQL 是否可响应。
func (p *Prober) Probe(ctx context.Context) error {
	return p.db.PingContext(ctx)
}
