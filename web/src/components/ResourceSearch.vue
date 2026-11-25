<script setup lang="ts">
/**
 * 资源搜索（本项目自有模块）。
 *
 * 后端 GET /api/res/search 会并发搜两类源：
 *   - TG 公开频道（t.me/s/<频道>?q=），中文帖 + 英文标题帖各搜一遍
 *   - 种子站（海盗湾 / Nyaa / 动漫花园 / Mikan / UIndex / TheRarBG / 磁力猫），英文索引
 * 中文片名会用 TMDB（查不到再退回 IMDb）换英文名，输入框里直接打中文就行。
 *
 * 一轮搜索把两类源都搜回来，上面的「全部 / 种子站 / TG 频道」只做本地过滤，
 * 不会重新打网络；后端还有几分钟的结果缓存，想拿最新的点「重搜」。
 *
 * 来源清单（tg_channels / res_sites / res_sites_custom）在「系统配置 → 资源来源」里改，
 * 这个页面只负责搜，以及把认出的 115 分享一键转存。
 */
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import TitlePicker from '@/components/TitlePicker.vue'
import HPanel from '@/components/HPanel.vue'
import HField from '@/components/HField.vue'
import HEmpty from '@/components/HEmpty.vue'
import DirPicker from '@/components/DirPicker.vue'
import SubscribeDialog from '@/components/SubscribeDialog.vue'
import { api } from '@/api/endpoints'
import { toast } from '@/stores/toast'
import { loadSubsIndex, subIdOf, subsVersion } from '@/stores/subscriptions'
import { fmtSize, KIND_FILTERS, SIZE_FILTERS, useResSearch } from '@/composables/useResSearch'
import type { ResItem, ResResult } from '@/composables/useResSearch'
import { use115Share } from '@/composables/use115Share'
import { loadResSearchSnapshot, saveResSearchSnapshot, clearResSearchSnapshot } from '@/stores/resSearchCache'
import type { ResPickedSnapshot } from '@/stores/resSearchCache'
import { copyText } from '@/utils/format'

/**
 * 从别的页面/标签跳过来时预填的关键词。
 *
 * 「发现与订阅」顶部那个搜索框选完片就直接切到这个标签 —— 用户在那边已经
 * 认过片了，这里不该再让他把片名敲一遍、也不该再弹一次候选。
 * 用 runId 而不是 watch(initialQ)：同一部片连点两次也要能重新搜。
 */
const props = withDefaults(
  defineProps<{
    initialQ?: string
    initialEn?: string
    initialSeason?: number
    runId?: number
    /** 父级的右栏详情是否开着：开着时「返回」先把面板关掉，再退页码 */
    detailOpen?: boolean
  }>(),
  { initialQ: '', initialEn: '', initialSeason: 0, runId: 0, detailOpen: false },
)

/**
 * 详情不再整页跳走，而是交给父级（资源搜索页）开在右栏。
 *
 * 以前这里 router.push('/title')，靠 KeepAlive 保搜索页的状态；刷新一次或
 * 换个设备就没有缓存，回来是一屏空白。现在点结果只「选中」，不导航。
 */
const emit = defineEmits<{
  (
    e: 'open-detail',
    t: { type?: string; tmdbId?: string | number; q?: string; year?: string | number },
  ): void
  /** 本页已经退无可退（还在第 1 页），交给父级做真正的路由后退 */
  (e: 'back'): void
  /** 「返回」在最前面那一步：把右栏详情收起来 */
  (e: 'close-detail'): void
}>()

const keyword = ref('')
const en = ref('')
const showEn = ref(false)

// 「先认片、再搜资源」：picked 是用户从 TMDB 候选里锁定的那部；
// pickerShown 控制候选面板显隐，pickerRef 用来预填关键词并触发查询。
// 结构直接复用快照里的那份（字段一致），刷新后能原样还原「锁定的是哪部片」。
type TitleHit = ResPickedSnapshot
const picked = ref<TitleHit | null>(null)
const pickerShown = ref(false)
const pickerRef = ref<InstanceType<typeof TitlePicker> | null>(null)

const res = useResSearch()
/** 结果列表顶部：翻页 / 返回时把视野带回来用 */
const listTop = ref<HTMLElement | null>(null)

/**
 * 这部剧有哪些季 —— 用来画「全部季 / 第1季 / 第2季」那一排按钮。
 *
 * 只在锁定剧集时去问一次 TMDB 详情（认片候选本身不带季列表）。拿不到就
 * 退回「结果里出现过的最大季号」：界面仍然能用，只是选项可能不全。
 *
 * 为什么必须知道总季数：想补第 1 季时，搜索结果里往往一条 S01 都没有
 * （新季在播，旧季整季包被每源条数上限挤掉了），只按结果生成选项
 * 就等于「用户永远点不到第 1 季」。
 */
const seasonNums = ref<number[]>([])
const seasonsLoading = ref(false)

async function loadSeasonNums(hit: TitleHit | null) {
  seasonNums.value = []
  if (!hit || hit.kind !== 'tv' || hit.source !== 'tmdb' || !hit.id) return
  seasonsLoading.value = true
  try {
    const d: any = await api.title.detail({
      type: 'tv',
      tmdb_id: hit.id,
      q: hit.title,
      year: hit.year || '',
    })
    const set = new Set<number>()
    for (const s of d?.season_episodes ?? []) {
      const n = Number(s?.season)
      if (n > 0) set.add(n)
    }
    for (const s of d?.seasons ?? []) {
      const n = Number(s)
      if (n > 0) set.add(n)
    }
    seasonNums.value = [...set].sort((a, b) => a - b)
  } catch {
    // 详情拉不到不影响搜资源：只剩「全部季」，用户仍可手动搜
  } finally {
    seasonsLoading.value = false
  }
}

/** 季按钮列表：TMDB 的季 ∪ 结果里认出来的季，补成 1..max 连续段。 */
const seasonChoices = computed(() => {
  const set = new Set<number>(seasonNums.value)
  for (const it of res.result.value?.items ?? []) {
    for (const s of it.seasons ?? []) if (s > 0) set.add(s)
  }
  const max = set.size ? Math.max(...set) : 0
  const out: number[] = []
  for (let i = 1; i <= max; i++) out.push(i)
  return out
})

/**
 * 切季 = 带季号重搜，同时本地再筛一遍。
 *
 * 只做本地筛选是不够的：新季在播时，旧季的整季包早就被挤出了每源上限，
 * 结果集里根本没有它。反过来只让后端搜也不行 —— 源站仍会掺几条别的季，
 * 所以两边都做。
 */
function pickSeason(n: number) {
  if (res.season.value === n || res.loading.value) return
  const q = picked.value?.title || keyword.value
  const e = picked.value?.original || en.value
  // 不用 refresh：不同季是不同的缓存键，第一次本来就要联网，切回来能秒回
  res.run({ q, en: e, season: n })
}

/** 结果行上的季标记：S02 / S01+S02（合集），认不出就不显示。 */
function seasonTag(r: ResItem): string {
  const ss = r.seasons ?? []
  if (!ss.length) return ''
  return ss.map((n) => 'S' + String(n).padStart(2, '0')).join('+')
}

/**
 * 结果行末尾的「已过滤」后缀。
 *
 * 广告和非影视分开说：只写「过滤了 3 条」，用户不知道少的是什么。
 * 这两个原因的意味也不同 —— 广告是垃圾清干净了，非影视（同名游戏）
 * 是后端主动挡住的，说明这部片确实有游戏版，但这里只给影视资源。
 */
function filteredNote(r: ResResult | null | undefined): string {
  if (!r) return ''
  const parts: string[] = []
  if (r.filtered) parts.push(`${r.filtered} 条广告`)
  if (r.not_video) parts.push(`${r.not_video} 条非影视`)
  return parts.length ? `（已过滤 ${parts.join(' / ')}）` : ''
}

const {
  busyKey: busy115,
  loadTarget: loadShareTarget,
  setTarget: setShareTarget,
  targetLabel,
  isBusy: isBusy115,
  offlineURI,
  save: saveTo115,
  offline: offlineTo115,
} = use115Share()
const dirPicker = ref(false)

/**
 * 夸克转存：和 115 那条完全独立。
 * TG 里夸克方向的频道（yunpanquark / quarkshare）全是 pan.quark.cn 分享，
 * 后端已经认出 quark_share / quark_pwd，这里点一下就走「网页 Cookie 转存」。
 * 播放不在这一步：转存完由夸克TV 的 302 直链接管。
 */
const quarkBusy = ref("")

function quarkKey(r: ResItem) {
  return r.source_key + r.title
}

async function saveToQuark(r: ResItem) {
  const key = quarkKey(r)
  if (quarkBusy.value) return
  quarkBusy.value = key
  try {
    const out: any = await api.quark.save({
      url: r.quark_url || undefined,
      share_code: r.quark_share,
      passcode: r.quark_pwd,
    })
    toast.success(
      "已存入夸克",
      `${out?.title || r.title} · ${out?.files ?? 0} 个${out?.dir ? " → " + out.dir : ""}`,
    )
    if (out?.synced) toast.info("已自动跑一轮同步", "稍后就能在媒体库里看到")
  } catch (e: any) {
    // Cookie 过期是最常见的失败：后端已经把「去重新粘贴」写进消息里，别覆盖它。
    toast.warning("夸克转存失败", e?.message || "稍后再试")
  } finally {
    quarkBusy.value = ""
  }
}

/** 换转存目录：立即写设置，海报墙详情那边也用同一份 */
async function onPickDir(v: { cid: string; path: string }) {
  await setShareTarget(v.cid, v.path)
}

/**
 * 「搜索」/回车 = 新流程第一步：只弹 TMDB 候选，不直接搜资源。
 * 选中某部（onPick）或跳过（onSkip）之后才会 res.run —— 输入词 → 先返回
 * TMDB 信息 → 用户点选 → 才搜资源。关键词通过组件暴露的 setQuery 预填并
 * 立即查候选；WallBrowser 抽屉复用同一入口（打开抽屉时 setQuery 即可）。
 */
function openPicker(q: string) {
  const v = q.trim()
  if (!v) {
    toast.warning('先输入要搜的片名')
    return
  }
  pickerShown.value = true
  nextTick(() => pickerRef.value?.setQuery(v))
}

function search() {
  openPicker(keyword.value)
}

/** 点选候选：锁定中文名 + 英文原名，同一轮里 TG 与种子站都会用上原名 */
function onPick(hit: TitleHit) {
  keyword.value = hit.title
  en.value = hit.original || ''
  picked.value = hit
  pickerShown.value = false
  // 选中即看详情：右侧面板同步展示这部片的海报 / 简介 / 入库状态，
  // 左侧继续把资源搜回来 —— 不用先跳页面再回来。
  emit('open-detail', {
    type: hit.kind === 'tv' ? 'tv' : 'movie',
    tmdbId: hit.source === 'tmdb' ? hit.id || '' : '',
    q: hit.title,
    year: hit.year || '',
  })
  res.run({ q: hit.title, en: hit.original, refresh: true })
  // 换了一部片，季选项跟着换：不重置的话，从「第 3 季」切到一部只有 1 季的
  // 剧，界面还留着上一部的季号，点一下就是一次毫无意义的搜索。
  void loadSeasonNums(hit)
  toast.success(`已锁定《${hit.title}》，同时按英文原名搜 TG 与种子站`)
}

/** 跳过候选：退回旧行为，按关键词（可带手动英文名）直接搜 */
function onSkip(q: string) {
  picked.value = null
  pickerShown.value = false
  seasonNums.value = []
  res.run({ q, en: en.value, refresh: true })
}

// ── 上一次搜索的现场 ────────────────────────────────────────────────
//
// 搜索页以前只靠 KeepAlive 保状态：侧栏里来回点没问题，但手动搜索不会把
// 关键词写进地址，所以只要刷新一次（或者换个标签页进来），落地就是一屏空白
// 的「新的搜索页」—— 片名要重敲、刚才翻到的第 7 页也得重翻。
//
// 现在把整份现场（关键词 / 锁定的片 / 季·来源·体积筛选 / 页码 / 结果）
// 存进 localStorage，进页面先还原；地址里带了 q 的那种入口照旧重新搜一遍，
// 它本来就是要看新的那一部。
/** 这份结果是几点搜出来的。快照里的 at 存的就是它，「接上次搜索 · N 分钟前」按它算 */
const resultAt = ref(0)
/** 本次进页面是「接上次搜索」还是刚搜的（刚搜的不需要那句提示） */
const restored = ref(false)
/** 还原进来的那份 result，用来判断「这是还原的还是用户新搜的」 */
let restoredResult: ResResult | null = null
/** 还原过程中不要回写快照，否则会把页码写回第 1 页 */
let hydrating = false

function restoreLastSearch() {
  // 地址里带着 q 的入口（外链、详情页「找资源」）本来就要看新的那一部，
  // 先还原再被覆盖只会闪一下旧结果，直接跳过。
  if (props.initialQ.trim()) return
  const snap = loadResSearchSnapshot()
  if (!snap || !snap.result) return

  hydrating = true
  keyword.value = snap.keyword || ''
  en.value = snap.en || ''
  showEn.value = !!snap.showEn || !!snap.en
  picked.value = snap.picked
  seasonNums.value = snap.seasonNums ?? []
  res.kind.value = snap.kind || ''
  res.minSize.value = snap.minSize || 0
  res.season.value = snap.season || 0
  res.result.value = snap.result
  restoredResult = snap.result
  resultAt.value = snap.at
  restored.value = true
  hydrating = false

  // 页码必须等 useResSearch 里「筛选条件一变就回第 1 页」的那个 watch flush 完
  // 再写回，否则刚还原就被重置成 1 —— 用户永远回不到刚才那一页。
  // 中间如果已经跑了一次新搜索（地址里带 q），就不要再动它的页码。
  nextTick(() => {
    if (res.result.value !== snap.result) return
    res.page.value = Math.min(Math.max(1, snap.page || 1), res.totalPages.value)
  })
}

restoreLastSearch()

/**
 * 现场一变就存（合并 250ms 内的连续变化：一次翻页会同时动页码和列表）。
 * 搜索失败 / 还没搜过时不写，免得一次网络抽风把上一次的好结果冲掉。
 */
let saveTimer: ReturnType<typeof setTimeout> | undefined
watch(
  [keyword, en, showEn, picked, seasonNums, res.result, res.page, res.kind, res.minSize, res.season],
  () => {
    if (hydrating) return
    if (!res.result.value) return
    if (saveTimer) clearTimeout(saveTimer)
    saveTimer = setTimeout(() => {
      const result = res.result.value
      if (!result) return
      // 换了一份结果（用户真搜过）就把「接上次搜索」摘掉，并把时间改到这一刻；
      // 还在这份结果上翻页 / 改筛选时，时间保持原样，免得越看越显示「刚刚」。
      if (result !== restoredResult) {
        restored.value = false
        restoredResult = result
        resultAt.value = Date.now()
      }
      saveResSearchSnapshot(
        {
          keyword: keyword.value,
          en: en.value,
          showEn: showEn.value,
          picked: picked.value,
          seasonNums: seasonNums.value,
          season: res.season.value,
          kind: res.kind.value,
          minSize: res.minSize.value,
          page: res.page.value,
          result,
        },
        resultAt.value,
      )
    }, 250)
  },
)

/** 还原来的结果要说明一句，不然用户以为「刚搜过、怎么 0ms 就有结果」 */
const restoredNote = computed(() => {
  if (!restored.value || !resultAt.value) return ''
  const mins = Math.floor((Date.now() - resultAt.value) / 60000)
  const when =
    mins < 1 ? '刚刚' : mins < 60 ? `${mins} 分钟前` : mins < 1440 ? `${Math.floor(mins / 60)} 小时前` : `${Math.floor(mins / 1440)} 天前`
  return `接上次搜索 · ${when}`
})

/** 清掉现场，回到空白搜索页（想从头搜的时候用） */
function clearLastSearch() {
  clearResSearchSnapshot()
  restored.value = false
  resultAt.value = 0
  restoredResult = null
  picked.value = null
  seasonNums.value = []
  keyword.value = ''
  en.value = ''
  showEn.value = false
  res.reset()
}

// 外部带着关键词跳进来：直接搜，不弹候选（那边已经认过片了）
//
// immediate 不能省：从影视详情页、「发现与订阅」或外链第一次进搜索页时，
// 父组件在自己的 setup 里就把 runId 从 0 加到了 1，等这个组件挂载时
// props.runId 的初值已经是 1 —— 不带 immediate 的 watch 看不到任何「变化」，
// 页面就停在空白（地址栏明明带着 q，用户以为搜索坏了）。
//
// 带上之后不会平白多搜一次：只有搜索页会用这个组件，而它传的 runId=0
// 必然对应空关键词，会被下面的 `if (!q)` 挡掉。
watch(
  () => props.runId,
  () => {
    const q = props.initialQ.trim()
    if (!q) return
    keyword.value = q
    if (props.initialEn) {
      en.value = props.initialEn
      showEn.value = true
    }
    picked.value = null
    pickerShown.value = false
    seasonNums.value = []
    res.run({ q, en: props.initialEn || '', season: props.initialSeason || 0, refresh: true })
  },
  { immediate: true },
)

/** 重搜：重搜当前锁定 / 关键词与当前季，不再弹候选（和 search 区分开） */
function rerun() {
  const q = picked.value?.title || keyword.value
  const e = picked.value?.original || en.value
  res.run({ q, en: e, season: res.season.value, refresh: true })
}

/**
 * 打开当前锁定影片的详情（右侧面板）。
 *
 * 搜索页以前没有这个入口：想看一眼海报/简介就得先回「发现与订阅」再点一次，
 * 回来还得重搜。现在详情开在右栏，左侧结果一动不动。
 */
function openTitle() {
  const hit = picked.value
  if (!hit) return
  emit('open-detail', {
    type: hit.kind === 'tv' ? 'tv' : 'movie',
    tmdbId: hit.source === 'tmdb' ? hit.id || '' : '',
    q: hit.title || keyword.value,
    year: hit.year || '',
  })
}

/**
 * 点结果行看详情。
 *
 * 已经锁定影视时直接看锁定那部 —— 整屏结果本来就是按它搜的；
 * 没锁定（直接按关键词搜）才拿行标题猜片名，交给后端问 TMDB。
 */
function openRow(r: ResItem) {
  if (picked.value) {
    openTitle()
    return
  }
  emit('open-detail', { q: guessTitle(r.title) })
}

/** 从种子/帖子标题里粗提片名：去年份之后的技术参数、去括号前缀与扩展名。 */
function guessTitle(raw: string) {
  let s = raw.replace(/\.(mkv|mp4|avi|ts|m2ts|iso|rmvb|flv)$/i, ' ')
  s = s.replace(/【[^】]*】|\[[^\]]*\]/g, ' ')
  s = s.replace(/(19|20)\d{2}\b.*$/g, ' ')
  s = s.replace(/[._]+/g, ' ')
  s = s.replace(/\s+/g, ' ').trim()
  return s || raw
}

/** 结果面板里的「换一部」：重新打开候选，预填锁定片名方便重选 */
function changeTitle() {
  openPicker(picked.value?.title || keyword.value)
}

function pickKind(v: string) {
  res.kind.value = v
}

/**
 * 页面左上角那颗「返回」。
 *
 * 为什么不是直接调 router.back()：浏览器的返回键退的是**路由**，用户在这里
 * 翻到第 3 页、点了个结果、或者只是想让列表往回走一屏，按返回却被扔回
 * 「发现与订阅」—— 看起来就像「返回去错了页面」。
 *
 * 所以这颗按钮先在本页里退：翻过页就退回上一页结果；已经在第一页（或者
 * 压根没搜过）才交回父级去做真正的路由后退。
 */
function goBack() {
  // 一、右栏详情开着：先收面板，退回结果列表
  if (props.detailOpen) {
    emit('close-detail')
    return
  }
  // 二、翻过页：退回上一页结果
  if (res.page.value > 1) {
    res.prevPage()
    // 退页后把列表顶部带回视野：不然还停在上一页末尾的位置，看着像没动
    listTop.value?.scrollIntoView({ block: 'start', behavior: 'smooth' })
    return
  }
  // 三、已经在第一页：交给父级做真正的路由后退
  emit('back')
}

// 模板 @click 直接绑 copy，保留名字；剪贴板与提示统一走 copyText。
async function copy(text?: string) {
  if (!text) {
    toast.warning('这条没有可复制的链接')
    return
  }
  await copyText(text)
}

function firstLink(it: { magnet?: string; torrent?: string; url?: string; links?: string[] }) {
  return it.magnet || it.torrent || it.url || it.links?.[0] || ''
}

onMounted(() => {
  void loadShareTarget()
  // 订阅按钮要能立刻判断「这部订过没」；store 内部有 loaded 缓存，重复调无害。
  void loadSubsIndex()
})

/**
 * 只有认片锁定、且命中 TMDB 的条目才能订阅：专有日历靠 tmdb_id 拉集数，
 * 豆瓣条目没有 TMDB id，硬建一条订阅只会永远停在「查不到集数」。
 */
const canSubscribe = computed(
  () => !!picked.value && picked.value.source !== 'douban' && picked.value.id > 0,
)
const currentSubId = computed(() => {
  void subsVersion.value // 订阅增删后强制重算
  const h = picked.value
  if (!h || !canSubscribe.value) return 0
  return subIdOf(h.kind === 'tv' ? 'tv' : 'movie', h.id)
})
const subOpen = ref(false)

function onSubscribed() {
  // 弹窗里已经 rememberSub + 强刷索引，这里只把订阅页的表格也标脏。
  void loadSubsIndex(true)
}

</script>

<template>
  <div class="col" style="gap: 16px">
    <!-- 搜索 -->
    <div class="panel search-hero">
      <div class="col" style="gap: 12px">
        <div>
          <div class="row" style="gap: 10px; align-items: center">
            <button
              class="btn btn-sm btn-tertiary"
              title="退回上一页结果；已经在第一页就回上一个菜单"
              @click="goBack"
            >
              <AppIcon name="chevronLeft" :size="14" />返回
            </button>
            <h2 style="font-size: 18px">资源搜索</h2>
          </div>
          <p class="muted small" style="margin-top: 4px">
            TG 公开频道 + 种子站并发检索。输入中文片名即可，会自动用 TMDB 换英文名再搜；
            一次搜全部来源，下面的切换只是筛选，不会重新联网。
          </p>
        </div>

        <div class="row wrap" style="gap: 8px">
          <div class="search" style="flex: 1; min-width: 260px; max-width: 560px">
            <AppIcon name="search" :size="16" />
            <input
              v-model="keyword"
              class="input"
              placeholder="片名，如：沙丘2 / 三体 / Dune"
              @keydown.enter="search"
            />
          </div>
          <button class="btn btn-primary" :disabled="res.loading.value" @click="search">
            {{ res.loading.value ? '搜索中…' : '搜索' }}
          </button>
          <button class="btn btn-tertiary" @click="showEn = !showEn">
            {{ showEn ? '收起英文名' : '指定英文名' }}
          </button>
        </div>

        <div v-if="showEn" class="row" style="gap: 8px; max-width: 560px">
          <input
            v-model="en"
            class="input mono"
            placeholder="英文原名（留空则由后端查 TMDB / IMDb 自动换）"
            @keydown.enter="search"
          />
        </div>

        <div class="row wrap" style="gap: 6px">
          <button
            v-for="k in KIND_FILTERS"
            :key="k.v"
            class="chip"
            :class="{ 'is-active': res.kind.value === k.v }"
            @click="pickKind(k.v)"
          >
            {{ k.l }}
          </button>
          <span class="grow" />
          <!-- 外链 / 详情页带季号进来时没有「锁定」，这里也留一个能取消的标记 -->
          <button
            v-if="!picked && res.season.value"
            class="chip is-active"
            title="取消季筛选，搜全部季"
            @click="pickSeason(0)"
          >
            只看第 {{ res.season.value }} 季 · 取消
          </button>
          <button
            v-for="s in SIZE_FILTERS"
            :key="s.v"
            class="chip"
            :class="{ 'is-active': res.minSize.value === s.v }"
            @click="res.minSize.value = s.v"
          >
            {{ s.l }}
          </button>
        </div>

        <!-- 季选择：只有锁定的剧集才出现。整部剧搜的时候，正在播的新季会
             把旧季的整季包挤出每源上限，想补哪一季就在这里点一下。 -->
        <div
          v-if="picked?.kind === 'tv' && (seasonsLoading || seasonChoices.length)"
          class="row wrap"
          style="gap: 6px; align-items: center"
        >
          <span class="muted small">季</span>
          <button
            class="chip"
            :class="{ 'is-active': !res.season.value }"
            @click="pickSeason(0)"
          >
            全部季
          </button>
          <button
            v-for="n in seasonChoices"
            :key="n"
            class="chip"
            :class="{ 'is-active': res.season.value === n }"
            @click="pickSeason(n)"
          >
            第 {{ n }} 季
          </button>
          <span v-if="seasonsLoading" class="muted small">查季数…</span>
          <span v-else-if="res.season.value" class="muted small">
            只搜第 {{ res.season.value }} 季 · 种子站按 S{{ String(res.season.value).padStart(2, '0') }} 搜，频道按「第{{ res.season.value }}季」搜
          </span>
        </div>

        <!-- 候选面板：search() 打开，选中 / 跳过之后才真正搜资源 -->
        <TitlePicker
          v-if="pickerShown"
          ref="pickerRef"
          :initial="keyword"
          @pick="onPick"
          @skip="onSkip"
        />
      </div>
    </div>

    <!-- 来源状态 -->
    <div v-if="res.result.value?.sources?.length" class="row wrap" style="gap: 8px">
      <span
        v-for="s in res.result.value.sources"
        :key="s.key"
        class="badge"
        :class="s.ok ? 'badge-success' : 'badge-danger'"
        :title="s.error || ''"
      >
        <i class="dot" />{{ s.name }} · {{ s.ok ? `${s.count} 条 / ${s.ms}ms` : s.error || '失败' }}<template v-if="s.cached"> · 缓存</template>
      </span>
      <span v-if="res.lookupNote.value" class="badge badge-info">{{ res.lookupNote.value }}</span>
      <span v-if="res.cachedNote.value" class="badge">{{ res.cachedNote.value }}</span>
      <span v-if="restoredNote" class="badge badge-info">{{ restoredNote }}</span>
      <span class="muted small">耗时 {{ res.result.value.took_ms }}ms</span>
    </div>

    <!-- 结果 -->
    <HPanel
      title="搜索结果"
      :desc="
          res.result.value
            ? `「${res.result.value.query}」· ${res.items.value.length} 条` +
              filteredNote(res.result.value)
            : '输入片名后回车'
        "
    >
      <template #actions>
        <button v-if="res.result.value" class="btn btn-sm btn-tertiary" :disabled="res.loading.value" @click="rerun">
          <AppIcon name="refresh" :size="14" />重搜
        </button>
        <button
          v-if="res.result.value"
          class="btn btn-sm btn-ghost"
          title="清掉上一次的搜索结果，回到空白搜索页"
          @click="clearLastSearch"
        >
          <AppIcon name="close" :size="14" />清空
        </button>
      </template>

      <!-- 当前锁定：明确告诉用户这一轮资源是按哪部片搜的 -->
      <div class="lock-bar" :class="{ locked: !!picked }">
        <template v-if="picked">
          <AppIcon name="check" :size="14" />
          <span class="small">
            当前锁定：<strong>《{{ picked.title }}》</strong>
            <span v-if="picked.original" class="muted">· {{ picked.original }}</span>
            <span v-if="picked.year" class="muted">· {{ picked.year }}</span>
            <span class="badge">{{ picked.kind === 'tv' ? '剧集' : '电影' }}</span>
            <span v-if="res.season.value" class="badge badge-accent">只看第 {{ res.season.value }} 季</span>
          </span>
          <span class="grow" />
          <button
            v-if="canSubscribe"
            class="btn btn-sm"
            :class="currentSubId ? 'btn-tertiary' : 'btn-primary'"
            :title="currentSubId ? '已经在订阅里了' : picked?.kind === 'tv' ? '按 TMDB 集数选起始集' : '有资源就自动下载'"
            @click="subOpen = true"
          >
            <AppIcon :name="currentSubId ? 'check' : 'plus'" :size="14" />
            {{ currentSubId ? '已订阅' : picked?.kind === 'tv' ? '订阅追更' : '订阅' }}
          </button>
          <button class="btn btn-sm btn-tertiary" title="看海报、简介与入库状态" @click="openTitle">
            <AppIcon name="info" :size="14" />详情
          </button>
          <button class="btn btn-sm btn-tertiary" @click="changeTitle">换一部</button>
        </template>
        <span v-else class="muted small">未锁定影视 · 直接按关键词搜索</span>
      </div>

      <div v-if="res.loading.value" class="col" style="gap: 8px">
        <div v-for="i in 5" :key="i" class="skeleton" style="height: 58px; border-radius: var(--r-sm)" />
      </div>

      <div v-else ref="listTop" class="col" style="gap: 8px">
        <div
          v-for="r in res.pagedItems.value"
          :key="r.source_key + r.title"
          class="res"
        >
          <!-- 整块主体（标题 + 元信息）都可点：以前只有标题那行文字能点，
               用户点行中间那一片毫无反应，看起来就像「搜索页根本没变」。 -->
          <div class="grow res-hit" title="在右侧查看这部片" @click="openRow(r)">
            <p class="res-title">{{ r.title }}</p>
            <div class="row wrap small muted" style="gap: 7px; margin-top: 3px">
              <span class="badge" :class="r.kind === 'tg' ? 'badge-info' : ''">{{ r.source }}</span>
              <!-- 季标记：一眼看出这条是第几季（合集显示 S01+S02） -->
              <span v-if="seasonTag(r)" class="badge mono badge-accent">{{ seasonTag(r) }}</span>
              <!-- 认出来的 115 分享：码 + 提取码都亮出来，不用点开原帖核对 -->
              <span v-if="r.share_code" class="badge badge-success mono" :title="r.share_url">
                115 · {{ r.share_code }}<template v-if="r.share_pwd"> · {{ r.share_pwd }}</template>
              </span>
              <!-- 夸克分享：同样把码和提取码亮出来，方便核对 -->
              <span v-if="r.quark_share" class="badge mono" :title="r.quark_url">
                夸克 · {{ r.quark_share }}<template v-if="r.quark_pwd"> · {{ r.quark_pwd }}</template>
              </span>
              <span class="mono">{{ fmtSize(r.size) }}</span>
              <span v-if="r.seeders">· {{ r.seeders }} 做种</span>
              <span v-if="r.date">· {{ r.date }}</span>
              <span v-if="r.category" class="truncate" style="max-width: 220px">· {{ r.category }}</span>
            </div>
          </div>
          <div class="row" style="gap: 6px; flex: none">
            <!-- 显式的详情入口：整块主体也能点，但按钮更直观 -->
            <button class="btn btn-sm btn-ghost" title="在右侧查看详情" @click="openRow(r)">
              <AppIcon name="info" :size="14" />
            </button>
            <!-- 认出 115 分享 → 直接转存，不跳网页 -->
            <button
              v-if="r.share_code"
              class="btn btn-sm btn-primary"
              :disabled="!!busy115"
              :title="r.share_url"
              @click="saveTo115(r)"
            >
              <AppIcon name="download" :size="14" />{{ isBusy115(r) ? '转存中…' : '存到 115' }}
            </button>
            <!-- 夸克分享 → 存进夸克网盘（播放走夸克TV 直链，不经过 115） -->
            <button
              v-if="r.quark_share"
              class="btn btn-sm btn-tertiary"
              :disabled="!!quarkBusy"
              :title="r.quark_url"
              @click="saveToQuark(r)"
            >
              <AppIcon name="cloud" :size="14" />{{ quarkBusy === quarkKey(r) ? "转存中…" : "存到夸克" }}
            </button>
            <!-- 种子站结果 → 直接丢给 115 离线，不用先复制磁力 -->
            <button
              v-else-if="offlineURI(r)"
              class="btn btn-sm btn-primary"
              :disabled="!!busy115"
              :title="offlineURI(r)"
              @click="offlineTo115(r)"
            >
              <AppIcon name="download" :size="14" />{{ isBusy115(r) ? '提交中…' : '离线下载' }}
            </button>
            <a
              v-else-if="firstLink(r)"
              class="btn btn-sm btn-tertiary"
              :href="firstLink(r)"
              target="_blank"
              rel="noreferrer"
            >
              <AppIcon name="external" :size="14" />打开
            </a>

            <button
              v-if="r.magnet"
              class="btn btn-sm btn-ghost"
              title="复制磁力"
              @click="copy(r.magnet)"
            >
              <AppIcon name="link" :size="14" />
            </button>
            <button
              v-if="r.torrent"
              class="btn btn-sm btn-ghost"
              title="复制种子直链"
              @click="copy(r.torrent)"
            >
              <AppIcon name="link" :size="14" />
            </button>
            <button
              v-if="r.links?.length && !r.share_code && !r.quark_share"
              class="btn btn-sm btn-ghost"
              title="复制网盘链接"
              @click="copy(r.links?.[0])"
            >
              <AppIcon name="link" :size="14" />
            </button>
          </div>
        </div>

        <!-- 一次 5 条：下一页只翻页，不再打网络 -->
        <div v-if="res.totalPages.value > 1" class="pager">
          <button class="btn btn-sm btn-tertiary" :disabled="res.page.value <= 1" @click="res.prevPage()">
            上一页
          </button>
          <span class="small muted">第 {{ Math.min(res.page.value, res.totalPages.value) }} / {{ res.totalPages.value }} 页</span>
          <button
            class="btn btn-sm btn-primary"
            :disabled="res.page.value >= res.totalPages.value"
            @click="res.nextPage()"
          >
            下一页<AppIcon name="chevron-right" :size="14" />
          </button>
        </div>

        <HEmpty
          v-if="!res.items.value.length"
          :title="res.error.value || (res.result.value ? '这几个源都没搜到' : '还没开始搜')"
          :desc="
            res.result.value
              ? res.season.value
                ? `第 ${res.season.value} 季没搜到：点「全部季」再翻一遍，或换英文名试`
                : '换英文名再试，或放开体积筛选；也可以到「系统配置 → 资源来源」加更多来源'
              : '中文名直接搜就行，后端会去 IMDb 换英文名'
          "
          icon="search"
        />
      </div>
    </HPanel>

    <!-- 转存目录；来源清单已搬到「系统配置 → 资源来源」 -->
    <HPanel title="转存目录" desc="TG 频道、种子站和自定义 RSS 源在「系统配置 → 资源来源」里配置">
      <HField
        label="转存目录"
        tip="资源里认出 115 分享后，一键转存落到这里"
        hint="默认 115 根目录；海报墙详情里的「存到 115」也存这儿"
      >
        <div class="row" style="gap: 8px">
          <input :value="targetLabel()" class="input mono" readonly />
          <button class="btn btn-tertiary" @click="dirPicker = true">
            <AppIcon name="folder" :size="14" />选择
          </button>
        </div>
      </HField>
      <p class="muted small" style="margin-top: 10px">
        搜索用的 TG 频道、内置种子站、自定义 RSS 源与连通性测试，已移到
        <RouterLink to="/settings?tab=resource">系统配置 → 资源来源</RouterLink>；
        改完保存，下一轮搜索立即生效。
      </p>
    </HPanel>

    <DirPicker v-model="dirPicker" @pick="onPickDir" />
    <SubscribeDialog v-model="subOpen" :hit="picked" @subscribed="onSubscribed" />
  </div>
</template>

<style scoped>
.search-hero {
  padding: 20px 22px;
  background:
    radial-gradient(80% 140% at 10% 0%, var(--accent-soft), transparent 62%),
    var(--surface);
}
.lock-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 8px 10px;
  margin-bottom: 12px;
  border: 1px dashed var(--border);
  border-radius: var(--r-sm);
  background: var(--surface-secondary);
}
.lock-bar.locked {
  border-style: solid;
  border-color: var(--accent);
}
.res {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px 12px;
  border-radius: var(--r-sm);
  border: 1px solid var(--border);
  background: var(--surface);
}
.pager {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 10px;
  padding-top: 10px;
}
.res-title {
  font-size: 13px;
  line-height: 1.5;
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
/* 结果主体整块可点：手型 + hover 变色，让人看得出「这里能点」 */
.res-hit {
  cursor: pointer;
  border-radius: var(--r-sm);
  transition: color 0.12s ease;
}
.res-hit:hover .res-title {
  color: var(--accent);
  text-decoration: underline;
  text-underline-offset: 3px;
}
.res-hit:active {
  opacity: 0.75;
}
</style>
