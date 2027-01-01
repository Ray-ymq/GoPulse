# GoPulse Web

React + TypeScript + Vite 社区前端，独立管理依赖。

## 本地运行

```bash
npm ci
npm run dev
```

开发地址为 `http://localhost:3000`。开发服务器将 `/api/*`、`/healthz`、`/readyz` 代理到 `http://127.0.0.1:8080`。可以用 `GOPULSE_BACKEND` 指定后端地址：

```bash
GOPULSE_BACKEND=http://192.168.1.10:8080 npm run dev
```

生产环境必须将前端路由回退到 `index.html`，并将 API 与健康检查路径转发到后端。生产构建不包含 Vite 开发代理。

## 路由

| 路径 | 功能 |
|---|---|
| `/` | 已登录进入关注流；游客进入热榜 |
| `/login`、`/register` | 密码登录、注册；注册后仍需登录；支持发起的 OAuth 登录/注册 |
| `/login/code` | 邮箱验证码登录 |
| `/login/qr` | 扫码登录二维码与状态轮询 |
| `/forgot-password` | 通过已验证邮箱找回或设置密码 |
| `/auth/oauth/callback` | OAuth 前端回调与一次性凭证兑换 |
| `/qr-login` | 已登录设备确认扫码登录（凭证在 URL fragment 中） |
| `/hot` | 公开热榜 |
| `/discover` | 公开发现页：搜索帖子/用户、热搜词与推荐 Feed；登录后按拉黑/屏蔽与关注/互动过滤 |
| `/posts/:postId` | 公开帖子详情、图片、评论；登录后可以互动，作者可以编辑或删除帖子 |
| `/users/:userId` | 公开用户主页与帖子列表；登录后可以关注或取关 |
| `/feed` | 关注流，需要登录 |
| `/me/likes` | 我赞过的帖子，需要登录 |
| `/me/collects` | 我收藏的帖子，需要登录 |
| `/notifications` | 通知与已读操作，需要登录 |
| `/settings/profile` | 资料编辑与我的帖子，需要登录 |
| `/settings/security` | 邮箱绑定、第三方身份、密码与注销账号，需要登录 |
| `/status`、`/about` | 开发状态与技术栈 |

帖子作者、评论作者与关注通知中的用户都可以进入用户主页；关注或取关会刷新公开主页计数与关注流缓存。

## 检查命令

```bash
npm run lint
npm run test
npm run build
npm run test:watch
npm run preview
```

测试使用 Vitest、Testing Library 和 MSW，不依赖真实后端。根目录 `make check` 执行 Go 格式检查、静态检查、Go 测试，以及前端 lint、组件测试和生产构建。浏览器检查不在 `make check` 中，CI 的 `Web browser` 任务会自动执行；本地需要单独运行。

## 数据与会话

- TanStack Query 管理公开缓存、会话缓存和游标分页。评论与回复缓存按会话隔离，退出或切换账号时清除旧缓存。ID 与游标全程保留为字符串。
- `localStorage` 的 `gopulse.auth.v1` 只保存 Token 与到期时间。接口仅支持 Bearer，前端没有刷新 Token 的能力。
- OAuth 只接收一次性兑换凭证，扫码轮询凭证只保存在创建页面的内存中；密码重置、邮箱绑定和注销成功后登录态版本失效，需要重新登录。
- 每次替换或清理 Token 都递增会话版本。请求返回时检查原会话，旧响应不能清理新 Token 或修改新会话缓存。
- 发帖和评论遇到网络失败、超时或任意 `5xx` 时保留输入，要求用户先核对结果，再明确选择重新提交。不会自动重试。
- 发帖和编辑支持 JPEG/PNG 配图（每帖最多 9 张、单张 5 MiB），选图后立即上传待关联图片，请求体只携带有序图片 ID；图片选择与上传状态不跨刷新保存，未使用的服务端草稿由后端 TTL 清理。
- 作者在帖子详情页编辑正文或图片列表，删除帖子后刷新相关列表与用户主页计数；编辑或删除结果未知时先重新读取帖子确认。
- 发现页使用 URL 参数 `q` 与 `type`（`posts` 默认 / `users`）保存搜索状态；搜索、发现查询按会话 epoch 隔离（`sessionKey(epoch, 'search', type, q)` 与 `sessionKey(epoch, 'discover')`），登录、退出或切换账号时旧 epoch 查询会被取消并移除，不复用上一会话结果。热搜词使用全局 `['hot-search']` 查询，缓存新鲜时间为 1 分钟，展示期间每分钟刷新；缓存过期后，重新挂载或恢复窗口焦点会重新获取，包括此前为空的榜单。
- 搜索提交、标签切换与点击热搜词都会先对目标查询调用 `resetPages` 再更新 URL：已激活的目标查询从第一页重新请求，未激活或已缓存多页的目标查询只保留第一页并标记失效，挂载后从第一页请求，避免复用旧空结果或旧的后续页；重复提交同一关键词或再次点击同一热搜词也会重新请求第一页。清除搜索、发起新操作、URL 导航及页面卸载都会使旧操作失效。异步重置完成后，必须确认操作和捕获的会话仍有效，才能更新 URL。
- 搜索框先去除首尾 Unicode 空白并折叠内部连续空白，再按 Unicode 码点校验 1～50 字符；不使用按 UTF-16 代码单元计数的 HTML `maxLength`。emoji 与补充平面汉字可以完整输入；超长关键词保留在输入框中，提交时提示修改且不发起搜索。
- 发帖、编辑、删除成功后除既有失效逻辑外，还会失效当前 epoch 的 `discover` 与 `search` 前缀查询；`patchPost` / `removePost` 同步修补当前 epoch 的发现与帖子搜索分页（不修改用户搜索分页），并保留既有失效标记。关注、取关、拉黑、解除拉黑、屏蔽、取消屏蔽及好友关系写入后的关系查询失效同时覆盖当前 epoch 的 `discover` 与 `search`。
- 登录失效时，正文草稿按用户 ID 写入 `sessionStorage` 的 `gopulse.drafts.v1`。回复草稿还会在编辑时保存正文与结果未知状态，切换楼层预览和完整回复列表时恢复；成功提交、主动退出或切换用户后清理相应草稿。
- 用户正文只通过 React 文本节点显示。禁止 `dangerouslySetInnerHTML`，不解析 Markdown 或 HTML。
- 社区与开发页面都按 `plan/GoPulse-前端视觉预览.html` 的云白蓝主题重做，样式集中在 `src/styles/community.css`，通过 `.ui-root` 作用域隔离；`src/styles.css` 只保留全局基础重置，图标使用 `components/Icon.tsx` 中的 SVG sprite。

## 目录

```text
src/
├── api/          # HTTP、错误分类与接口类型
├── app/          # QueryClient、反馈与错误边界
├── auth/         # 会话存储、校验与路由守卫
├── components/   # 图标 sprite、帖子卡片、互动操作、壳层与基础组件
├── features/     # 游标查询、缓存修补、草稿、发帖与未读轮询
├── lib/          # 校验、格式化与站内跳转
├── pages/        # 页面与表单
├── styles/       # 云白蓝社区与开发页面样式（.ui-root 作用域）
└── test/         # MSW 与组件测试
```

## 浏览器检查

浏览器脚本使用 Playwright 拦截 API，验证三种屏幕宽度下的主要页面、横向溢出和发帖弹层键盘操作。CI 的 `Web browser` 任务会自动安装 Chromium、启动开发服务器并执行脚本；本地先启动开发服务器，再执行：

```bash
npx playwright install chromium
npm run test:browser
```

已有兼容 Chromium 时，可以通过 `PLAYWRIGHT_CHROMIUM_EXECUTABLE` 指定其可执行文件；`GOPULSE_WEB_URL` 可以覆盖开发服务器地址。模拟接口测试不能替代计划第 8.2 节的真实后端验收。
