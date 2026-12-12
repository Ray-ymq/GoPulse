// Command migrate 执行数据库迁移。
package main

import (
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/golang-migrate/migrate/v4"
	migratemysql "github.com/golang-migrate/migrate/v4/database/mysql"
	"github.com/golang-migrate/migrate/v4/source/iofs"

	"gopulse/internal/config"
	"gopulse/migrations"
)

func main() {
	var (
		configPath = flag.String("config", "", "配置文件路径，默认读取 "+config.DefaultConfigPath)
		action     = flag.String("action", "up", "迁移动作：up、down、version、force")
		steps      = flag.Int("steps", 0, "up/down 的步数，0 表示执行全部")
		version    = flag.Int("version", 0, "force 的目标版本，-1 表示清空版本")
	)
	flag.Parse()

	if err := run(*configPath, *action, *steps, *version); err != nil {
		fmt.Fprintf(os.Stderr, "迁移失败: %v\n", err)
		os.Exit(1)
	}
}

func run(configPath, action string, steps, version int) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	db, err := sql.Open("mysql", cfg.MySQL.DSN(true))
	if err != nil {
		return fmt.Errorf("初始化数据库连接: %w", err)
	}
	defer func() { _ = db.Close() }()

	driver, err := migratemysql.WithInstance(db, &migratemysql.Config{})
	if err != nil {
		return fmt.Errorf("创建迁移驱动: %w", err)
	}

	source, err := iofs.New(migrations.FS, ".")
	if err != nil {
		return fmt.Errorf("加载迁移文件: %w", err)
	}

	m, err := migrate.NewWithInstance("iofs", source, "mysql", driver)
	if err != nil {
		return fmt.Errorf("初始化迁移器: %w", err)
	}
	defer func() { _, _ = m.Close() }()

	switch action {
	case "up":
		if steps > 0 {
			err = m.Steps(steps)
		} else {
			err = m.Up()
		}
	case "down":
		if steps > 0 {
			err = m.Steps(-steps)
		} else {
			err = m.Down()
		}
	case "version":
		return printVersion(m)
	case "force":
		if version < -1 {
			return fmt.Errorf("version 不能小于 -1，当前为 %d", version)
		}
		err = m.Force(version)
	default:
		return fmt.Errorf("不支持的迁移动作 %q", action)
	}

	if errors.Is(err, migrate.ErrNoChange) {
		fmt.Println("没有需要执行的迁移")
		return nil
	}
	if err != nil {
		return err
	}

	fmt.Println("迁移执行完成")
	return printVersion(m)
}

func printVersion(m *migrate.Migrate) error {
	v, dirty, err := m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		fmt.Println("当前版本: 无（空数据库）")
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取迁移版本: %w", err)
	}
	fmt.Printf("当前版本: %d, dirty: %t\n", v, dirty)
	return nil
}
