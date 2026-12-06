package downloaderclient

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// newProxyTestDownloader 构造一个「代理模式」下载器，并返回测试服务的 host 与端口。
// 参数/返回：serverURL 为 httptest 服务地址；返回 downloader、代理 host、代理端口。
// 失败场景：测试服务地址解析失败时直接让测试失败。
// 副作用：无。
func newProxyTestDownloader(t *testing.T, serverURL string) (Downloader, string, int) {
	t.Helper()
	parsed, err := url.Parse(serverURL)
	if err != nil {
		t.Fatalf("解析测试服务地址失败: %v", err)
	}
	host, portText, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatalf("拆分测试服务地址失败: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("解析测试服务端口失败: %v", err)
	}
	return Downloader{
		ID:       "dl-1",
		Name:     "测试下载器",
		Type:     "qbittorrent",
		Host:     "http://5.135.178.15:8080/",
		Username: "admin",
		Password: "secret",
		Enabled:  true,
		UseProxy: true,
	}, host, port
}

// 覆盖代理加种的四种返回：成功、qB 用 Fails. 拒绝、旧版代理 404、success=false。
// 参数/返回：无入参；断言错误文案符合预期。
// 失败场景：任一分支的错误映射不正确时测试失败。
// 副作用：无，全部走本地 httptest 服务。
func TestPostProxyAddTorrentResponseMapping(t *testing.T) {
	cases := []struct {
		name        string
		status      int
		body        string
		wantErrPart string
	}{
		{name: "成功", status: http.StatusOK, body: `{"success":true,"message":"torrent added"}`},
		{
			name:        "qB 拒绝（Fails.）",
			status:      http.StatusOK,
			body:        `{"success":false,"rejected":true,"message":"Fails."}`,
			wantErrPart: "下载器拒绝了该种子",
		},
		{
			name:        "旧版代理缺少接口",
			status:      http.StatusNotFound,
			body:        "404 page not found",
			wantErrPart: "盒子代理版本过旧",
		},
		{
			name:        "代理返回业务失败",
			status:      http.StatusOK,
			body:        `{"success":false,"message":"login failed"}`,
			wantErrPart: "login failed",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/torrents/add" {
					t.Errorf("请求路径不对: %s", r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			downloader, proxyHost, proxyPort := newProxyTestDownloader(t, server.URL)
			err := downloader.postProxyAddTorrent(proxyHost, proxyPort, []byte(`{}`), "application/json")
			if tc.wantErrPart == "" {
				if err != nil {
					t.Fatalf("期望成功，实际报错: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("期望报错包含 %q，实际成功", tc.wantErrPart)
			}
			if !strings.Contains(err.Error(), tc.wantErrPart) {
				t.Fatalf("期望报错包含 %q，实际: %v", tc.wantErrPart, err)
			}
		})
	}
}

// 校验 URL 加种请求体：host 必须换成代理侧的 127.0.0.1:<端口>，其余参数照搬。
// 参数/返回：无入参；断言请求 JSON 字段。
// 失败场景：host 未替换、参数丢失或类型不对时测试失败。
// 副作用：无，全部走本地 httptest 服务。
func TestAddTorrentURLByProxyPayload(t *testing.T) {
	var captured map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &captured)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()

	downloader, proxyHost, proxyPort := newProxyTestDownloader(t, server.URL)
	// proxyEndpoint 从 Host 里取代理 IP，端口优先用 ProxyPort（<=0 会回落 9090），
	// 所以这里把 Host 指到测试服务、并把 ProxyPort 设成测试服务端口。
	downloader.Host = server.URL + "/"
	downloader.ProxyPort = proxyPort
	if proxyHost != "127.0.0.1" {
		t.Fatalf("测试服务应监听 127.0.0.1，实际: %s", proxyHost)
	}

	skipChecking := false
	options := AddTorrentOptions{
		Paused:          true,
		Tags:            []string{"PT Nexus", "自动发种"},
		Category:        "电影",
		UploadLimitMBps: 3,
		SkipChecking:    &skipChecking,
	}
	if err := downloader.addTorrentURLByProxy("https://example.com/a.torrent", "/downloads", options); err != nil {
		t.Fatalf("代理加种失败: %v", err)
	}

	downloaderPayload, _ := captured["downloader"].(map[string]any)
	if got := toString(downloaderPayload["host"], ""); !strings.HasPrefix(got, "http://127.0.0.1:") {
		t.Fatalf("downloader.host 应替换为代理侧地址，实际: %q", got)
	}
	if got := toString(captured["urls"], ""); got != "https://example.com/a.torrent" {
		t.Fatalf("urls 不正确: %q", got)
	}
	if got := toString(captured["savepath"], ""); got != "/downloads" {
		t.Fatalf("savepath 不正确: %q", got)
	}
	if captured["paused"] != true {
		t.Fatalf("paused 应为 true，实际: %v", captured["paused"])
	}
	if captured["skip_checking"] != false {
		t.Fatalf("skip_checking 应透传 false，实际: %v", captured["skip_checking"])
	}
	if got := toString(captured["tags"], ""); got != "PT Nexus,自动发种" {
		t.Fatalf("tags 不正确: %q", got)
	}
	if got := toString(captured["category"], ""); got != "电影" {
		t.Fatalf("category 不正确: %q", got)
	}
	if upLimit, _ := captured["up_limit"].(float64); upLimit != 3*1024*1024 {
		t.Fatalf("up_limit 应换算成字节，实际: %v", captured["up_limit"])
	}
}

// 校验种子文件加种：走 multipart，文件名与内容原样透传，downloader 仍是代理侧地址。
// 参数/返回：无入参；断言表单字段与上传文件内容。
// 失败场景：表单字段缺失、文件名/内容不一致或 host 未替换时测试失败。
// 副作用：无，全部走本地 httptest 服务。
func TestAddTorrentDataByProxyMultipart(t *testing.T) {
	var (
		formFileName string
		formContent  []byte
		formFields   map[string]string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			t.Errorf("解析 multipart 失败: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		formFields = map[string]string{}
		for key, values := range r.MultipartForm.Value {
			if len(values) > 0 {
				formFields[key] = values[0]
			}
		}
		file, header, err := r.FormFile("torrent")
		if err != nil {
			t.Errorf("缺少 torrent 文件域: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		defer file.Close()
		formFileName = header.Filename
		formContent, _ = io.ReadAll(file)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer server.Close()

	downloader, _, proxyPort := newProxyTestDownloader(t, server.URL)
	downloader.Host = server.URL + "/"
	downloader.ProxyPort = proxyPort

	content := []byte("d4:infod4:name4:teste")
	options := AddTorrentOptions{Paused: false, Tags: []string{"PT Nexus"}}
	// 故意带路径，验证代理侧只取基名（与直连一致）。
	if err := downloader.addTorrentDataByProxy(content, "sub/dir/demo.torrent", "/downloads", options); err != nil {
		t.Fatalf("代理上传种子失败: %v", err)
	}

	if formFileName != "demo.torrent" {
		t.Fatalf("文件名应原样透传，实际: %q", formFileName)
	}
	if string(formContent) != string(content) {
		t.Fatalf("文件内容不一致，实际: %q", string(formContent))
	}
	if got := formFields["savepath"]; got != "/downloads" {
		t.Fatalf("savepath 不正确: %q", got)
	}
	if got := formFields["paused"]; got != "false" {
		t.Fatalf("paused 应为 false，实际: %q", got)
	}
	if got := formFields["tags"]; got != "PT Nexus" {
		t.Fatalf("tags 不正确: %q", got)
	}
	var downloaderPayload map[string]any
	if err := json.Unmarshal([]byte(formFields["downloader"]), &downloaderPayload); err != nil {
		t.Fatalf("downloader 字段不是合法 JSON: %v", err)
	}
	if got := toString(downloaderPayload["host"], ""); !strings.HasPrefix(got, "http://127.0.0.1:") {
		t.Fatalf("downloader.host 应替换为代理侧地址，实际: %q", got)
	}
}
