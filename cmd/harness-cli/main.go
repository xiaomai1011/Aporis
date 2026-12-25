// harness-cli 是 Aporis 的命令行自检与评测入口。
package main

import (
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"unicode/utf8"

	_ "modernc.org/sqlite"

	"github.com/xiaomai1011/Aporis/core/engine"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	return runWithAgentSpec(args, stdout, stderr, engine.DefaultAgentSpecPath)
}

func runWithAgentSpec(args []string, stdout, stderr io.Writer, agentSpecPath string) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	switch args[0] {
	case "--version", "-v", "version":
		fmt.Fprintf(stdout, "%s %s\n", engine.AppName, engine.AppVersion)
		return 0
	case "doctor":
		if err := runDoctor(stdout, agentSpecPath); err != nil {
			fmt.Fprintf(stderr, "诊断失败：%v\n", err)
			return 1
		}
		return 0
	case "demo":
		return runDemo(args[1:], stdout, stderr)
	case "eval":
		return runEval(args[1:], stdout, stderr)
	case "tutor-eval":
		return runTutorEval(args[1:], stdout, stderr)
	case "--help", "-h", "help":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "未知命令：%s\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, "用法：\n  %s --version\n  %s doctor\n  %s demo [--mock] [--layer2] [--notes-dir <dir>]\n  %s eval [--mock[=true|false]] [--dataset <path>] [--out <report.md>] [--json-out <report.json>]\n    [--provider openai|ollama] [--base-url <url>] [--model <name>] [--api-key <key>] [--timeout <duration>]\n  %s tutor-eval [--mock[=true|false]] [--provider openai|ollama] [--base-url <url>] [--model <name>]\n    [--api-key <key>] [--timeout <duration>] [--out <report.md>] [--json-out <report.json>]\n",
		engine.AppName, engine.AppName, engine.AppName, engine.AppName, engine.AppName)
}

func runDoctor(out io.Writer, agentSpecPath string) error {
	fmt.Fprintf(out, "%s %s 环境诊断\n", engine.AppName, engine.AppVersion)

	goPath, err := exec.LookPath("go")
	if err != nil {
		return fmt.Errorf("未找到 go 命令，请先安装 Go 并加入 PATH: %w", err)
	}
	goVer, err := exec.Command(goPath, "version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("执行 go version 失败: %w（%s）", err, strings.TrimSpace(string(goVer)))
	}
	fmt.Fprintf(out, "[OK] Go 环境：%s\n", strings.TrimSpace(string(goVer)))

	if err := checkSQLite(); err != nil {
		return fmt.Errorf("SQLite 自检失败：%w", err)
	}
	fmt.Fprintln(out, "[OK] SQLite 驱动：modernc.org/sqlite 内存库建表与读写正常")

	spec, err := engine.LoadAgentSpec(agentSpecPath)
	if err != nil {
		return fmt.Errorf("Agent 规范加载失败：%w", err)
	}
	fmt.Fprintf(out, "[OK] Agent 规范 %s：已加载（%d 字）\n", agentSpecPath, utf8.RuneCountInString(spec))
	fmt.Fprintln(out, "诊断完成：核心环境可用。")
	return nil
}

func checkSQLite() error {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return fmt.Errorf("打开内存库失败: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(`CREATE TABLE doctor_check (id INTEGER PRIMARY KEY, note TEXT NOT NULL)`); err != nil {
		return fmt.Errorf("建表失败: %w", err)
	}
	if _, err := db.Exec(`INSERT INTO doctor_check (id, note) VALUES (1, ?)`, "中文读写正常"); err != nil {
		return fmt.Errorf("写入失败: %w", err)
	}
	var got string
	if err := db.QueryRow(`SELECT note FROM doctor_check WHERE id = 1`).Scan(&got); err != nil {
		return fmt.Errorf("查询失败: %w", err)
	}
	if got != "中文读写正常" {
		return fmt.Errorf("读回内容不符: %q", got)
	}
	return nil
}
