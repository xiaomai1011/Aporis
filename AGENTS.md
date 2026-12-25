# Aporis 开发主控交接

2026-12-25 · 当前 Windows 候选为 `bin/Aporis-RC5.exe`（SHA-256 前 12 位 `814AA624F130`，保留 `bin/Aporis-RC2.exe`、`bin/Aporis-RC3.exe` 与 `bin/Aporis-RC4.exe`）。在 RC4 全链路真模扫雷与离线全通基线上，已修复真人试用反馈的工作台对话流鼠标滚轮上下滚动失效问题并补齐 4 组 MyGo `tt.Wheel` 永久回归测试；当前待验项为真人实体鼠标与中文输入法日常试用及跨天学习效率对照。

## 2026-12-25 RC5 对话流鼠标滚轮修复

- 工作树仍在 `D:\Documents\deepseek-harness\Aporis\开发`（`xiaomai1011/开发`）。新候选 `bin/Aporis-RC5.exe` SHA-256：`814AA624F1304C4D2064B9E825794868CC72413CFB39605371492EC6013FB714`。详见[RC5 对话流鼠标滚轮修复与回归](docs/tutor_acceptance.md#rc5-对话流鼠标滚轮修复与回归)与[故障排查](docs/lessons_and_troubleshooting.md#已修--rc5-对话流鼠标滚轮上下滚动被逐帧贴底逻辑打断)。
- 根因为 `desktop/workbench.go` 每帧在 `wbChatScroll.Y >= wbChatScroll.MaxY` 时写入 `math.MaxFloat32`，在 Windows 实体鼠标滚轮触发 MyGo 150ms `wheelGlide` 动画的首帧（位移尚未变化）被 `adoptScroll()` 误判为应用接管并执行 `st.wheel = nil`，导致每格上滚都被立即取消。现改为通过 `wbChatScrollSig` / `wbSyncChatScroll` 仅在显式跳底、切上下文或贴底且内容/高度增长时贴底，并给对话流 `ui.Scroll` 绑定稳定键 `workbench-chat-stream`。
- 本轮为纯桌面滚动状态修复，未重复发起付费真实模型调用；全仓 13 包 `go vet ./...`、`go test -count=1 -timeout 180s ./...`（含新增 `desktop/chat_scroll_test.go` 4 组 `tt.Wheel` 用例）、`harness-cli doctor`、打包 Worker 与原生隔离启停/重开校验均已通过。

## 2026-12-25 RC4 全链路真模扫雷与修复收口

- 工作树仍在 `D:\Documents\deepseek-harness\Aporis\开发`（`xiaomai1011/开发`）。新候选 `bin/Aporis-RC4.exe` SHA-256：`B84A8EC7D77996EDECCE5340A3480D528B22A92B40B3B6487AD19915E2FDE3F9`。详见[RC4 全链路真实模型扫雷修复与全通验收](docs/tutor_acceptance.md#rc4-全链路真实模型扫雷修复与全通验收)。
- 在获用户授权后，使用 `nerv-base/DeepSeek-V4.1-Flash` 对导入导览、双真实 PDF 跨课件回忆、流式 `Ctrl+Enter` 插话、Wine 正反语序/改种子/拒跑卡/参数隔离、Starlark「运行并解释」、作业统计与算式、双学科单题出题、B2-S 漏答补答、B3-S 同句改口、B6 求助推迟、B5 申诉复核、整卷闭卷防泄题与交卷重开、B7-S 联网表格正文校验/仅标题降级、M3 17 轮归档回查、M2 更正与忘记、复习计划、真模环境下整轮离线 0 外呼共 5 大端到端套件全部扫雷实测。
- 扫雷当场定位并一次性修通 3 项真模型代码缺陷：`learner_request.go` 同目标主题词过度字面硬匹配（T7）、排除词机械子串误杀显式排除说明（S3B）、`tutor_modes.go`/`public_query.go` 联网查证二次覆写关闭与网页载体尾词遗漏（S5A-1）；修完后全量离线 13 包（500 顶层用例）与受影响真模 S3/S5 套件、以及 `bin/Aporis-RC4.exe` 打包 Worker 与原生窗口启动/发送/重开全部 100% 通过。
- **下一步**：交付 `bin/Aporis-RC4.exe` 进入真人连续试用（中文输入法 + 跨天学习），随后按真实试用反馈启动 M4 最小结构化能力调度（停止堆叠中文正则）。

## 2026-12-25 RC3 止血与工程收口

- 仍在唯一有效开发树 `D:\Documents\deepseek-harness\Aporis\开发`（`xiaomai1011/开发`），已完成 M0→RC3 阶段性本地提交；旧 `.exe`（`Aporis.exe` 至 `Aporis-RC.exe` 共 7 份）已归档至 `D:\Documents\Aporis\archive-bins\`，`bin/` 仅保留 `Aporis-RC2.exe`、`Aporis-RC3.exe` 与 `harness-cli.exe`；3 份校验 PDF 测试夹具已固定为只读副本存于 `D:\Documents\Aporis\fixtures\StudyNext-Slides\`（附 `SHA256SUMS.txt`）。`bin/Aporis-RC3.exe` 的 SHA-256 为 `7AA7E838EDCDE2D69D4A53A7A3E74677A08F8510986DEBEC246980E3B24FEBFA`（前 12 位 `7AA7E838EDCD`）。详见[RC3 止血与独立反例复测](docs/tutor_acceptance.md#rc3-止血与独立反例复测)。
- 本轮修复 RC2 独立 QA 与评审暴露的 5 项缺陷：P0 整轮离线守门按含逗号短分句判定并覆盖“发给远程模型”；P1 消除泛词劫持无关学科/本地计算；P1 修复 Wine 先解释后运行语序、`k` 词边界与单位误判、后置划分拦截及随机种子修改；P1 修复条件/假设延迟出题、放开作业全部本地纯计算、接通拒跑分支「实验未运行」卡片（并与成功实验参数继承严格隔离）；P2 过滤 PDF 封面/目录页出默认学习目标和 `掌握 X/Y` 分母，并中文化 Starlark 禁用 `while`/递归报错。同时同步更新 `docs/architecture.md`、`docs/lessons_and_troubleshooting.md`、`docs/tutor_acceptance.md` 与本文件。
- 实测结论：`$env:CGO_ENABLED='0'` 下 `go run ./cmd/harness-cli doctor`、`go vet ./...`、`go test -count=1 -timeout 180s ./...`（13 包、499 顶层用例、382 子用例）全通；`Aporis-RC2-Independent-QA-20261225/audit2_test.go` 7 组原失败反例、全部 `TestRCExtra*` 与三份固定 PDF 完整导入/跨课件回归（`TestAuditUnstarted` / `TestDeckAcceptance`）全通；`bin/Aporis-RC3.exe` 隔离配置原生启动、发送“运行 Wine 数据集的 KNN 标准化对比实验，k=4，3句话内总结”+Enter、关闭、重开与数据库核验全通（退出码均为 0）。
- **授权真实模型端到端抽测（`nerv-base/DeepSeek-V4.1-Flash`，证据见 `D:\Documents\Aporis\Aporis-RC3-20261225\`）**：共 8 次调用、17,485 token。T1–T6（先解释后运行 + `k=4，3句话内总结`、改种子 19 续跑与比喻延续、留 20% 拒跑卡与防编造、拒跑后参数继承隔离、真模环境整轮离线 0 外呼、英语课不串 Wine 与延迟出题）全部通过；T7（“我准备好了，来一道关于一般过去时的单选题。”）失败，定位 `core/pedagogy/learner_request.go` 把考点主题词强制要求字面出现在题干导致真实英语选择题被盲解门禁误杀（单题白耗 9,352 token），列为下一轮优先修复项。真人中文输入法与跨天学习效率仍未测。
- **硬红线与下阶段方向**：本轮止血后停止继续堆叠中文自然语言正则；下一阶段按先真实授课/真人试用验证、再渐进落地的节奏推进 M4 最小结构化能力调度与旧债清理。

## 2026-12-25 RC2 独立反例复测

- 仍在实际开发树，保留所有既有未提交改动。RC2 的 SHA-256 前 12 位为 `1813966AA435`。压缩包、测试脚本和证据在 `D:\Documents\Aporis\Aporis-RC2-20261225`。详见[RC2 独立反例复测](docs/tutor_acceptance.md#rc2-独立反例复测)。
- Neon 实现并修复前端，DeepSeek 完成后端、测试和解压包实测，Codex 负责主控、审查、测试资料路径适配及交付记录。MiniMax 未调用。13 包及 21 组场景通过。RC2 没有新增真实授课调用，旧 RC 的远程实录不可替代本版评测。
- StudyNext-Slides 原路径中的三份 PDF 已移走。复测使用临时副本和单独的预置库，原资料和原库未改。重放前先确认资料位置与哈希。保留旧候选，后续修改请使用新名称。

## 2026-12-25 记忆与实验 RC

- 工作树仍为 `xiaomai1011/开发`、`e02bd79` 上未提交成果。Windows x64 入口 `bin/Aporis-RC.exe`，SHA-256 前 12 位 `4DA7AE626020`。证据与解压可运行的程序包在 `D:\Documents\Aporis\Aporis-RC-20261225`。旧程序和验收记录均保留。
- DeepSeek V4.1 Flash 负责同课历史索引、摘要缓存、工具选择、UCI Wine 分类、受限解释器以及离线续学测量。Gemini 4 Neon High 负责复习与扩展页实验卡。Codex 集成、自审后台时序、编辑失效、延期、进程限制和工具执行，修复真实数据请求误选小样本，完成交叉验证和原生包验收。MiniMax 未调用。
- 详见[记忆与实验 RC 验收](docs/tutor_acceptance.md#记忆与实验-rc-验收)。优先复用 `live-final.log`。调用 `live.ps1` 会实际消耗模型额度。桌面运行依赖 Windows，实验使用独立的 Starlark 子进程，不能执行通用 Python 环境。需要复现时加载当前目录中的 `agent.md`。人工输入法与真人隔天学习效率还没有结论。

## 2026-12-25 多资料 Beta

- 仍在 `xiaomai1011/开发` 的未提交工作树上，基线 `e02bd79`。启动 `bin/Aporis-Beta.exe`，SHA-256 前 12 位 `512C0C553DDC`。Windows x64 压缩包与证据在 `D:\Documents\Aporis\Aporis-Beta-20261225`。旧程序与旧证据保留。
- DeepSeek V4.1 Flash 实现跨资料、笔记事件、对话压缩、超限重试、算术与 KNN 小实验、Windows 图标资源和离线验收。Gemini 4 Neon High 负责侧栏、品牌、主题与空页。第二次界面细化及一次同模型重试超时，Codex 完成导览卡和知识库操作收纳。Codex 主控、审查、组装实际请求、学习与复习界面、证据与打包，自审所写代码。MiniMax 本轮未调用。
- [多资料 Beta 验收](docs/tutor_acceptance.md#多资料-beta-验收)含复现脚本与边界。请先重用离线记录，`live.ps1` 会调用真实模型。下一步优先补记忆整合、工具调度和真实学习效率验证。用户希望常规测试由开发方完成，避免把排错交给使用者。

## 2026-12-25 单资料连续学习

- 开发树仍基于 `e02bd79`，包含交接前成果和本轮未提交改动。新程序 SHA-256 前 12 位 `C3FBA9D0A016`。证据和 Windows 包在 `D:\Documents\Aporis\Aporis-M1-20261224`，目录沿用开工日期。旧 UX 版仅作对照。
- DeepSeek 实现搜索计划、练习条件、同会话回忆和正文与笔记拆分。Neon 对首屏导览给出修改方案。Codex 主控、集成和验收，亲自完成并自审出站限制、导览保存与稀疏大纲定位、流式接线、插话隔离、输入焦点与关窗保存。MiniMax 未调用。
- 详见[单资料续学与插话复测](docs/tutor_acceptance.md#单资料续学与插话复测)。使用验收目录的 `replay.ps1` 离线复查。原独立脚本的旧替身没有适配流式接口，不要用它的全部结果替代本轮记录。真实调用见已有日志，无需重复付费。
- 本轮只覆盖单资料。下一步先做真人中文输入法与隔天续学，再按产品决定安排《机器学习（一）》与（二）的课程关联。模型偶有概念表述误差，示例答复需要核实。

## 2026-12-24 输入交互修复

当时试用入口为 `bin/Aporis-UX.exe`。首批候选和更早版本均保留。新验收证据在 `D:\Documents\Aporis\Aporis-UX-20261224`。对话框 Enter 发送，Shift+Enter 换行，回答中 Ctrl+Enter 插话。S7 新要求和复测结果见[验收清单](docs/tutor_acceptance.md#输入交互复测)。

## 2026-12-24 首批交付

- 开发树基于 e02bd79，保留交接时未提交的源码与测试。候选程序在 `bin/Aporis-candidate.exe`，旧版保留。交付与实测证据在 `D:\Documents\Aporis\Aporis-M0-20261224`。详见[逐项记录](docs/tutor_acceptance.md#首批实测记录)。
- DeepSeek 负责导览和选题、搜索隔离、跨知识点恢复与测试。Codex 主控并审查，桌面交互、练习路由、导览整合、教学修正和验收工具由 Codex 实现并自审。全库测试与静态检查通过，最终桌面调整后复跑了桌面包和原生窗口。
- 本批完成 M0 和同一资料内的 M1 首段。之后优先讨论同课程多资料衔接。真实模型仍可能把术语讲得不够严谨，真人隔天学习与学习效率未测。不要为重放已有证据再次付费。

## 先确认手里的版本

这台机器上，**实际开发工作树**是 `D:\Documents\deepseek-harness\Aporis\开发`，分支 `xiaomai1011/开发`。Orca 可能从相邻的 `Aporis\Aporis` 打开。先在 PowerShell 核对，再在开发树内操作。

```powershell
Set-Location -LiteralPath 'D:\Documents\deepseek-harness\Aporis\开发'
git rev-parse --show-toplevel
git status --short --branch -uall
git rev-parse HEAD
Get-Item .\docs\product.md, .\desktop\study.go, .\core\memory\study.go, .\tools\build-windows.go
```

交接前两棵树都指向 `e02bd79`。开发树当时有 34 个已修改文件和 40 个未跟踪文件，含上一轮源码、测试和文档。本次又整理了文档。以实查为准，`git diff` 看不到未跟踪文件。保留现有工作，不要用干净分支、旧 exe、历史样稿或仅按 HEAD 新建的工作树替代它。

## 谁做决定

- **新会话的 Codex 主控开发、集成、审查和最终验收。** 原会话负责产品设计与讨论。已定需求直接执行，出现会改变学习体验的取舍时，带具体复现、方案和影响回来讨论。
- 常规实现、测试和修复优先交给 DeepSeek，MiniMax 按需补位。Neon 只在明确安排时处理前端、交互或疑难修复。沿用可用的模型和权限，先核对实际可用性，按需分工，同一文件同时只交给一位作者。Codex 亲自实现的部分注明自审。
- 本机 `~/.gemini/GEMINI.md` 的 Aporis 专节已更新。无需另开 Neon 主控或固定轮次的只读验收。`agent.md`（单数）是程序加载的导师规则，开发协作规则放在本文件。

## 第一批任务记录

先读[产品方案](docs/product.md)第 1–4、9–10 节和[验收清单](docs/tutor_acceptance.md)开头的 S1–S8。首批建议覆盖 **M0 和 M1 中从导入到续学的一段**。开发会话按下列顺序推进，交付能实测的桌面版本。

1. **让离线测试可重复。** 先按[故障记录](docs/lessons_and_troubleshooting.md)隔离测试搜索器，验证短材料导入没有外网请求，保留允许搜索时的对照。上一轮 `go test ./desktop -timeout 60s` 是整包到时，栈停在导入速查卡的 DuckDuckGo 请求。不要据此判定申诉逻辑卡死。
2. **先把导入和第一问接上。** 复用现有大纲和原文，主动给一段有出处的简短导览、一个建议起点和可替换路线。导览可以跳过，资料不足时说明缺口。输入框默认直接问老师。课件与笔记按需打开，移除常驻模式、联网开关和内部状态。
3. **让练习来去自如。** 独立「出题」入口与明确的自然语言请求进入已有练习流程。取消或退出后回到学习位置。保留进行中考试的草稿、求助记录与答案保护。
4. **走完第二天。** 留下一个具体问题，切换知识点再返回，关闭重开仍能继续。核对学生原话、老师解释、待办、来源和练习记录。用另一份讲义反查是否写死了示例。

这一批复用已存在的同资料会话与学习笔记。跨课程长期记忆、可逆压缩、完整工具调度、组卷或判题引擎重写不在首批范围。需要改动旧行为时先看[实现入口与旧测试](docs/architecture.md)。首批通过也不代表整个 M1 完成。

## 可复查的起点

- 真实材料为 `D:\Downloads\Documents\StudyNext-Slides\2.1.2-01 机器学习（二）.pdf`。用副本或只读导入，测试用临时配置、数据库和笔记目录。不要把学习库或完整课件发给搜索服务。
- 旧证据在 `D:\Documents\Aporis\Aporis-StudyNext-20261223`。其中 `final-deepseek` 子目录的 `loaded.png`、`notes.png`、`restart.png` 可对照原界面，根目录的 `continue.log` 记录一次续问。旧记录仅作基线，本轮需重新构建。`bin\Aporis.exe` 在交接时仍是 12 月 22 日的产物。
- 12 月 24 日在开发树跑过以下诊断和五个离线用例，全部通过。范围仅含 PDF 目标、说话人、待办、版本和同目标重启恢复。首批体验、整库回归和真实模型尚待新版本验证。

```powershell
$env:CGO_ENABLED = '0'
go run ./cmd/harness-cli doctor
go test -count=1 -timeout 90s -v ./core/knowledge ./core/memory ./core/pedagogy ./desktop -run '^(TestPDFOutlineReusesNamedPointsAndSkipsUnreadablePages|TestStudyTurnScopeAndVersion|TestStudyNoteKeepsSpeakersSeparate|TestStudyExplicitLater|TestStudyResumeScopeAndReview)$'
```

## 怎样交回结果

先做针对性回归，稳定候选由一人执行 `go vet ./...` 和 `go test -count=1 ./...`。桌面交付用 `go run ./tools/build-windows.go -o bin/Aporis-candidate.exe` 从开发树构建，保留旧程序作对照。用新构建在隔离配置下启动、关闭、重开。付费调用按现有授权和预算执行，同一证据不重复购买。

简短交付可执行文件路径、版本与改动范围、学生实际看到的一段对话、S1–S8 逐项结果及证据、未测项和下一步。区分模拟、真实模型与人工体验。同一问题连续两次修复无效，先查共同根因。后续直接更新本文件的批次状态和现有验收清单，避免新增一套平行需求。
