# Aporis

> **归档说明**：这是一个关于“本地 AI 学习书桌”的个人实验性雏形，目前已停止迭代，仅整理上传至 GitHub 留作纪念。
>
> 目前开源社区里已经有完成度高得多的同类工具，这个项目本身仍有很多不完善之处，继续投入精力死磕意义不大，因此停在当前原型状态做一次完整收口。

---

## 这个小实验试了什么

一次用纯 Go（零 CGO、不依赖 Python / Node 运行时）做轻量本地桌面学习工具的尝试，探索了以下几个想法：

- **粗会话 × 细知识库**：导入一份资料就是一条连续对话（本地托管副本），也支持零资料新建主题起步；后台尝试异步提炼原子概念卡并镜像为本地 Obsidian Markdown。
- **单 `.exe` 混合界面**：用 `Go + MyGo` 原生画侧栏和对话流，右侧复用单个内嵌 WebView2 放离线 PDF.js 预览和动态讲义。
- **按需自测与基础护栏**：平时自由对话，需要时再切换小测模式（带简单的防透题遮罩、联网脱敏检查和受限 Starlark 沙箱）。

---

## 本地运行与构建（留档参考）

环境：Go `1.27+`，纯 Go 零 CGO。

```powershell
$env:CGO_ENABLED = '0'

# 环境检查与本地单测
go run ./cmd/harness-cli doctor
go vet ./...
go test -count=1 -timeout 180s ./...

# 构建 Windows 单文件原型（不修改全局 Go 模块缓存）
go run ./tools/build-windows.go -o bin/Aporis-v2-prototype.exe
```

运行后首次可用内置 Mock 体验；如需接入模型，可在设置中填写 OpenAI 兼容接口或本地 Ollama（密钥保存在系统凭据库，本地数据默认位于 Windows `%APPDATA%\Aporis`）。

---

## 仓库里的历史记录

- **v1 早期原型归档**：分支 `archive/v1-rc5` / 标签 `v1.0-rc5-archive`
- **v2 雏形归档**：当前 `main` / 标签 `v2-archive`
- **过程文档**：[v2 设计草稿](docs/v2_blueprint.md) · [界面原型参考](docs/design/aporis-v2-apple-minimal-mockup.html) · [架构记录](docs/architecture.md) · [测试记录](docs/tutor_acceptance.md) · [踩坑笔记](docs/lessons_and_troubleshooting.md)
