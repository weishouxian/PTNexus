package sitetask

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math/rand"
	"testing"
)

// 本测试验证验证码识别链路：合成一张跟 NexusPHP outputImage() 同构的图
// （白底 + 随机噪点 + 字体 5 的居中文字），确认定位、单帧二值化、多帧投票、
// 长度推断都能把 6 位码原样还原。
//
// 为什么不拿真实站点图做夹具：真实图体积大且带用户站点信息；这里只需要复现
// 「字形是字体 5 位图、位置居中、噪点随机」这三个前提，就能覆盖识别逻辑本身。

// lookupFont5Glyph 在字形表里按字符查位图（找不到返回零值）。
func lookupFont5Glyph(ch byte) (font5Glyph, bool) {
	for _, glyph := range font5Glyphs {
		if glyph.ch == ch {
			return glyph, true
		}
	}
	return font5Glyph{}, false
}

// renderCaptchaFrame 按 PHP 的方式合成一帧验证码图片。
//
// noise 是噪点数量，seed 决定噪点分布：同一 text + 不同 seed = 真实场景下的「多帧取图」。
func renderCaptchaFrame(t *testing.T, text string, width, height, noise int, seed int64) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)

	rnd := rand.New(rand.NewSource(seed))
	for index := 0; index < noise; index++ {
		x := rnd.Intn(width)
		y := rnd.Intn(height)
		img.Set(x, y, color.RGBA{
			R: uint8(rnd.Intn(256)),
			G: uint8(rnd.Intn(256)),
			B: uint8(rnd.Intn(256)),
			A: 255,
		})
	}

	// 跟 PHP 一致：字符之间插一个空格再整体居中（implode(' ', str_split($text))）。
	chars := make([]rune, 0, len(text))
	for _, ch := range text {
		chars = append(chars, ch, ' ')
	}
	if len(chars) > 0 {
		chars = chars[:len(chars)-1]
	}
	lineWidth := captchaGlyphStride * len(chars)
	x0 := (width - lineWidth) / 2
	y0 := (height - captchaGlyphHeight) / 2
	ink := color.RGBA{A: 255}
	for index, ch := range chars {
		if ch == ' ' {
			continue
		}
		glyph, ok := lookupFont5Glyph(byte(ch))
		if !ok {
			t.Fatalf("字形表缺少字符 %q", ch)
		}
		drawFont5Glyph(img, x0+index*captchaGlyphStride, y0, glyph, ink)
	}

	var buffer bytes.Buffer
	if err := png.Encode(&buffer, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buffer.Bytes()
}

// drawFont5Glyph 把字形画到图上（1 像素 = 1 位）。
func drawFont5Glyph(img *image.RGBA, x0, y0 int, glyph font5Glyph, ink color.Color) {
	for row := 0; row < captchaGlyphHeight; row++ {
		bits := glyph.rows[row]
		for col := 0; col < captchaGlyphWidth; col++ {
			if bits>>col&1 == 1 {
				img.Set(x0+col, y0+row, ink)
			}
		}
	}
}

// TestSolveNexusPHPCaptchaSingleFrame 验证单帧也能识别（站点关掉噪声时的最简场景）。
func TestSolveNexusPHPCaptchaSingleFrame(t *testing.T) {
	frames := [][]byte{renderCaptchaFrame(t, "ABC123", 200, 50, 0, 1)}
	code, confidence, err := solveNexusPHPCaptcha(frames)
	if err != nil {
		t.Fatalf("solveNexusPHPCaptcha err = %v", err)
	}
	if code != "ABC123" {
		t.Fatalf("code = %q, want ABC123", code)
	}
	if confidence < 0.9 {
		t.Fatalf("confidence = %.2f，干净图不该这么低", confidence)
	}
}

// TestSolveNexusPHPCaptchaVotesNoise 验证多帧投票能压掉随机噪点：
// 单帧带 400 个彩色噪点时识别可能被干扰，三帧投票后必须稳定还原。
func TestSolveNexusPHPCaptchaVotesNoise(t *testing.T) {
	frames := [][]byte{
		renderCaptchaFrame(t, "PRM789", 200, 50, 400, 11),
		renderCaptchaFrame(t, "PRM789", 200, 50, 400, 12),
		renderCaptchaFrame(t, "PRM789", 200, 50, 400, 13),
	}
	code, confidence, err := solveNexusPHPCaptcha(frames)
	if err != nil {
		t.Fatalf("solveNexusPHPCaptcha err = %v", err)
	}
	if code != "PRM789" {
		t.Fatalf("code = %q, want PRM789", code)
	}
	if confidence < solveCaptchaMinConfidence {
		t.Fatalf("confidence = %.2f, want >= %.2f", confidence, solveCaptchaMinConfidence)
	}
}

// TestSolveNexusPHPCaptchaGuessesLength 验证长度不是写死 6 位：
// 4 位、8 位都要能自己找回来（站点改过 random_str($length) 时不会整站失败）。
func TestSolveNexusPHPCaptchaGuessesLength(t *testing.T) {
	cases := []string{"A1B2", "ABCDEFGH", "2345"}
	for _, text := range cases {
		frames := [][]byte{
			renderCaptchaFrame(t, text, 220, 50, 200, 21),
			renderCaptchaFrame(t, text, 220, 50, 200, 22),
			renderCaptchaFrame(t, text, 220, 50, 200, 23),
		}
		code, _, err := solveNexusPHPCaptcha(frames)
		if err != nil {
			t.Fatalf("%s: solveNexusPHPCaptcha err = %v", text, err)
		}
		if code != text {
			t.Fatalf("code = %q, want %q", code, text)
		}
	}
}

// TestSolveNexusPHPCaptchaRejectsBlank 验证「白图」不会被硬猜出一个码：
// 置信度低时必须报错（调用方据此放弃提交，而不是拿错码去撞站点）。
func TestSolveNexusPHPCaptchaRejectsBlank(t *testing.T) {
	blank := image.NewRGBA(image.Rect(0, 0, 200, 50))
	draw.Draw(blank, blank.Bounds(), &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, blank); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	if _, confidence, err := solveNexusPHPCaptcha([][]byte{buffer.Bytes()}); err == nil {
		t.Fatalf("空白图不该识别成功（confidence=%.2f）", confidence)
	}
}

// TestSolveNexusPHPCaptchaBadImage 验证非图片字节给出明确错误，而不是 panic。
func TestSolveNexusPHPCaptchaBadImage(t *testing.T) {
	if _, _, err := solveNexusPHPCaptcha([][]byte{[]byte("not a png")}); err == nil {
		t.Fatal("非图片内容必须报错")
	}
}

// TestCaptchaTextOrigin 验证定位公式跟 PHP 的居中算法一致（多一个像素都不能差）。
func TestCaptchaTextOrigin(t *testing.T) {
	mask := &captchaMask{w: 200, h: 50, bits: make([]bool, 200*50)}
	x0, y0, ok := captchaTextOrigin(mask, 6)
	if !ok {
		t.Fatal("6 位码在 200x50 上应该放得下")
	}
	// textwidth = 9 * (2*6-1) = 99 → x0 = (200-99)/2 = 50；y0 = (50-15)/2 = 17
	if x0 != 50 || y0 != 17 {
		t.Fatalf("origin = (%d,%d), want (50,17)", x0, y0)
	}
	if _, _, ok := captchaTextOrigin(&captchaMask{w: 20, h: 50}, 6); ok {
		t.Fatal("宽度放不下 6 位码时必须返回 false")
	}
}
