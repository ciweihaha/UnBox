import { describe, expect, it } from 'vitest'
import { mergeHotLists, pickHotCategories } from './hotList'

const item = (Title: string, ID = Title) => ({ ID, Title, Logo: '', Group: '', Site: '' })

describe('最近热播聚合', () => {
  it('按分类名挑电影/电视/综艺/动漫/儿童，每组只取第一个', () => {
    const cats = [
      { ID: '1', Title: '电影片' }, { ID: '2', Title: '动作片' },
      { ID: '3', Title: '连续剧' }, { ID: '4', Title: '综艺节目' },
      { ID: '5', Title: '动画' }, { ID: '6', Title: '少儿' },
      { ID: '7', Title: '纪录片' },
    ]
    expect(pickHotCategories(cats).map(c => c.ID)).toEqual(['1', '3', '4', '5', '6'])
  })

  it('按各分类名次轮转合并（源站列表即热度/更新序），同名去重', () => {
    const merged = mergeHotLists([
      [item('甲'), item('乙'), item('丙')],
      [item('乙'), item('丁')],
      [item('戊')],
    ])
    expect(merged.map(i => i.Title)).toEqual(['甲', '乙', '戊', '丁', '丙'])
  })

  it('去重忽略空格与大小写，空标题跳过，总量封顶', () => {
    const merged = mergeHotLists([[item('A B'), item('ab'), item(''), item('丙')]], 2)
    expect(merged.map(i => i.Title)).toEqual(['A B', '丙'])
  })
})
