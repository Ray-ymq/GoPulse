# GoPulse 提交信息规范

> 本文档基于 [Conventional Commits 1.0.0](https://www.conventionalcommits.org/zh-hans/v1.0.0/)，
> 并结合 GoPulse 的模块划分做了具体约定。

## 1. 目的与适用范围

统一提交信息带来的收益：

- **可回溯**：从提交历史直接读出「改了什么、为什么改」；
- **可自动化**：`feat` / `fix` / `BREAKING CHANGE` 能驱动语义化版本（SemVer）与 CHANGELOG 生成；
- **可审查**：一个提交一件事，降低 code review 与 revert 的成本。

适用范围：

- 所有进入 `main`、`main-refactor` 及任何长期分支的提交；
- `merge`、`revert` 提交同样适用（见第 6 节、第 8 节）；
- 本地临时分支、实验分支上的 WIP 提交不作强制要求，但**合入前必须整理**（见第 7 节）。

## 2. 基本格式

```
<type>(<scope>): <subject>
<空行>
<body>
<空行>
<footer>
```

| 部分      | 必填 | 说明                                     |
| --------- | ---- | ---------------------------------------- |
| `type`    | 是   | 提交类型，见第 3 节                       |
| `scope`   | 否   | 影响范围，见第 4 节；省略时括号一并省略   |
| `subject` | 是   | 一句话描述，见第 5 节                     |
| `body`    | 视情况 | 详细说明「为什么改」，必填条件见第 6 节 |
| `footer`  | 否   | 破坏性变更、关联 issue，见第 6 节          |

格式硬性要求：

- `type` 与 `scope` 之间无空格，`: ` 为**冒号 + 一个空格**；
- `type`、`scope` 全小写；
- 标题行（第 1 行）与 body 之间必须有**一个空行**；
- 不得出现中文冒号 `：`、全角括号 `（）`。

## 3. type 取值

| type       | 含义                       | GoPulse 典型场景                                   | 版本影响 |
| ---------- | -------------------------- | -------------------------------------------------- | -------- |
| `feat`     | 新增功能                   | 新增探测项、新增 API 路由、新增配置项               | minor    |
| `fix`      | 修复缺陷                   | 修复内存泄漏、修复并发竞态、修复错误码              | patch    |
| `docs`     | 仅文档变更                 | README、本文档、代码注释                           | 无       |
| `style`    | 格式调整，不影响逻辑       | `gofmt`、`goimports`、空行与缩进                   | 无       |
| `refactor` | 重构，既不修 bug 也不加功能 | 拆分函数、调整包结构、替换内部实现                  | 无       |
| `perf`     | 性能优化                   | 减少内存分配、加缓存、优化 SQL                     | patch    |
| `test`     | 测试相关                   | 新增/修正单元测试、测试数据                        | 无       |
| `build`    | 构建系统或依赖变更         | `go.mod` / `go.sum`、Makefile、Dockerfile、编译标签 | 无       |
| `ci`       | CI 配置变更                | GitHub Actions、lint 配置、发布流水线              | 无       |
| `chore`    | 杂务，不属于以上任何一类   | 版本号、`.gitignore`、脚本、初始化提交             | 无       |
| `revert`   | 回滚此前的提交             | 见第 8 节                                          | 视被回滚提交 |

约定：

- 拿不准时优先 `chore`，不要滥用 `feat`；
- **纯格式化提交必须单独使用 `style`**，不得夹带逻辑改动（见第 7 节）；
- 增删依赖统一走 `build(deps)`，不要用 `chore`。

## 4. scope 约定

scope 描述**改动落在哪个模块**，小写、用 `-` 连接、不超过 15 个字符，可省略。

推荐取值（与目录结构对应）：

| scope        | 对应范围                             |
| ------------ | ------------------------------------ |
| `api`        | 对外 HTTP 接口、路由、请求/响应结构   |
| `handler`    | handler 层                           |
| `service`    | 业务逻辑层                           |
| `model`      | 领域模型、数据结构                   |
| `store`      | 存储层（数据库、缓存）               |
| `db`         | 迁移脚本、表结构                     |
| `config`     | 配置加载、校验、默认值               |
| `middleware` | 中间件（日志、鉴权、限流）           |
| `cmd`        | `cmd/` 入口、命令行参数              |
| `deps`       | 第三方依赖升级（配合 `build`）        |
| `ci`         | 流水线与发布                         |
| `docs`       | 文档                                 |

规则：

- 跨多个模块的改动可省略 scope，或使用最外层模块名（如 `service`）；
- **不要**用文件名、人名、issue 号作为 scope；
- 同一项目内 scope 要稳定，新增 scope 前先看表里能否复用。

## 5. subject 规则

- 采用**祈使句、现在时**，描述「这个提交做了什么」，读起来应能接在
  「If applied, this commit will ___」之后；
  - ✅ `add health check endpoint`
  - ❌ `added health check endpoint` / `adds health check endpoint`
- 首字母小写（专有名词、缩写除外，如 `add HTTP/2 support`）；
- **结尾不加句号**；
- 长度：中文 ≤ 30 字，英文 ≤ 50 字符；整行标题不超过 72 字符；
- 必须能独立看懂，禁止以下无信息量写法：

  | 反例              | 问题                     |
  | ----------------- | ------------------------ |
  | `update code`     | 完全无信息量             |
  | `fix bug`         | 修了什么 bug？           |
  | `修改`            | 同上                     |
  | `feat: 优化一下`  | 无 scope、无可验证内容   |
  | `feat: 修复内存泄漏` | type 用错，应为 `fix`   |

## 6. body 与 footer

### body

- 功能、缺陷修复和重要重构必须写正文：说明原因、行为变化、验证方式及结果。未验证时说明原因。
- 涉及接口、配置或数据库兼容性时：补充影响范围和迁移方式。
- 简单文档、拼写和格式修改：标题能完整说明时，可以省略正文。
- 说明 **为什么** 改、改动带来了什么影响，而不是复述 diff「做了什么」；
- 每行不超过 72 字符，段落之间空行分隔，可用 `-` 列表；
- 涉及取舍时写明备选方案与放弃原因；
- 修复类提交建议写清触发条件、影响范围、验证方式。

正文模板：

```text
原因：<触发条件及原有问题>
变化：<修复后的行为，必要时说明取舍>
验证：<实际检查及结果；未运行时说明原因>
```

### footer

常用 footer，每条独占一行：

| footer              | 用途                              | 示例                          |
| ------------------- | --------------------------------- | ----------------------------- |
| `BREAKING CHANGE:`  | 破坏性变更说明，后接影响与迁移方式 | `BREAKING CHANGE: 移除 /v1 API` |
| `Closes`            | 关闭 issue                        | `Closes #42`                  |
| `Refs`              | 仅关联、不关闭                    | `Refs #17, #23`               |
| `Co-authored-by:`   | 共同作者                          | `Co-authored-by: A <a@b.com>` |

### 破坏性变更

两种等价写法，**推荐第一种**（`!` 醒目、便于工具识别）：

```
feat(api)!: 移除 /v1 系列接口

BREAKING CHANGE: /v1 全部下线，请迁移至 /v2；v1 客户端将收到 410。
```

```
feat(api): 移除 /v1 系列接口

BREAKING CHANGE: /v1 全部下线，请迁移至 /v2；v1 客户端将收到 410。
```

`BREAKING CHANGE:` 必须**大写**且包含冒号，正文里出现这个词组不会触发识别。

## 7. 提交粒度与拆分原则

- **一个提交只做一件事**，能独立 review、独立 revert、独立通过 CI；
- 每个提交都应处于可编译、可测试状态，避免「中间态」提交；
- 以下内容**不得**与业务改动混在同一提交：
  - 全仓库格式化（`gofmt`、行尾、导入排序）；
  - 依赖升级（`go.mod` / `go.sum`）；
  - 重命名文件或大规模移动代码；
- 一个 PR 内部可以多提交，但应为有意义的逻辑单元，而不是「一次保存一个提交」；
- 合入前的整理手段：

  | 目的                 | 命令                                   |
  | -------------------- | -------------------------------------- |
  | 修改最近一次提交     | `git commit --amend`                   |
  | 合并/重排最近 N 个提交 | `git rebase -i HEAD~N`               |
  | 撤销暂存             | `git restore --staged <file>`          |
  | 拆出部分改动         | `git add -p` + `git commit`            |

> 只能整理**尚未推送**或**个人分支**上的提交；已推送的公共分支禁止强推，
> 需要修正时用 `revert`（见第 8 节）。

## 8. 示例库

### 正例

```
feat(api): 新增 /healthz 健康检查接口
```

```
fix(store): 修复连接池满时 goroutine 泄漏

连接归还失败时未触发 close 通知，导致等待者永久阻塞。
改为 defer 中统一释放，并补充并发测试。
```

```
perf(service): 批量查询替代循环单条查询

单次指标拉取从 N+1 查询降为 1 次 IN 查询，P99 从 320ms 降至 45ms。
```

```
build(deps): 升级 golang.org/x/net 至 v0.28.0
```

```
feat(config)!: 配置文件改用 TOML

BREAKING CHANGE: 原 YAML 配置不再兼容。
迁移方式：运行 `gopulse migrate-config` 自动转换，或参考 docs/config.md。
```

```
revert: feat(api): 新增 /healthz 健康检查接口

This reverts commit 4f2a1c9.
原因：该接口与网关探活路径冲突，回滚后换路径重做。
```

### 反例对照

| 反例                              | 问题                                        | 改为                              |
| --------------------------------- | ------------------------------------------- | --------------------------------- |
| `update`                          | 无 type、无信息量                            | `chore: 更新 .gitignore`          |
| `fix bug`                         | 未说明修什么                                | `fix(handler): 修复空 body 导致 500` |
| `feat: 修改了配置读取逻辑`         | type 应为 `refactor`，subject 非祈使句       | `refactor(config): 提取默认值注入`  |
| `feat: 新增A功能并修复B并升级依赖` | 一个提交做三件事                            | 拆成 3 个提交                     |
| `style: 格式化（顺带改了点逻辑）`   | 混入逻辑改动                                | 格式与逻辑分两次提交              |
| `Feat(API): Add Endpoint.`        | 大写、句号结尾                              | `feat(api): add endpoint`         |

## 9. 工具与自动校验

### commitlint

仓库已提供配置，提交信息不符合规范时会被 `commit-msg` 钩子拦截：

- `commitlint.config.js`：规则定义（type 枚举、subject 长度、header 格式等）；
- `package.json`：`@commitlint/cli`、`@commitlint/config-conventional`、`husky`；
- `.husky/commit-msg`：调用 commitlint 校验本次提交信息。

首次使用：

```bash
npm install          # 安装依赖（会自动注册 husky 钩子）
```

手动校验某条信息：

```bash
echo "feat(api): add endpoint" | npx commitlint
```

**钩子的降级行为**：若未安装依赖（无 `node_modules`），钩子会退化为内置正则校验，
只检查 `type(scope): subject` 的基本形态并给出提示，不会阻塞提交。
如需临时跳过校验（不推荐），使用 `git commit --no-verify`。

### 提交模板（可选）

如需交互式模板，可自行创建 `.gitmessage`（内容即第 2 节格式，`#` 开头的行不会进入最终提交信息），然后启用：

```bash
git config commit.template .gitmessage
```

### 与 CI 的配合

- GitHub Actions 的 `Commit messages` 任务在 PR 事件中检出完整历史，安装根目录依赖后执行 `npm run commitlint -- --from "$BASE_SHA" --to "$HEAD_SHA"`，校验 base 到 PR head 之间的新增提交；真实 merge commit 按 commitlint 默认规则忽略。
- push 到长期分支不重复做提交信息检查；长期分支直接推送时仍需自行保证规范，或后续扩展为检查 push 的 `before..after` 范围。
- 规范化的 type 可直接用于 `git-cliff` / `goreleaser changelog` 生成发布说明。

## 10. 速查表

```
<type>(<scope>): <subject>

feat | fix | docs | style | refactor | perf | test | build | ci | chore | revert
```

- 一行标题，小写 type/scope，祈使句，无句号，≤ 72 字符；
- 破坏性变更：`feat(api)!: ...` + footer `BREAKING CHANGE: ...`；
- 一个提交一件事，格式化和依赖升级单独提交；
- 写到一半发现错了：未推送用 `--amend` / `rebase -i`，已推送用 `revert`；
- 公共分支**禁止** `push --force`。
