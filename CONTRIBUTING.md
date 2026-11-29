# GoPulse 贡献说明

提交说明、PR 描述和自动校验规则统一维护在[CI 与提交规范](tools/ci/CI.md#提交规范)。创建提交或 PR 前请阅读该规范，并使用仓库提供的模板。

- 每项完整改动单独提交，标题遵循 Conventional Commits。
- 提交正文包含非空的背景、改动和验证；PR 正文还需填写影响与风险。
- 验证结果按实际执行情况填写，未执行的检查不得记录为通过。
- 产品版本以根目录 `VERSION` 为准，完整规则见 [版本管理](docs/版本管理.md)。

项目通过源码交付。安装 Go、Node.js、Python、Git 和 Make 后，执行 `make help` 查看构建与验证入口。前端依赖通过 `make -C frontend/web install` 安装。宿主机源码运行前需自行准备依赖；单机容器部署使用根 `compose.yml`，步骤见 [部署说明](deploy/README.md)。仓库不提供压测工具。

## 版本分支与发布

开发分支使用 `develop/x.x.x`。提交完成后继续使用当前分支；分支推送成功后，将其合入本地 `main` 并创建下一开发分支，完整流程见 [推送后的本地分支流程](AGENTS.md#推送后的本地分支流程)。

1. 从本地 `main` 创建开发分支，或继续使用当前开发分支。
2. 在该分支上完成本轮各项改动，提交类型遵循现有提交规范。
3. 每项改动提交前，按提交说明同步产品版本，版本只使用 `x.y.z`。`feat` 升级次版本，`fix`、`perf`、`revert` 升级补丁版本；破坏性标记优先升级主版本，其他类型保持版本。
4. 完成验证后，将代码与版本变化放在同一个 commit 中。可使用 `make version-update MESSAGE_FILE=<提交说明文件>` 提前同步；暂存本次改动后，使用 `make commit MESSAGE_FILE=<提交说明文件>` 自动同步暂存区版本并创建提交。
5. 推送当前开发分支后，先确认推送成功，再切换到本地 `main` 并合入刚推送的分支。合并成功后，从本地 `main` 创建并切换到下一未占用的 `develop/x.x.x` 分支。候选名称从合并后的 `VERSION` 开始；若本地或推送目标远程已存在同名分支，则逐次递增补丁号。新分支仅留在本地，不推送、不设置 upstream，也不修改产品版本。实际发布时按根 `VERSION` 创建版本标签。

历史 `2.6.5` 等阶段编号和已有候选版本记录保留。当前版本不再使用候选后缀，逐次提交的版本变化以根 `VERSION` 为准。版本递增不触发分支重命名，不得覆盖已有分支。推送失败或合并尚未成功时，不创建下一分支。上述流程不包含推送远程 `main` 或通过 PR 合入远程 `main`。

## 目录与模块入口

业务后端位于 `backend/business/`，日志与健康检查使用业务模块内的 `internal/logging` 和 `internal/platform`。用户前端位于 `frontend/web/`，启动与验证步骤见[前端说明](frontend/web/README.md)。CI 和共享构建规则位于 `tools/`。完整目录说明见 [AGENTS.md](AGENTS.md#项目结构)。

`MODULE` 和 `ci:<模块目录>` 标签使用迁移后的完整目录，例如：

```sh
make test MODULE=backend/business
make ci-plan LABELS="ci:backend/business"
```

业务 Go module 名称保持不变。runtimekit 模块及其 CI 标签已移除；基础日志、健康检查和退出管理由标准库与现有业务包实现。旧模块目录参数和旧 CI 标签需要改为新路径。PR 按完整差异自动选择模块，并在检查通过后同步 `ci:*` 标签；所需远端标签由流程按需创建。手动运行仍通过模块标签指定检查范围。根目录保留模块构建、测试和 CI 入口。
