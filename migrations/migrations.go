// Package migrations 内嵌数据库迁移文件，供 cmd/migrate 与测试使用。
package migrations

import "embed"

// FS 包含全部 .sql 迁移文件。
//
//go:embed *.sql
var FS embed.FS
