package shell

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testVodConfigJSON 是一份最小 TVBox 点播配置：一个 CMS 站点。
const testVodConfigJSON = `{"sites":[{"key":"a","name":"站点A","type":1,"api":"http://example.com/api"}]}`

func newVodConfigServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(testVodConfigJSON))
	}))
}

// newVodBodyServer 返回固定 body 的测试服务器（目录 JSON 用，不走 TVBox 配置）。
func newVodBodyServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
}

// testVodListResponseJSON 是 agg 风格的列表响应（不是 TVBox 配置）：
// 有 class/list 但没有 sites，Parse 出 0 站点。
const testVodListResponseJSON = `{"code":1,"msg":"ok","class":[{"type_id":1,"type_name":"电影"}],"list":[{"vod_id":1,"vod_name":"寻梦环游记"}]}`

func TestImportVodSourceRejectsZeroSites(t *testing.T) {
	good := newVodConfigServer(t)
	t.Cleanup(good.Close)
	svc := newTestService(t)
	if _, err := svc.SetCloudflareVodURL(good.URL + "/vod.json"); err != nil {
		t.Fatalf("先导入好源: %v", err)
	}
	bad := newVodBodyServer(t, testVodListResponseJSON)
	t.Cleanup(bad.Close)
	if _, err := svc.ImportVodSource(bad.URL + "/agg"); err == nil {
		t.Fatal("0 站点源导入成功，想要错误（不能把好源清空成 0 站）")
	}
	st := svc.GetVodSourceStatus()
	if st.Sites != 1 || st.CloudflareURL != good.URL+"/vod.json" {
		t.Fatalf("0 站点导入后状态 = %+v，想要仍是好源/1 站", st)
	}
}

func TestSetCloudflareVodURLRejectsZeroSites(t *testing.T) {
	good := newVodConfigServer(t)
	t.Cleanup(good.Close)
	svc := newTestService(t)
	if _, err := svc.SetCloudflareVodURL(good.URL + "/vod.json"); err != nil {
		t.Fatalf("先导入好源: %v", err)
	}
	bad := newVodBodyServer(t, testVodListResponseJSON)
	t.Cleanup(bad.Close)
	if _, err := svc.SetCloudflareVodURL(bad.URL + "/agg"); err == nil {
		t.Fatal("0 站点源切入成功，想要错误（当前来源不能被空源顶掉）")
	}
	st := svc.GetVodSourceStatus()
	if st.Kind != VodSourceCloudflare || st.CloudflareURL != good.URL+"/vod.json" || st.Sites != 1 {
		t.Fatalf("0 站点切入后状态 = %+v，想要仍是好源/1 站", st)
	}
}

func TestVodSourceStatusDefaults(t *testing.T) {
	svc := newTestService(t)
	st := svc.GetVodSourceStatus()
	if st.Kind != VodSourceLocal || st.LocalRef != "" || st.CloudflareURL != "" || st.DirectoryURL != "" || st.UpdatedAt != 0 || st.Sites != 0 {
		t.Fatalf("默认状态 = %+v，想要 local/空/0", st)
	}
}

func TestSetCloudflareVodURLRejectsNonHTTP(t *testing.T) {
	svc := newTestService(t)
	for _, bad := range []string{"", "not a url", "/tmp/vod.json", "file:///tmp/vod.json", "ftp://example.com/vod.json"} {
		if _, err := svc.SetCloudflareVodURL(bad); err == nil {
			t.Fatalf("SetCloudflareVodURL(%q) 成功，想要错误（只要 http(s) 地址）", bad)
		}
	}
}

func TestSetCloudflareVodURLImportsAndPersists(t *testing.T) {
	srv := newVodConfigServer(t)
	t.Cleanup(srv.Close)
	svc := newTestService(t)
	res, err := svc.SetCloudflareVodURL(srv.URL + "/vod.json")
	if err != nil {
		t.Fatalf("SetCloudflareVodURL: %v", err)
	}
	if res.Sites != 1 {
		t.Fatalf("导入站点数 = %d，想要 1", res.Sites)
	}
	st := svc.GetVodSourceStatus()
	if st.Kind != VodSourceCloudflare || st.CloudflareURL != srv.URL+"/vod.json" || st.Sites != 1 {
		t.Fatalf("状态 = %+v，想要 cloudflare/该地址/1 站", st)
	}
	if st.UpdatedAt == 0 || time.Since(time.Unix(st.UpdatedAt, 0)) > time.Minute {
		t.Fatalf("UpdatedAt = %d，想要最近的时间", st.UpdatedAt)
	}
	// 换一个服务实例读同一 store：来源与地址要能读回。
	svc2 := newPlaybackSettingsService(t, svc.store)
	st2 := svc2.GetVodSourceStatus()
	if st2.Kind != VodSourceCloudflare || st2.CloudflareURL != srv.URL+"/vod.json" {
		t.Fatalf("重读状态 = %+v，想要 cloudflare/该地址", st2)
	}
}

func TestRefreshCloudflareVodSource(t *testing.T) {
	svc := newTestService(t)
	if _, err := svc.RefreshCloudflareVodSource(); err == nil {
		t.Fatal("未填 CF 地址时 RefreshCloudflareVodSource 成功，想要错误")
	}
	srv := newVodConfigServer(t)
	t.Cleanup(srv.Close)
	if _, err := svc.SetCloudflareVodURL(srv.URL + "/vod.json"); err != nil {
		t.Fatal(err)
	}
	res, err := svc.RefreshCloudflareVodSource()
	if err != nil {
		t.Fatalf("RefreshCloudflareVodSource: %v", err)
	}
	if res.Sites != 1 {
		t.Fatalf("刷新后站点数 = %d，想要 1", res.Sites)
	}
}

func TestUseLocalVodSource(t *testing.T) {
	svc := newTestService(t)
	if _, err := svc.UseLocalVodSource(); err == nil {
		t.Fatal("未导入过本地源时 UseLocalVodSource 成功，想要错误")
	}
	path := filepath.Join(t.TempDir(), "vod.json")
	if err := os.WriteFile(path, []byte(testVodConfigJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ImportVodSource(path); err != nil {
		t.Fatalf("ImportVodSource(本地文件): %v", err)
	}
	st := svc.GetVodSourceStatus()
	if st.Kind != VodSourceLocal || st.LocalRef != path || st.Sites != 1 {
		t.Fatalf("本地导入后状态 = %+v，想要 local/该文件/1 站", st)
	}
	srv := newVodConfigServer(t)
	t.Cleanup(srv.Close)
	if _, err := svc.SetCloudflareVodURL(srv.URL + "/vod.json"); err != nil {
		t.Fatal(err)
	}
	if got := svc.GetVodSourceStatus().Kind; got != VodSourceCloudflare {
		t.Fatalf("切 CF 后 Kind = %q，想要 cloudflare", got)
	}
	res, err := svc.UseLocalVodSource()
	if err != nil {
		t.Fatalf("UseLocalVodSource: %v", err)
	}
	if res.Sites != 1 {
		t.Fatalf("切回本地后站点数 = %d，想要 1", res.Sites)
	}
	st = svc.GetVodSourceStatus()
	if st.Kind != VodSourceLocal {
		t.Fatalf("切回本地后 Kind = %q，想要 local", st.Kind)
	}
}

// 删掉的正是已填的 CF 地址时，CF 入口一并清空、来源回到本地。
func TestDeleteSourceClearsCloudflareURL(t *testing.T) {
	srv := newVodConfigServer(t)
	t.Cleanup(srv.Close)
	svc := newTestService(t)
	url := srv.URL + "/vod.json"
	if _, err := svc.SetCloudflareVodURL(url); err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteSource("vod", url); err != nil {
		t.Fatal(err)
	}
	st := svc.GetVodSourceStatus()
	if st.CloudflareURL != "" || st.Kind != VodSourceLocal {
		t.Fatalf("删 CF 源后状态 = %+v，想要地址清空、回到 local", st)
	}
}

func TestCfVodDirectoryURLDefaultAndRoundTrip(t *testing.T) {
	svc := newTestService(t)

	if got := svc.GetCfVodDirectoryURL(); got != DefaultCfVodDirectoryURL {
		t.Fatalf("未设置时 = %q, want 默认目录地址 %q", got, DefaultCfVodDirectoryURL)
	}
	dir := "https://example.com/my-sources.json"
	if err := svc.SetCfVodDirectoryURL(dir); err != nil {
		t.Fatalf("SetCfVodDirectoryURL: %v", err)
	}
	if got := svc.GetCfVodDirectoryURL(); got != dir {
		t.Fatalf("设置后 = %q, want %q", got, dir)
	}
}

func TestSetCfVodDirectoryURLRejectsNonHTTP(t *testing.T) {
	svc := newTestService(t)
	if err := svc.SetCfVodDirectoryURL("ftp://example.com/x.json"); err == nil {
		t.Fatal("非 http(s) 目录地址应该被拒绝")
	}
	if err := svc.SetCfVodDirectoryURL(""); err == nil {
		t.Fatal("空目录地址应该被拒绝")
	}
}

func TestFetchCfVodDirectory(t *testing.T) {
	good := newVodConfigServer(t)
	t.Cleanup(good.Close)
	dead := newVodBodyServer(t, testVodConfigJSON)
	deadURL := dead.URL + "/vod.json"
	dead.Close() // 拉不到：保留（未知，不隐藏）
	dir := newVodBodyServer(t, `{"sources":[
		{"name":"好源","url":"`+good.URL+`/vod.json"},
		{"name":"死源","url":"`+deadURL+`"},
		{"name":"","url":"https://bad.example/x.json"},
		{"name":"坏地址","url":"ftp://bad.example/x.json"}
	]}`)
	t.Cleanup(dir.Close)
	svc := newTestService(t)
	if err := svc.SetCfVodDirectoryURL(dir.URL + "/sources.json"); err != nil {
		t.Fatalf("SetCfVodDirectoryURL: %v", err)
	}
	got, err := svc.FetchCfVodDirectory()
	if err != nil {
		t.Fatalf("FetchCfVodDirectory: %v", err)
	}
	if len(got) != 2 || got[0].Name != "好源" || got[0].Sites != 1 || got[1].Name != "死源" || got[1].Sites != -1 {
		t.Fatalf("拉取结果 = %#v, want 好源(Sites=1)+死源(Sites=-1)", got)
	}
}

// TestFetchCfVodDirectoryFiltersUnsupported：目录里 0 站点的源
// （能拉到、解析出 0 个支持格式站点，如 agg 的列表响应）不进下拉框。
func TestFetchCfVodDirectoryFiltersUnsupported(t *testing.T) {
	good := newVodConfigServer(t)
	t.Cleanup(good.Close)
	bad := newVodBodyServer(t, testVodListResponseJSON)
	t.Cleanup(bad.Close)
	dir := newVodBodyServer(t, `{"sources":[
		{"name":"好源","url":"`+good.URL+`/vod.json"},
		{"name":"空源","url":"`+bad.URL+`/agg"}
	]}`)
	t.Cleanup(dir.Close)
	svc := newTestService(t)
	if err := svc.SetCfVodDirectoryURL(dir.URL + "/sources.json"); err != nil {
		t.Fatalf("SetCfVodDirectoryURL: %v", err)
	}
	got, err := svc.FetchCfVodDirectory()
	if err != nil {
		t.Fatalf("FetchCfVodDirectory: %v", err)
	}
	if len(got) != 1 || got[0].Name != "好源" || got[0].Sites != 1 {
		t.Fatalf("拉取结果 = %#v, want 只有好源(Sites=1)，0 站点的空源要滤掉", got)
	}
}

func TestFetchCfVodDirectoryAcceptsBareArray(t *testing.T) {
	dir := newVodBodyServer(t, `[{"name":"甲","url":"https://a.example/vod.json"}]`)
	svc := newTestService(t)
	if err := svc.SetCfVodDirectoryURL(dir.URL + "/sources.json"); err != nil {
		t.Fatalf("SetCfVodDirectoryURL: %v", err)
	}
	got, err := svc.FetchCfVodDirectory()
	if err != nil {
		t.Fatalf("FetchCfVodDirectory: %v", err)
	}
	if len(got) != 1 || got[0].Name != "甲" {
		t.Fatalf("裸数组结果 = %#v, want 1 项", got)
	}
}

func TestFetchCfVodDirectoryErrors(t *testing.T) {
	svc := newTestService(t)
	bad := newVodBodyServer(t, `not json`)
	if err := svc.SetCfVodDirectoryURL(bad.URL + "/sources.json"); err != nil {
		t.Fatalf("SetCfVodDirectoryURL: %v", err)
	}
	if _, err := svc.FetchCfVodDirectory(); err == nil {
		t.Fatal("非法 JSON 应该返回错误，不能静默当成空目录")
	}
}

// TestFetchCfVodDirectoryRejectsOversized：目录地址可由用户改、服务端不可信，
// 正文必须有上限，不能无限读进内存（与 config 拉取的上限口径一致）。
func TestFetchCfVodDirectoryRejectsOversized(t *testing.T) {
	dir := newVodBodyServer(t, strings.Repeat(" ", (4<<20)+1))
	t.Cleanup(dir.Close)
	svc := newTestService(t)
	if err := svc.SetCfVodDirectoryURL(dir.URL + "/sources.json"); err != nil {
		t.Fatalf("SetCfVodDirectoryURL: %v", err)
	}
	_, err := svc.FetchCfVodDirectory()
	if err == nil || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("超限目录应报大小错误，got %v", err)
	}
}

// TestMigrateLegacyDomain：已存旧域名地址读出时改写新域名，其他地址不动。
func TestMigrateLegacyDomain(t *testing.T) {
	cases := map[string]string{
		"https://live.ciweihaha.win/vod.json":       "https://live.ciweihaha.dpdns.org/vod.json",
		"https://ysp.ciweihaha.win/agg":             "https://ysp.ciweihaha.dpdns.org/agg",
		"https://live.ciweihaha.dpdns.org/vod.json": "https://live.ciweihaha.dpdns.org/vod.json",
		"https://example.com/vod.json":              "https://example.com/vod.json",
		"":                                          "",
	}
	for in, want := range cases {
		if got := migrateLegacyDomain(in); got != want {
			t.Errorf("migrateLegacyDomain(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestFetchCfVodDirectoryRetriesTransientFailure：目录服务偶发 502
// （上一轮云电脑实测初拉失败、手动刷新才恢复）时自动重试一次，
// 不把一次抖动直接变成「目录暂时拉不到」。
func TestFetchCfVodDirectoryRetriesTransientFailure(t *testing.T) {
	good := newVodConfigServer(t)
	t.Cleanup(good.Close)
	var hits int32
	dir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&hits, 1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sources":[{"name":"好源","url":"` + good.URL + `/vod.json"}]}`))
	}))
	t.Cleanup(dir.Close)
	svc := newTestService(t)
	if err := svc.SetCfVodDirectoryURL(dir.URL + "/sources.json"); err != nil {
		t.Fatalf("SetCfVodDirectoryURL: %v", err)
	}
	got, err := svc.FetchCfVodDirectory()
	if err != nil {
		t.Fatalf("FetchCfVodDirectory: %v（502 后应重试成功）", err)
	}
	if len(got) != 1 || got[0].Name != "好源" || got[0].Sites != 1 {
		t.Fatalf("拉取结果 = %#v, want 好源(Sites=1)", got)
	}
	if hits != 2 {
		t.Fatalf("目录请求次数 = %d, want 2（失败一次 + 重试一次）", hits)
	}
}

// TestFetchCfVodDirectoryNoRetryOn404：目录不存在（404）重试也没用，
// 只请求一次、立即报错，前端照常用内置源顶着。
func TestFetchCfVodDirectoryNoRetryOn404(t *testing.T) {
	var hits int32
	dir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(dir.Close)
	svc := newTestService(t)
	if err := svc.SetCfVodDirectoryURL(dir.URL + "/sources.json"); err != nil {
		t.Fatalf("SetCfVodDirectoryURL: %v", err)
	}
	if _, err := svc.FetchCfVodDirectory(); err == nil {
		t.Fatal("404 应返回错误")
	}
	if hits != 1 {
		t.Fatalf("目录请求次数 = %d, want 1（404 不重试）", hits)
	}
}
