// Package tvbox 实现 FongMi多线路 点播站点的 Provider（首期仅 CMS JSON，type=1）。
package tvbox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/unbox/unbox/internal/config"
	"github.com/unbox/unbox/internal/player"
	"github.com/unbox/unbox/internal/provider"
)

// maxCachedEpisodes 是 Detail 剧集缓存的上限：每次 Detail 都把全集
// 剧集记入缓存、永不清，长期浏览会无界膨胀。超限时整体清空后重记
// （剧集可按需从详情重新拉取，清空只是丢缓存、不丢数据）。
const maxCachedEpisodes = 10000

// cacheEpisodes 把剧集记入缓存；与上限之和超限时整体清空后重记
// （剧集可按需从详情重新拉取，清空只是丢缓存、不丢数据）。调用方
// 在持锁期间调用，返回的新 map 要写回调用方的 cache 字段。
func cacheEpisodes(cache map[string]provider.Episode, eps []provider.Episode) map[string]provider.Episode {
	if len(cache)+len(eps) > maxCachedEpisodes {
		cache = make(map[string]provider.Episode, len(eps))
	}
	for _, e := range eps {
		cache[e.ID] = e
	}
	return cache
}

// Provider 是单个 CMS 站点的 Provider 实现。
type Provider struct {
	site config.Site
	c    *client

	mu    sync.Mutex
	cache map[string]provider.Episode // epID → 剧集（Detail 时填充，Resolve 反查）
}

// New 用站点定义构造 Provider。
func New(site config.Site) *Provider {
	return &Provider{
		site:  site,
		c:     newClient(site.API),
		cache: map[string]provider.Episode{},
	}
}

func (p *Provider) ID() string { return p.site.Key }

func (p *Provider) Home(ctx context.Context) ([]provider.Section, error) {
	if classes, err := p.c.categories(ctx); err == nil && len(classes) > 0 {
		sections := make([]provider.Section, 0, len(classes))
		seen := make(map[string]bool, len(classes))
		for _, class := range classes {
			name := strings.TrimSpace(class.TypeName)
			id := class.TypeID.String()
			if id == "" || name == "" || seen[id] {
				continue
			}
			seen[id] = true
			sections = append(sections, provider.Section{ID: id, Title: name, Filters: class.filterGroups()})
		}
		if len(sections) > 0 {
			return sections, nil
		}
	}
	items, err := p.c.videolist(ctx, "", "", 1)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var secs []provider.Section
	for _, v := range items {
		id := v.TypeID.String()
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		secs = append(secs, provider.Section{ID: id, Title: v.TypeName})
	}
	return secs, nil
}

func (p *Provider) Browse(ctx context.Context, cat string, page int) (provider.Page, error) {
	return p.BrowseFiltered(ctx, cat, page, nil)
}

func (p *Provider) BrowseFiltered(ctx context.Context, cat string, page int, filters map[string]string) (provider.Page, error) {
	filterJSON := ""
	if len(filters) > 0 {
		b, err := json.Marshal(filters)
		if err != nil {
			return provider.Page{}, fmt.Errorf("筛选条件序列化失败: %w", err)
		}
		filterJSON = string(b)
	}
	resp, err := p.c.videolistFilteredPage(ctx, cat, "", page, filterJSON)
	if err != nil {
		return provider.Page{}, err
	}
	current := jsonInt(resp.Page)
	if current <= 0 {
		current = page
		if current <= 0 {
			current = 1
		}
	}
	pageCount := jsonInt(resp.PageCount)
	return provider.Page{
		Items:     toItems(resp.List),
		Page:      current,
		PageCount: pageCount,
		Total:     jsonInt(resp.Total),
		HasMore:   pageCount > current || (pageCount == 0 && len(resp.List) > 0),
	}, nil
}

func (p *Provider) Search(ctx context.Context, q string) ([]provider.Item, error) {
	items, err := p.c.videolist(ctx, "", q, 0)
	if err != nil {
		return nil, err
	}
	return toItems(items), nil
}

func (p *Provider) Detail(ctx context.Context, id string) (provider.Media, error) {
	v, err := p.c.detail(ctx, id)
	if err != nil {
		return provider.Media{}, err
	}
	sources := splitSources(v.VodPlayFrom)
	eps := parseEpisodes(id, v.VodPlayURL, sources)
	p.mu.Lock()
	p.cache = cacheEpisodes(p.cache, eps)
	p.mu.Unlock()
	return provider.Media{
		ID:          id,
		Title:       v.VodName,
		Logo:        v.VodPic,
		Group:       v.TypeName,
		Description: v.VodContent,
		Year:        v.VodYear,
		Area:        v.VodArea,
		Type:        v.TypeName,
		Remarks:     v.VodRemarks,
		Sources:     sources,
		Episodes:    eps,
	}, nil
}

// Resolve 按剧集 id（"<vodID>/<线路下标>/<集下标>"）反查播放地址。
func (p *Provider) Resolve(ctx context.Context, epID string) (player.Stream, error) {
	p.mu.Lock()
	ep, ok := p.cache[epID]
	p.mu.Unlock()
	if !ok {
		vodID, _, _, err := parseEpID(epID)
		if err != nil {
			return player.Stream{}, err
		}
		if _, derr := p.Detail(ctx, vodID); derr != nil {
			return player.Stream{}, derr
		}
		p.mu.Lock()
		ep, ok = p.cache[epID]
		p.mu.Unlock()
		if !ok {
			return player.Stream{}, fmt.Errorf("剧集不存在: %s", epID)
		}
	}
	playURL := strings.TrimSpace(ep.URL)
	if !playableAddress(playURL) {
		// 部分私有接口的剧集字段不是 URL，而是自家客户端的解析令牌
		// （如分享迷你的 "PAN1-xxxx"）。这种地址交给 mpv 只会弹出窗口无画面，
		// 这里提前给出可定位的提示。
		return player.Stream{}, fmt.Errorf("剧集地址不是可播放链接（%s），该站点可能需要配套客户端解析，请换线路或其他源", shortToken(playURL))
	}
	return player.Stream{
		URL:     playURL,
		Kind:    kindForURL(playURL),
		Headers: map[string]string{"Referer": originOf(p.site.API)},
	}, nil
}

// playableAddress 判断剧集地址是否是播放器能直接打开的地址。
func playableAddress(raw string) bool {
	if raw == "" {
		return false
	}
	// 协议相对地址按 https 处理。
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "rtmp", "rtmps", "rtsp", "rtsps", "file":
		return true
	}
	return false
}

// shortToken 截断异常地址用于报错展示（令牌可能很长）。
func shortToken(raw string) string {
	runes := []rune(raw)
	if len(runes) <= 24 {
		return raw
	}
	return string(runes[:24]) + "…"
}

// toItems 把 cmsVideo 映射为 provider.Item。
func toItems(videos []cmsVideo) []provider.Item {
	out := make([]provider.Item, 0, len(videos))
	for _, v := range videos {
		out = append(out, provider.Item{
			ID:    v.VodID.String(),
			Title: v.VodName,
			Logo:  v.VodPic,
			Group: v.TypeName,
		})
	}
	return out
}

// parseEpID 拆 "<vodID>/<si>/<ei>"。vodID 本身可含斜杠（drpy 站的详情
// 地址就是路径或 URL），所以从右往左拆：最后两段是数字下标，其余全是 vodID。
func parseEpID(id string) (vodID string, si, ei int, err error) {
	parts := strings.Split(id, "/")
	if len(parts) < 3 {
		return "", 0, 0, fmt.Errorf("剧集 id 非法: %s", id)
	}
	si, err1 := strconv.Atoi(parts[len(parts)-2])
	ei, err2 := strconv.Atoi(parts[len(parts)-1])
	if err1 != nil || err2 != nil {
		return "", 0, 0, fmt.Errorf("剧集 id 非法: %s", id)
	}
	return strings.Join(parts[:len(parts)-2], "/"), si, ei, nil
}

// originOf 取站点 api 的 scheme://host 作 Referer（防盗链）。
// 地址无 scheme/host（如相对路径、空串）时拼不出合法 origin，原样返回，
// 避免 Referer/报错里出现非法的 "://"。
func originOf(api string) string {
	u, err := url.Parse(api)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return api
	}
	return u.Scheme + "://" + u.Host
}

// kindForURL 依据 URL 扩展名猜流形态。
func kindForURL(u string) player.StreamKind {
	return player.KindForURL(u)
}
