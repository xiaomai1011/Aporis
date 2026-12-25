# 示例插件

每个子目录都包含独立的 `go.mod`、`plugin.yaml` 和 `main.go`。复制示例时保留整个目录。

| 示例 | 类型 | 功能 |
| --- | --- | --- |
| [powercontext-bridge](powercontext-bridge/) | `memory_sync` | 将活跃盲区和速查卡同步到本机 PowerContext 服务。服务不可达时写入本地 JSON 快照。 |
| [anki-tsv-exporter](anki-tsv-exporter/) | `exporter` | 将速查卡和盲区导出为可导入 Anki 的 TSV 文件。 |

个人插件建议放到用户配置目录的 `plugins/` 下。清单、权限、发现路径、调用示例和超时限制统一见[插件开发契约](../docs/plugin_protocol.md)。
