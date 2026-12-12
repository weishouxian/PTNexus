package bdflow

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

var (
	bdinfoMultiBlankLinePattern = regexp.MustCompile(`\n{3,}`)
	bdinfoColonBlankLinePattern = regexp.MustCompile(`:\s*\n\s*\n`)
	// bdinfoMergedSubtitleRowPattern 匹配「上一行码率 + 空白 + 下一条字幕行开头」的拼接点。
	// $1 是上一行到码率为止的内容，$2 是下一条字幕行的开头（含它自己的列间距），替换成换行分开。
	bdinfoMergedSubtitleRowPattern = regexp.MustCompile(`(\d+(?:\.\d+)?[ \t]*kbps)[ \t]{2,}(Presentation[ \t]+Graphics[ \t]+)`)
	// bdinfoTrailingBlankPattern 匹配行尾空白（BDInfo 会把每行补齐到固定列宽）。
	bdinfoTrailingBlankPattern = regexp.MustCompile(`[ \t]+\n`)
)

type bdinfoPostProcessResult struct {
	Content         string
	UsedSubstractor bool
	UsedInvariant   bool
	FallbackReason  string
}

func resolveBDInfoDataSubstractorPath(bdinfoPath string) string {
	dir := strings.TrimSpace(filepath.Dir(strings.TrimSpace(bdinfoPath)))
	if dir == "" {
		return ""
	}

	candidates := []string{"BDInfoDataSubstractor"}
	if runtime.GOOS == "windows" {
		candidates = []string{"BDInfoDataSubstractor.exe", "BDInfoDataSubstractor"}
	}

	for _, name := range candidates {
		candidate := filepath.Join(dir, name)
		if stat, err := os.Stat(candidate); err == nil && !stat.IsDir() {
			return candidate
		}
	}
	return ""
}

func postProcessBDInfoOutput(inputFile string, substractorPath string) (bdinfoPostProcessResult, error) {
	content, err := os.ReadFile(inputFile)
	if err != nil {
		return bdinfoPostProcessResult{}, fmt.Errorf("读取 BDInfo 原始输出失败: %w", err)
	}

	result := bdinfoPostProcessResult{
		Content: normalizeBDInfoText(string(content)),
	}

	trimmedSubstractor := strings.TrimSpace(substractorPath)
	if trimmedSubstractor == "" {
		result.FallbackReason = "未找到 BDInfoDataSubstractor，可执行文件与 BDInfo 不在同目录"
		return result, nil
	}

	output, runErr, usedInvariant := runDotnetToolWithICUFallback(trimmedSubstractor, inputFile)
	result.UsedInvariant = usedInvariant
	if runErr != nil {
		text := strings.TrimSpace(string(output))
		if text == "" {
			text = runErr.Error()
		}
		result.FallbackReason = "BDInfoDataSubstractor 执行失败: " + text
		return result, nil
	}

	baseWithoutExt := strings.TrimSuffix(inputFile, filepath.Ext(inputFile))
	outputFile := baseWithoutExt + ".bdinfo.txt"
	quickSummaryFile := baseWithoutExt + ".quicksummary.txt"
	defer cleanupBDInfoGeneratedFiles(outputFile, quickSummaryFile)

	processedContent, readErr := os.ReadFile(outputFile)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			result.FallbackReason = "BDInfoDataSubstractor 未生成输出文件"
			return result, nil
		}
		result.FallbackReason = fmt.Sprintf("读取 BDInfoDataSubstractor 输出失败: %v", readErr)
		return result, nil
	}

	normalized := normalizeBDInfoText(string(processedContent))
	if normalized == "" {
		result.FallbackReason = "BDInfoDataSubstractor 输出为空"
		return result, nil
	}

	result.Content = normalized
	result.UsedSubstractor = true
	return result, nil
}

func runDotnetToolWithICUFallback(bin string, args ...string) ([]byte, error, bool) {
	output, err := exec.Command(bin, args...).CombinedOutput()
	if err == nil || !bdinfoNeedsInvariantMode(output, err) {
		return output, err, false
	}

	retryCmd := exec.Command(bin, args...)
	retryCmd.Env = append(os.Environ(), "DOTNET_SYSTEM_GLOBALIZATION_INVARIANT=1")
	retryOutput, retryErr := retryCmd.CombinedOutput()
	return retryOutput, retryErr, true
}

func cleanupBDInfoGeneratedFiles(paths ...string) {
	for _, path := range paths {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			continue
		}
		_ = os.Remove(trimmed)
	}
}

func normalizeBDInfoText(content string) string {
	// 先修排版缺陷再压缩空行：拼接修复依赖行内「kbps + 多个空格 + 下一行开头」这个特征。
	filtered := RepairBDInfoMergedSubtitleRows(content)
	filtered = bdinfoMultiBlankLinePattern.ReplaceAllString(filtered, "\n\n")
	filtered = bdinfoColonBlankLinePattern.ReplaceAllString(filtered, ":\n")
	return strings.TrimSpace(filtered)
}

// RepairBDInfoMergedSubtitleRows 修复 BDInfoDataSubstractor 的排版缺陷：把被拼到同一行的字幕行拆开。
//
// 缺陷形态（线上实测，377 个 BDInfo 种子里有 50 个中招）：
// BDInfo 的 SUBTITLES 表有四列 Codec/Language/Bitrate/Description，DataSubstractor 重排这张表时，
// 一旦某条字幕的 Description 为空，它就不写行尾换行，下一条字幕直接接在同一行：
//
//	Presentation Graphics  English  43.213 kbps         Presentation Graphics  Chinese  25.572 kbps 简体中文
//	Presentation Graphics  Chinese  26.172 kbps 繁体中文
//
// 期望（每轨一行）：
//
//	Presentation Graphics  English  43.213 kbps
//	Presentation Graphics  Chinese  25.572 kbps 简体中文
//
// 只认「kbps + 2 个以上空白 + Presentation Graphics」这个组合：音轨行的码率后面跟的是声道描述
// （`192 kbps        2.0 / 48 kHz`），不会被误拆；字幕描述里也不会再出现 `Presentation Graphics`。
// 顺带把行尾补齐到固定列宽留下的空白清掉，避免下游按行切分时多出空字段。
//
// 导出供维护脚本复用：历史库里已存的文本要用同一套规则回写，否则修了生成端、旧数据还是拼在一起的。
func RepairBDInfoMergedSubtitleRows(content string) string {
	if !strings.Contains(content, "Presentation Graphics") {
		return content
	}
	repaired := bdinfoMergedSubtitleRowPattern.ReplaceAllString(content, "$1\n$2")
	// 只删行尾空白、保留换行：替换成空串会把换行一起吃掉，导致所有行粘成一坨。
	repaired = bdinfoTrailingBlankPattern.ReplaceAllString(repaired, "\n")
	return repaired
}
