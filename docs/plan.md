# GoPulse 项目骨架搭建计划

目标：搭建可启动、可连接中间件、可完成前后端请求的基础工程。业务功能按现有功能清单逐步实现。

## 当前基础

- 已有功能清单、技术栈、8 张表的数据库设计和 Redis Key 设计。
- 已有 Go 模块及依赖、提交规范和 Git 提交检查。
- 已有 MySQL、Redis、RabbitMQ 的 `compose.yaml` 配置。
- 尚无后端入口、前端工程和数据库迁移文件。

## 建议目录

```text
GoPulse/
├── cmd/server/          # 后端启动入口
├── internal/
│   ├── config/          # 配置加载与校验
│   ├── infra/           # 日志、MySQL、Redis、RabbitMQ、雪花 ID
│   ├── router/          # 路由注册
│   ├── middleware/      # 请求日志、异常恢复、请求 ID
│   ├── response/        # 统一响应与错误码
│   └── modules/         # 按需添加业务模块
├── configs/             # 配置示例
├── migrations/          # 数据库迁移
├── api/openapi.yaml     # 接口定义
├── web/                 # React + TypeScript + Vite 前端
├── docs/                # 设计文档与计划
├── compose.yaml         # 本地中间件配置
├── Makefile             # 常用开发命令
└── README.md            # 本地启动说明
```

业务模块按需划分为用户、帖子、关注、互动、热榜、通知和 Feed。每个模块按职责组织 `handler`、`service`、`repository` 和数据类型。

## 搭建步骤

1. **建立后端入口**：创建目录，接入 Viper 和 Zap，完成配置校验、启动与优雅退出。
2. **接入中间件**：复用 Compose 配置，初始化 MySQL、Redis 和 RabbitMQ 连接，设置超时并在退出时释放连接。
3. **补齐数据库迁移**：按现有设计编写 8 张表的迁移文件。保留雪花 ID、UTC 时间和不建外键的约定。
4. **建立 HTTP 基础**：接入 Gin，统一响应、错误处理和请求日志。增加 `/healthz` 存活检查及 `/readyz` 依赖检查，建立 `/api/v1` 路由分组。
5. **初始化前端**：在 `web/` 独立管理依赖，接入 React Router 和 Axios。创建基础页面，通过 Vite 代理请求后端检查接口。
6. **补齐开发入口**：提供启动、迁移、测试和构建命令。编写 README，并在 OpenAPI 中记录已实现的检查接口。

## 验收条件

- 按 README 可启动中间件、后端和前端。
- 可在空数据库执行全部迁移，生成设计中的 8 张表。
- 前端可显示后端检查结果；依赖不可用时，`/readyz` 返回失败状态。
- 后端可正常退出并释放连接；后端测试及前后端构建通过。
