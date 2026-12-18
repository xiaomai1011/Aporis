# 插件开发契约

Aporis 提供两类扩展方式：**教学风格规则包**（纯配置，影响提示风格与护栏档位）与**外部能力插件**（独立可执行程序，通过 `plugin.yaml` + stdio JSON-RPC 2.0 提供记忆同步、导出、搜索或解析能力）。

## 一、教学风格规则包（`.yaml` / `.json`）

规则包由 `core/plugin/rules.go` 解析与序列化，可在「插件与自定义」板块通过表单创建、导入或导出。JSON 以 `{` 开头时按 JSON 解析，否则按简洁 YAML 解析（支持 `key: value` 与 `|` 多行块；未知键会被忽略，不会导致导入失败）。

### 字段定义

| 字段 | JSON 键 | 类型 | 说明 |
| --- | --- | --- | --- |
| ID | `id` | string | 规则包唯一标识，内置包使用 `ladder` / `feynman` / `code-boundary` |
| 名称 | `name` | string | **必填**，界面显示名称 |
| 简介 | `description` | string | 一句话说明 |
| 作者 | `author` | string | 作者或机构 |
| 内置标记 | `builtin` | bool | 导入的用户规则包通常为 `false` |
| 教学风格指令 | `style_directives` | string | **必填**，与 `agent.md` 一起注入导师的出题、提示与追问提示词 |
| 护栏档位 | `guard_preset` | string | `strict`（通过阈值 0.85，重合上限 0.25/0.40/0.55）/ `balanced`（默认 0.80，0.35/0.50/0.65）/ `relaxed`（0.70，0.45/0.60/0.75） |
| 通过阈值 | `pass_threshold` | number | 覆盖档位默认值；`> 0` 时优先生效 |
| 语义复查开关 | `enable_semantic_check` | bool | 是否默认启用第二层模型语义防剧透复查（界面也可临时覆盖） |
| 盲区笔记模板 | `weakness_note_template` | string | 可选，Go `text/template` 模板，用于渲染会话盲区 Markdown（`notes/weaknesses/<学科>/<会话ID>.md`）；可访问 `.Title`、`.SessionID`、`.Subject`、`.Mode`、`.UpdatedAt`、`.Items`（元素为 `memory.Weakness`），内置函数 `inc`（索引转 1 起始序号）；为空或模板解析/执行失败时回退为默认格式 |

### YAML 示例

```yaml
id: socratic-question
name: 苏格拉底式追问
description: 只反问不解释，逼学习者自己说出依据
author: 学习者
builtin: false
guard_preset: balanced
pass_threshold: 0.8
enable_semantic_check: false
weakness_note_template: |
  # 我的盲区清单：{{.Title}}
  {{range $i, $w := .Items}}
  ## {{inc $i}}. {{$w.Title}}
  - 学科：{{$w.Subject}} · 原因：{{$w.Reason}}
  - 备注：{{$w.Notes}}
  {{end}}
style_directives: |
  每次只提出一个具体问题；学习者答错时不直接纠正，先反问其依据；
  只有连续两次卡壳后才给出最小提示，严禁直接给出答案或完整推导。
```

### JSON 示例

```json
{
  "id": "socratic-question",
  "name": "苏格拉底式追问",
  "description": "只反问不解释，逼学习者自己说出依据",
  "author": "学习者",
  "builtin": false,
  "guard_preset": "balanced",
  "pass_threshold": 0.8,
  "enable_semantic_check": false,
  "style_directives": "每次只提出一个具体问题，先反问依据再给最小提示。"
}
```

导出时 `.json` 输出缩进 JSON，其余扩展名输出简洁 YAML；解析校验要求 `name` 与 `style_directives` 非空。`weakness_note_template` 使用 Go `text/template` 数据模型（见 `memory.WeaknessDocTemplateData`），模板错误在保存/渲染时会优雅降级为内置默认盲区格式。

## 二、外部能力插件（`plugin.yaml` + stdio JSON-RPC 2.0）

外部能力插件是独立可执行目录，至少包含 `plugin.yaml`（兼容 `plugin.yml` / `plugin.json`）与插件程序。桌面端从配置目录 `plugins/`、可执行文件同级/上级 `plugins/`、当前工作目录 `plugins/` 发现清单；损坏的单个清单会被跳过，不阻塞其他插件。

### 清单字段

```yaml
id: anki-tsv-exporter
name: Anki TSV 导出器
version: 0.1.0
description: 将知识点速查卡与活跃学习盲区导出为标准 Anki 制表符分隔 TSV 文件。
author: Aporis
kind: exporter
command: ["go", "run", "."]
permissions: ["write_notes"]
timeout_seconds: 10
homepage: https://github.com/xiaomai1011/pedagogy-harness
builtin: true
```

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `id` | 是 | 仅允许字母、数字、`-` 与 `_`，最长 128 字符 |
| `name` | 是 | 插件显示名 |
| `kind` | 是 | `memory_sync` / `exporter` / `searcher` / `ingester`（界面显示为「解析器 / parser」） |
| `command` | 是 | 命令及参数数组；禁止任何 `..` 路径段，相对路径必须位于插件自身目录内 |
| `version` / `description` / `author` / `homepage` | 否 | 展示与诊断元数据 |
| `permissions` | 否 | 如 `read_files`、`network`、`local_http`、`write_notes`，启用前在界面明示 |
| `timeout_seconds` | 否 | 归一化到 1–30 秒，默认 10 秒 |
| `builtin` | 否 | 是否为官方内置插件 |

### 四种插件类型

| `kind` | 用途 | 宿主调用方法 |
| --- | --- | --- |
| `memory_sync` | 将活跃盲区与速查卡同步到外部记忆服务 | `aporis.ping`、`aporis.sync_memory` |
| `exporter` | 将速查卡与盲区导出为外部格式（如 Anki TSV） | `aporis.ping`、`aporis.export` |
| `searcher` | 作为联网查证的可插拔搜索源 | `aporis.ping`、`aporis.search` |
| `ingester`（parser） | 声明解析扩展能力（当前宿主以连通探测为主） | `aporis.ping` |

### 调用模型与 JSON-RPC 2.0 协议

宿主每次调用拉起一个受控子进程：向 `stdin` 写入**单行** JSON-RPC 2.0 请求，从 `stdout` 读取**首行**响应；进程结束即完成一次调用。支持标准 JSON-RPC 2.0 字段 `jsonrpc`（须为 `"2.0"`）、`id`、`method`、`params`、`result`、`error{code,message}`。插件可附带 `aporis.ping` 响应中的 `methods` 列表，用于自描述。

#### `aporis.ping` — 连通探测

请求：

```json
{"jsonrpc":"2.0","id":1,"method":"aporis.ping","params":null}
```

响应：

```json
{"jsonrpc":"2.0","id":1,"result":{"name":"anki-tsv-exporter","version":"0.1.0","methods":["aporis.ping","aporis.export"]}}
```

宿主会补齐缺失的 `name` / `version` 并计算 `latency_ms`。

#### `aporis.sync_memory` — 记忆同步

请求 `params`：

```json
{
  "weaknesses": [
    {"ID":"w1","KPID":"kp1","SessionID":"s1","SourceID":"src1","Subject":"计算机网络","Title":"TCP 三次握手","Reason":"used_hint_L1","Notes":"","HintLevelUsed":1,"GaveUp":false,"Status":"active"}
  ],
  "quick_ref_cards": [
    {"ID":"c1","KPID":"kp1","SourceID":"src1","Subject":"计算机网络","Title":"TCP 三次握手速查","Summary":"SYN → SYN+ACK → ACK","Pitfalls":"漏第三次 ACK","Comparisons":"对比四次挥手","Citations":[]}
  ],
  "target_dir": "/path/to/notes/sync",
  "dry_run": false
}
```

响应 `result`：

```json
{
  "synced": true,
  "skipped": false,
  "message": "已同步 1 条盲区、1 张速查卡",
  "snapshot_path": "/path/to/notes/sync/powercontext-snapshot.json",
  "endpoint": "http://127.0.0.1:8765",
  "weakness_count": 1,
  "card_count": 1
}
```

#### `aporis.export` — 导出

请求 `params`：

```json
{
  "output_path": "/path/to/notes/exports/anki-tsv-exporter.tsv",
  "quick_ref_cards": [],
  "weaknesses": []
}
```

响应 `result`：

```json
{
  "output_path": "/path/to/notes/exports/anki-tsv-exporter.tsv",
  "card_count": 10,
  "quick_ref_count": 8,
  "weakness_count": 2,
  "bytes": 2048,
  "message": "已导出 8 张速查卡、2 条盲区"
}
```

#### `aporis.search` — 外部搜索源

请求 `params`：

```json
{"query": "TCP 三次握手", "max_results": 3}
```

响应 `result`（支持直接返回数组或 `{"results":[...]}` 包装）：

```json
{
  "results": [
    {
      "title": "Transmission Control Protocol",
      "url": "https://en.wikipedia.org/wiki/Transmission_Control_Protocol",
      "snippet": "TCP uses a three-way handshake to establish a connection.",
      "source": "my-searcher"
    }
  ]
}
```

`source` 留空时宿主自动填入插件 ID/名称，结果数量会被截断到 `max_results`（默认 3）。

> 说明：`weaknesses` / `quick_ref_cards` 内的字段沿用 Go 导出结构体的首字母大写 JSON 键（如 `ID`、`KPID`、`Title`），与官方插件实现保持一致；`params` 顶层与响应字段为 snake_case。

### 安全与超时限制

- **默认未信任未启用**：发现插件后 `Trusted=false`、`Enabled=false`；只有 `Trusted && Enabled` 时才允许执行，取消信任会强制停用。
- **超时**：`timeout_seconds` 归一化到 **[1, 30] 秒**，非正数回落到默认 **10 秒**；超时或取消返回带上下文的错误。
- **输出上限**：stdout **2MB**、stderr **4KB**，超出部分会被截断，避免恶意/异常插件撑爆内存或阻塞。
- **命令路径防越界**：清单禁止含 `..` 路径段；相对路径经 `filepath.Rel` 校验必须留在插件目录内；工作目录同样校验为真实目录。
- **子进程隐藏**：Windows 下设置 `HideWindow: true`，GUI 宿主调用插件时不闪烁控制台黑框。
- **错误隔离**：插件返回非零退出码、非法 JSON 或错误响应时仅影响本次调用，并向界面展示截断后的 stderr / 错误信息。
