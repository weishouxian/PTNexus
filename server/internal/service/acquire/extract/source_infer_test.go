package extract

import "testing"

// shuNvNovaHDBody 是 NovaHD 源站模板正文的真实片段（种子 230072 / 庶女 S01E22，2026-12-07 抓取）：
// 字段被压在同一行里、用 [b]xxx[/b] 标记，行首只有一个 `◎首　播`。
const shuNvNovaHDBody = `◎首 播 2026(中国大陆) [b]片名[/b]庶女 [b]译名[/b]千面庶女 [b]年代[/b]2026 [b]产地[/b]中国大陆 [b]类别[/b]爱情 / 古装 [b]语言[/b]汉语普通话 [b]豆瓣链接[/b][url=https://movie.douban.com/subject/38481395/]https://movie.douban.com/subject/38481395/[/url] [b]集数[/b]24 [b]季数[/b]1 [b]片长[/b]15分钟`

// TestInferSourceFromDescriptionMarkup 验证「标记包裹」的产地写法能被识别。
func TestInferSourceFromDescriptionMarkup(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"NovaHD 内嵌 [b]产地[/b]", shuNvNovaHDBody, "source.china"},
		{"【产地】写法", "◎片　　名　庶女\n【产地】中国大陆\n【类别】爱情", "source.china"},
		{"标记式美国", "[b]片名[/b]某某 [b]产地[/b]美国 [b]类别[/b]动作", "source.western"},
		{"标准 ◎产　　地（回归）", "◎片　　名　庶女\n◎产　　地　中国大陆", "source.china"},
		{"带冒号的 ◎产地", "◎产　地：日本", "source.japan"},
		{"没有产地行", "◎片　　名　庶女\n◎类　　别　爱情 / 古装", ""},
		{"只有首播地区不应误判", "◎首　播 2026(中国大陆) [b]片名[/b]庶女", ""},
	}
	for _, c := range cases {
		if got := InferSourceFromDescription(c.body); got != c.want {
			t.Fatalf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}
