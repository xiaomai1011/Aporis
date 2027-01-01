# Aporis 归档记录

2027-01-02 · 本项目作为个人学习工具方向的早期实验雏形，已于此版本停止开发并归档留念。

## 归档索引

- **主分支与归档标签**：`main` / `v2-archive`（版本标识 `2.0-prototype`，本地打包原型位于 `bin/Aporis-v2-prototype.exe`）。
- **v1 早期基线**：分支 `archive/v1-rc5` 与标签 `v1.0-rc5-archive`（提交 `a77d939`），离线包位于本机 `D:\Documents\Aporis\archive-backup\2026-12-30-v1-rc5-archive\`。
- **过程产物**：历史本地测试构建（`RC2`–`RC8`、`v2-RC1`–`RC6`）已统一移至本机 `D:\Documents\Aporis\archive-bins\`。

## 当前原型包含的尝试

- 双空间界面（书桌 / 知识库）、浅色/暗色极简配色（`desktop/ui_system/`）与单常驻 WebView2 Studio（`desktop/studio/`，内嵌离线 PDF.js 与 KaTeX）；
- 托管原件副本 `sources/`、粗会话（带资料 / 零资料起手与动态讲义）、SQLite Schema v5（含学习小档案与长对话后台滚动压缩）、后台原子概念卡与 Obsidian Markdown 镜像；
- 6 项结构化能力调度（`read_material / search_knowledge / web_verify / update_handout / run_sandbox / start_quiz`）、脱敏联网检查与受限 Starlark 沙箱。

## 本地复现与检查命令

```powershell
$env:CGO_ENABLED = '0'
go run ./cmd/harness-cli doctor
go vet ./...
go test -count=1 -timeout 180s ./...
go run ./tools/build-windows.go -o bin/Aporis-v2-prototype.exe
```

## 参考文档

- [README.md](README.md)
- [docs/v2_blueprint.md](docs/v2_blueprint.md)
- [docs/architecture.md](docs/architecture.md)
- [docs/tutor_acceptance.md](docs/tutor_acceptance.md)
