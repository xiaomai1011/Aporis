# 架构与目录说明

`pedagogy-harness` 采用“纯 Go 核心 + MyGo Native UI 桌面壳 + 插件规则”的分层结构，所有学习资料与记录默认留在本机。

## 目录结构

```text
.
├── agent.md                  # 默认 Agent 行为规范（原文依据、核实、防泄题、客观评估）
├── core/                     # 纯 Go 核心业务包
│   ├── engine/               # 应用元信息与 agent.md 规范加载
│   ├── context/              # 会话与学习上下文状态
│   ├── ingest/               # 资料导入、解析与规范化
│   ├── knowledge/            # 知识库、原文索引与出处定位
│   ├── pedagogy/             # 学习流程、题目、分级提示与评估策略
│   ├── guardrail/            # 防泄答案、边界与安全护栏
│   ├── grounding/            # 原文依据校验与事实核实
│   ├── memory/               # 学习记忆、错误记录与复盘
│   ├── llm/                  # 模型接入与调用适配
│   └── plugin/               # 插件加载与自定义规则扩展
├── desktop/                  # MyGo Native UI 桌面客户端
├── cmd/harness-cli/          # 命令行评测与 doctor 自检入口
├── plugins/                  # 内置特色策略配置包与社区插件
├── docs/                     # 设计文档
└── bin/                      # 本地编译产物（不入库）
```

## core/ 子模块职责

- `core/engine`：导出 `AppName`、`AppVersion`、`DefaultAgentSpecPath` 与 `LoadAgentSpec`，供桌面端与 CLI 复用。
- `core/context`：一次学习会话的上下文、用户输入与状态流转。
- `core/ingest`：读取并解析导入资料，产出可溯源的结构化内容。
- `core/knowledge`：维护知识条目与原文索引，为引用出处提供定位。
- `core/pedagogy`：题目、学习任务、提示阶梯和客观评估流程。
- `core/guardrail`：防止泄露完整答案、越权访问与不当输出。
- `core/grounding`：检查回答是否有原文依据，标注不确定项。
- `core/memory`：记录学习轨迹、错误与掌握情况，支持复盘。
- `core/llm`：隔离模型供应商差异，统一请求与流式响应接口。
- `core/plugin`：加载内置/外部规则包，向核心流程注入可配置策略。

## desktop/ 五大板块规划

1. **学习工作台**：三栏布局（考点清单 / 原文或图片素材 / 受控问答与默认折叠的「Harness 透视」），支持考点闯关与原文自由追问。
2. **盲区中心**：按 Session 生成盲区文档并由 AI 自动按学科归类，支持选中单个盲点一键单开复测、独立掌握后从盲区清单与文档移除。
3. **知识点速查**：自动提炼精简易懂的速查卡片（含出处与参考链接），支持按关键词、学科与来源瞬时检索。
4. **插件市场与自定义**：内置官方特色策略插件、普通人表单/YAML 规则包自定义，以及基于 `plugin.yaml` + stdio JSON-RPC 的社区能力插件市场。
5. **设置与 `agent.md`**：多模态优先的模型与本地 Ollama 配置（系统凭据存 Key）、本地笔记目录设置与内置 `agent.md` 行为规范编辑器。

Phase 0 仅提供最小冒烟窗口：展示应用名、版本、`agent.md` 加载状态、中文输入框与 Markdown 渲染示例。

## plugins/ 约定

- 内置特色策略配置包与社区插件放在仓库 `plugins/` 下，每个插件使用独立子目录。
- 用户本地/外部插件后续从本机用户数据目录加载，不默认写入仓库，避免把个人配置提交到版本库。
- 插件接口在后续阶段随 `core/plugin` 实现稳定后补充。

## cmd/harness-cli/

命令行入口，用于自动化评测与本机自检：

- `--version`：输出应用名与版本号。
- `doctor`：检查 Go 工具链、`modernc.org/sqlite` 内存库读写以及 `agent.md` 加载状态，失败时返回非零退出码并输出中文提示。
