# 模块 CI

旧工作流和旧 CI 脚本已移除。`.github/workflows/ci.yml` 负责 Go 模块检查、提交规范和分支名校验、前端检查汇总及 PR 自动合并。它调用 `.github/workflows/frontend.yml` 验证用户前端。不自动删除分支、预热缓存或发布。

## 什么时候运行

- 所有分支的 `push` 都会运行，包括直接推送 `main`。不监听标签推送；分支删除事件跳过检查任务。
- PR 创建、更新、重新打开、修改标题或正文、添加或移除标签时运行；模块测试使用 GitHub 生成的合并版本，提交规范检查使用 PR 的实际提交。
- 手动运行必须输入模块标签，支持逗号或空格分隔，不再默认全量检查。
- 不监听 `merge_group`，不支持合并队列检查。
- 同一种事件下，同一个 PR 或分支有新任务时，取消旧任务；每个任务有独立超时。同一分支已有 PR 时，推送会分别产生 push 和 PR 检查。

## 自动创建与合并 PR

非默认分支 push 的 `CI result` 通过后，工作流向仓库当前默认分支创建 PR。默认分支推送、标签推送、分支删除、PR 事件和手动运行均不创建 PR。push 检查失败或取消时，也不创建 PR。

- 同一来源分支和目标分支已有开放 PR 时，复用该 PR，保留人工修改的标题、正文和非 `ci:*` 标签。已关闭或已合并的 PR 不参与复用；后续 push 有新的文件改动时可以创建新 PR。
- 分支相对默认分支没有新增提交，或没有文件改动时，跳过创建。
- 创建前核对来源分支的最新 SHA。分支已删除或已有新提交时，跳过旧任务，由新 push 的检查结果决定是否创建 PR。
- PR 标题使用 `chore(repo): 合并 <分支名>`。正文包含背景、部分提交摘要、本次 push 的 CI 运行链接，以及自动合并范围和影响说明。维护者需按最终改动补充兼容性、迁移及回滚要求；自动生成的验证记录只代表该次 push 检查的范围。
- 创建或复用 PR 后，按整个分支相对默认分支的差异同步 `ci:*` 标签。PR 事件的检查通过后，也按该 PR 的实际目标分支同步标签。同步会添加缺少的标签并移除已不匹配的 `ci:*` 标签，保留其他标签；所需仓库标签不存在时自动创建。人工添加的 `ci:*` 标签也会在后续同步时按差异更新。
- 标签同步与创建 PR 均要求 `CI result` 通过；检查失败或取消时不写入标签。fork PR 仍自动计算模块范围，但不执行标签写入。

模块检查与前端任务保持只读权限。`auto_pr` 任务使用 `contents: read` 和 `pull-requests: write` 创建 PR 及同步标签。`auto_merge` 任务在 `CI result` 和 PR 管理任务均成功后，使用 `contents: write` 和 `pull-requests: write` 合并 PR。这两个写入任务均不检出分支或执行项目脚本，只运行工作流内联的 GitHub API 调用。API 操作失败时，任务失败并记录原因。

自动合并仅处理同仓库、名称符合 `develop/x.y.z` 且目标为默认分支的 PR。合并前重新读取 PR，核对当前 head SHA 与本次已验证提交一致；草稿、关闭的 PR、合并冲突和已变化的 head 均跳过。PR 状态为 `clean` 或 `unstable` 时，使用指定 head SHA 的 merge API，由 GitHub 分支保护检查必需的 CI 和评审条件；`unstable` 不走 GitHub 会拒绝的启用 auto-merge 接口。状态为其他待处理状态时，启用 GitHub 原生 auto-merge 等待条件满足。使用 merge commit 保留逐次提交的版本记录，不绕过分支保护。其他分支仍可自动创建 PR，但不自动合并。

该流程使用内置 `GITHUB_TOKEN`，不需要新增 secret。仓库需在 Settings → Actions → General → Workflow permissions 中启用 **Allow GitHub Actions to create and approve pull requests**；组织策略也必须允许此操作。自动合并还需启用仓库的 **Allow auto-merge**，允许 merge commit，并将 `CI result` 设置为默认分支的必需检查。配置说明见 [GitHub Actions 仓库设置](https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/enabling-features-for-your-repository/managing-github-actions-settings-for-a-repository)。

按 GitHub 当前规则，由 `GITHUB_TOKEN` 创建 PR 所产生的 `opened` 工作流会等待人工批准。若 PR 页面显示 **Approve workflows to run**，具有仓库写权限的维护者需批准运行。后续人工修改 PR 或标签仍按上述事件规则触发检查。相关限制见 [GITHUB_TOKEN 事件规则](https://docs.github.com/en/actions/concepts/security/github_token#when-github_token-triggers-workflow-runs)。

## 按事件选择模块

支持的 Go 模块来自根 Makefile 的 `GO_MODULES`。`NPM_MODULES` 注册 `frontend/web`，供本地模块命令使用；前端由可复用的 `.github/workflows/frontend.yml` 检查，不进入 Go 模块选择矩阵，但其结果属于 `CI result`。

### 分支推送

`push` 没有 PR 标签。非默认分支使用共同祖先到来源分支 HEAD 的完整差异选择模块，与 PR 标签计划一致，避免只验证最后一次推送而漏掉该分支此前的改动。公共 CI 文件变化时检查全部 Go 模块。

默认分支推送及 `modules.py plan` 的 push 事件计划按以下规则选择模块：

- 普通推送比较事件中的 `before` 与 `after` 两个版本，选择文件直接所属的 Go 模块。一次推送中的多个提交、文件删除及跨模块移动都会计入；强制推送也比较两个版本的完整文件树，不使用共同祖先缩小范围。
- 新分支的 `before` 为全零 SHA，或旧 SHA 在检出历史中不可用时，检查全部已注册 Go 模块。无法解析新 SHA 或事件字段无效时，计划失败。
- 根 `Makefile`、`.golangci.yml`、`.conventional-commits.json`，以及 `.github/workflows/`、`tools/make/`、`tools/ci/` 中的非文档文件变化时，检查全部已注册 Go 模块。
- 其他变化只选择文件直接所属的模块，不自动增加依赖或使用方。例如修改 `backend/business/internal/platform/` 的 Go 代码时，检查所属的 `backend/business` 模块；需要验证其他模块时，通过手动运行指定。
- 文档、前端和未归属 Go 模块的其他文件不选择模块任务。若没有选中任何模块，CI 工具测试和提交规范检查仍然运行。文档包括 `docs/` 下的文件、扩展名为 `.md`、`.rst`、`.adoc` 的文件和根目录 `LICENSE`。

### PR 自动选择

PR 比较目标分支和来源分支的共同祖先到来源分支 HEAD 的完整差异，不只比较最后一次 push，也不计入目标分支独有的修改。模块检查仍使用 GitHub 生成的合并版本。

- 选择文件直接所属的 Go 模块；文件删除和跨模块移动也计入。读取完整 Git 差异，不受 GitHub 文件列表 API 的单页或文件数量限制。
- 公共 CI 文件变化时检查全部 Go 模块，公共文件范围与 push 规则相同。
- 仅文档、前端或未归属 Go 模块的其他文件变化时，不运行模块任务，标签为 `ci:none`。CI 工具测试和提交规范检查仍运行。
- 标签反映自动计算的范围，不再作为 PR 检查的输入。缺少标签、旧标签或人工设置 `ci:none` 都不会缩小检查范围；同步标签不会改变已计算的模块计划。
- 不自动扩展依赖或使用方。需要检查未直接变化的模块时，手动运行并指定对应模块标签。
- base 或 head SHA 无效、提交不可读取或无法计算共同祖先时，计划失败，不按空差异跳过检查。

可在本地查看整个分支的自动计划及标签：

```sh
python3 tools/ci/modules.py pr-labels --base-ref origin/main
```

### 手动运行

手动运行使用输入的 `ci:<模块目录>` 标签，不按路径补齐或扩大模块范围：

- `ci:backend/business`：只运行业务系统的检查、构建和单测。
- 多个模块标签：只运行这些模块，不增加其他模块。
- 根 Makefile、CI、公共配置变化：仍只运行贴了标签的模块，不自动全量检查。
- `ci:none`：明确不运行模块任务，适合仅前端、文档等改动；CI 工具测试和提交规范检查仍然运行。
- 没有模块标签也没有 `ci:none`、存在未知 `ci:` 标签、或 `ci:none` 与模块标签混用：选择失败，最终 CI 失败。

普通的 `bug`、`documentation` 等标签不参与模块选择。自动流程按需创建仓库标签；手动运行直接校验输入名称，无需先在 GitHub 创建标签。全部合法名称可以查看：

```sh
make list-ci-labels
```

Go 模块任务只选择和验证模块，不执行真实环境集成或容器运行。可复用前端工作流执行隔离的浏览器流程验证；真实环境联调与容器运行仍需单独执行。

## 每个模块检查什么

每个被选中的 Go 模块运行三个独立并行任务，同一套命令可以在本地执行：

```sh
make ci-check MODULE=backend/business  # gofmt、go vet、golangci-lint
make ci-test MODULE=backend/business   # go test -race -count=1 ./...
make ci-build MODULE=backend/business  # 模块构建
```

用户前端位于 `frontend/web/`。模块 CI 每次调用可复用前端工作流，执行 `npm ci`、单元测试、类型检查、生产构建和 Chromium 浏览器流程验证，不再通过路径过滤跳过前端。浏览器验证使用隔离的接口 fixture，不写入真实业务环境。前端失败、取消或意外跳过时，`CI result` 失败。前端工作流也保留独立手动运行入口。

```sh
make -C frontend/web install
make check MODULE=frontend/web
make test MODULE=frontend/web
make build MODULE=frontend/web
```

前端依赖使用模块的 `install` 入口。

根 Makefile 分发到各模块 Makefile。`tools/ci/toolchains.json` 固定 Go lint 工具的版本和校验和。`make lint-tool` 通过 `tools/ci/lint_tool.py` 安装该工具。lint 不使用旧 CI 的基线豁免；发现问题会直接失败。

`ci-*` 命令使用 `.run/ci/go.work`，确保共享 Go 代码来自当前检出目录。不会覆盖开发者根目录的 `go.work`，也不会修改各模块的 `go.mod`。

`make ci-tools` 需要 Python 3 和 Node.js；自动创建 PR 的回归测试通过模拟 API 执行实际工作流脚本，不会访问远端或创建 PR。

查看指定标签的计划和复现完整模块检查：

```sh
make ci-tools
make ci-plan LABELS="ci:backend/business"
make ci-plan LABELS=ci:none
make ci-check MODULE=backend/business
make ci-test MODULE=backend/business
make ci-build MODULE=backend/business
```

`ALL=1` 不再支持。`make ci-plan BASE_REF=origin/main` 保留为本地差异工具：比较共同祖先到 HEAD，只选择直接变动的 Go 模块，不扩展依赖、不对公共文件全量兜底。GitHub 工作流通过事件数据选择模块，不使用这个本地入口；push 的比较范围和公共配置规则见上文。尚未提交的修改可以直接用 `MODULE=...` 运行检查。

## 合并门禁

自动合并要求在 GitHub 分支保护中将固定的 `CI result` 设置为必需检查，并要求分支在合并前保持最新。它要求模块选择、提交规范、开发分支名和前端检查成功，且选中的 Check、Test、Build 全部成功；失败、取消、意外跳过都会失败。PR 或 push 自动计算后未选中模块，或手动运行显式使用 `ci:none` 时，允许模块任务正常跳过。

旧的必需检查名如果仍在仓库设置中，需要核对后移除或替换。仓库设置须保留已有评审和会话解决要求；CI 不修改保护规则，不使用管理员绕过选项。GitHub 原生自动合并按必需检查和评审要求等待，见 [GitHub 自动合并说明](https://docs.github.com/en/pull-requests/how-tos/merge-and-close-pull-requests/automatically-merging-a-pull-request)。

## 提交规范

采用 [Conventional Commits 1.0.0](https://www.conventionalcommits.org/en/v1.0.0/)，项目类型固定在 `.conventional-commits.json`：`build`、`chore`、`ci`、`feat`、`fix`、`perf`、`refactor`、`revert`、`style`、`test`，统一小写。

产品版本只使用 `x.y.z`。每个 commit 按 `.conventional-commits.json` 的 `versioning` 规则递增一次：破坏性标记升级主版本，`feat` 升级次版本，`fix`、`perf`、`revert` 升级补丁版本，其他类型保持版本。各产品版本字段必须随同一提交同步，完整操作见 [版本管理](../../docs/版本管理.md)。

不得单独创建 `docs` 类型的 commit。文档修改必须随对应改动一并提交，标题使用对应改动的类型，例如 `feat`、`fix` 或 `ci`。本地提交钩子和 CI 均拒绝新提交的 `docs:`、`docs(scope):` 及带 `!` 的形式；PR 标题也不得使用 `docs`。校验按标题中的类型判断，不根据文件路径识别纯文档改动。

标题格式为 `type(scope)!: description`，scope 和 `!` 可省略，描述可用中文或英文。破坏性改动使用 `!` 或 `BREAKING CHANGE: 描述`（也支持 `BREAKING-CHANGE`），说明兼容性变化和迁移要求。例如 `fix(frontend): 等待发帖后的路由跳转`、`ci: rebuild module-based checks`。

### Commit 正文

一个 commit 描述一项完整改动。标题与正文之间空一行，正文固定包含三个非空部分；小改动可以每部分各写一句，不省略章节。

- `背景：`：说明问题、触发条件或改动原因。
- `改动：`：说明具体改动和行为变化。
- `验证：`：记录实际执行的命令及结果，必要时补充人工检查。

也支持英文标签 `Background:`、`Changes:`、`Validation:`，以及 Markdown 标题形式（例如 `## 背景`）。以下是假设修复已完成、测试已通过时的写法，不代表本规范修改执行过这些业务测试：

```text
fix(backend): 避免重复点赞导致计数增加

背景：
同一用户重复点赞时，帖子点赞数可能重复增加。

改动：
- 已点赞时直接返回成功。
- 仅在新增点赞记录成功后更新计数。

验证：
- 新增重复点赞测试，确认点赞数只增加一次。
- 在 backend/business 目录执行 go test ./...，通过。
```

验证必须如实填写。没有运行测试时写“未执行：具体原因”；不适用时说明原因和已做的检查，例如“未执行产品测试：仅修改文档，已人工核对命令和链接”。不要预填“通过”，也不要把计划运行的命令写成已执行结果。

### PR 描述

PR 标题使用相同的标题格式。正文汇总 PR 的最终改动，使用以下四个非空章节，不必逐条重复 commit 历史：

```markdown
## 背景
说明问题、触发条件和预期行为。

## 改动
说明本次交付的最终行为和主要改动。

## 验证
填写实际执行的命令及结果；未执行或不适用时说明原因。

## 影响与风险
说明影响范围、兼容性，以及迁移、部署或回滚要求。
无额外要求时，也需要明确说明。
```

英文对应标题是 `Background`、`Changes`、`Validation`、`Impact and risks`。验证部分遵循与 commit 相同的真实性要求。

### 模板与校验

- [`.gitmessage`](../../.gitmessage) 提供 commit 模板；[PR 模板](../../.github/pull_request_template.md) 在 GitHub 创建 PR 时提供正文结构。模板提示均为注释，需填写实际内容。
- 运行 `make hooks-install` 安装提交钩子并设置当前仓库的 commit 模板；之后不带 `-m` 的 `git commit` 会打开模板。`commit-msg` 钩子检查提交说明、暂存区产品版本及本地分支名称冲突；版本漏更或不一致时拒绝提交。提交成功后，`post-commit` 同步开发分支名；推送前，`pre-push` 校验本地和远程目标名称均与提交中的版本一致。`make commit MESSAGE_FILE=<提交说明文件>` 会先同步暂存区版本，再创建提交；需要更新的版本文件有未暂存修改时，命令会失败，且不会覆盖这些修改。克隆到新目录后需重新安装。安装不会覆盖已有的其他 hook 路径或 commit 模板。
- `git commit -m` 不会自动带出模板，仍需填写完整正文；本地钩子始终检查新提交的三个部分。
- `make check-commits MESSAGE_FILE=/path/to/message.txt` 检查一份提交说明；`make check-commits BASE_REF=origin/main` 检查分支新增提交。
- `make check-version-files` 检查工作区产品版本一致性；`make check-versions BASE_REF=origin/main` 检查分支新增提交的版本递增。CI 的 Conventional Commits 作业同时检查提交规范、产品版本及开发分支名与来源提交版本的一致性，`ci:none` 不跳过这些检查。
- CI 检查新增提交；PR 事件还检查 PR 标题和正文，修改 PR 标题或正文会重新触发校验。push 检查 `before` 到 `after` 的全部新增非 merge 提交。新建功能分支或其旧 SHA 不可用时，优先排除 `origin/<默认分支>` 已接受的历史；默认分支不可用时，检查 `after` 可达历史中受提交规范约束的提交。默认分支自身的推送不会用自身的新版本排除提交。缺少章节、空章节、仅含注释、`TODO`、`TBD`、`待补充` 等占位内容会失败。放在代码块或 HTML 注释中的章节示例不能代替实际章节。
- 校验检查结构和非空内容，不判断测试结果是否真实。模块测试结果仍由对应 CI 任务验证；人工检查和未执行原因由评审核对。

标题规则仍从配置中的 `legacy_ref`（`2c4d661`）之后生效。新增正文规则从 `body_required_after`（`5accf0b`）之后生效：该提交及其已有祖先保留原正文，之后的新提交必须填写三个部分。新增正文生效点不改变原有标题检查范围；两个生效点都不能移动来豁免后续提交。

禁止独立 `docs` 提交的规则从 `docs_forbidden_after`（`c5107e24`）之后生效。该提交及其祖先中的 `docs` 提交保留原类型，仍接受原有标题和正文检查；其他新增提交均受新规则约束，包括分叉分支上的提交。此生效点固定，不得移动来豁免后续提交。本地提交钩子和 PR 标题立即使用新规则。

真实 merge commit 豁免，但普通提交仅写成 `Merge ...` 不会被放行。`--no-verify` 只能绕过本地钩子，push、PR 和手动运行中的 CI 仍会拦截不合规的新提交。PR 正文使用当前规则，直接推送 main 也会触发本工作流。
