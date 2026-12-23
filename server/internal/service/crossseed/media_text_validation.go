package crossseed

import (
	"regexp"
	"strings"
	"unicode"
)

// 媒体信息文本（MediaInfo / BDInfo）格式校验。
// 与前端 webui/src/utils/mediaTextValidation.ts 同口径：
// 发布前门禁（下一步按钮）与发布前提醒（BuildWarnings）共用同一套判定。

var (
	mediaInfoKeywords           = []string{"General", "Video", "Audio", "Complete name", "File size", "Duration", "Width", "Height"}
	bdInfoRequiredKeywords      = []string{"DISC INFO", "PLAYLIST REPORT"}
	bdInfoOptionalKeywords      = []string{"VIDEO:", "AUDIO:", "SUBTITLES:", "FILES:", "Disc Label", "Disc Size", "BDInfo:", "Protection:", "Codec", "Bitrate", "Language", "Description"}
	mediaTextHeaderPattern      = regexp.MustCompile(`(?i)^(General|Video|Audio|Text|Menu|Chapters)(\s*#\d+)?$`)
	mediaTextBDHeaderPattern    = regexp.MustCompile(`(?i)^(DISC INFO|PLAYLIST REPORT|QUICK SUMMARY|VIDEO:|AUDIO:|SUBTITLES:|FILES:|CHAPTERS:|DISC SIZE)$`)
	mediaTextDescriptionPattern = regexp.MustCompile(`(?i)^\s*Description\s*:`)
	mediaTextIndentPattern      = regexp.MustCompile(`^[\t ]`)
	mediaTextForbiddenPattern   = regexp.MustCompile(`★{2,}|。{3,}|…{2,}|……{2,}`)
)

// isMediaTextSectionHeaderLike 判断一行是否为媒体信息段落标题（General / Video / DISC INFO 等）。
func isMediaTextSectionHeaderLike(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	return mediaTextHeaderPattern.MatchString(trimmed) || mediaTextBDHeaderPattern.MatchString(trimmed)
}

// sanitizeMediaTextForValidation 校验前清洗媒体文本：统一换行，并截掉 Description 及其缩进续行，
// 避免描述正文里的关键字（General/Video 等）造成误判。
func sanitizeMediaTextForValidation(text string) string {
	normalized := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if normalized == "" {
		return ""
	}

	lines := strings.Split(normalized, "\n")
	sanitized := make([]string, 0, len(lines))
	skipContinuation := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if skipContinuation {
			if trimmed == "" {
				continue
			}
			if isMediaTextSectionHeaderLike(line) {
				skipContinuation = false
			} else if mediaTextIndentPattern.MatchString(line) {
				continue
			} else {
				skipContinuation = false
			}
		}

		if mediaTextDescriptionPattern.MatchString(line) {
			if idx := strings.Index(line, ":"); idx >= 0 {
				sanitized = append(sanitized, line[:idx+1])
			} else {
				sanitized = append(sanitized, strings.TrimRightFunc(line, unicode.IsSpace))
			}
			skipContinuation = true
			continue
		}
		sanitized = append(sanitized, line)
	}
	return strings.TrimSpace(strings.Join(sanitized, "\n"))
}

// isValidMediainfoText 判断是否为有效的 MediaInfo 标准文本。
func isValidMediainfoText(text string) bool {
	sanitized := sanitizeMediaTextForValidation(text)
	matches := 0
	for _, keyword := range mediaInfoKeywords {
		if strings.Contains(sanitized, keyword) {
			matches++
		}
	}
	if matches < 3 {
		return false
	}
	return !mediaTextForbiddenPattern.MatchString(sanitized)
}

// isValidBDInfoText 判断是否为有效的 BDInfo 文本。
func isValidBDInfoText(text string) bool {
	sanitized := sanitizeMediaTextForValidation(text)
	requiredMatches := 0
	for _, keyword := range bdInfoRequiredKeywords {
		if strings.Contains(sanitized, keyword) {
			requiredMatches++
		}
	}
	optionalMatches := 0
	for _, keyword := range bdInfoOptionalKeywords {
		if strings.Contains(sanitized, keyword) {
			optionalMatches++
		}
	}
	hasRequired := requiredMatches == len(bdInfoRequiredKeywords) || (requiredMatches >= 1 && optionalMatches >= 2)
	if !hasRequired {
		return false
	}
	return !mediaTextForbiddenPattern.MatchString(sanitized)
}

// isValidMediaText 判断媒体信息是否有效（MediaInfo 或 BDInfo 任一通过）。
func isValidMediaText(text string) bool {
	return isValidMediainfoText(text) || isValidBDInfoText(text)
}
