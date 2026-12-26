# Aporis 开发主控交接

2026-12-26 · 当前 Windows 候选为 `bin/Aporis-RC5.exe`（SHA-256 `814AA624F1304C4D2064B9E825794868CC72413CFB39605371492EC6013FB714`，前 12 位 `814AA624F130`；保留 `bin/Aporis-RC2.exe`–`Aporis-RC4.exe`，更早版本已归档至 `D:\Documents\Aporis\archive-bins\`）。

## 当前状态与下一步

- **工作树**：实际开发工作树为 `D:\Documents\deepseek-harness\Aporis\开发`（分支 `xiaomai1011/开发`），已与 `main` 同步。操作前先核对 `git rev-parse --show-toplevel` 与 `git status --short --branch`。
- **最新进展（RC5）**：在 RC4 全链路真模扫雷与 13 包离线全通基线上，修复了对话流鼠标滚轮上下滚动被每帧贴底取消的问题（`desktop/workbench.go` 改由 `wbChatScrollSig` / `wbSyncChatScroll` 按需贴底并绑定稳定键 `workbench-chat-stream`），补齐 4 组 MyGo `tt.Wheel` 永久回归测试（`desktop/chat_scroll_test.go`），全仓 `doctor` / `go vet` / `go test` 与原生隔离启停校验均已通过。
- **待验与下阶段方向**：
  - 当前待验项为真人实体鼠标、中文输入法日常试用与跨天学习效率对照。
  - **硬红线**：停止继续堆叠中文自然语言正则；下一阶段按先真人试用验证、再渐进落地的节奏推进 M4 最小结构化能力调度与旧债清理。

## 必读文档与历史记录索引

- 产品方案与 M0–M5 进度：[docs/product.md](docs/product.md)
- 代码架构与存储不变量：[docs/architecture.md](docs/architecture.md)
- 故障防线与回归命令：[docs/lessons_and_troubleshooting.md](docs/lessons_and_troubleshooting.md)
- 验收清单（S1–S8）与 M0→RC5 全量历史批次实测记录：[docs/tutor_acceptance.md](docs/tutor_acceptance.md)（历史批次详情留存该文档，本文件仅保留当前最新一轮摘要，避免重复注入上下文）

## 协作分工与约束

- **角色分工**：新会话 Codex 主控开发、集成、审查与最终验收；常规实现、测试和修复优先交给 DeepSeek，MiniMax 按需补位；Neon 仅在用户或 Codex 明确安排时处理前端、交互或疑难修复。同一文件同一时间只由一位作者修改；Codex 亲自实现部分注明自审。完整分工见本机 `~/.gemini/GEMINI.md` 的 Aporis 专节。
- **文件区分**：`agent.md`（单数）是程序运行时加载的导师行为规范；本文件 `AGENTS.md` 是开发协作规约。
- **测试隔离与费用边界**：
  - 三份固定只读校验 PDF 位于 `D:\Documents\Aporis\fixtures\StudyNext-Slides\`（附 `SHA256SUMS.txt`）。测试一律使用副本、临时配置与隔离数据库；严禁将学习库或完整课件发给外部搜索服务。
  - 付费真实模型调用按用户明确授权与预算执行，同一证据不重复购买，优先复用已有离线脚本与实录。

## 验证与交付规范

```powershell
Set-Location -LiteralPath 'D:\Documents\deepseek-harness\Aporis\开发'
$env:CGO_ENABLED = '0'
go run ./cmd/harness-cli doctor
go vet ./...
go test -count=1 -timeout 180s ./...
# 打包新候选（勿覆盖历史候选，使用新名称）
go run ./tools/build-windows.go -o bin/Aporis-RC6.exe
```

- 修复后先做针对性回归，稳定候选由一人执行全仓 `go vet ./...`、`go test -count=1 -timeout 180s ./...` 与隔离配置下的原生启动、关闭、重开校验。
- 简短交付可执行文件路径、哈希、改动范围、实测证据、未测项与下一步，严格区分离线模拟、真实模型与真人体验。同一问题连续两次修复无效先查共同根因。
- 后续迭代请直接将旧轮次细节写入 `docs/tutor_acceptance.md`，本文件仅刷新最新一轮摘要。
