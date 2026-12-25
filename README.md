# Aporis

Aporis 是一款围绕个人课件学习的 AI 私人老师。当前开发版支持导入资料、导入后主动导览、自由提问、学习笔记、同一资料内跨知识点续学和自愿练习。

**接手开发先读 [AGENTS.md](AGENTS.md)**，里面有开发工作树、分工、首批任务、实测起点和交付方式。[产品方案](docs/product.md)列出了目标体验和当前差距。首批实测见[验收清单](docs/tutor_acceptance.md#首批实测记录)。同课程多资料衔接、长期记忆和可逆压缩尚待后续开发。

## 在本机开始

在对话框按 Enter 发送，Shift+Enter 换行。老师回答时输入新问题，按 Ctrl+Enter 或点「插话」可停止本轮回答并立即发送新问题。这时单按 Enter 会保留草稿。练习作答区仍可用 Enter 换行，Ctrl+Enter 按当前规则提交或保存草稿。

首次试用可以用 Mock 模型载入示例。若需完全离线，请同时在设置中关闭联网查证。要使用自己的模型，在设置中选择 OpenAI 兼容服务或本地 Ollama。使用在线模型时，完成当前任务所需的内容会发给所选模型服务。

可导入 Markdown、纯文本、常见源码、文字型 PDF 和 Word docx。图片支持 PNG、JPEG、GIF、WebP 和剪贴板截图。图片识别需要支持视觉的模型。扫描页缺少可提取文本时，请检查导入提示。

Windows 默认将设置、学习库和笔记保存在 %APPDATA%\Aporis。笔记目录可以指向 Obsidian 仓库。遇到启动或导入错误，先查[故障排查](docs/lessons_and_troubleshooting.md)。

## 从源码运行

在仓库根目录打开 PowerShell。Go 版本见 go.mod。

    $env:CGO_ENABLED='0'
    go run ./cmd/harness-cli doctor
    go run ./desktop

Windows 上直接运行或编译时，课件栏提供提取文本和“打开 PDF”。需要内嵌预览时使用下面的构建命令。它只在临时副本中修正 MyGo v0.11.1 退出时未释放 WebView2 环境的问题，保留原有模块缓存。

    go run ./tools/build-windows.go -o bin/Aporis.exe
    go build -o bin/harness-cli.exe ./cmd/harness-cli
    go vet ./...
    go test ./...

## 文档入口

| 想了解什么 | 从这里开始 |
| --- | --- |
| 产品目标、交互、记忆、压缩与实现阶段 | [产品方案](docs/product.md) |
| 首批 S1–S8、专项测试和交付证据 | [验收清单](docs/tutor_acceptance.md) |
| 代码入口、存储、当前限制和改造建议 | [架构与存储](docs/architecture.md) |
| 正式练习、出题和评分 | [护栏与评测](docs/guardrail_and_eval.md) · [出题规范](docs/item_writing_guide.md) |
| 插件与导师规则 | [插件协议](docs/plugin_protocol.md) · [默认教学规则](agent.md) |
| 已知问题、历史故障与项目沿革 | [故障排查与开发实录](docs/lessons_and_troubleshooting.md) |

[历史交互样稿](docs/learning_workspace/OPEN.html)及同目录的离线实验仅供回顾。当前产品设计统一维护在 [docs/product.md](docs/product.md)。
