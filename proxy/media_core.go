package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"math"
	"math/rand"
	"mime/multipart"
	"net/http"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const defaultPixhostDirectHost = "img3.pixhost.to"
const defaultPixhostUploadAPIURL = "https://api.pixhost.to/images"

type pixhostUploadConfig struct {
	DirectHost   string
	UploadAPIURL string
}

func newPixhostUploadConfig(domain string) pixhostUploadConfig {
	directHost := normalizePixhostDirectDomain(domain)
	return pixhostUploadConfig{
		DirectHost:   directHost,
		UploadAPIURL: buildPixhostUploadAPIURL(directHost),
	}
}

func normalizePixhostDirectDomain(domain string) string {
	trimmed := strings.TrimSpace(domain)
	if trimmed == "" {
		return defaultPixhostDirectHost
	}
	if parsed, err := neturl.Parse(trimmed); err == nil && parsed != nil && parsed.Host != "" {
		trimmed = parsed.Host
	}
	if i := strings.IndexAny(trimmed, "/?#"); i >= 0 {
		trimmed = trimmed[:i]
	}
	host := strings.ToLower(strings.TrimSpace(trimmed))
	host = strings.TrimPrefix(host, "http://")
	host = strings.TrimPrefix(host, "https://")
	host = strings.Trim(host, ". ")
	if host == "" {
		return defaultPixhostDirectHost
	}
	if strings.HasPrefix(host, "api.") {
		host = "img3." + strings.TrimPrefix(host, "api.")
	}
	if host == "pixhost.to" || host == "pixhost.cc" {
		host = "img3." + host
	}
	return host
}

func buildPixhostUploadAPIURL(directHost string) string {
	host := normalizePixhostDirectDomain(directHost)
	if strings.HasPrefix(host, "api.") {
		return "https://" + host + "/images"
	}
	if strings.HasPrefix(host, "img") {
		if dot := strings.Index(host, "."); dot >= 0 && dot+1 < len(host) {
			root := host[dot+1:]
			if root == "pixhost.to" || root == "pixhost.cc" {
				return "https://api." + root + "/images"
			}
		}
	}
	if host == "pixhost.to" || host == "pixhost.cc" {
		return "https://api." + host + "/images"
	}
	return defaultPixhostUploadAPIURL
}

func normalizePath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	// 不能对整条路径做 TrimSpace：下载器上的目录/文件名可能以空格结尾（真实遇到过 qB 目录「…-LuckWeb 」），
	// 裁掉空格后 os.Stat 会找不到对应文件，请求会被误判成「路径不存在」。
	return filepath.Clean(path)
}

func isISOFileInput(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	return strings.EqualFold(filepath.Ext(trimmed), ".iso")
}

func withMountedISOIfNeeded(inputPath string, scene string, fn func(resolvedPath string) error) (retErr error) {
	session, err := OpenMediaSession(inputPath, scene)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := session.Close(); closeErr != nil {
			if retErr != nil {
				retErr = fmt.Errorf("%v; %v", retErr, closeErr)
			} else {
				retErr = closeErr
			}
		}
	}()
	return fn(session.ResolvedPath)
}

func executeCommand(name string, args ...string) (string, error) {
	resolvedName, err := resolveToolCommandPath(name)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(resolvedName, args...)
	applyUTF8LocaleEnv(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	if err != nil {
		return "", fmt.Errorf("command %q failed: %v, stderr: %s", resolvedName, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func executeCommandWithTimeout(timeout time.Duration, name string, args ...string) (string, error) {
	resolvedName, err := resolveToolCommandPath(name)
	if err != nil {
		return "", err
	}
	cmd := exec.Command(resolvedName, args...)
	applyUTF8LocaleEnv(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("failed to start %q: %v", resolvedName, err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		if err != nil {
			return "", fmt.Errorf("command %q failed: %v, stderr: %s", resolvedName, err, strings.TrimSpace(stderr.String()))
		}
		return stdout.String(), nil
	case <-time.After(timeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return "", fmt.Errorf("command %q timed out after %.0f seconds", resolvedName, timeout.Seconds())
	}
}

func executeCommandWithTimeoutAndStderr(timeout time.Duration, name string, args ...string) (string, string, error) {
	resolvedName, err := resolveToolCommandPath(name)
	if err != nil {
		return "", "", err
	}
	cmd := exec.Command(resolvedName, args...)
	applyUTF8LocaleEnv(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return "", "", fmt.Errorf("failed to start %q: %v", resolvedName, err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case err := <-done:
		if err != nil {
			return "", stderr.String(), fmt.Errorf("command %q failed: %v, stderr: %s", resolvedName, err, strings.TrimSpace(stderr.String()))
		}
		return stdout.String(), stderr.String(), nil
	case <-time.After(timeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return "", "", fmt.Errorf("command %q timed out after %.0f seconds", resolvedName, timeout.Seconds())
	}
}

func getVideoDuration(videoPath string) (float64, error) {
	output, err := executeCommand("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", videoPath)
	if err == nil {
		if duration, parseErr := strconv.ParseFloat(strings.TrimSpace(output), 64); parseErr == nil && duration > 0 {
			return duration, nil
		}
	}
	// Blu-ray 原盘/ISO 里的 .m2ts（MPEG-TS）容器头不携带 duration（就连裸 m2ts 也不带，时长只写在播放列表 .mpls 里），
	// ffprobe format=duration 会输出 N/A。依次回退：流级 duration/DURATION 标签 → mediainfo（毫秒） → 解析 BDMV/PLAYLIST 时长。
	if duration, ok := probeStreamDurationWithFFprobe(videoPath); ok {
		return duration, nil
	}
	if duration, ok := probeDurationWithMediaInfo(videoPath); ok {
		return duration, nil
	}
	if duration, ok := probeDurationFromBlurayPlaylist(videoPath); ok {
		return duration, nil
	}
	if err != nil {
		return 0, err
	}
	return 0, fmt.Errorf("failed to parse video duration from %q", strings.TrimSpace(output))
}

// probeStreamDurationWithFFprobe 读取视频流的 duration 字段或 DURATION 标签（形如 01:42:00.000）。
func probeStreamDurationWithFFprobe(videoPath string) (float64, bool) {
	output, err := executeCommand(
		"ffprobe",
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "stream=duration:stream_tags=DURATION",
		"-of", "default=noprint_wrappers=1",
		videoPath,
	)
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(output, "\n") {
		key, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found {
			continue
		}
		key = strings.ToLower(strings.TrimPrefix(key, "TAG:"))
		if key != "duration" {
			continue
		}
		if duration, ok := parseFlexibleDuration(value); ok {
			return duration, true
		}
	}
	return 0, false
}

// probeDurationWithMediaInfo 用 mediainfo 的 Inform 模板取时长；mediainfo 的 %Duration% 单位是毫秒。
func probeDurationWithMediaInfo(videoPath string) (float64, bool) {
	for _, inform := range []string{"Video;%Duration%", "General;%Duration%"} {
		output, err := executeCommandWithTimeout(2*time.Minute, "mediainfo", "--Inform="+inform, videoPath)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(output, "\n") {
			milliseconds, parseErr := strconv.ParseFloat(strings.TrimSpace(line), 64)
			if parseErr == nil && milliseconds > 0 {
				return milliseconds / 1000.0, true
			}
		}
	}
	return 0, false
}

// probeDurationFromBlurayPlaylist 从 BDMV/PLAYLIST/*.mpls 解析时长。
// 蓝光原盘/ISO 里的 .m2ts 容器头不携带 duration：视频流与 mediainfo 都拿不到时，
// 它所在的播放列表里有准确的 IN_time/OUT_time（单位 45kHz tick），取引用该 m2ts 的播放列表最长时长；
// 没有匹配到引用时退而取全部播放列表里的最长时长。
func probeDurationFromBlurayPlaylist(videoPath string) (float64, bool) {
	playlistDir, clipName := locateBlurayPlaylistDir(videoPath)
	if playlistDir == "" {
		return 0, false
	}
	entries, err := os.ReadDir(playlistDir)
	if err != nil {
		return 0, false
	}
	bestMatch := 0.0
	bestAny := 0.0
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".mpls") {
			continue
		}
		content, readErr := os.ReadFile(filepath.Join(playlistDir, entry.Name()))
		if readErr != nil {
			continue
		}
		duration, clips, ok := parseMplsDuration(content)
		if !ok || duration <= 0 {
			continue
		}
		if duration > bestAny {
			bestAny = duration
		}
		if clipName != "" && clips[clipName] && duration > bestMatch {
			bestMatch = duration
		}
	}
	if bestMatch > 0 {
		return bestMatch, true
	}
	if bestAny > 0 {
		return bestAny, true
	}
	return 0, false
}

// locateBlurayPlaylistDir 从媒体文件路径向上找 BDMV 目录，返回 PLAYLIST 目录与 5 位剪辑名。
func locateBlurayPlaylistDir(videoPath string) (string, string) {
	clipName := strings.TrimSuffix(filepath.Base(strings.TrimSpace(videoPath)), filepath.Ext(videoPath))
	if len(clipName) != 5 {
		clipName = ""
	}
	dir := filepath.Dir(videoPath)
	for depth := 0; depth < 6; depth++ {
		for _, candidate := range []string{filepath.Join(dir, "PLAYLIST"), filepath.Join(dir, "playlist")} {
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				return candidate, clipName
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", ""
}

// parseMplsDuration 解析 MPLS 播放列表：返回总时长（秒）与播放列表引用的剪辑名集合。
func parseMplsDuration(data []byte) (float64, map[string]bool, bool) {
	if len(data) < 20 || string(data[0:4]) != "MPLS" {
		return 0, nil, false
	}
	playListStart := int(binary.BigEndian.Uint32(data[8:12]))
	if playListStart < 0 || playListStart+10 > len(data) {
		return 0, nil, false
	}
	itemCount := int(binary.BigEndian.Uint16(data[playListStart+6 : playListStart+8]))
	offset := playListStart + 10
	clips := make(map[string]bool, itemCount)
	var totalTicks uint64
	for i := 0; i < itemCount; i++ {
		if offset+2 > len(data) {
			break
		}
		itemLen := int(binary.BigEndian.Uint16(data[offset : offset+2]))
		if itemLen < 20 || offset+2+itemLen > len(data) {
			break
		}
		item := data[offset+2 : offset+2+itemLen]
		clips[string(item[0:5])] = true
		inTime := binary.BigEndian.Uint32(item[12:16])
		outTime := binary.BigEndian.Uint32(item[16:20])
		if outTime > inTime {
			totalTicks += uint64(outTime - inTime)
		}
		offset += 2 + itemLen
	}
	if totalTicks == 0 {
		return 0, clips, false
	}
	return float64(totalTicks) / 45000.0, clips, true
}

// parseFlexibleDuration 解析秒数或 hh:mm:ss(.fff) 形式的时长字符串。
func parseFlexibleDuration(value string) (float64, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || strings.EqualFold(trimmed, "N/A") {
		return 0, false
	}
	if seconds, err := strconv.ParseFloat(trimmed, 64); err == nil {
		if seconds > 0 {
			return seconds, true
		}
		return 0, false
	}
	parts := strings.Split(trimmed, ":")
	if len(parts) != 3 {
		return 0, false
	}
	hours, errH := strconv.ParseFloat(parts[0], 64)
	minutes, errM := strconv.ParseFloat(parts[1], 64)
	seconds, errS := strconv.ParseFloat(parts[2], 64)
	if errH != nil || errM != nil || errS != nil {
		return 0, false
	}
	total := hours*3600 + minutes*60 + seconds
	if total <= 0 {
		return 0, false
	}
	return total, true
}

func takeScreenshot(videoPath, outputPath string, timePoint float64, subtitleSID int) error {
	args := []string{
		"--no-audio",
		fmt.Sprintf("--start=%.2f", timePoint),
		"--frames=1",
		"--screenshot-sw=yes",
		"--screenshot-png-compression=6",
		"--screenshot-tag-colorspace=no",
	}
	if subtitleSID > 0 {
		args = append(args, fmt.Sprintf("--sid=%d", subtitleSID), "--sub-visibility=yes")
	} else {
		args = append(args, "--sid=no")
	}
	args = append(args, fmt.Sprintf("--o=%s", outputPath), videoPath)

	_, err := executeCommandWithTimeout(600*time.Second, "mpv", args...)
	if err != nil {
		return fmt.Errorf("mpv screenshot failed: %v", err)
	}
	if stat, statErr := os.Stat(outputPath); statErr != nil || stat.Size() == 0 {
		return fmt.Errorf("screenshot output was not generated")
	}
	return nil
}

// takeScreenshotDV captures a Dolby Vision source directly with ffmpeg's libplacebo filter and
// writes a full-resolution PNG. mpv 0.35's default vo=gpu does not understand DV Profile 5's
// IPTPQc2 color space and would produce wrong colors, so DV sources bypass mpv entirely.
// screenshotSeekWindow 返回安全 seek 起点与 select 相对时间。
// UHD-BD 的 HEVC 常为开放 GOP（CRA 关键帧），-ss 直接落到 CRA 之后时缺参考帧，
// ffmpeg 会输出一张发灰的坏帧；提前 2 秒从更早的关键帧开始解码，再用 select 精确定位目标帧。
func screenshotSeekWindow(t float64) (float64, float64) {
	const back = 2.0
	if t <= back {
		return 0, t
	}
	return t - back, back
}

func takeScreenshotDV(videoPath, outputPath string, timePoint float64) error {
	isProfile5 := detectDolbyVisionProfile5(videoPath)
	candidates := buildToneMapFilterCandidates(true, dvImageToneMapChainOptions)
	if isProfile5 {
		// DV Profile 5 (IPTPQc2) carries no HDR10 backward-compatible layer, so zscale has no color
		// path at all and libplacebo is the only decoder for it. Earlier libplacebo/lavapipe builds
		// emitted a solid green frame here; current ones (system 5.1 and the static 9.0 used in
		// production) render P5 correctly, so try it and validate the frame instead of refusing up
		// front. A broken render is still dropped rather than published.
		candidates = []toneMapFilterCandidate{{
			Name:    "libplacebo-dv-p5",
			Filter:  libplaceboFilter(dvImageToneMapChainOptions),
			PreArgs: libplaceboHwDeviceArgs,
		}}
	}
	_, output, err := runToneMapFilterAttempts(outputPath, candidates, func(candidate toneMapFilterCandidate) (string, error) {
		seekStart, seekRel := screenshotSeekWindow(timePoint)
		args := prependToneMapPreArgs(candidate, []string{
			"-y", "-v", "error",
			"-ss", fmt.Sprintf("%.3f", seekStart),
			"-accurate_seek",
			"-i", videoPath,
			"-frames:v", "1",
			"-an",
			"-sn",
			"-vf", fmt.Sprintf("select='gte(t,%.3f)',%s", seekRel, candidate.Filter),
			"-compression_level", "4",
			"-pred", "mixed",
			outputPath,
		})
		_, stderrStr, cmdErr := executeCommandWithTimeoutAndStderr(600*time.Second, "ffmpeg", args...)
		if cmdErr != nil {
			return stderrStr, cmdErr
		}
		if isProfile5 && looksLikeBrokenToneMap(outputPath) {
			return stderrStr, fmt.Errorf("DV Profile 5 frame looked like a broken (green/blank) render, discarding it")
		}
		return stderrStr, nil
	})
	if err != nil {
		return fmt.Errorf("ffmpeg DV screenshot failed: %v, stderr: %s", err, strings.TrimSpace(output))
	}
	return nil
}

// looksLikeBrokenToneMap reports whether a captured frame is a solid-color / near-solid-color image,
// which is how a broken Dolby Vision Profile 5 tone-map shows up (lavapipe used to emit a uniform
// green frame). Normal frames are never uniform, so this only rejects obvious garbage; it is used as
// a guard rather than a color accuracy check.
func looksLikeBrokenToneMap(imagePath string) bool {
	file, err := os.Open(imagePath)
	if err != nil {
		return false
	}
	defer file.Close()

	img, _, err := image.Decode(file)
	if err != nil {
		return false
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 {
		return false
	}

	// Sample at most ~4096 pixels; a per-pixel walk over a 4K frame would be needlessly slow.
	stepX, stepY := width/64, height/64
	if stepX < 1 {
		stepX = 1
	}
	if stepY < 1 {
		stepY = 1
	}

	var samples, greenCount int
	var minLuma, maxLuma int = 255, 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y += stepY {
		for x := bounds.Min.X; x < bounds.Max.X; x += stepX {
			r, g, b, _ := img.At(x, y).RGBA()
			red, green, blue := int(r>>8), int(g>>8), int(b>>8)
			luma := (red*299 + green*587 + blue*114) / 1000
			if luma < minLuma {
				minLuma = luma
			}
			if luma > maxLuma {
				maxLuma = luma
			}
			if green > 60 && green > red*3/2 && green > blue*3/2 {
				greenCount++
			}
			samples++
		}
	}
	if samples == 0 {
		return false
	}
	// Uniform brightness across the whole frame: nothing to publish.
	if maxLuma-minLuma <= 2 {
		return true
	}
	// Overwhelmingly green: the classic broken DV P5 render.
	return greenCount*100 >= samples*85
}

// detectHDRFromVideo reports whether the video source should be treated as HDR.
// It also covers Dolby Vision Profile 5 sources whose color metadata is missing: those carry no
// bt2020/smpte2084 tags, so a tags-only check would classify them as SDR and skip tone mapping.
func detectHDRFromVideo(videoPath string) bool {
	output, err := executeCommand("ffprobe", "-v", "error", "-show_streams", videoPath)
	if err != nil {
		return false
	}
	return isHDRMetadataText(output)
}

// detectDolbyVisionFromVideo reports whether the video source is Dolby Vision (any profile).
// mpv 0.35's default vo=gpu does not understand DV Profile 5's IPTPQc2 color space and would
// produce wrong colors, so DV sources must be tone-mapped by ffmpeg's libplacebo filter instead.
func detectDolbyVisionFromVideo(videoPath string) bool {
	output, err := executeCommand("ffprobe", "-v", "error", "-show_streams", videoPath)
	if err != nil {
		return false
	}
	lower := strings.ToLower(output)
	return strings.Contains(lower, "dovi") ||
		strings.Contains(lower, "dolby vision") ||
		strings.Contains(lower, "dolbyvision") ||
		containsDolbyVisionToken(lower)
}

// detectDolbyVisionProfile5 reports whether the source is Dolby Vision Profile 5 (dvhe.05 / IPTPQc2).
// DV P5 carries no HDR10 backward-compatible layer: its color_space/transfer/primaries are all
// unannotated (unknown), unlike Profile 8.x which embeds BT.2020/PQ metadata for HDR10 fallback.
// This matters because zscale can tone-map P8.1 (it reads the HDR10 tags) but has no color path for
// P5's IPTPQc2, so P5 relies entirely on libplacebo — which fails on GPU-less hosts and falls through
// to the passthrough chain, producing a green-tinted frame. Callers use this to suppress that bogus
// green fallback.
func detectDolbyVisionProfile5(videoPath string) bool {
	if !detectDolbyVisionFromVideo(videoPath) {
		return false
	}
	output, err := executeCommand("ffprobe", "-v", "error", "-show_streams", videoPath)
	if err != nil {
		return false
	}
	// DV P5 has no HDR10 backward-compatible metadata: none of the color triple is annotated.
	return !hasKnownColorMetadata(output)
}

// isHDRMetadataText classifies ffprobe output as HDR. Standard color tags and Dolby Vision
// keywords win immediately; otherwise a 10-bit-or-higher HEVC/VP9/AV1 stream whose color triple is
// entirely unannotated is treated as HDR, which is the usual shape of Dolby Vision Profile 5.
func isHDRMetadataText(text string) bool {
	lower := strings.ToLower(text)
	if strings.Contains(lower, "smpte2084") || strings.Contains(lower, "bt2020") ||
		strings.Contains(lower, "dovi") || strings.Contains(lower, "dolby vision") ||
		strings.Contains(lower, "dolbyvision") || containsDolbyVisionToken(lower) {
		return true
	}
	if !hasTenBitOrHigherPixelFormat(lower) {
		return false
	}
	if !hasAnyToken(lower, "hevc", "h265", "vp9", "av1") {
		return false
	}
	return !hasKnownColorMetadata(lower)
}

// hasTenBitOrHigherPixelFormat reports whether the ffprobe text declares a 10-bit-or-higher format.
func hasTenBitOrHigherPixelFormat(text string) bool {
	for _, marker := range []string{"pix_fmt=yuv420p10", "pix_fmt=yuv422p10", "pix_fmt=yuv444p10",
		"pix_fmt=yuv420p12", "pix_fmt=yuv422p12", "pix_fmt=yuv444p12", "pix_fmt=p010", "pix_fmt=p012"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// hasAnyToken reports whether any of the given keywords occurs in the text.
func hasAnyToken(text string, tokens ...string) bool {
	for _, token := range tokens {
		if strings.Contains(text, token) {
			return true
		}
	}
	return false
}

// hasKnownColorMetadata reports whether ffprobe annotated any of the color triple fields.
// unknown / unspecified / reserved all count as "no metadata".
func hasKnownColorMetadata(text string) bool {
	for _, key := range []string{"color_space=", "color_transfer=", "color_primaries="} {
		index := strings.Index(text, key)
		if index < 0 {
			continue
		}
		value := text[index+len(key):]
		if end := strings.IndexAny(value, "\r\n"); end >= 0 {
			value = value[:end]
		}
		switch strings.TrimSpace(value) {
		case "", "unknown", "unspecified", "reserved":
			continue
		}
		return true
	}
	return false
}

// containsDolbyVisionToken reports whether the text (case-insensitive) contains a standalone "dv"
// marker, as in ".DV." / "[DV]" / "DV-". A plain Contains("dv") would wrongly match dvdr, hence the
// separator check.
func containsDolbyVisionToken(value string) bool {
	lower := strings.ToLower(value)
	for offset := 0; offset+2 <= len(lower); {
		index := strings.Index(lower[offset:], "dv")
		if index < 0 {
			return false
		}
		position := offset + index
		beforeOK := position == 0 || isTokenSeparator(lower[position-1])
		after := position + 2
		afterOK := after >= len(lower) || isTokenSeparator(lower[after])
		if beforeOK && afterOK {
			return true
		}
		offset = position + 2
	}
	return false
}

// isTokenSeparator reports whether b separates tokens in a release name.
func isTokenSeparator(b byte) bool {
	switch b {
	case ' ', '.', '_', '-', '+', '[', ']', '(', ')', '/', '\\', ',', ':', '~':
		return true
	}
	return false
}

func hasHDRKeyword(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "hdr") ||
		strings.Contains(lower, "hdr10") ||
		strings.Contains(lower, "dovi") ||
		strings.Contains(lower, "dolby vision") ||
		containsDolbyVisionToken(lower)
}

type toneMapFilterCandidate struct {
	Name   string
	Filter string
	// PreArgs are extra ffmpeg options prepended to the command, e.g. creating a Vulkan device up front.
	PreArgs  []string
	Degraded bool
}

type toneMapChainOptions struct {
	SDRFilter      string
	HDRTail        string
	FallbackFilter string
	OutRange       string
}

var previewToneMapChainOptions = toneMapChainOptions{
	SDRFilter:      "scale='min(640,iw)':-2,format=yuv420p",
	HDRTail:        "scale='min(640,iw)':-2,format=yuv420p",
	FallbackFilter: "scale='min(640,iw)':-2,format=yuv420p",
	OutRange:       "tv",
}

var imageToneMapChainOptions = toneMapChainOptions{
	SDRFilter:      "format=rgb24",
	HDRTail:        "scale='min(3840,iw)':-2:flags=lanczos,unsharp=5:5:0.30:3:3:0.15,format=yuv420p",
	FallbackFilter: "scale='min(3840,iw)':-2:flags=lanczos,unsharp=5:5:0.30:3:3:0.15,format=yuv420p",
	OutRange:       "pc",
}

// dvImageToneMapChainOptions is the tone-mapping chain for Dolby Vision sources that outputs a
// full-resolution PNG. DV Profile 5 (IPTPQc2) is not understood by mpv 0.35's default vo=gpu, so
// these sources are tone-mapped directly by ffmpeg's libplacebo filter. The chain ends in rgb24 so
// the encoder writes a PNG (matching the non-HDR path) instead of the legacy HDR JPEG output.
var dvImageToneMapChainOptions = toneMapChainOptions{
	SDRFilter:      "format=rgb24",
	HDRTail:        "scale='min(3840,iw)':-2:flags=lanczos,format=rgb24",
	FallbackFilter: "scale='min(3840,iw)':-2:flags=lanczos,format=rgb24",
	OutRange:       "pc",
}

// libplaceboHwDeviceArgs makes ffmpeg create a Vulkan device through its own hwcontext and pass it to
// libplacebo. On CPU-only hosts (lavapipe only, no discrete GPU) libplacebo rejects the CPU device with
// "Found no suitable device"; a device created by the hwcontext works.
var libplaceboHwDeviceArgs = []string{"-init_hw_device", "vulkan=vk", "-filter_hw_device", "vk"}

// libplaceboFilter builds the filter chain for the libplacebo GPU filter. libplacebo is a Vulkan filter,
// so the frame must be uploaded to the Vulkan device (hwupload) before it and downloaded back (hwdownload)
// afterwards; the input is forced to 10-bit YUV so libplacebo receives a stable, high-bit-depth format.
// The format=yuv420p right after hwdownload tells hwdownload which pixel format to produce (it cannot
// infer it from the GPU frame alone); the HDRTail then does any scaling/final format conversion.
func libplaceboFilter(options toneMapChainOptions) string {
	return "format=yuv420p10le,hwupload=extra_hw_frames=64,libplacebo=tonemapping=hable:colorspace=bt709:color_primaries=bt709:color_trc=bt709:range=" + options.OutRange + ":format=yuv420p,hwdownload,format=yuv420p," + options.HDRTail
}

// buildToneMapFilterCandidates returns the tone mapping filter chains ordered by priority.
// zscale (pure CPU) is tried first: it reliably tone-maps HDR10/HLG and needs no GPU. On CPU-only hosts
// the Vulkan software renderer (lavapipe) behind libplacebo can produce green/garbled output, so
// libplacebo is only a fallback — it still handles Dolby Vision Profile 5 (IPTPQc2), which zscale cannot
// decode and thus fails on before libplacebo is reached. The last chain only resamples pixels so that a
// screenshot is always produced, at the cost of inaccurate colors.
func buildToneMapFilterCandidates(isHDR bool, options toneMapChainOptions) []toneMapFilterCandidate {
	if !isHDR {
		return []toneMapFilterCandidate{{Name: "sdr", Filter: options.SDRFilter}}
	}
	lbFilter := libplaceboFilter(options)
	return []toneMapFilterCandidate{
		{
			Name:   "zscale",
			Filter: "zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709,tonemap=tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=" + options.OutRange + "," + options.HDRTail,
		},
		{
			Name:   "zscale-explicit",
			Filter: "zscale=pin=bt2020:tin=smpte2084:min=bt2020nc:rin=pc:t=linear:npl=100,format=gbrpf32le,zscale=p=bt709,tonemap=tonemap=hable:desat=0,zscale=t=bt709:m=bt709:r=" + options.OutRange + "," + options.HDRTail,
		},
		{
			Name:    "libplacebo",
			Filter:  lbFilter,
			PreArgs: libplaceboHwDeviceArgs,
		},
		{
			Name:     "passthrough",
			Filter:   options.FallbackFilter,
			Degraded: true,
		},
	}
}

// prependToneMapPreArgs puts the candidate's extra ffmpeg options in front of the command arguments.
func prependToneMapPreArgs(candidate toneMapFilterCandidate, args []string) []string {
	if len(candidate.PreArgs) == 0 {
		return args
	}
	merged := make([]string, 0, len(candidate.PreArgs)+len(args))
	merged = append(merged, candidate.PreArgs...)
	return append(merged, args...)
}

// runToneMapFilterAttempts tries each candidate chain in order and returns the first one that
// produced a non-empty output file.
func runToneMapFilterAttempts(outputPath string, candidates []toneMapFilterCandidate, run func(toneMapFilterCandidate) (string, error)) (toneMapFilterCandidate, string, error) {
	var lastOutput string
	var lastErr error
	for _, candidate := range candidates {
		output, err := run(candidate)
		if err == nil {
			if stat, statErr := os.Stat(outputPath); statErr == nil && stat.Size() > 0 {
				if candidate.Degraded {
					log.Printf("tone mapping filters unavailable, converting directly (filter=%s), colors may be off", candidate.Name)
				} else {
					log.Printf("tone mapping filter chain selected: %s output=%s", candidate.Name, outputPath)
				}
				return candidate, output, nil
			}
			err = fmt.Errorf("output file was not generated")
		}
		log.Printf("tone mapping filter chain failed: %s err=%v stderr=%s", candidate.Name, err, strings.TrimSpace(output))
		lastOutput = output
		lastErr = err
		_ = os.Remove(outputPath)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no usable tone mapping filter chain")
	}
	return toneMapFilterCandidate{}, lastOutput, lastErr
}

func takePreviewScreenshot(videoPath, outputPath string, timePoint float64, isHDR bool, isDVProfile5 bool) error {
	candidates := buildToneMapFilterCandidates(isHDR, previewToneMapChainOptions)
	if isDVProfile5 {
		// DV P5 (IPTPQc2): zscale has no color path, libplacebo is the only decoder. It renders P5
		// correctly on the current lavapipe build, so attempt it and validate the frame instead of
		// refusing outright; a green/blank render is dropped by looksLikeBrokenToneMap.
		candidates = []toneMapFilterCandidate{{
			Name:    "libplacebo-dv-p5",
			Filter:  libplaceboFilter(previewToneMapChainOptions),
			PreArgs: libplaceboHwDeviceArgs,
		}}
	}
	_, _, err := runToneMapFilterAttempts(outputPath, candidates, func(candidate toneMapFilterCandidate) (string, error) {
		seekStart, seekRel := screenshotSeekWindow(timePoint)
		args := prependToneMapPreArgs(candidate, []string{
			"-y",
			"-v", "error",
			"-ss", fmt.Sprintf("%.3f", seekStart),
			"-accurate_seek",
			"-i", videoPath,
			"-frames:v", "1",
			"-an",
			"-sn",
			"-vf", fmt.Sprintf("select='gte(t,%.3f)',%s", seekRel, candidate.Filter),
			"-q:v", "14",
			outputPath,
		})
		_, stderrStr, cmdErr := executeCommandWithTimeoutAndStderr(180*time.Second, "ffmpeg", args...)
		if cmdErr != nil {
			return stderrStr, cmdErr
		}
		if isDVProfile5 && looksLikeBrokenToneMap(outputPath) {
			return stderrStr, fmt.Errorf("DV Profile 5 preview looked like a broken (green/blank) render, discarding it")
		}
		return stderrStr, nil
	})
	if err != nil {
		return fmt.Errorf("ffmpeg preview capture failed: %v", err)
	}
	return nil
}

func takePreviewScreenshotWithSubtitle(videoPath, outputPath string, timePoint float64, subtitleSID int) error {
	tmpDir, err := os.MkdirTemp("", "ptnexus-proxy-preview-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	rawPNG := filepath.Join(tmpDir, "preview_raw.png")
	if err := takeScreenshot(videoPath, rawPNG, timePoint, subtitleSID); err != nil {
		return err
	}

	isHDR := false
	if output, probeErr := executeCommand("ffprobe", "-v", "error", "-show_streams", rawPNG); probeErr == nil {
		text := strings.ToLower(output)
		isHDR = strings.Contains(text, "smpte2084") || strings.Contains(text, "bt2020")
	}

	candidates := buildToneMapFilterCandidates(isHDR, previewToneMapChainOptions)
	_, _, err = runToneMapFilterAttempts(outputPath, candidates, func(candidate toneMapFilterCandidate) (string, error) {
		args := prependToneMapPreArgs(candidate, []string{
			"-y",
			"-v", "error",
			"-i", rawPNG,
			"-frames:v", "1",
			"-vf", candidate.Filter,
			"-q:v", "14",
			outputPath,
		})
		_, stderrStr, cmdErr := executeCommandWithTimeoutAndStderr(180*time.Second, "ffmpeg", args...)
		return stderrStr, cmdErr
	})
	if err != nil {
		return fmt.Errorf("ffmpeg preview capture failed: %v", err)
	}
	return nil
}

func convertPngToOptimizedImage(sourcePath, destPath string, isHDR bool) (string, error) {
	const maxUploadSize = 10 * 1024 * 1024

	if isHDR {
		jpegPath := strings.TrimSuffix(destPath, filepath.Ext(destPath)) + ".jpg"
		candidates := buildToneMapFilterCandidates(true, imageToneMapChainOptions)
		_, output, err := runToneMapFilterAttempts(jpegPath, candidates, func(candidate toneMapFilterCandidate) (string, error) {
			args := prependToneMapPreArgs(candidate, []string{
				"-y", "-v", "error", "-i", sourcePath, "-frames:v", "1",
				"-vf", candidate.Filter,
				"-q:v", "2",
				jpegPath,
			})
			_, stderrStr, cmdErr := executeCommandWithTimeoutAndStderr(600*time.Second, "ffmpeg", args...)
			return stderrStr, cmdErr
		})
		if err != nil {
			return "", fmt.Errorf("ffmpeg HDR JPEG optimization failed: %v, stderr: %s", err, strings.TrimSpace(output))
		}
		log.Printf("HDR screenshot optimized directly as JPEG: %s (%.2f MB)", filepath.Base(jpegPath), fileSizeMB(jpegPath))
		return jpegPath, nil
	}

	vfFilter := "format=rgb24"
	args := []string{
		"-y", "-v", "error", "-i", sourcePath, "-frames:v", "1",
		"-vf", vfFilter,
		"-compression_level", "4",
		"-pred", "mixed",
		destPath,
	}
	_, stderrStr, err := executeCommandWithTimeoutAndStderr(600*time.Second, "ffmpeg", args...)
	if err != nil {
		return "", fmt.Errorf("ffmpeg PNG optimization failed: %v, stderr: %s", err, stderrStr)
	}

	destInfo, err := os.Stat(destPath)
	if err != nil {
		return "", fmt.Errorf("failed to stat optimized PNG: %v", err)
	}

	if destInfo.Size() > maxUploadSize {
		tempRecompressPath := destPath + ".recompressed.png"
		recompressArgs := []string{
			"-y", "-v", "error", "-i", destPath,
			"-compression_level", "100",
			tempRecompressPath,
		}
		_, recompressStderrStr, err := executeCommandWithTimeoutAndStderr(600*time.Second, "ffmpeg", recompressArgs...)
		if err != nil {
			return "", fmt.Errorf("ffmpeg second-pass compression failed: %v, stderr: %s", err, recompressStderrStr)
		}
		if err := os.Rename(tempRecompressPath, destPath); err != nil {
			return "", fmt.Errorf("failed to replace optimized PNG: %v", err)
		}
	}

	return destPath, nil
}

func fileSizeMB(path string) float64 {
	stat, err := os.Stat(path)
	if err != nil || stat == nil {
		return 0
	}
	return float64(stat.Size()) / 1024 / 1024
}

func preparePixhostUploadImage(sourcePath string) (string, error) {
	const maxUploadSize = 8 * 1024 * 1024

	if stat, err := os.Stat(sourcePath); err == nil && stat != nil && stat.Size() > 0 && stat.Size() <= maxUploadSize {
		return sourcePath, nil
	}

	type compressionProfile struct {
		width   int
		quality int
	}

	profiles := []compressionProfile{
		{width: 3840, quality: 2},
		{width: 3840, quality: 3},
		{width: 3840, quality: 4},
		{width: 3200, quality: 3},
		{width: 3200, quality: 4},
		{width: 3200, quality: 5},
		{width: 2560, quality: 3},
		{width: 2560, quality: 4},
		{width: 2560, quality: 5},
		{width: 1920, quality: 4},
		{width: 1920, quality: 6},
	}

	for _, profile := range profiles {
		candidatePath := strings.TrimSuffix(sourcePath, filepath.Ext(sourcePath)) + fmt.Sprintf(".w%d.q%d.jpg", profile.width, profile.quality)
		vfFilter := fmt.Sprintf("scale='min(%d,iw)':-2:flags=lanczos,unsharp=5:5:0.35:3:3:0.20,format=yuv420p", profile.width)
		args := []string{
			"-y", "-v", "error", "-i", sourcePath,
			"-frames:v", "1",
			"-vf", vfFilter,
			"-q:v", strconv.Itoa(profile.quality),
			candidatePath,
		}
		_, stderrStr, err := executeCommandWithTimeoutAndStderr(300*time.Second, "ffmpeg", args...)
		if err != nil {
			_ = os.Remove(candidatePath)
			return "", fmt.Errorf("ffmpeg JPEG compression failed: %v, stderr: %s", err, stderrStr)
		}
		stat, statErr := os.Stat(candidatePath)
		if statErr != nil || stat == nil || stat.Size() == 0 {
			_ = os.Remove(candidatePath)
			continue
		}
		if stat.Size() <= maxUploadSize || profile == profiles[len(profiles)-1] {
			log.Printf("prepared screenshot for Pixhost upload: %s -> %s (width<=%d q=%d %.2f MB)", filepath.Base(sourcePath), filepath.Base(candidatePath), profile.width, profile.quality, float64(stat.Size())/1024/1024)
			return candidatePath, nil
		}
		_ = os.Remove(candidatePath)
	}

	return sourcePath, nil
}

type subtitleStreamProbe struct {
	Streams []struct {
		Index       int               `json:"index"`
		CodecName   string            `json:"codec_name"`
		Tags        map[string]string `json:"tags"`
		Disposition map[string]any    `json:"disposition"`
	} `json:"streams"`
}

func normalizeSubtitleLanguage(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func subtitleCodecPriority(codec string) int {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "ass":
		return 0
	case "subrip":
		return 1
	case "hdmv_pgs_subtitle":
		return 2
	default:
		return 9
	}
}

func subtitleChineseScore(language string, title string) int {
	score := 0
	lang := strings.ToLower(strings.TrimSpace(language))
	titleText := strings.ToLower(strings.TrimSpace(title))

	switch {
	case lang == "chi", lang == "zho", lang == "zh", lang == "cmn":
		score += 10
	case strings.HasPrefix(lang, "zh-"), strings.HasPrefix(lang, "zh_"):
		score += 10
	}

	switch {
	case strings.Contains(titleText, "简体"),
		strings.Contains(titleText, "简中"),
		strings.Contains(titleText, "chs"),
		strings.Contains(titleText, "sc"),
		strings.Contains(titleText, "simplified"):
		score += 5
	case strings.Contains(titleText, "繁体"),
		strings.Contains(titleText, "繁中"),
		strings.Contains(titleText, "cht"),
		strings.Contains(titleText, "tc"),
		strings.Contains(titleText, "traditional"):
		score += 3
	case strings.Contains(titleText, "中文"),
		strings.Contains(titleText, "中字"),
		strings.Contains(titleText, "chinese"):
		score += 2
	}

	if strings.Contains(titleText, "双语") || strings.Contains(titleText, "bilingual") {
		score++
	}
	return score
}

func isSupportedSubtitleCodec(codec string) bool {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "ass", "subrip", "hdmv_pgs_subtitle":
		return true
	default:
		return false
	}
}

func buildSubtitleDisplayName(candidate subtitleStreamCandidate) string {
	parts := make([]string, 0, 6)
	parts = append(parts, fmt.Sprintf("Subtitle %d", candidate.SubtitleSID))
	if candidate.IsDefault {
		parts = append(parts, "default")
	}
	if candidate.IsConfidentChinese {
		parts = append(parts, "zh")
	}
	if candidate.CodecName != "" {
		parts = append(parts, strings.ToUpper(candidate.CodecName))
	}
	if candidate.Language != "" {
		parts = append(parts, candidate.Language)
	}
	if candidate.Title != "" {
		parts = append(parts, candidate.Title)
	}
	return strings.Join(parts, " / ")
}

func inspectSubtitleStreams(videoPath string) (subtitleInspectionResult, error) {
	ffprobePath, err := resolveToolCommandPath("ffprobe")
	if err != nil {
		return subtitleInspectionResult{}, err
	}

	cmd := exec.Command(ffprobePath, "-v", "quiet", "-print_format", "json", "-show_entries", "stream=index,codec_name,disposition:stream_tags=language,title", "-select_streams", "s", videoPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if text == "" {
			text = err.Error()
		}
		return subtitleInspectionResult{}, fmt.Errorf("failed to inspect subtitle streams: %s", text)
	}

	var probe subtitleStreamProbe
	if err := json.Unmarshal(out, &probe); err != nil {
		return subtitleInspectionResult{}, fmt.Errorf("failed to parse subtitle stream JSON: %w", err)
	}

	candidates := make([]subtitleStreamCandidate, 0, len(probe.Streams))
	for i, stream := range probe.Streams {
		language := normalizeSubtitleLanguage(stream.Tags["language"])
		title := strings.TrimSpace(stream.Tags["title"])
		score := subtitleChineseScore(language, title)
		candidate := subtitleStreamCandidate{
			SubtitleSID:        i + 1,
			StreamIndex:        stream.Index,
			StreamOrdinal:      i,
			CodecName:          strings.ToLower(strings.TrimSpace(stream.CodecName)),
			Language:           language,
			Title:              title,
			ConfidenceScore:    score,
			IsConfidentChinese: score > 0,
			IsDefault:          toBoolAny(stream.Disposition["default"]),
			IsSupported:        isSupportedSubtitleCodec(stream.CodecName),
		}
		candidate.DisplayName = buildSubtitleDisplayName(candidate)
		candidates = append(candidates, candidate)
	}

	streams := make([]ScreenshotSubtitleStream, 0, len(candidates))
	for _, candidate := range candidates {
		streams = append(streams, ScreenshotSubtitleStream{
			SubtitleSID:        candidate.SubtitleSID,
			StreamIndex:        candidate.StreamIndex,
			CodecName:          candidate.CodecName,
			Language:           candidate.Language,
			Title:              candidate.Title,
			DisplayName:        candidate.DisplayName,
			IsConfidentChinese: candidate.IsConfidentChinese,
			IsDefault:          candidate.IsDefault,
		})
	}

	result := subtitleInspectionResult{
		State:      ScreenshotSubtitleStateNoUsableSubtitle,
		Streams:    streams,
		Candidates: candidates,
	}

	if best, ok := selectBestChineseSubtitle(candidates); ok {
		result.State = ScreenshotSubtitleStateConfirmedChinese
		result.CurrentSubtitleSID = best.SubtitleSID
		return result, nil
	}
	if best, ok := selectDefaultSubtitle(candidates); ok {
		result.State = ScreenshotSubtitleStateUsableButUnconfirmed
		result.CurrentSubtitleSID = best.SubtitleSID
	}
	return result, nil
}

func selectBestChineseSubtitle(candidates []subtitleStreamCandidate) (subtitleStreamCandidate, bool) {
	ranked := make([]subtitleStreamCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.ConfidenceScore > 0 {
			ranked = append(ranked, candidate)
		}
	}
	if len(ranked) == 0 {
		return subtitleStreamCandidate{}, false
	}

	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].ConfidenceScore != ranked[j].ConfidenceScore {
			return ranked[i].ConfidenceScore > ranked[j].ConfidenceScore
		}
		if ranked[i].IsDefault != ranked[j].IsDefault {
			return ranked[i].IsDefault
		}
		if subtitleCodecPriority(ranked[i].CodecName) != subtitleCodecPriority(ranked[j].CodecName) {
			return subtitleCodecPriority(ranked[i].CodecName) < subtitleCodecPriority(ranked[j].CodecName)
		}
		return ranked[i].SubtitleSID < ranked[j].SubtitleSID
	})
	return ranked[0], true
}

func selectDefaultSubtitle(candidates []subtitleStreamCandidate) (subtitleStreamCandidate, bool) {
	if len(candidates) == 0 {
		return subtitleStreamCandidate{}, false
	}

	best := candidates[0]
	for _, candidate := range candidates[1:] {
		if candidate.IsDefault && !best.IsDefault {
			best = candidate
			continue
		}
		if candidate.IsDefault == best.IsDefault && subtitleCodecPriority(candidate.CodecName) < subtitleCodecPriority(best.CodecName) {
			best = candidate
			continue
		}
		if candidate.IsDefault == best.IsDefault && subtitleCodecPriority(candidate.CodecName) == subtitleCodecPriority(best.CodecName) && candidate.SubtitleSID < best.SubtitleSID {
			best = candidate
		}
	}
	return best, true
}

func resolveSubtitleCandidate(videoPath string, requestedSID *int) (subtitleInspectionResult, subtitleStreamCandidate, bool, int, error) {
	inspection, err := inspectSubtitleStreams(videoPath)
	if err != nil {
		return subtitleInspectionResult{}, subtitleStreamCandidate{}, false, 0, err
	}

	if requestedSID != nil {
		sid := *requestedSID
		inspection.CurrentSubtitleSID = sid
		if sid <= 0 {
			return inspection, subtitleStreamCandidate{}, false, 0, nil
		}
		for _, candidate := range inspection.Candidates {
			if candidate.SubtitleSID == sid {
				return inspection, candidate, true, sid, nil
			}
		}
		return inspection, subtitleStreamCandidate{}, false, 0, fmt.Errorf("selected subtitle stream does not exist: %d", sid)
	}

	if inspection.CurrentSubtitleSID <= 0 {
		return inspection, subtitleStreamCandidate{}, false, 0, nil
	}
	for _, candidate := range inspection.Candidates {
		if candidate.SubtitleSID == inspection.CurrentSubtitleSID {
			return inspection, candidate, true, inspection.CurrentSubtitleSID, nil
		}
	}
	return inspection, subtitleStreamCandidate{}, false, 0, nil
}

func buildUniformPreviewPoints(duration float64, count int) []float64 {
	if duration <= 0 || count <= 0 {
		return nil
	}
	start := duration * 0.12
	end := duration * 0.88
	if end <= start {
		start = math.Max(1, duration*0.10)
		end = math.Max(start+1, duration*0.90)
	}

	step := (end - start) / float64(count)
	if step <= 0 {
		step = duration / float64(count+1)
	}
	points := make([]float64, 0, count)
	for i := 0; i < count; i++ {
		point := start + step*(float64(i)+0.5)
		if point < 1 {
			point = 1
		}
		if point > duration-1 {
			point = math.Max(1, duration-1)
		}
		points = append(points, point)
	}
	return points
}

func buildSmartScreenshotPointsForPreview(videoPath string, duration float64, count int, currentSubtitleSID int, candidate subtitleStreamCandidate, hasCandidate bool) []float64 {
	_ = videoPath
	_ = currentSubtitleSID
	_ = candidate
	_ = hasCandidate
	return buildUniformPreviewPoints(duration, count)
}

func buildRandomScreenshotPointsForDuration(duration float64, count int) []float64 {
	if count <= 0 {
		count = 3
	}
	if count > 10 {
		count = 10
	}
	if duration <= 1 || count <= 0 {
		return []float64{}
	}
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	bucketDuration := duration / float64(count)
	points := make([]float64, 0, count)
	for i := 0; i < count; i++ {
		start := bucketDuration * float64(i)
		end := bucketDuration * float64(i+1)
		margin := bucketDuration * 0.2
		if margin < 1 {
			margin = bucketDuration * 0.1
		}
		lower := start + margin
		upper := end - margin
		point := (start + end) / 2
		if upper > lower {
			point = lower + rng.Float64()*(upper-lower)
		}
		if point < 0.5 {
			point = 0.5
		}
		if point > duration-0.5 {
			point = duration - 0.5
		}
		points = append(points, point)
	}
	sort.Float64s(points)
	return points
}

func sanitizeSelectedScreenshotTimes(values []float64, duration float64, maxCount int) []float64 {
	clean := make([]float64, 0, len(values))
	for _, value := range values {
		if value <= 0 || value >= duration {
			continue
		}
		duplicate := false
		for _, existing := range clean {
			if math.Abs(existing-value) < 0.8 {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		clean = append(clean, value)
	}
	sort.Float64s(clean)
	if maxCount > 0 && len(clean) > maxCount {
		clean = clean[:maxCount]
	}
	return clean
}

func formatSecondClockValue(value float64) string {
	totalSeconds := int(math.Round(value))
	if totalSeconds < 0 {
		totalSeconds = 0
	}
	hours := totalSeconds / 3600
	minutes := (totalSeconds % 3600) / 60
	seconds := totalSeconds % 60
	return fmt.Sprintf("%02d:%02d:%02d", hours, minutes, seconds)
}

func markRecommendedPreviewCandidates(candidates []ScreenshotPreviewCandidate, want int) {
	if len(candidates) == 0 || want <= 0 {
		return
	}
	if want >= len(candidates) {
		for i := range candidates {
			candidates[i].Recommended = true
		}
		return
	}

	indices := make([]int, 0, want)
	if want == 1 {
		indices = append(indices, len(candidates)/2)
	} else {
		step := float64(len(candidates)-1) / float64(want-1)
		seen := map[int]struct{}{}
		for i := 0; i < want; i++ {
			idx := int(math.Round(float64(i) * step))
			if idx < 0 {
				idx = 0
			}
			if idx >= len(candidates) {
				idx = len(candidates) - 1
			}
			if _, ok := seen[idx]; ok {
				continue
			}
			seen[idx] = struct{}{}
			indices = append(indices, idx)
		}
	}

	for _, idx := range indices {
		if idx >= 0 && idx < len(candidates) {
			candidates[idx].Recommended = true
		}
	}
}

func generatePreviewCandidates(videoPath string, duration float64, count int, currentSubtitleSID int, selectedCandidate subtitleStreamCandidate, hasSelectedCandidate bool) ([]ScreenshotPreviewCandidate, error) {
	const previewMinCount = 5
	if count <= 0 {
		count = 12
	}
	if count < previewMinCount {
		count = previewMinCount
	}

	points := buildSmartScreenshotPointsForPreview(videoPath, duration, count, currentSubtitleSID, selectedCandidate, hasSelectedCandidate)
	if len(points) == 0 {
		points = buildUniformPreviewPoints(duration, count)
	}
	if len(points) == 0 {
		return nil, fmt.Errorf("failed to generate preview timestamps")
	}

	tempDir, err := os.MkdirTemp("", "ptnexus-preview-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tempDir)

	isHDR := detectHDRFromVideo(videoPath)
	isDV := detectDolbyVisionFromVideo(videoPath)
	isDVProfile5 := detectDolbyVisionProfile5(videoPath)
	needsDirectCapture := isHDR || isDV
	candidates := make([]ScreenshotPreviewCandidate, 0, len(points))
	for _, point := range points {
		outputPath := filepath.Join(tempDir, fmt.Sprintf("preview-%.0f.jpg", point*1000))
		// HDR 源（HDR10/HLG/DV）：mpv 0.35 不识别 DV P5，且 headless 下对 HDR10 不做色调映射，
		// 带字幕也会白屏，统一走 ffmpeg libplacebo 直截（无字幕）。
		if currentSubtitleSID > 0 && !needsDirectCapture {
			err = takePreviewScreenshotWithSubtitle(videoPath, outputPath, point, currentSubtitleSID)
		} else {
			err = takePreviewScreenshot(videoPath, outputPath, point, isHDR, isDVProfile5)
		}
		if err != nil {
			log.Printf("preview capture skipped at %.2fs: %v", point, err)
			continue
		}

		content, err := os.ReadFile(outputPath)
		if err != nil {
			continue
		}
		candidates = append(candidates, ScreenshotPreviewCandidate{
			ID:          fmt.Sprintf("candidate-%02d", len(candidates)+1),
			TimeSeconds: point,
			TimeLabel:   formatSecondClockValue(point),
			PreviewData: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(content),
		})
	}

	if len(candidates) < previewMinCount {
		return nil, fmt.Errorf("not enough preview candidates generated: %d", len(candidates))
	}

	markRecommendedPreviewCandidates(candidates, 5)
	return candidates, nil
}

var seasonEpisodePattern = regexp.MustCompile(`(?i)S\d{1,2}E\d{1,3}`)
var seasonOnlyPattern = regexp.MustCompile(`(?i)S\d{1,2}`)
var multiEpisodePattern = regexp.MustCompile(`(?i)S\d{1,2}E\d{1,3}\s*(?:[-~]\s*(?:S?\d{1,2})?E?\d{1,3}|E\d{1,3})`)

func extractSeasonEpisode(text string) string {
	if text == "" {
		return ""
	}
	if match := seasonEpisodePattern.FindString(text); match != "" {
		return strings.ToUpper(match)
	}
	if match := seasonOnlyPattern.FindString(text); match != "" {
		return strings.ToUpper(match)
	}
	return ""
}

func parseSeasonEpisodeNumbers(seasonEpisode string) (int, int, bool) {
	re := regexp.MustCompile(`(?i)^S(\d{1,2})(?:E(\d{1,3}))?$`)
	match := re.FindStringSubmatch(strings.TrimSpace(seasonEpisode))
	if match == nil {
		return 0, 0, false
	}
	season, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, 0, false
	}
	if match[2] == "" {
		return season, 0, false
	}
	episode, err := strconv.Atoi(match[2])
	if err != nil {
		return 0, 0, false
	}
	return season, episode, true
}

func findTargetVideoFile(path string, contentName string) (string, error) {
	videoExtensions := map[string]bool{
		".mkv": true, ".mp4": true, ".ts": true, ".avi": true,
		".wmv": true, ".mov": true, ".flv": true, ".m2ts": true,
	}

	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return "", fmt.Errorf("path does not exist: %s", path)
	}
	if err != nil {
		return "", fmt.Errorf("failed to stat path: %v", err)
	}

	if !info.IsDir() {
		if videoExtensions[strings.ToLower(filepath.Ext(path))] {
			return path, nil
		}
		return "", fmt.Errorf("path is not a supported video file: %s", path)
	}

	type videoFileInfo struct {
		path string
		size int64
	}
	videoFiles := make([]videoFileInfo, 0)
	err = filepath.Walk(path, func(filePath string, fileInfo os.FileInfo, walkErr error) error {
		if walkErr != nil {
			log.Printf("warning: failed to visit %s: %v", filePath, walkErr)
			return nil
		}
		if fileInfo.IsDir() {
			return nil
		}
		if videoExtensions[strings.ToLower(filepath.Ext(filePath))] {
			videoFiles = append(videoFiles, videoFileInfo{path: filePath, size: fileInfo.Size()})
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("failed to walk directory: %v", err)
	}
	if len(videoFiles) == 0 {
		return "", fmt.Errorf("no video files found in: %s", path)
	}
	if len(videoFiles) == 1 {
		return videoFiles[0].path, nil
	}

	seasonEpisode := ""
	if strings.TrimSpace(contentName) != "" {
		seasonEpisode = extractSeasonEpisode(contentName)
	}
	if seasonEpisode == "" {
		seasonEpisode = extractSeasonEpisode(filepath.Base(path))
	}

	if seasonEpisode != "" {
		targetSeason, targetEpisode, hasEpisode := parseSeasonEpisodeNumbers(seasonEpisode)
		if targetSeason > 0 {
			if !hasEpisode {
				targetEpisode = 1
			}

			type episodeCandidate struct {
				episode int
				isMulti bool
				path    string
			}
			episodeMatches := make([]episodeCandidate, 0)
			seasonCandidates := make([]episodeCandidate, 0)

			for _, file := range videoFiles {
				baseName := filepath.Base(file.path)
				candidate := extractSeasonEpisode(baseName)
				if candidate == "" {
					continue
				}
				candSeason, candEpisode, candHasEpisode := parseSeasonEpisodeNumbers(candidate)
				if candSeason != targetSeason || !candHasEpisode {
					continue
				}
				item := episodeCandidate{
					episode: candEpisode,
					isMulti: multiEpisodePattern.MatchString(baseName),
					path:    file.path,
				}
				seasonCandidates = append(seasonCandidates, item)
				if candEpisode == targetEpisode {
					episodeMatches = append(episodeMatches, item)
				}
			}

			if len(episodeMatches) > 0 {
				sort.SliceStable(episodeMatches, func(i, j int) bool {
					if episodeMatches[i].isMulti != episodeMatches[j].isMulti {
						return !episodeMatches[i].isMulti
					}
					return episodeMatches[i].path < episodeMatches[j].path
				})
				return episodeMatches[0].path, nil
			}

			if len(seasonCandidates) > 0 {
				sort.SliceStable(seasonCandidates, func(i, j int) bool {
					if seasonCandidates[i].episode != seasonCandidates[j].episode {
						return seasonCandidates[i].episode < seasonCandidates[j].episode
					}
					if seasonCandidates[i].isMulti != seasonCandidates[j].isMulti {
						return !seasonCandidates[i].isMulti
					}
					return seasonCandidates[i].path < seasonCandidates[j].path
				})
				return seasonCandidates[0].path, nil
			}
		}
	}

	sort.SliceStable(videoFiles, func(i, j int) bool {
		if videoFiles[i].size != videoFiles[j].size {
			return videoFiles[i].size > videoFiles[j].size
		}
		return videoFiles[i].path < videoFiles[j].path
	})
	if videoFiles[0].size < 100*1024*1024 {
		log.Printf("warning: selected largest video file is smaller than 100MB and may not be the main feature")
	}
	return videoFiles[0].path, nil
}

func uploadToPixhost(imagePath string, cfg pixhostUploadConfig) (string, error) {
	if strings.TrimSpace(cfg.DirectHost) == "" {
		cfg = newPixhostUploadConfig("")
	}
	apiURLs := []string{
		cfg.UploadAPIURL,
		"http://pt-nexus-proxy.sqing33.dpdns.org/" + cfg.UploadAPIURL,
		"http://pt-nexus-proxy.1395251710.workers.dev/" + cfg.UploadAPIURL,
	}

	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		for _, apiURL := range apiURLs {
			showURL, statusCode, err := uploadToPixhostDirectStream(imagePath, apiURL)
			if err == nil && strings.TrimSpace(showURL) != "" {
				return strings.TrimSpace(showURL), nil
			}
			if err != nil {
				lastErr = err
			} else if statusCode > 0 {
				lastErr = fmt.Errorf("pixhost HTTP %d", statusCode)
			}
		}
		if attempt < 3 {
			time.Sleep(2 * time.Second)
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("pixhost upload failed")
	}
	return "", lastErr
}

func uploadToPixhostDirectStream(imagePath string, apiURL string) (string, int, error) {
	pr, pw := io.Pipe()
	writer := multipart.NewWriter(pw)

	var writeErr error
	go func() {
		defer func() {
			if writeErr == nil {
				_ = pw.Close()
			}
		}()
		defer writer.Close()

		file, err := os.Open(imagePath)
		if err != nil {
			writeErr = err
			_ = pw.CloseWithError(err)
			return
		}
		defer file.Close()

		part, err := writer.CreateFormFile("img", filepath.Base(imagePath))
		if err != nil {
			writeErr = err
			_ = pw.CloseWithError(err)
			return
		}
		if _, err := io.Copy(part, file); err != nil {
			writeErr = err
			_ = pw.CloseWithError(err)
			return
		}
		if err := writer.WriteField("content_type", "0"); err != nil {
			writeErr = err
			_ = pw.CloseWithError(err)
			return
		}
	}()

	req, err := http.NewRequest(http.MethodPost, apiURL, pr)
	if err != nil {
		_ = pr.Close()
		return "", 0, err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36")

	client := &http.Client{Timeout: 180 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		_ = pr.Close()
		if writeErr != nil {
			return "", 0, writeErr
		}
		return "", 0, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", resp.StatusCode, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", resp.StatusCode, fmt.Errorf("pixhost HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	parsed := map[string]any{}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return "", resp.StatusCode, fmt.Errorf("failed to parse pixhost response: %w body=%s", err, compactResponseBody(string(respBody)))
	}
	// 优先用 th_url 推导直链：pixhost 会把图片落到不同镜像节点（t3.pixhost.cc → img3.pixhost.cc），
	// 配置里写死的 img2 主机对其它节点会 302 到 removed.png。
	thumbURL := strings.TrimSpace(toStringAny(parsed["th_url"], ""))
	if thumbURL == "" {
		if dataMap, ok := parsed["data"].(map[string]any); ok {
			thumbURL = strings.TrimSpace(toStringAny(dataMap["th_url"], ""))
		}
	}
	if direct := pixhostDirectURLFromThumb(thumbURL); direct != "" {
		return direct, resp.StatusCode, nil
	}

	showURL := strings.TrimSpace(toStringAny(parsed["show_url"], ""))
	if showURL == "" {
		if dataMap, ok := parsed["data"].(map[string]any); ok {
			showURL = strings.TrimSpace(toStringAny(dataMap["show_url"], ""))
		}
	}
	if showURL == "" {
		return "", resp.StatusCode, fmt.Errorf("pixhost response did not include show_url")
	}
	return showURL, resp.StatusCode, nil
}

// pixhostDirectURLFromThumb 由缩略图地址（https://t3.pixhost.cc/thumbs/7976/x.png）
// 推导出直链地址（https://img3.pixhost.cc/images/7976/x.png）。
func pixhostDirectURLFromThumb(thURL string) string {
	parsed, err := neturl.Parse(strings.TrimSpace(thURL))
	if err != nil || parsed == nil || parsed.Host == "" {
		return ""
	}
	host := strings.ToLower(parsed.Host)
	if !strings.HasPrefix(host, "t") || !strings.Contains(host, "pixhost.") {
		return ""
	}
	directHost := "img" + strings.TrimPrefix(host, "t")
	path := parsed.Path
	if strings.HasPrefix(path, "/thumbs/") {
		path = "/images/" + strings.TrimPrefix(path, "/thumbs/")
	} else if !strings.HasPrefix(path, "/images/") {
		return ""
	}
	return "https://" + directHost + path
}

func compactResponseBody(text string) string {
	trimmed := strings.TrimSpace(text)
	if len([]rune(trimmed)) <= 240 {
		return trimmed
	}
	runes := []rune(trimmed)
	return string(runes[:240]) + "..."
}
