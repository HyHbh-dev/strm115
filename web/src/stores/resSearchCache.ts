/**
 * 资源搜索的「上一次搜索」快照。
 *
 * 以前搜索页只靠 KeepAlive 保住状态：在侧栏里来回点没问题，可只要刷新一次
 * 就回到一屏空白的搜索页 —— 手动搜索从来不会把关键词写进地址（/search 后面
 * 什么都没有），刷新、新开标签页、从别的设备进来，全是「新的搜索页」，
 * 用户得把片名重敲一遍，再一页页翻回刚才看到的位置。
 *
 * 这里把一次搜索的**全部现场**存进 localStorage，进页面时先还原，再决定
 * 要不要真去搜：
 *   - 关键词 / 英文名 / 锁定的是哪部片
 *   - 季、来源、体积筛选（结果里的「只看第 2 季」这类状态也是用户点出来的）
 *   - 当前页码（翻到第 7 页看了一半，回来还得在第 7 页）
 *   - 整份结果（含每个源的状态），省掉一次六个种子站 + 三个 TG 频道的重打
 *
 * 为什么是 localStorage 而不是 sessionStorage：换个标签页、关掉再打开，
 * 用户的心理预期同样是「我刚才搜的还在」。太久的结果本来也不该看，
 * 所以带 TTL（默认 12 小时），过期的快照直接丢掉。
 */

import type { ResResult } from '@/composables/useResSearch'

const KEY = 'strmstation.resSearch.v1'

/** 快照有效期：半天。资源站的种子半天基本换了一批，再久就该重搜了。 */
const TTL_MS = 12 * 60 * 60 * 1000

/**
 * 锁定的影视（认片候选选中后那一条）。
 *
 * 只存还原界面要用到的字段，和 TitlePicker 的候选结构保持结构兼容 ——
 * 这里刻意不用 `import type` 去引 .vue 里的类型，跨组件引类型会把组件
 * 模块拖进 store 的依赖图。
 */
export interface ResPickedSnapshot {
  id: number
  kind: string
  title: string
  original: string
  year: string
  poster: string
  vote: number
  overview: string
  source?: 'tmdb' | 'douban'
}

export interface ResSearchSnapshot {
  keyword: string
  en: string
  showEn: boolean
  picked: ResPickedSnapshot | null
  /** 锁定的剧集有哪些季（「第 N 季」那排按钮），不存就只剩结果里出现过的季 */
  seasonNums: number[]
  /** 当前筛的季，0 = 全部 */
  season: number
  kind: string
  minSize: number
  page: number
  result: ResResult
  /** 写入时间戳，只用于 TTL 与「上次搜索 · N 分钟前」的文案 */
  at: number
}

/** 读快照；没有、坏了、过期了一律返回 null（调用方按「没搜过」处理）。 */
export function loadResSearchSnapshot(): ResSearchSnapshot | null {
  try {
    const raw = localStorage.getItem(KEY)
    if (!raw) return null
    const snap = JSON.parse(raw) as ResSearchSnapshot
    if (!snap || !snap.result || !Array.isArray(snap.result.items)) return null
    if (!snap.at || Date.now() - snap.at > TTL_MS) {
      localStorage.removeItem(KEY)
      return null
    }
    return snap
  } catch {
    // 隐私模式 / 配额满 / 半截 JSON：都当没存过，别让首页因为缓存坏掉打不开
    return null
  }
}

/**
 * 写快照；配额满之类写不进去就算了，搜索本身不受影响。
 *
 * `at` 由调用方给：它表示「这份结果是几点搜出来的」，不是「几点写的盘」——
 * 在还原出来的结果上翻页、改筛选不该让时间变新，否则每次都显示「刚刚」。
 */
export function saveResSearchSnapshot(snap: Omit<ResSearchSnapshot, 'at'>, at = Date.now()): void {
  try {
    localStorage.setItem(KEY, JSON.stringify({ ...snap, at }))
  } catch {
    /* 存不下就不存，功能照用 */
  }
}

/** 用户主动放弃上一次搜索时用（目前只有「清空」走这里）。 */
export function clearResSearchSnapshot(): void {
  try {
    localStorage.removeItem(KEY)
  } catch {
    /* 同上 */
  }
}
