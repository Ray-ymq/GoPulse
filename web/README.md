# GoPulse Web

GoPulse 前端工程，React 19 + TypeScript + Vite，独立管理依赖。

## 命令

```bash
npm install     # 安装依赖
npm run dev     # 开发服务器，http://localhost:3000
npm run build   # 类型检查并构建到 dist/
npm run preview # 预览构建产物
npm run lint    # Oxlint 检查
```

## 与后端的连接

开发服务器通过 Vite 代理访问后端，避免跨域：

| 前端路径 | 转发到 |
|---|---|
| `/healthz` | `http://127.0.0.1:8080/healthz` |
| `/readyz` | `http://127.0.0.1:8080/readyz` |
| `/api/*` | `http://127.0.0.1:8080/api/*` |

后端地址可用 `GOPULSE_BACKEND` 覆盖，例如：

```bash
GOPULSE_BACKEND=http://192.168.1.10:8080 npm run dev
```

## 目录

```text
src/
├── api/client.ts        # Axios 实例与检查接口
├── hooks/useHealth.ts   # 周期拉取 /healthz 与 /readyz
├── layouts/AppLayout.tsx
├── pages/               # 概览、技术栈、404
├── router.tsx           # React Router 路由表
├── main.tsx
└── styles.css
```

> 端口固定为 3000。Vite 默认的 5173 在部分 Windows + WSL 环境会落在系统保留端口段内，
> 表现为 `Port 5173 is already in use`。
