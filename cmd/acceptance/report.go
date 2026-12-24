package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type checkResult struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Detail     string `json:"detail"`
	DurationMs int64  `json:"durationMs"`
}

type acceptanceReport struct {
	GeneratedAt  string        `json:"generatedAt"`
	OS           string        `json:"os"`
	Arch         string        `json:"arch"`
	BinarySHA256 string        `json:"binarySha256"`
	Checks       []checkResult `json:"checks"`
	Unverified   []string      `json:"unverified"`
}

type acceptanceRun struct {
	client *http.Client
	base   string
	origin string
	report acceptanceReport
	secret []string
}

func (a *acceptanceRun) redact(s string) string {
	for _, token := range a.secret {
		if token == "" {
			continue
		}
		s = strings.ReplaceAll(s, token, "[REDACTED]")
		s = strings.ReplaceAll(s, url.PathEscape(token), "[REDACTED]")
	}
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")
}

func (a *acceptanceRun) add(id, title, status, detail string) {
	a.report.Checks = append(a.report.Checks, checkResult{ID: id, Title: title, Status: status, Detail: a.redact(detail)})
}

func (a *acceptanceRun) check(id, title string, fn func() (detail, skipReason string, err error)) {
	start := time.Now()
	detail, skipReason, err := fn()
	status := "PASS"
	if err != nil {
		status = "FAIL"
		detail = err.Error()
	} else if skipReason != "" {
		status = "SKIP"
		detail = skipReason
	}
	a.report.Checks = append(a.report.Checks, checkResult{
		ID: id, Title: title, Status: status, Detail: a.redact(detail), DurationMs: time.Since(start).Milliseconds(),
	})
}

func renderMarkdownForGuard(report acceptanceReport) string {
	var b strings.Builder
	for _, c := range report.Checks {
		b.WriteString(c.ID)
		b.WriteString(c.Status)
		b.WriteString(c.Detail)
	}
	return b.String()
}

func writeReports(report acceptanceReport, mdPath, jsonPath string) error {
	if err := os.MkdirAll(filepath.Dir(mdPath), 0755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(jsonPath), 0755); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# Vapra LAN 自动验收结果\n\n")
	fmt.Fprintf(&b, "- 生成时间：%s\n- 平台：%s/%s\n- 被测 exe SHA-256：`%s`\n\n", report.GeneratedAt, report.OS, report.Arch, report.BinarySHA256)
	b.WriteString("所有条目来自真实 exe 的自动验收；真实手机相关项固定列在最后的“未验证”，不冒充通过。\n\n")
	b.WriteString("| 状态 | 验收项 | 断言与证据 | 耗时 ms |\n| --- | --- | --- | ---: |\n")
	for _, c := range report.Checks {
		detail := strings.ReplaceAll(strings.ReplaceAll(c.Detail, "|", "\\|"), "\n", " ")
		fmt.Fprintf(&b, "| %s | %s | %s | %d |\n", c.Status, c.Title, detail, c.DurationMs)
	}
	b.WriteString("\n## 未验证（真机）\n\n")
	for _, v := range report.Unverified {
		fmt.Fprintf(&b, "- %s\n", v)
	}
	if err := os.WriteFile(mdPath, []byte(b.String()), 0644); err != nil {
		return err
	}
	jb, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	jb = append(jb, '\n')
	return os.WriteFile(jsonPath, jb, 0644)
}
