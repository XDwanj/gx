# Query pipeline 重构与 decide 模块

Status: ready-for-agent

## Problem Statement

gx 的使用者（AI agent）和本仓库的维护者都在为同一个设计缺陷付账：命令面和查询层从未按领域建模，而是边长边贴。可观察的问题有四个：

1. 命令面有低价值重复。`gx callees` 回答"F 调用了谁"，但同一信息读 F 的函数体（`gx definition`）就能得到；`references` 回答"谁用了 X"已覆盖调用关系查询的主力场景。`gx tree` 是 AI 调用树的展示命令，价值撑不起它占据的实现和维护成本。
2. 分页元数据只以人类可读的 hint 打到 stderr，JSON/TOON 输出里没有，agent 无法机器化地翻页。
3. AI 消歧（aifilter）以 `AIOptions.DefineIn` 字段寄生在每个命令的 Options 里，每种命令有一份自己的候选转换和过滤代码，prompt 靠 command 字符串区分，缓存和限流散在查询层。它读起来像补丁，因为它就是补丁。
4. flag 面互相重叠：`--limit`、`--offset`、`--all` 三个 flag 表达一个分页维度，`--all` 隐式覆盖 `--limit`；环境变量叫 `GX_OPENAI_*`，但用户接的可能是 OpenRouter。测试基础设施被删除后需要重建，而旧 fixture 矩阵（467 个文件）维护成本过高，不应恢复。

本次设计不考虑向后兼容：目标是收敛出正确的命令面和内部结构，不是给旧契约留桥。

## Solution

命令面收敛到四件查询工具：`overview`（结构）、`symbols`（找符号）、`definition`（读定义体）、`references`（查引用）。删除 `callees` 和 `tree`。

把隐式流水线显式化：每个命令收敛为 `Query(intent, scope) → 候选集 → Decide(可选裁决) → 分页+输出` 的同一条路径。`Intent`、`Scope`、`Page` 成为查询层的领域类型，取代目前五个雷同的 Options 结构。AI 从"命令 Options 里的一个字段"提升为一等模块 `decide`：输入意图和候选集，输出裁决结果。

查询结果统一为 `{rows, page}` 信封，`page` 携带 `total`、`offset`、`next_offset`、`out_of_range`。分页 flag 收敛为 `--limit <N|all>` 加 `--offset`。provider 配置改名为 `GX_AI_*`，OpenRouter 等 OpenAI 兼容端点只是 base URL 配置，不需要新代码。

测试只保留单元测试：在包公开 API 这个 seam 上驱动行为断言，源码以字符串或临时目录内联提供，不重建 `tests/` fixture 树。

## User Stories

1. 作为使用 gx 的 AI agent，我想让查询结果在 stdout 里携带 `page` 元数据（total、offset、next_offset），这样我不解析 stderr 文本也能判断还有没有下一页。
2. 作为 AI agent，我想在 `--json` 和默认 TOON 两种输出里拿到同样的 `{rows, page}` 结构，这样我的解析逻辑不用分流。
3. 作为 AI agent，我想让 `--offset` 超出结果总数时得到 `page.out_of_range` 信号，这样我能区分"查完了"和"查错了"。
4. 作为 AI agent，我想用 `--limit all` 表达"返回全部"而不是另一个互斥 flag，这样分页只有一个入口。
5. 作为 AI agent，我想让命令面只有 overview、symbols、definition、references 四种查询，这样我不用在功能重叠的命令之间做选择。
6. 作为 AI agent，当我想知道"F 调用了谁"时，我用 `gx definition` 读 F 的函数体得到答案，而不是依赖一个独立的 callees 命令。
7. 作为 AI agent，我想用 `--define-in <file>` 指定"我要的定义在这个文件里"，由 decide 模块裁决全局候选中哪些与它指向同一声明，这样重名符号能被消歧。
8. 作为 AI agent，我想在 symbols、definition、references 三个命令上使用一致的 `--define-in` 语义，这样我不用记每种命令的特殊规则。
9. 作为 AI agent，我想让 decide 的请求结果按 provider 加请求内容哈希缓存，这样重复查询不重复烧 token。
10. 作为运维 gx 的用户，我想通过 `GX_AI_BASE_URL`、`GX_AI_API_KEY`、`GX_AI_MODEL` 配置任何 OpenAI 兼容端点（包括 OpenRouter），这样换 provider 不需要等版本发布，变量名也不谎称 provider 身份。
11. 作为运维用户，我想在缺 API key 或 base URL 时得到明确报错而不是静默跳过 AI 裁决，这样我不会误以为消歧生效了。
12. 作为仓库维护者，我想让 `gx callees`、`gx tree` 连同它们的 cmd 接线、Service 方法、行类型、AI plumbing、`internal/language` 的 callee 抽取一起消失，这样命令面每保留一件都有理由。
13. 作为仓库维护者，我想让每个查询命令走完 scope、候选、decide、分页、输出这条显式路径后只保留自己的差异，这样加一个命令不用复制粘贴整条流水线。
14. 作为仓库维护者，我想让 `Intent`、`Scope`、`Page` 作为领域类型贯穿所有查询方法，取代目前五个雷同的 Options 结构，这样签名本身就说明命令需要什么。
15. 作为仓库维护者，我想让 `internal/query` 按职责拆成多个文件（scope 过滤、各命令、decide 调用、行类型与输出），这样单文件不再膨胀到无法导航。
16. 作为仓库维护者，我想让 `Runtime` 这个只持有 `Query *Service` 的透传层消失，cmd 直接持有 Service，这样少一层无信息跳转。
17. 作为仓库维护者，我想让 AI 相关的 prompt 构建、候选转换、缓存、限流全部收在 decide 模块内部，这样查询层不再出现 AI plumbing。
18. 作为仓库维护者，我想让 decide 的限流（并发上限）作为模块内部状态存在而不是全局 channel，这样它的生命周期跟着实例走。
19. 作为仓库维护者，我想让 `Service` 的 stdout、stderr 可通过构造注入，这样单元测试能断言真实输出而不是去捕获进程级 fd。
20. 作为仓库维护者，我想让新增的 decide 接口保持"一次调用裁决一组候选"的批量形状，这样不引入 per-candidate 调用的 token 成本。
21. 作为仓库维护者，我想让公共 CLI 契约变化时 README、skill.md、--help 同步更新，这样文档不骗人。
22. 作为仓库维护者，我想让单元测试覆盖各语言 symbol kind 归一化这个核心契约，这样 tree-sitter query 改动会被测试拦住。
23. 作为仓库维护者，我想让单元测试覆盖索引的增量更新行为（mtime 变化触发重解析），这样缓存正确性有防线。
24. 作为仓库维护者，我想让分页逻辑（total、next_offset、越界）有纯函数表驱动测试，这样边界条件一目了然。
25. 作为仓库维护者，我想让 decide 模块的响应解码有单元测试（fake HTTP provider），这样 OpenRouter 接入不靠真烧 token 验证。
26. 作为仓库维护者，我想让输出层对 `{rows, page}` 信封的 TOON、JSON 编码有测试，这样两种格式不发散。

## Implementation Decisions

- 删除 `gx callees`：cmd 接线、Service.Callees、CalleesOptions、CalleeRow、calleeTextRow 全部移除；`internal/language` 的 Callee、FindCallees、SupportsCallees、extractCallTarget 以及每种语言 Config 里的 CallNodeTypes 一并删除；aifilter Candidate 的 callee 字段随之消失。"F 调用了谁"的覆盖路径是 `gx definition` 读函数体。
- 删除 `gx tree`：cmd 接线、Service.Tree、全部 walk 方法、TreeOptions/TreeRow/TreeResult/TreeOutputNode/treeBuildNode/treeWalkState 等类型、tree 专用 AI 调用（tree-out、tree-in prompt 分支、resolveAIMatch、treeTargetForMatch）全部移除。这是决定削减的功能，不保留任何残桩。
- 流水线显式化：`internal/query` 的 Service 收敛为编排者。每个命令方法的固定步骤为：解析 scope、收集候选、（可选）decide 裁决、分页、输出信封。共享步骤提取为包内私有 helper，不新建抽象层。
- 领域类型取代 Options 结构（决策要点，以类型形式表达）：

    ```go
    type Intent struct {            // 用户在找哪个符号
        Name      string           // glob
        Kind      *SymbolKind
        DefinedIn string           // 目标定义所在文件；非空则启用 decide
    }

    type Scope struct {             // 在哪个代码范围内找
        Targets []string
        Include []string
        Exclude []string
    }

    type Page struct {
        Limit  int                  // 0 表示 all
        Offset int
    }
    ```

    命令签名收敛为 `Symbols(Intent, Scope, Page)`、`Definition(Intent, Scope, Page, maxLines)`、`References(Intent, Scope, Page, unique)` 这类形状；`overview` 保留自己的 path 参数形状。五个 Options 结构和 AIOptions 删除。

- 删除 `Runtime` 类型：cmd 包直接持有 `*query.Service`。构造函数返回 `*Service`，io.Writer（stdout、stderr）随构造注入，取代目前硬编码的 `os.Stdout`、`os.Stderr`。`internal/app` 的 `NewQuery` 同步收窄。
- `internal/aifilter` 重构为 `internal/decide`：模块承载 Intent（decide 侧的请求意图）、Candidate、Verdict 领域类型、OpenAI 兼容 client、prompt 构建、selected_ids 解码、SQLite 缓存、并发限流。对外类型改名为 decide 语义。
- decide 接口形状（决策要点，以类型形式表达）：

    ```go
    type Decider interface {
        ProviderID() string
        Decide(ctx context.Context, req Request) (Verdict, error)
    }

    type Request struct {
        Intent     Intent           // command、name、target（含 defined-in 约束与调用上下文）
        Candidates []Candidate
    }

    type Verdict struct {
        SelectedIDs []string
    }
    ```

    裁决保持批量形状：一次调用返回被选中的 candidate ID 集合，不引入 per-candidate 评分。调用方为 symbols、definition、references 三个命令。

- `--define-in` 语义不变：它是 Intent 的 defined-in 约束，同时是 decide 的唯一开关。不改名、不新增开关 flag。
- flag 收敛：`--all` 删除，`--limit` 改为接受 `<N|all>`，`--offset` 保留。默认值仍按命令区分（definition 5、symbols 100、references 50、overview 不限）。
- 环境变量改名：`GX_OPENAI_API_KEY`、`GX_OPENAI_BASE_URL`、`GX_OPENAI_MODEL` 改为 `GX_AI_API_KEY`、`GX_AI_BASE_URL`、`GX_AI_MODEL`，报错文案同步。不引入 OpenRouter 专有概念。
- 输出信封：symbols、definition、references、overview 的列表输出从裸数组改为 `{rows, page}`：

    ```diff
    -[{"file":"a.go","line":1,"name":"F"}, ...]
    +{"rows":[{"file":"a.go","line":1,"name":"F"}, ...],
    + "page":{"total":237,"offset":0,"next_offset":50}}
    ```

    `next_offset` 为 0 或省略表示无下一页；offset 越界时 `page` 给出 `out_of_range: true`。TOON 与 JSON 输出同一结构。本契约变更不留兼容路径。
- stderr 回归本职：分页 hint、debug 进度继续走 stderr；凡是 agent 需要机器消费的字段一律进 stdout 信封。
- `internal/query` 文件拆分（移动优先于改写）：scope、glob 过滤一个文件、每命令一个文件、decide 调用一个文件、行类型与信封一个文件、分页一个文件。`Service` 方法体只做编排。
- 限流收进 decide：全局 `treeAIRequestLimiter` 随 tree 删除自然消失；若 decide 仍需限流，作为模块实例状态存在。
- 文档同步：README、README.zh-CN、skill.md、--help 中 callees、tree、`--all`、`GX_OPENAI_*` 的描述全部按新契约重写。
- 实施顺序（先减后加）：1) 删 callees、tree 及全部关联代码；2) 删 Runtime 透传层、Service 注入 writer；3) runtime.go 纯移动拆文件、Options 收敛为 Intent/Scope/Page；4) aifilter 重构为 decide 加环境变量改名；5) 输出信封加 page meta、flag 收敛；6) 单元测试补齐；7) 文档同步。

## Testing Decisions

- 测试粒度：只做单元测试，不恢复 `tests/` fixture 目录和 CLI 端到端矩阵。源码输入用内联字符串或 `t.TempDir()` 临时文件，不落盘成 fixture。
- Seam：最高可用 seam 是各包的公开 API。Service 输出通过构造注入的 io.Writer 断言；decide 通过 `httptest.Server` 假 provider 断言请求载荷与被选中结果的可观察行为，不断言 prompt 文本本身（prompt 是实现细节）。
- 测试什么行为：语言层 `ParseAndExtract`、`FindReferences` 的 kind 归一化契约（输入源码字符串，断言抽出的 symbol 名字、kind、行号）；`internal/index` 的增量更新与 ignore 作用域规则；分页的 total、next_offset、越界边界；`{rows, page}` 信封的 JSON、TOON 编码；decide 的 selected_ids 解码、非法 ID 报错、缓存命中不再发请求。
- 不测什么：Cobra flag 解析的排列组合、错误消息措辞、内部 helper 调用顺序、golden 文件逐字节比对。
- Prior art：被删掉的 `internal/` 各包测试就是同形态单元测试，按"断言契约而非实现"的标准有选择地恢复其价值部分；fixture harness 不恢复。

## Out of Scope

- `gx callees`、`gx tree` 功能的任何形式复活（AI 调用树、出调用列表都砍掉）。
- 新增语言 grammar 或扩充各语言 kind 覆盖。
- cursor-based 分页、向后兼容层、旧 flag 别名。
- per-candidate 的 AI 评分、置信度模型、非 OpenAI 兼容的 provider 协议（Anthropic 原生 API 等）。
- references 的索引化预计算等性能改造。
- MCP server、IDE 集成等新分发渠道。
- GLOSSARY.md、docs/adr/ 的补建（按仓库约定由 domain-modeling 流程懒创建）。

## Further Notes

- 此前讨论中确认的架构事实：索引只存 symbol（SQLite 每文件一行 symbols_json，按 mtime 增量），references 均查询时现算；本次重构不改变该策略。
- callees 删除的判定依据：references 回答"谁在用 X"覆盖调用关系的主力查询方向；"F 调用了谁"用 `gx definition` 读 F 函数体即可回答，独立命令没有增量信息。
- tree 此前强制要求 `--define-in` 且是 decide 的最大调用方；删除 tree 后 decide 只服务三个消歧场景，复杂度大幅下降。
- mermaid 注意：本机 mmdc 渲染器对含 `[]` 的未加引号标签、`<br/>`、超长 CJK 标签会失败；文档中的图保持标签加引号且短。
- `internal/skill/skill.md` 有未提交改动，实施时注意保留。
- 工作区尚有 485 个已删除测试文件未提交（`git rm` 已 stage），本 spec 的单元测试重建是在这个基线上新增，不是恢复。
- 仓库规则文件已从 CLAUDE.md 切换为 AGENTS.md（仅含 tracker/skill 约定）；旧 CLAUDE.md 中的 gx tree 等规则随文件删除自然失效。

## Comments

- 2026-11-17 实施完成：callees/tree 及关联代码全删；Intent/Scope/Page 取代 Options；decide 模块落地（Decider 接口、SQLite 缓存、实例限流、GX_AI_*）；`--limit <N|all>`；`{rows,page}` 信封全命令全格式统一（含 definition TOON 与 overview 多目标 TOON，评审后补齐）；单元测试 6 个文件，`make test` 与 CI test job 保留；`--define-in` 缺 `--name` 在三命令前置报错；README/README.zh-CN/skill.md 已同步。评审修复：filterXxxWithDecide 的 command 参数内化、`filterBySelection` 泛型消重、`validateSelectedIDs` 单点校验、`buildService` 收窄为双返回值。`golangci-lint run ./...` 0 issues，`go test ./...` 全过。
