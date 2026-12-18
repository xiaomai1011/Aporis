// Package grounding 提供可插拔的联网查证底座，用于降低教学回答中的幻觉风险。
//
// 默认零配置使用 Wikipedia 与 DuckDuckGo 的公开 JSON API，也可按需接入
// Tavily / Bocha 等专业搜索服务。所有网络错误、超时与上游异常都会被转化为
// 降级警告而非致命错误，确保离线或受限网络下教学主流程仍可退回原文模式。
package grounding
