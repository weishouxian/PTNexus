package sitetask

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	_ "image/png" // 站点验证码是 imagepng() 输出，注册解码器
	"net/http"
	"strings"

	"github.com/pt-nexus/server/internal/platform/logx"
)

// 本文件负责还原 NexusPHP 的签到图形验证码（就是签到表单里那个 imagehash / imagestring）。
//
// 为什么能还原得很准，取决于站点那边的实现（见 nexusphp-php8 的 ImageCaptchaDriver）：
//   - 答案本身就存在站点库里（regimages.imagestring），不是「考点」，客户端只能从图上抄；
//   - 图是 imagecreatefrompng(固定背景) + imagesetpixel(随机噪点) + imagestring(字体 5)
//     拼出来的：字形是 9×15 的固定位图、纯黑、无抗锯齿，位置按「居中」算出来，
//     所以这不是 OCR，是「按坐标对图」——形近字（1/7、8/B、6/5）也不会串；
//   - 噪点是每次请求重新 rand() 撒的，而同一个 imagehash 可以反复取图（解码只在
//     校验时才删记录），所以多取几帧做多数表决，随机噪点几乎能被完全剔除。
//
// 剩下剔不掉的是背景图自带的纹理（reg1~5.png 固定 5 张），靠打分里的「误亮轻罚」容忍。

const (
	// captchaGlyphWidth / captchaGlyphHeight 对应 PHP 的 imageFontWidth(5) / imageFontHeight(5)。
	captchaGlyphWidth  = 9
	captchaGlyphHeight = 15
	// captchaGlyphStride 是每个字符（含它后面那个空格字符）前进的像素数。
	// PHP 会把原文拆成 "A B C 1 2 3" 再画，所以第 i 个真字符的起点是 i*2*stride。
	captchaGlyphStride = 9
	// captchaLengthMin / captchaLengthMax 是允许的验证码长度区间：
	// random_str() 默认 6 位，站点改过长度时靠整体匹配置信度自己找回来。
	captchaLengthMin = 4
	captchaLengthMax = 8
	// captchaDarkThreshold 判定「这个像素是墨」的阈值（16 位色值，约 96/255）。
	// 取这么紧是因为字形是纯黑 (0,0,0)，放宽会把背景纹理也算成墨。
	captchaDarkThreshold = 0x6000
	// solveCaptchaMinConfidence 是单个字符可接受的最低置信度，低于它就整体放弃。
	// 宁可不上报「签到失败」，也不用一个可能错的码去撞站点（错码会白烧一次 hash）。
	solveCaptchaMinConfidence = 0.62
	// 打分权重：漏笔最致命，多出来的墨（噪点/背景）只是干扰，罚得轻。
	scoreInkHit      = 1.0
	scoreInkMiss     = -1.0
	scoreInkSpurious = -0.55
	// scoreInkUncovered 是「窗口外的墨」的罚分系数。
	// 长度靠它来定：猜短了会把首尾字符甩在窗口外，那些墨没人认领，必须扣回来，
	// 否则「从第二个字符开始的 4 位」会和「完整的 6 位」打成平手（前者的 4 个字符同样满分）。
	scoreInkUncovered = 1.2
)

// captchaMask 是二值化（多数表决后）的验证码位图。
type captchaMask struct {
	w    int
	h    int
	bits []bool // 行优先，true 表示该像素是墨
}

// dark 判断坐标是否落在墨上（越界当空白）。
func (m *captchaMask) dark(x, y int) bool {
	if m == nil || x < 0 || y < 0 || x >= m.w || y >= m.h {
		return false
	}
	return m.bits[y*m.w+x]
}

// countInkAll 统计整张位图的墨像素数。
func (m *captchaMask) countInkAll() int {
	if m == nil {
		return 0
	}
	total := 0
	for _, bit := range m.bits {
		if bit {
			total++
		}
	}
	return total
}

// countInk 统计指定矩形内的墨像素数（越界自动裁剪）。
func (m *captchaMask) countInk(x0, y0, width, height int) int {
	if m == nil {
		return 0
	}
	total := 0
	for y := y0; y < y0+height; y++ {
		if y < 0 || y >= m.h {
			continue
		}
		for x := x0; x < x0+width; x++ {
			if x < 0 || x >= m.w {
				continue
			}
			if m.bits[y*m.w+x] {
				total++
			}
		}
	}
	return total
}

// solveNexusPHPCaptcha 从同一 imagehash 的若干帧图片里还原验证码。
//
// 参数/返回：frames 是同一张验证码的多次抓取结果（至少 1 帧，≥2 帧才能投掉噪点）；
// 返回识别结果、整串最低的字符置信度。
// 失败场景：图片无法解码、尺寸不一致、置信度过低、长度推不出来。
// 副作用：无（纯计算，测试可以直接喂合成图）。
func solveNexusPHPCaptcha(frames [][]byte) (string, float64, error) {
	mask, err := voteCaptchaMask(frames)
	if err != nil {
		return "", 0, err
	}
	totalInk := mask.countInkAll()
	bestCode := ""
	bestScore := -1e18
	bestConf := 0.0
	// 长度不写死：站点换过 random_str 长度时，猜错长度会让整体明显变形，
	// 让「哪个长度的整体最像」自己决出结果，比硬编码 6 位更耐改。
	for length := captchaLengthMin; length <= captchaLengthMax; length++ {
		x0, y0, ok := captchaTextOrigin(mask, length)
		if !ok {
			continue
		}
		code, confidence, lineScore, ok := matchCaptchaLine(mask, x0, y0, length)
		if !ok {
			// 这一位怎么也对不上（比如长度猜长了，末尾落在空白处），这个长度直接淘汰。
			continue
		}
		// 扣掉窗口外的墨：长度猜短时首尾字符会被甩在外面，那些墨不该白扔。
		covered := mask.countInk(x0, y0, captchaGlyphStride*(2*length-1), captchaGlyphHeight)
		uncovered := totalInk - covered
		if uncovered < 0 {
			uncovered = 0
		}
		score := lineScore - scoreInkUncovered*float64(uncovered)
		if score > bestScore {
			bestScore, bestCode, bestConf = score, code, confidence
		}
	}
	if bestCode == "" {
		return "", 0, fmt.Errorf("验证码图片尺寸异常（%dx%d），无法定位字符", mask.w, mask.h)
	}
	if bestConf < solveCaptchaMinConfidence {
		return "", bestConf, fmt.Errorf("字符置信度不足（%.2f）", bestConf)
	}
	return bestCode, bestConf, nil
}

// voteCaptchaMask 把多帧图片合成一张位图：某像素在过半帧里都是墨，才认为是墨。
//
// 为什么用「过半」而不是「取最暗」：字形每帧都在（必然过半），随机噪点只出现在
// 少数帧上（自然被投掉）；取最暗反而会把噪点留下的黑点全部保留。
func voteCaptchaMask(frames [][]byte) (*captchaMask, error) {
	if len(frames) == 0 {
		return nil, fmt.Errorf("没有可识别的验证码图片")
	}
	images := make([]image.Image, 0, len(frames))
	for index, frame := range frames {
		img, _, err := image.Decode(bytes.NewReader(frame))
		if err != nil || img == nil {
			// 单帧坏掉不必整体失败：还有别的帧能投票（只有 1 帧时才会退化成失败）。
			logx.Warnf(logModule, "验证码图片解码失败 frame=%d err=%v", index, err)
			continue
		}
		images = append(images, img)
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("验证码图片无法解码")
	}
	first := images[0].Bounds()
	width, height := first.Dx(), first.Dy()
	need := len(images)/2 + 1
	mask := &captchaMask{w: width, h: height, bits: make([]bool, width*height)}
	hits := make([]int, width*height)
	for _, img := range images {
		bounds := img.Bounds()
		if bounds.Dx() != width || bounds.Dy() != height {
			// 尺寸变了说明取图期间换了一张验证码（站点重新 issue），这一帧不可比。
			continue
		}
		for y := 0; y < height; y++ {
			for x := 0; x < width; x++ {
				if isCaptchaInk(img.At(bounds.Min.X+x, bounds.Min.Y+y)) {
					hits[y*width+x]++
				}
			}
		}
	}
	for index, count := range hits {
		mask.bits[index] = count >= need
	}
	return mask, nil
}

// isCaptchaInk 判断像素是不是「黑墨」。
func isCaptchaInk(value color.Color) bool {
	r, g, b, _ := value.RGBA()
	return r < captchaDarkThreshold && g < captchaDarkThreshold && b < captchaDarkThreshold
}

// captchaTextOrigin 按 PHP outputImage() 的居中算法算出文字左上角。
//
// 参数/返回：mask 为位图，length 为假设的字符数；ok=false 表示这个长度放不下。
// 公式与站点一致：textwidth = 9 * (2*length-1)，水平/垂直都居中取 floor。
func captchaTextOrigin(mask *captchaMask, length int) (int, int, bool) {
	if length <= 0 {
		return 0, 0, false
	}
	textWidth := captchaGlyphStride * (2*length - 1)
	if textWidth > mask.w || captchaGlyphHeight > mask.h {
		return 0, 0, false
	}
	return (mask.w - textWidth) / 2, (mask.h - captchaGlyphHeight) / 2, true
}

// matchCaptchaLine 按行匹配出一串字符。
//
// 参数/返回：返回识别结果、整串最低置信度、整行得分，以及「每位都够可信」。
// ok=false 表示某一位怎么都对不上（通常是长度猜错，末尾落在空白处）。
func matchCaptchaLine(mask *captchaMask, x0, y0, length int) (string, float64, float64, bool) {
	var builder strings.Builder
	builder.Grow(length)
	lowest := 1.0
	total := 0.0
	for index := 0; index < length; index++ {
		x := x0 + index*2*captchaGlyphStride
		glyph, confidence := matchFont5Glyph(mask, x, y0)
		if glyph.ch == 0 {
			return "", 0, 0, false
		}
		if confidence < solveCaptchaMinConfidence {
			return "", confidence, 0, false
		}
		builder.WriteByte(glyph.ch)
		total += font5GlyphScore(mask, x, y0, glyph)
		if confidence < lowest {
			lowest = confidence
		}
	}
	return builder.String(), lowest, total, true
}

// matchFont5Glyph 在指定位置找最像的字体 5 字符。
//
// 参数/返回：返回最佳候选与其置信度（得分 / 该字形的实心像素数）。
func matchFont5Glyph(mask *captchaMask, x0, y0 int) (font5Glyph, float64) {
	best := font5Glyph{}
	bestScore := -1e9
	for _, glyph := range font5Glyphs {
		score := font5GlyphScore(mask, x0, y0, glyph)
		if score > bestScore {
			bestScore, best = score, glyph
		}
	}
	dark := font5GlyphDark(best)
	if dark == 0 {
		return font5Glyph{}, 0
	}
	return best, bestScore / float64(dark)
}

// font5GlyphScore 给「字形 vs 图上这一格」打分。
func font5GlyphScore(mask *captchaMask, x0, y0 int, glyph font5Glyph) float64 {
	score := 0.0
	for row := 0; row < captchaGlyphHeight; row++ {
		bits := glyph.rows[row]
		for col := 0; col < captchaGlyphWidth; col++ {
			wantInk := bits>>col&1 == 1
			hasInk := mask.dark(x0+col, y0+row)
			switch {
			case wantInk && hasInk:
				score += scoreInkHit
			case wantInk && !hasInk:
				score += scoreInkMiss
			case !wantInk && hasInk:
				score += scoreInkSpurious
			}
		}
	}
	return score
}

// fetchCaptchaFrames 对同一个 imagehash 连取几帧图。
//
// 参数/返回：count 为期望帧数；返回成功取到的帧（可能少于 count）。
// 失败场景：一帧都取不到、HTTP 非 2xx、响应为空。
// 副作用：向站点发起 count 次 GET（只读，不会消耗 imagehash）。
func fetchCaptchaFrames(ctx context.Context, cookie, imageURL string, count int) ([][]byte, error) {
	if strings.TrimSpace(imageURL) == "" {
		return nil, fmt.Errorf("验证码地址为空")
	}
	if count < 1 {
		count = 1
	}
	headers := map[string]string{
		"Accept": "image/png,image/*;q=0.8,*/*;q=0.5",
	}
	if strings.TrimSpace(cookie) != "" {
		headers["Cookie"] = cookie
	}
	frames := make([][]byte, 0, count)
	var lastErr error
	for index := 0; index < count; index++ {
		body, status, err := doTaskRequest(ctx, http.MethodGet, imageURL, headers, "")
		if err != nil {
			lastErr = err
			continue
		}
		if status < 200 || status >= 300 {
			lastErr = fmt.Errorf("验证码图片返回 HTTP %d", status)
			continue
		}
		if len(body) == 0 {
			lastErr = fmt.Errorf("验证码图片为空")
			continue
		}
		frames = append(frames, body)
	}
	if len(frames) == 0 {
		if lastErr == nil {
			lastErr = fmt.Errorf("验证码图片获取失败")
		}
		return nil, lastErr
	}
	return frames, nil
}
