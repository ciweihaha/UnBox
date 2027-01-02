package live

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/unbox/unbox/internal/config"
	"github.com/unbox/unbox/internal/player"
	"github.com/unbox/unbox/internal/provider"
)

// pageSize 是 Browse 每页条数。
const pageSize = 200

// unclassifiedGroup 是 group-title 缺失/为空时使用的分组名。
// 许多 M3U（如 iptv-org）的频道没有分组属性，空 Group 会被 New() 收集成
// 一个空白分类；统一归为「未分类」，避免界面上出现无文案的按钮。
const unclassifiedGroup = "未分类"

// Provider 是直播 IPTV 的 Provider 实现。
type Provider struct {
	groups   []string
	channels []config.Channel
	byID     map[string]int
}

// New 从扁平频道列表构建直播源，并按 Group 有序分组。
// 空 Group 统一归为「未分类」（在入口归一，保证分组列表、频道列表与频道 ID
// 三处对空组使用同一名称，ID 才能匹配）。
// 同组同名重复条目合并为一条频道、多条备用源：配置内嵌频道
// （lives[].channels）里同名重复是多线路的常见写法，与 M3U 的 Assemble
// 归并一致；不合并时列表出现两条同 ID，点哪条都解析到最后一条的流，
// 第一条地址永远播不到。
func New(channels []config.Channel) *Provider {
	p := &Provider{byID: make(map[string]int)}
	seen := map[string]bool{}
	for _, ch := range channels {
		ch.URLs = cleanURLs(ch.URLs)
		// 库里已存坏的频道名/分组名（CP437 二重编码乱码）在这里修回中文，
		// 界面直接显示正常，不用用户重新导入；修好后下次保存即落盘干净数据。
		ch.Name = repairMojibake(ch.Name)
		ch.Group = repairMojibake(ch.Group)
		if ch.Group == "" {
			ch.Group = unclassifiedGroup
		}
		if !seen[ch.Group] {
			seen[ch.Group] = true
			p.groups = append(p.groups, ch.Group)
		}
		if i, ok := p.byID[channelID(ch.Group, ch.Name)]; ok {
			existing := &p.channels[i]
			existing.URLs = cleanURLs(append(existing.URLs, ch.URLs...))
			if existing.Logo == "" {
				existing.Logo = ch.Logo
			}
			continue
		}
		p.byID[channelID(ch.Group, ch.Name)] = len(p.channels)
		p.channels = append(p.channels, ch)
	}
	sort.Strings(p.groups)
	return p
}

// channelID 是频道在 Provider 内的稳定标识：group/name。
func channelID(group, name string) string { return group + "/" + name }

func (p *Provider) ID() string { return "live" }

func (p *Provider) Home(ctx context.Context) ([]provider.Section, error) {
	out := make([]provider.Section, 0, len(p.groups))
	for _, g := range p.groups {
		out = append(out, provider.Section{ID: g, Title: g})
	}
	return out, nil
}

func (p *Provider) Browse(ctx context.Context, cat string, page int) (provider.Page, error) {
	return p.BrowseFiltered(ctx, cat, page, nil)
}

// BrowseFiltered 直播频道不参与点播筛选，忽略 filters。
func (p *Provider) BrowseFiltered(ctx context.Context, cat string, page int, _ map[string]string) (provider.Page, error) {
	if page < 0 {
		page = 0 // 前端 page 原样传入，负数会在切片时 panic，按第 0 页处理
	}
	var items []provider.Item
	for _, ch := range p.channels {
		if cat != "" && cat != "*" && ch.Group != cat {
			continue
		}
		items = append(items, provider.Item{ID: channelID(ch.Group, ch.Name), Title: ch.Name, Logo: ch.Logo, Group: ch.Group})
	}
	start := page * pageSize
	if start >= len(items) {
		return provider.Page{}, nil
	}
	end := start + pageSize
	if end > len(items) {
		end = len(items)
	}
	return provider.Page{Items: items[start:end]}, nil
}

func (p *Provider) Search(ctx context.Context, q string) ([]provider.Item, error) {
	q = strings.ToLower(q)
	var out []provider.Item
	for _, ch := range p.channels {
		if strings.Contains(strings.ToLower(ch.Name), q) {
			out = append(out, provider.Item{ID: channelID(ch.Group, ch.Name), Title: ch.Name, Logo: ch.Logo, Group: ch.Group})
		}
	}
	return out, nil
}

func (p *Provider) Detail(ctx context.Context, id string) (provider.Media, error) {
	i, ok := p.byID[id]
	if !ok {
		return provider.Media{}, fmt.Errorf("频道不存在: %s", id)
	}
	ch := p.channels[i]
	return provider.Media{ID: id, Title: ch.Name, Logo: ch.Logo, Group: ch.Group}, nil
}

func (p *Provider) Resolve(ctx context.Context, id string) (player.Stream, error) {
	i, ok := p.byID[id]
	if !ok {
		return player.Stream{}, fmt.Errorf("频道不存在: %s", id)
	}
	ch := p.channels[i]
	primary := ""
	var backups []string
	if len(ch.URLs) > 0 {
		primary = ch.URLs[0]
		backups = append(backups, ch.URLs[1:]...)
	}
	if primary == "" {
		return player.Stream{}, fmt.Errorf("频道 %s 没有可用流地址", ch.Name)
	}
	return player.Stream{URL: primary, Backups: backups, Kind: kindForURL(primary)}, nil
}

// FetchLive 拉取 Live.URL 指向的 m3u 并解析为频道；同名条目归并为同一频道的
// 多个备用源（URLs）。Live.Channels 非空时调用方直接使用它们，无需走本函数。
func FetchLive(ctx context.Context, l config.Live, fetcher *config.Fetcher) ([]config.Channel, error) {
	raw, err := fetcher.Fetch(ctx, l.URL)
	if err != nil {
		return nil, fmt.Errorf("拉取直播源 %s 失败: %w", l.Name, err)
	}
	return Assemble(ParseM3U(raw)), nil
}

// RepairChannels 把频道列表里的 CP437 二重编码乱码修回中文（原地修改并返回）。
// 供 shell 在恢复订阅时调用：库里已存坏的数据在这里修好，下次保存即落盘
// 干净数据；显示层 live.New 另有同一修复做兜底。
func RepairChannels(channels []config.Channel) []config.Channel {
	for i := range channels {
		channels[i].Name = repairMojibake(channels[i].Name)
		channels[i].Group = repairMojibake(channels[i].Group)
	}
	return channels
}

// Assemble 把扁平 Entry 按 Name+Group 归并为 Channel（同名=同频道多备用源）。
// 导出供 shell 处理独立 M3U/TXT 导入。频道名/分组名过一遍 repairMojibake，
// 防止 CP437 二重编码乱码进库（解析层已修过，这里是兜底）。
func Assemble(entries []Entry) []config.Channel {
	var out []config.Channel
	idx := map[string]int{}
	for _, e := range entries {
		e.Name = repairMojibake(e.Name)
		e.Group = repairMojibake(e.Group)
		key := channelID(e.Group, e.Name)
		if i, ok := idx[key]; ok {
			out[i].URLs = cleanURLs(append(out[i].URLs, e.URL))
			continue
		}
		idx[key] = len(out)
		out = append(out, config.Channel{Name: e.Name, Group: e.Group, Logo: e.Logo, URLs: cleanURLs([]string{e.URL})})
	}
	return out
}

// cleanURLs 保序去重并滤掉空地址：聚合源同频道重复同一 URL 很常见，
// 重复条目会被重复探测、failover 对同一死地址反复"切换"；空地址排在
// 首位时 Resolve 直接报错，后面的有效备用源永远用不上。
func cleanURLs(urls []string) []string {
	seen := make(map[string]bool, len(urls))
	out := make([]string, 0, len(urls))
	for _, u := range urls {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, u)
	}
	return out
}

// kindForURL 依据 URL 扩展名猜测流形态。
func kindForURL(u string) player.StreamKind {
	return player.KindForURL(u)
}
