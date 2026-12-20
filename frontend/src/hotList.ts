// hotList.ts — 「最近热播」聚合：把电影/电视/综艺/动漫/儿童各分类
// 第一页（源站按热度/更新时间排好）按名次轮转合并、按片名去重。
// 纯函数，可单测；取数在 App.vue（复用 VodListFiltered）。

export interface HotCategoryLike {
  ID: string
  Title?: string
}

export interface HotItemLike {
  ID: string
  Title: string
}

// 热播取的分类组（顺序即轮转顺序）：分类名源站下发、命名不一，按包含匹配。
const HOT_CATEGORY_GROUPS = [
  ['电影'],
  ['电视剧', '连续剧', '剧集', '电视'],
  ['综艺'],
  ['动漫', '动画'],
  ['儿童', '少儿'],
]

/** pickHotCategories 每组取第一个命中的真实分类，找不到的组跳过。 */
export function pickHotCategories<T extends HotCategoryLike>(cats: T[]): T[] {
  return HOT_CATEGORY_GROUPS
    .map(names => cats.find(c => names.some(n => (c.Title ?? '').includes(n))))
    .filter((c): c is T => !!c)
}

/**
 * mergeHotLists 按名次轮转合并各分类列表：第 1 名们先、各分类第 2 名随后，
 * 这样每个分类的热门都靠前，不被单一分类占满。按片名去重（忽略空格/大小写），
 * 空标题跳过，总量封顶 limit。
 */
export function mergeHotLists<T extends HotItemLike>(lists: T[][], limit = 60): T[] {
  const seen = new Set<string>()
  const out: T[] = []
  const maxLen = Math.max(0, ...lists.map(l => l.length))
  for (let rank = 0; rank < maxLen && out.length < limit; rank++) {
    for (const list of lists) {
      const it = list[rank]
      if (!it) continue
      const key = it.Title.replace(/\s+/g, '').toLowerCase()
      if (!key || seen.has(key)) continue
      seen.add(key)
      out.push(it)
      if (out.length >= limit) break
    }
  }
  return out
}
