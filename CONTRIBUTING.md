# GoPulse 贡献说明

提交说明、PR 描述和自动校验规则统一维护在[CI 与提交规范](tools/ci/CI.md#提交规范)。创建提交或 PR 前请阅读该规范，并使用仓库提供的模板。

- 每项完整改动单独提交，标题遵循 Conventional Commits。
- 提交正文包含非空的背景、改动和验证；PR 正文还需填写影响与风险。
- 验证结果按实际执行情况填写，未执行的检查不得记录为通过。
- 产品版本以根目录 `VERSION` 为准，完整规则见 [版本管理](docs/版本管理.md)。

项目通过源码交付。安装 Go、Node.js、Python、Git 和 Make 后，执行 `make help` 查看构建与验证入口。前端依赖通过 `make -C frontend/web install` 安装。宿主机源码运行前需自行准备依赖；单机容器部署使用根 `compose.yml`，步骤见 [部署说明](deploy/README.md)。仓库不提供压测工具。

## 版本分支与发布

开发分支使用 `develop/<VERSION>`，其中版本来自该分支最新提交的根 `VERSION`。完整流程见 [提交、分支与远程合并流程](AGENTS.md#提交分支与远程合并流程)。

1. 在开发分支完成改动，准备包含背景、改动和验证的提交说明。
2. 按提交类型同步产品版本。`feat` 升级次版本，`fix`、`perf`、`revert` 升级补丁版本；破坏性标记优先升级主版本，其他类型保持版本。
3. 完成必要验证，暂存本次改动，再使用 `make commit MESSAGE_FILE=<提交说明文件>` 同步暂存区版本并创建提交。
4. 提交成功后，工具将当前开发分支改名为 `develop/<VERSION>`；版本未变化时保留名称。目标本地分支已存在时，提交前检查停止，需先处理冲突。不得通过递增分支号绕开冲突。
5. 用户要求推送时，执行 `git push -u origin develop/<VERSION>`。远程 CI 验证完整分支差异及前端，创建或复用 PR，并在检查通过且满足分支保护要求后自动合入远程 `main`。
6. 推送后继续使用当前分支。下一次提交按自身的产品版本同步名称。只有远程合并完成后，才可获取远程更新并快进本地 `main`。

分支改名时会清除旧名称的 upstream，下次推送必须明确指定目标。推送不得覆盖远程已有的不同历史。旧远程分支和历史记录保留；需要删除时另行处理。实际发布时才按根 `VERSION` 创建版本标签。历史 `2.6.5` 等阶段编号和已有候选版本记录不变。

## 目录与模块入口

业务后端位于 `backend/business/`，日志与健康检查使用业务模块内的 `internal/logging` 和 `internal/platform`。用户前端位于 `frontend/web/`，启动与验证步骤见[前端说明](frontend/web/README.md)。CI 和共享构建规则位于 `tools/`。完整目录说明见 [AGENTS.md](AGENTS.md#项目结构)。

`MODULE` 和 `ci:<模块目录>` 标签使用迁移后的完整目录，例如：

```sh
make test MODULE=backend/business
make ci-plan LABELS="ci:backend/business"
```

业务 Go module 名称保持不变。runtimekit 模块及其 CI 标签已移除；基础日志、健康检查和退出管理由标准库与现有业务包实现。旧模块目录参数和旧 CI 标签需要改为新路径。PR 按完整差异自动选择模块，并在检查通过后同步 `ci:*` 标签；所需远端标签由流程按需创建。手动运行仍通过模块标签指定检查范围。根目录保留模块构建、测试和 CI 入口。
