package sitetask

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件提供「把抓到的任务页落盘」的排查开关。
//
// 为什么需要：任务页没有统一模板，领取按钮可能是链接、表单或 JS，
// 识别不出任务时只看解析结果无法判断原文长什么样。
//
// 怎么打开（生产容器内，不改代码也不重启）：
//
//	mkdir /app/data/tmp/sitetask-dump      # 存在即视为开启
//
// 也可用环境变量 PTN_SITETASK_DUMP_DIR 指定其他目录（优先级更高）。
// 排查完记得删掉目录，否则每次执行都会写盘。
const (
	taskDumpEnvKey    = "PTN_SITETASK_DUMP_DIR"
	taskDumpMountDir  = "/app/data/tmp/sitetask-dump"
	taskDumpMaxBytes  = 6 << 20
	taskDumpFilePerms = 0o644
)

// taskDumpDir 返回当前生效的落盘目录；未开启时返回空串。
func taskDumpDir() string {
	dir := strings.TrimSpace(os.Getenv(taskDumpEnvKey))
	if dir == "" {
		if info, err := os.Stat(taskDumpMountDir); err == nil && info.IsDir() {
			dir = taskDumpMountDir
		}
	}
	if dir == "" {
		return ""
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	return dir
}

// dumpTaskPage 把任务页原始 HTML 写进落盘目录（失败只记日志，不影响执行）。
func dumpTaskPage(site, path, page string) {
	dir := taskDumpDir()
	if dir == "" || page == "" {
		return
	}
	content := page
	if len(content) > taskDumpMaxBytes {
		content = content[:taskDumpMaxBytes]
	}
	file := filepath.Join(dir, sanitizeTaskFileName(site)+"_"+sanitizeTaskFileName(path)+".html")
	if err := os.WriteFile(file, []byte(content), taskDumpFilePerms); err != nil {
		logx.Warnf(logModule, "任务页落盘失败 file=%s err=%v", file, err)
		return
	}
	logx.Infof(logModule, "任务页已落盘 file=%s bytes=%d", file, len(content))
}

// sanitizeTaskFileName 把站点代码/路径里的特殊符号换成下划线，避免生成子目录。
func sanitizeTaskFileName(raw string) string {
	replacer := strings.NewReplacer("/", "_", "?", "_", "=", "_", "&", "_", " ", "_", ":", "_", "\\", "_")
	name := strings.Trim(replacer.Replace(strings.TrimSpace(raw)), "_")
	if name == "" {
		return "page"
	}
	return name
}
