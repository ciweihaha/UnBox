<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import Hls, { type ErrorData, type Events } from 'hls.js'
import mpegts from 'mpegts.js'
import { useHlsTracks, type TrackState } from '../useHlsTracks'
import { LIVE_STALL_MS, PlaybackStallDetector } from '../playbackStall'
import { activeCueText } from '../subtitleTranslate'
import { LiveAudioCapture, type LiveAudioPusher } from '../liveAudio'
import type { VodSkipMarks } from '../vodSkip'
import TrackMenu from './TrackMenu.vue'

export interface PlaybackPlan {
  ID: string
  Backend: 'web' | 'mpv'
  URL: string
  Kind: string
  CanFallback: boolean
}

/** 标准播放信号：组件只上报，不决定切集或换源。 */
export type PlaybackState = 'playing' | 'buffering' | 'ready' | 'error' | 'ended'

const props = defineProps<{
  plan: PlaybackPlan | null
  seekTo?: number
  emptyText?: string
  /** 为真时播放错误只上报，不再自行降级到 mpv，由点播会话协调器决定换源。 */
  suppressFallback?: boolean
  /** 起播加载中：App 在拿到播放计划到画面真正出现之间置真。 */
  loading?: boolean
  /** 当前剧集的跳过标记（秒，0 为未标记），由 App 持久化。 */
  skipMarks?: VodSkipMarks
  /** 本地字幕翻译开关（设置页「字幕翻译」）；开时英文字幕实时翻成中文显示。 */
  translateEnabled?: boolean
  /** 逐条翻译函数（App 注入，内部带缓存与失败回退原文）；不传表示不翻译。 */
  translateText?: (text: string) => Promise<string>
  /** 直播实时字幕当前文本（App 经 live-subtitle 事件注入）；有值时显示在画面上。 */
  liveSubtitle?: string
  /** 直播实时字幕开关（设置页「直播实时字幕」）；开时抓 <video> 的声音做识别。 */
  liveSubtitleEnabled?: boolean
  /** 直播音频推送入口（App 注入，对应后端 PushLiveAudioChunk）；不传不抓音频。 */
  liveAudioPusher?: LiveAudioPusher
  /** mpv 后端是否暂停：mpv 没有 <video> 元素，暂停状态由 App 经 ShellService 维护。 */
  mpvPaused?: boolean
  /** 进度停滞多久判死（毫秒）：直播默认 10 秒，点播默认 15 秒。 */
  stallThresholdMs?: number
  /** 直播模式：没有有限时长——不显示进度条/片头片尾标记，播到窗口末尾
   * （ended）按停滞上报触发重连回直播边缘，而不是当点播播完停住。 */
  live?: boolean
}>()
const emit = defineEmits<{
  fallback: [id: string, position: number]
  progress: [time: number, duration: number]
  playback: [state: PlaybackState, message?: string]
  /** 进度停滞：播着播着不动了（直播冻住、点播断流），上层据此重连/换线。 */
  stalled: []
  markIntro: [position: number]
  markOutro: [position: number]
  resetIntro: []
  resetOutro: []
  /** mpv 后端：上层经 ShellService Pause/Resume 暂停或继续。 */
  togglePause: []
}>()
const video = ref<HTMLVideoElement | null>(null)
const trackState = ref<TrackState | null>(null)
const menuOpen = ref(false)
// 字幕翻译：译文覆盖层文本；translationSeq 丢弃过期的在途翻译；
// hiddenSubtitleTracks 记下为防重影而隐藏的原生轨道，关闭翻译时恢复。
const translatedSubtitle = ref('')
let translationSeq = 0
const hiddenSubtitleTracks = new Set<TextTrack>()
const boundCueTracks = new Map<TextTrack, () => void>()
// 直播实时字幕音频抓取：同一 <video> 只能建一次 MediaElementSource，
// 因此 LiveAudioCapture 实例随 video 元素只建一次，开关只接/断分流。
let liveCapture: LiveAudioCapture | null = null
const liveCaptureError = ref('')
// 画面旋转角度（度），90/270 时按容器比例缩放，避免旋转后画面被裁掉。
const rotation = ref(0)
// 自绘播放控件状态：原生 controls 会跟着画面一起旋转，且全屏时无法与工具按钮共存。
const playing = ref(false)
// hasStarted：本集至少播起来过一次——没播过时暂停提示没有意义。
const hasStarted = ref(false)
// 暂停提示：web 看 video 元素（播起来过 + 当前暂停）；mpv 看 App 维护的 mpvPaused。
const showPauseBadge = computed(
  () => (props.plan?.Backend === 'mpv' ? !!props.mpvPaused : hasStarted.value && !playing.value),
)
const currentTime = ref(0)
const duration = ref(0)
const muted = ref(false)
const volume = ref(1)
const isFullscreen = ref(false)
const controlsVisible = ref(false)
// 手动拖进度或播放器内部跳转中：给出「正在跳转…」反馈，直到重新出画。
const seeking = ref(false)
// 音量弹层用 mouseenter/mouseleave 驱动（覆盖按钮+弹层整棵子树，移出整体关闭；
// 不用 :focus-within 兜底——拖完滑条后 range 持有焦点会让弹层赖着不消失）。
const volumeMenuOpen = ref(false)
const playbackRate = ref(1)
const rateMenuOpen = ref(false)
// 悬停进度条的时间气泡；refreshResume 是「刷新重载」记住的续播位置。
const seekHover = ref<number | null>(null)
const refreshResume = ref<number | null>(null)
const pipActive = ref(false)
const pipSupported = ref(false)
const HIDE_CONTROLS_DELAY = 3000
// 单击画面切换播放/暂停，但要等一小会儿确认不是双击（双击是切全屏）。
const CLICK_TOGGLE_DELAY = 250
const RATE_OPTIONS = [0.5, 0.75, 1, 1.25, 1.5, 2]
let hideTimer: ReturnType<typeof setTimeout> | null = null
let clickTimer: ReturnType<typeof setTimeout> | null = null
let hls: Hls | null = null
let flv: ReturnType<typeof mpegts.createPlayer> | null = null
let fallbackSent = false
let errorReported = false
let networkRestarts = 0
let mediaRecoveries = 0
let attachGeneration = 0
// 停滞检测：进度不动就判死（直播冻住不报错、不缓冲时唯一能发现的信号）。
// 只在 web 播放器起播后盯；mpv 没有 <video> 元素，停滞由后端另行处理。
let stallDetector: PlaybackStallDetector | null = null
function ensureStallDetector(): PlaybackStallDetector {
  if (!stallDetector) {
    stallDetector = new PlaybackStallDetector(props.stallThresholdMs ?? LIVE_STALL_MS, () => {
      emit('stalled')
    })
  }
  return stallDetector
}
// autoplayPending：本次挂载的流就绪后是否要自动开始播放。
let autoplayPending = false

// 传输抖动（签名过期、CDN 限流）与「后端确实解不了」必须区别对待：前者原地重试，
// 后者直接换 mpv。预算内的重试只影响这一条播放，不重置后端选择。
const MAX_NETWORK_RESTARTS = 3
const MAX_MEDIA_RECOVERIES = 2
const isHls = computed(() => props.plan?.Backend === 'web' && props.plan?.Kind === 'hls' && Hls.isSupported())

// hideTrackForTranslation 把正在显示的原生字幕轨藏起来，只留译文覆盖层，防重影。
function hideTrackForTranslation(track: TextTrack) {
  if (track.mode === 'showing') {
    track.mode = 'hidden'
    hiddenSubtitleTracks.add(track)
  }
}

// restoreHiddenTracks 把翻译期间隐藏的原生轨道恢复显示。
function restoreHiddenTracks() {
  hiddenSubtitleTracks.forEach((track) => {
    track.mode = 'showing'
  })
  hiddenSubtitleTracks.clear()
}

// onSubtitleCueChange：活动 cue 变化时翻译当前句；cue 结束（无活动 cue）清掉译文。
function onSubtitleCueChange(track: TextTrack) {
  const text = activeCueText(track)
  if (!props.translateEnabled || !props.translateText || text === '') {
    translatedSubtitle.value = ''
    return
  }
  hideTrackForTranslation(track)
  const seq = ++translationSeq
  void props.translateText(text).then((out) => {
    if (seq === translationSeq) translatedSubtitle.value = out
  })
}

// bindTranslationTrack 给一条字幕轨挂 cuechange；重复挂同一条直接跳过。
function bindTranslationTrack(track: TextTrack) {
  if (boundCueTracks.has(track)) return
  const handler = () => onSubtitleCueChange(track)
  track.addEventListener('cuechange', handler)
  boundCueTracks.set(track, handler)
}

// unbindTranslationTracks 摘掉全部 cuechange 监听（切集/卸载时调用）。
function unbindTranslationTracks() {
  boundCueTracks.forEach((handler, track) => {
    track.removeEventListener('cuechange', handler)
  })
  boundCueTracks.clear()
}

// bindAllTranslationTracks 挂当前全部字幕轨；后到的轨道由
// onHlsSubtitleTracksUpdated（hls.js SUBTITLE_TRACKS_UPDATED）补挂。
function bindAllTranslationTracks() {
  const element = video.value
  if (!element) return
  const list = element.textTracks
  for (let i = 0; i < list.length; i++) {
    const track = list[i]
    if (track) bindTranslationTrack(track)
  }
}

// onHlsSubtitleTracksUpdated：hls.js 字幕轨列表变化（清单解析/后到轨道）时
// 挂上新轨的 cuechange。不用 video.textTracks 的 addtrack——jsdom 的
// TextTrackList 没有 addEventListener，个别浏览器实现也不完整。
function onHlsSubtitleTracksUpdated() {
  bindAllTranslationTracks()
  applyTranslationMode()
}

// applyTranslationMode：翻译开启时把当前显示中的轨道藏起来；
// 关闭时恢复原生轨道并清掉译文与在途翻译。
function applyTranslationMode() {
  const element = video.value
  if (!element) return
  if (props.translateEnabled) {
    const list = element.textTracks
    for (let i = 0; i < list.length; i++) {
      const track = list[i]
      if (track) hideTrackForTranslation(track)
    }
    return
  }
  translationSeq++
  translatedSubtitle.value = ''
  restoreHiddenTracks()
}

// maybeStartLiveCapture：直播实时字幕开着、Web 播放、video 就绪时开始抓音频。
// 抓取失败只记一条错误（显示在播放器下方），不挡播放。
async function maybeStartLiveCapture(): Promise<void> {
  if (!props.liveSubtitleEnabled || !props.liveAudioPusher) return
  if (props.plan?.Backend !== 'web') return
  const element = video.value
  if (!element) return
  if (liveCapture?.running) return
  if (!liveCapture) {
    liveCapture = new LiveAudioCapture(element, props.liveAudioPusher, (msg) => {
      liveCaptureError.value = msg
    })
  }
  await liveCapture.start()
}

// stopLiveCapture 断开音频抓取（切台/停播/关开关时调用）；
// destroyLiveCapture 在组件卸载时彻底释放。
function stopLiveCapture(): void {
  liveCapture?.stop()
}

function destroyLiveCapture(): void {
  liveCapture?.destroy()
  liveCapture = null
}

function cleanup() {
  attachGeneration++
  stallDetector?.stop()
  trackState.value?.detach(); trackState.value = null
  menuOpen.value = false
  autoplayPending = false
  playing.value = false
  currentTime.value = 0
  duration.value = 0
  pipActive.value = false
  translationSeq++
  translatedSubtitle.value = ''
  unbindTranslationTracks()
  restoreHiddenTracks()
  stopLiveCapture()
  clearHideTimer()
  if (clickTimer !== null) {
    clearTimeout(clickTimer)
    clickTimer = null
  }
  hls?.destroy(); hls = null
  flv?.destroy(); flv = null
  if (video.value) { video.value.pause(); video.value.removeAttribute('src'); video.value.load() }
}

// cycleRotation 依次切换 0° → 90° → 180° → 270° → 0°。
function cycleRotation() {
  rotation.value = (rotation.value + 90) % 360
  applyRotation()
}

// applyRotation 把画面按当前角度旋转。旋转 90/270 时内容宽高互换，需要按容器
// 与视频的实际比例做一次等比缩放，否则宽画面转竖后会溢出、被 overflow 裁掉。
function applyRotation() {
  const element = video.value
  const box = element?.parentElement
  if (!element || !box) return
  const degrees = rotation.value
  let scale = 1
  if (degrees % 180 !== 0) {
    const boxWidth = box.clientWidth
    const boxHeight = box.clientHeight
    const videoWidth = element.videoWidth || boxWidth
    const videoHeight = element.videoHeight || boxHeight
    if (boxWidth > 0 && boxHeight > 0 && videoWidth > 0 && videoHeight > 0) {
      // object-fit: contain 下内容在元素内的显示尺寸
      let contentWidth = boxWidth
      let contentHeight = (boxWidth * videoHeight) / videoWidth
      if (contentHeight > boxHeight) {
        contentHeight = boxHeight
        contentWidth = (boxHeight * videoWidth) / videoHeight
      }
      // 旋转后内容宽高互换，等比缩放到容器内
      scale = Math.min(boxWidth / contentHeight, boxHeight / contentWidth)
    }
  }
  element.style.transform = degrees === 0 ? '' : `rotate(${degrees}deg) scale(${scale})`
}

// requestAutoplay 在流就绪后自动起播：切集/换源后画面应当接着播，
// 而不是停在那里等用户再点一次原生播放按钮。被浏览器拦截时保持暂停。
function requestAutoplay() {
  const element = video.value
  if (!element || !autoplayPending) return
  autoplayPending = false
  try {
    const result = element.play()
    if (result && typeof result.catch === 'function') result.catch(() => {})
  } catch { /* 自动播放被拦截：保留原生控件供手动播放 */ }
}

// onFullscreenChange 让整个播放容器进全屏。原生全屏按钮只把 <video> 全屏，
// 那样右上角的轨道/旋转控件会跟着消失；检测到 video 独占全屏就换成容器全屏。
function onFullscreenChange() {
  const element = video.value
  const box = element?.parentElement
  if (element && box && document.fullscreenElement === element) {
    const request = box.requestFullscreen?.bind(box)
    if (request) {
      const result = request()
      if (result && typeof result.catch === 'function') result.catch(() => {})
    }
  }
  isFullscreen.value = !!box && fullscreenElement() === box
  applyRotation()
}

// fullscreenElement/requestFullscreen/exitFullscreen 兼容 WebKitGTK 的 webkit 前缀。
function fullscreenElement(): Element | null {
  const doc = document as Document & { webkitFullscreenElement?: Element | null }
  return doc.fullscreenElement ?? doc.webkitFullscreenElement ?? null
}

function requestFullscreen(el: HTMLElement): void {
  const target = el as HTMLElement & { webkitRequestFullscreen?: () => Promise<void> | void }
  const request = el.requestFullscreen?.bind(el) ?? target.webkitRequestFullscreen?.bind(el)
  if (!request) return
  const result = request() as Promise<void> | void
  if (result && typeof (result as Promise<void>).catch === 'function') (result as Promise<void>).catch(() => {})
}

function exitFullscreen(): void {
  const doc = document as Document & { webkitExitFullscreen?: () => void }
  const exit = document.exitFullscreen?.bind(document) ?? doc.webkitExitFullscreen?.bind(doc)
  exit?.()
}

function clearHideTimer(): void {
  if (hideTimer !== null) {
    clearTimeout(hideTimer)
    hideTimer = null
  }
}

// showControls 在鼠标靠近时显示控件；播放中静置一段时间后自动隐藏。
function showControls(): void {
  controlsVisible.value = true
  scheduleHideControls()
}

function scheduleHideControls(): void {
  clearHideTimer()
  // 暂停中或轨道菜单打开时保持可见，避免用户找不到控件。
  if (!playing.value || menuOpen.value) return
  hideTimer = setTimeout(() => { controlsVisible.value = false }, HIDE_CONTROLS_DELAY)
}

function onPlay(): void {
  // 播起来了就清零重试预算：直播一播几小时，预算只该约束连续失败，
  // 不能攒满后一次抖动就放弃恢复（2026-12-20 直播卡住报告）。
  networkRestarts = 0
  mediaRecoveries = 0
  playing.value = true
  hasStarted.value = true
  seeking.value = false
  ensureStallDetector().start()
  emit('playback', 'playing')
  scheduleHideControls()
  void maybeStartLiveCapture()
}

function onPause(): void {
  playing.value = false
  controlsVisible.value = true
  clearHideTimer()
  stallDetector?.setPlaying(false)
}

// onSeeked：跳转完成，重计时（跳转本身不是冻住）。
function onSeeked(): void {
  seeking.value = false
  stallDetector?.setPlaying(true)
}

function onVolumeChange(): void {
  const element = video.value
  if (!element) return
  muted.value = element.muted
  volume.value = element.muted ? 0 : element.volume
}

function togglePlay(): void {
  // mpv 没有 <video> 元素：交给上层走已有的 ShellService Pause/Resume。
  if (props.plan?.Backend === 'mpv') {
    emit('togglePause')
    return
  }
  const element = video.value
  if (!element) return
  if (element.paused) {
    try {
      const result = element.play()
      if (result && typeof result.catch === 'function') result.catch(() => {})
    } catch { /* 播放被拦截时保持暂停 */ }
  } else {
    element.pause()
  }
}

function toggleMute(): void {
  const element = video.value
  if (element) element.muted = !element.muted
}

// selectRate 用自绘菜单设置倍速，避免原生 select 与其它控件观感不一致。
function selectRate(rate: number): void {
  const element = video.value
  playbackRate.value = rate
  rateMenuOpen.value = false
  if (element) element.playbackRate = rate
}

function onRateUpdate(): void {
  const element = video.value
  if (element) playbackRate.value = element.playbackRate
}

// togglePictureInPicture 优先用标准 API，Safari/WebKitGTK 回退到 webkit 模式切换。
async function togglePictureInPicture(): Promise<void> {
  const element = video.value as (HTMLVideoElement & {
    webkitSetPresentationMode?: (mode: string) => void
  }) | null
  if (!element) return
  try {
    if (document.pictureInPictureElement === element && document.exitPictureInPicture) {
      await document.exitPictureInPicture()
      return
    }
    const request = element.requestPictureInPicture?.bind(element)
    if (request) await request()
    else element.webkitSetPresentationMode?.('picture-in-picture')
  } catch { /* 画中画不可用时静默忽略 */ }
}

function onEnterPictureInPicture(): void { pipActive.value = true }
function onLeavePictureInPicture(): void { pipActive.value = false }

// detectPictureInPicture 判断当前 WebView 是否支持画中画：Chromium 用标准 API，
// WebKit（Safari / WebKitGTK）走 webkitSetPresentationMode。
function detectPictureInPicture(): void {
  if (typeof HTMLVideoElement === 'undefined') return
  const doc = document as Document & { pictureInPictureEnabled?: boolean }
  const webkit = 'webkitSetPresentationMode' in HTMLVideoElement.prototype
  const standard = doc.pictureInPictureEnabled === true && 'requestPictureInPicture' in HTMLVideoElement.prototype
  pipSupported.value = webkit || standard
}

// onVideoClick 单击画面切换播放/暂停；若是双击（切全屏）则取消这次单击动作。
function onVideoClick(): void {
  showControls()
  if (clickTimer !== null) return
  clickTimer = setTimeout(() => {
    clickTimer = null
    togglePlay()
  }, CLICK_TOGGLE_DELAY)
}

function onVideoDblClick(): void {
  if (clickTimer !== null) {
    clearTimeout(clickTimer)
    clickTimer = null
  }
  toggleFullscreen()
}

function onSeekInput(event: Event): void {
  const element = video.value
  if (!element) return
  const next = Number((event.target as HTMLInputElement).value)
  seeking.value = true
  element.currentTime = next
  currentTime.value = next
}

function onVolumeInput(event: Event): void {
  const element = video.value
  if (!element) return
  const next = Number((event.target as HTMLInputElement).value)
  element.volume = next
  element.muted = next === 0
}

// refresh 在不丢进度的情况下重载当前视频：视频卡住时点「刷新」，重建媒体
// （hls/flv/src 全部重置）并回到刷新前的位置。hls.js 无参 startLoad 本就会在
// 当前时间续播，这里对非 hls 路径用 refreshResume 兜底。
function refresh(): void {
  const element = video.value
  if (!element || !props.plan) return
  // 直播刷新回直播边缘，不续旧位置（旧窗口可能已滑出清单）。
  refreshResume.value = props.live ? null : element.currentTime || 0
  seeking.value = true // 重载期间给「正在跳转…」反馈，出画后由 onPlay 清除
  attach(props.plan)
}

// onSeekHover/onSeekLeave 给进度条悬停气泡喂百分比（按鼠标在条上的坐标算，
// 不是当前播放进度）；仅展示，不做帧预览。
function onSeekHover(event: MouseEvent): void {
  const input = event.target as HTMLInputElement
  const rect = input.getBoundingClientRect()
  if (rect.width <= 0) return
  const ratio = (event.clientX - rect.left) / rect.width
  seekHover.value = Math.max(0, Math.min(1, ratio))
}
function onSeekLeave(): void {
  seekHover.value = null
}

function toggleFullscreen(): void {
  const box = video.value?.parentElement
  if (!box) return
  if (fullscreenElement()) exitFullscreen()
  else requestFullscreen(box)
}

// onKeydown 补回原生控件提供的常用快捷键（自绘控件后浏览器不再代劳）。
function onKeydown(event: KeyboardEvent): void {
  const element = video.value
  if (!element) return
  switch (event.key) {
    // 空格不走这里：App 有全局监听，播点播和直播时都接管空格暂停/继续；
    // 这里再处理一次会跟全局监听重复，按一次变两次。
    case 'k':
      event.preventDefault()
      togglePlay()
      break
    case 'ArrowLeft':
      event.preventDefault()
      element.currentTime = Math.max(0, element.currentTime - 5)
      break
    case 'ArrowRight':
      event.preventDefault()
      element.currentTime = Math.min(element.duration || 0, element.currentTime + 5)
      break
    case 'f':
      event.preventDefault()
      toggleFullscreen()
      break
  }
}

// markIntro/markOutro/clearMarks 把标记动作连同当前播放位置上交给 App 持久化。
// 两个标记按钮直接显示在播放器上（不再收进二级菜单），按钮里回显已标记的时间。
function markIntro(): void {
  emit('markIntro', video.value?.currentTime ?? 0)
}

function markOutro(): void {
  emit('markOutro', video.value?.currentTime ?? 0)
}

// formatTime 输出 mm:ss（超过一小时给 h:mm:ss）。
function formatTime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '00:00'
  const total = Math.floor(seconds)
  const pad = (n: number) => String(n).padStart(2, '0')
  const hours = Math.floor(total / 3600)
  const minutes = Math.floor((total % 3600) / 60)
  const secs = total % 60
  return hours > 0 ? `${hours}:${pad(minutes)}:${pad(secs)}` : `${pad(minutes)}:${pad(secs)}`
}

function requestFallback() {
  if (!fallbackSent && props.plan?.CanFallback && props.plan.Backend === 'web') {
    fallbackSent = true
    // 带上已看位置：mpv 据此续播，否则降级等于从头重播。
    emit('fallback', props.plan.ID, video.value?.currentTime || 0)
  }
}

// reportError 把播放失败上报给上层。suppressFallback 为真时不再自行降级，
// 换源交给 App 的点播会话协调器；同一次播放只上报一次错误信号。
function reportError(message?: string) {
  if (!errorReported) {
    errorReported = true
    emit('playback', 'error', message)
  }
  if (!props.suppressFallback) requestFallback()
}

// 原生 <video> 的 error 事件在 hls.js/mpegts 路径下可能只是内部恢复过程中的
// 中间态，这两条路径由各自的错误回调按重试预算处理，避免误判成致命错误。
function onVideoError() {
  if (hls || flv) return
  reportError()
}

// hls.js 的 fatal 只表示它自己的重试策略用尽，不等于后端能力不足。
// 1.7.1 里 attachMediaError 是 details 而非 type，挂载失败归入 MEDIA_ERROR。
function onHlsError(_event: Events, data: ErrorData) {
  if (!data.fatal) return
  console.warn('[hls] fatal', data.type, data.details)
  if (data.type === Hls.ErrorTypes.MEDIA_ERROR) {
    mediaRecoveries++
    if (mediaRecoveries <= MAX_MEDIA_RECOVERIES && hls) hls.recoverMediaError()
    else reportError(String(data.details ?? data.type))
    return
  }
  if (data.type === Hls.ErrorTypes.NETWORK_ERROR) {
    networkRestarts++
    // 无参调用：hls.js 会回到当前播放位置；传 undefined 会被算成 NaN。
    if (networkRestarts <= MAX_NETWORK_RESTARTS && hls) hls.startLoad()
    else reportError(String(data.details ?? data.type))
    return
  }
  reportError(String(data.details ?? data.type))
}

// mpegts 没有内部重试，也没有 recoverMediaError：传输错误只能靠 unload()+load() 重连，
// 编解码/能力错误（MEDIA_ERROR）重连也不会好，直接换 mpv。
function onMpegtsError(errType: string, errDetail: string, info: unknown) {
  console.warn('[mpegts] error', errType, errDetail, info)
  if (errType === mpegts.ErrorTypes.MEDIA_ERROR) {
    reportError(errDetail)
    return
  }
  networkRestarts++
  if (networkRestarts <= MAX_NETWORK_RESTARTS && flv) {
    flv.unload(); flv.load()
  } else reportError(errDetail)
}

function onTimeUpdate() {
  const element = video.value
  if (!element) return
  currentTime.value = element.currentTime
  duration.value = Number.isFinite(element.duration) ? element.duration : 0
  // 跳转中的进度跳变不算前进：seek 完再重计时，免得一次跳转掩盖冻住。
  if (!seeking.value) stallDetector?.progress(element.currentTime)
  emit('progress', element.currentTime, element.duration || 0)
}

function applySeek() {
  const pos = props.seekTo
  if (pos && pos > 0 && video.value) {
    video.value.currentTime = pos
  }
}

function onLoadedMetadata() {
  applySeek()
  // 刷新重载：元数据就绪后回到刷新前的位置（hls 路径由无参 startLoad 自己续）。
  if (refreshResume.value != null && video.value) {
    video.value.currentTime = refreshResume.value
    refreshResume.value = null
  }
  applyRotation()
}

// onEnded：点播播完上报 ended；直播没有「播完」——清单窗口滑到末尾、
  // 新分片没续上时 video 也会 ended 并暂停，停滞检测随暂停停表，
  // 不上报就永久冻在最后一帧（2026-12-20 实拍：02:32/02:50 后卡住）。
  // 直播 ended 按停滞上报，上层重连回直播边缘。
function onEnded(): void {
  if (props.live) {
    emit('stalled')
    return
  }
  emit('playback', 'ended')
}

function onCanPlay() {
  emit('playback', 'ready')
  requestAutoplay()
}

function onSelectSubtitle(index: number) {
  trackState.value?.selectSubtitle(index)
  // hls.js 会把新轨设为 showing，翻译开着就立刻藏起来防重影。
  applyTranslationMode()
}

function onDocumentClick(event: MouseEvent) {
  const target = event.target as HTMLElement
  if (menuOpen.value && !target.closest('.track-menu, .track-toggle')) menuOpen.value = false
  if (rateMenuOpen.value && !target.closest('.rate-menu, .rate-btn')) rateMenuOpen.value = false
}

async function attach(plan: PlaybackPlan | null) {
  hasStarted.value = false
  cleanup()
  const generation = attachGeneration
  fallbackSent = false
  errorReported = false
  networkRestarts = 0
  mediaRecoveries = 0
  if (!plan || plan.Backend !== 'web') return
  autoplayPending = true
  await nextTick()
  if (generation !== attachGeneration || plan !== props.plan) return
  const element = video.value
  if (!element) return
  // 挂上计划就开始盯停滞：流根本起不来（一直没 playing 事件）时，
  // 只在 onPlay 里启动检测就永远等不到，播失败也无人管。
  ensureStallDetector().start()
  // 用户选过的倍速在切集/换源后继续保持。
  element.playbackRate = playbackRate.value
  applyRotation()
  if (plan.Kind === 'hls' && Hls.isSupported()) {
    // 直播清单只有 3 片约 17 秒、服务端偶发返旧清单（序号倒退），
    // 默认缓冲（30 秒）一抖就 underrun 卡住；直播加大缓冲+重试扛抖动。
    hls = new Hls(props.live ? {
      enableWorker: false,
      maxBufferLength: 60,
      maxMaxBufferLength: 120,
      backBufferLength: 60,
      liveSyncDurationCount: 3,
      liveMaxLatencyDurationCount: 10,
      manifestLoadingMaxRetry: 6,
      levelLoadingMaxRetry: 6,
      fragLoadingMaxRetry: 6,
      startFragPrefetch: true,
    } : { enableWorker: false })
    hls.on(Hls.Events.ERROR, onHlsError)
    hls.on(Hls.Events.SUBTITLE_TRACKS_UPDATED, onHlsSubtitleTracksUpdated)
    hls.loadSource(plan.URL); hls.attachMedia(element)
    trackState.value = useHlsTracks(hls)
    bindAllTranslationTracks()
    applyTranslationMode()
    return
  }
  if ((plan.Kind === 'flv' || plan.Kind === 'ts') && mpegts.getFeatureList().mseLivePlayback) {
    flv = mpegts.createPlayer({ type: plan.Kind === 'flv' ? 'flv' : 'mpegts', url: plan.URL })
    flv.on(mpegts.Events.ERROR, onMpegtsError); flv.attachMediaElement(element); flv.load(); return
  }
  element.src = plan.URL
  bindAllTranslationTracks()
  applyTranslationMode()
}

watch(() => props.plan, attach, { immediate: true })
watch(() => props.seekTo, applySeek)
// 翻译开关变化：开时藏原生轨、关时恢复原生轨并清译文。
watch(() => props.translateEnabled, () => {
  bindAllTranslationTracks()
  applyTranslationMode()
})
// 直播实时字幕开关变化：开时开始抓音频、关时断开。
watch(() => props.liveSubtitleEnabled, (enabled) => {
  if (enabled) void maybeStartLiveCapture()
  else stopLiveCapture()
})
// 用户切字幕轨：hls.js 会把新轨设为 showing，翻译开着就立刻藏起来防重影。
watch(() => trackState.value?.currentSubtitle, () => {
  bindAllTranslationTracks()
  applyTranslationMode()
})
// 轨道菜单打开期间固定显示控件，关闭后再按播放状态决定何时自动隐藏。
watch(menuOpen, (open) => {
  if (open) {
    controlsVisible.value = true
    clearHideTimer()
    return
  }
  scheduleHideControls()
})
defineExpose({ togglePlay })

onMounted(() => {
  detectPictureInPicture()
  document.addEventListener('click', onDocumentClick)
  document.addEventListener('fullscreenchange', onFullscreenChange)
  window.addEventListener('resize', applyRotation)
})
onBeforeUnmount(() => {
  document.removeEventListener('click', onDocumentClick)
  document.removeEventListener('fullscreenchange', onFullscreenChange)
  window.removeEventListener('resize', applyRotation)
  destroyLiveCapture()
  cleanup()
})
</script>

<template>
  <div class="playback-view" :class="{ 'controls-visible': controlsVisible }" tabindex="0"
    @mousemove="showControls" @mouseleave="scheduleHideControls" @keydown="onKeydown">
    <video v-if="plan?.Backend === 'web'" ref="video" playsinline preload="metadata" aria-label="视频播放器"
      @timeupdate="onTimeUpdate" @loadedmetadata="onLoadedMetadata"
      @playing="onPlay"
      @pause="onPause"
      @waiting="emit('playback', 'buffering')"
      @stalled="emit('playback', 'buffering')"
      @canplay="onCanPlay"
      @ended="onEnded"
      @volumechange="onVolumeChange"
      @ratechange="onRateUpdate"
      @seeking="seeking = true"
      @seeked="onSeeked"
      @enterpictureinpicture="onEnterPictureInPicture"
      @leavepictureinpicture="onLeavePictureInPicture"
      @dblclick="onVideoDblClick"
      @click="onVideoClick"
      @error="onVideoError" />
    <div v-if="liveSubtitle" class="subtitle-translation" role="status">{{ liveSubtitle }}</div>
    <div v-else-if="translatedSubtitle" class="subtitle-translation" role="status">{{ translatedSubtitle }}</div>
    <div v-if="liveCaptureError" class="live-subtitle-error" role="status">{{ liveCaptureError }}</div>
    <div v-if="seeking && !loading" class="seek-notice" role="status" aria-live="polite">正在跳转…</div>
    <div v-if="loading" class="player-loading" role="status" aria-live="polite">
      <span class="player-loading-spinner" aria-hidden="true"></span>
    </div>
    <div v-if="plan?.Backend === 'web'" class="player-controls">
      <div class="player-tools">
        <button v-if="isHls" class="track-toggle" type="button" title="轨道设置" aria-label="轨道设置" @click.stop="menuOpen = !menuOpen">⚙</button>
        <button class="refresh-btn" type="button" title="刷新：不丢进度重新加载当前视频" aria-label="刷新当前视频" @click.stop="refresh">↻ 刷新</button>
        <button class="rotate-toggle" type="button" :title="`画面旋转（当前 ${rotation}°）`" aria-label="画面旋转" @click.stop="cycleRotation">⟳ {{ rotation }}°</button>
        <button v-if="!live" class="skip-btn" type="button"
          title="左键：把当前位置标记为片头结束点；右键：重置为 00:00（不跳片头）"
          aria-label="片头标记" @click.stop="markIntro" @contextmenu.prevent.stop="emit('resetIntro')">片头 {{ formatTime(skipMarks?.IntroEnd || 0) }}</button>
        <button v-if="!live" class="skip-btn" type="button"
          :title="`左键：把当前位置标记为片尾开始点；右键：重置为片尾 ${formatTime(duration)}（不跳片尾）`"
          aria-label="片尾标记" @click.stop="markOutro" @contextmenu.prevent.stop="emit('resetOutro')">片尾 {{ formatTime(skipMarks?.OutroStart || duration) }}</button>
      </div>
      <div class="player-bar">
        <button class="ctrl-btn" type="button" :title="playing ? '暂停' : '播放'" :aria-label="playing ? '暂停' : '播放'" @click.stop="togglePlay">
          <svg v-if="playing" viewBox="0 0 24 24" aria-hidden="true"><path d="M6 5h4v14H6zM14 5h4v14h-4z" /></svg>
          <svg v-else viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5v14l11-7z" /></svg>
        </button>
        <span class="ctrl-time">{{ live ? '直播中' : formatTime(currentTime) + ' / ' + formatTime(duration) }}</span>
        <div v-if="!live" class="seek-slot">
          <span v-if="seekHover !== null" class="seek-bubble" :style="{ left: (seekHover * 100) + '%' }">{{ formatTime((seekHover ?? 0) * (duration || 0)) }}</span>
          <input class="ctrl-seek" type="range" min="0" :max="duration || 0" step="0.1" :value="currentTime"
            :style="{ '--seek-fill': (duration ? Math.round(Math.min(1, Math.max(0, currentTime / duration)) * 100) : 0) + '%' }"
            aria-label="播放进度" @input="onSeekInput" @mousemove="onSeekHover" @mouseleave="onSeekLeave" @click.stop />
        </div>
        <div class="rate-control">
          <button class="ctrl-btn rate-btn" type="button" title="播放速度" aria-label="播放速度"
            @click.stop="rateMenuOpen = !rateMenuOpen">{{ playbackRate }}×</button>
          <ul v-if="rateMenuOpen" class="rate-menu">
            <li v-for="rate in RATE_OPTIONS" :key="rate" :class="{ active: rate === playbackRate }"
              @click.stop="selectRate(rate)">{{ rate }}×</li>
          </ul>
        </div>
        <div class="volume-control" :class="{ 'volume-open': volumeMenuOpen }"
          @mouseenter="volumeMenuOpen = true" @mouseleave="volumeMenuOpen = false">
          <button class="ctrl-btn" type="button" :title="`${muted ? '取消静音' : '静音'}（点击）；悬停弹出音量条`" :aria-label="muted ? '取消静音' : '静音'" @click.stop="toggleMute">
            <svg v-if="muted" viewBox="0 0 24 24" aria-hidden="true"><path d="M4 9v6h4l5 4V5L8 9H4zm13.6 3 2.4 2.4-1.4 1.4L16.2 13.4 13.8 15.8 12.4 14.4 14.8 12 12.4 9.6l1.4-1.4 2.4 2.4 2.4-2.4 1.4 1.4z" /></svg>
            <svg v-else viewBox="0 0 24 24" aria-hidden="true"><path d="M4 9v6h4l5 4V5L8 9H4zm12 3a4 4 0 0 0-2-3.5v7A4 4 0 0 0 16 12zm-2-7.5v2.1a6.9 6.9 0 0 1 0 12.8v2.1a9 9 0 0 0 0-17z" /></svg>
          </button>
          <div class="volume-menu">
            <input class="ctrl-volume" type="range" min="0" max="1" step="0.05" :value="muted ? 0 : volume"
              aria-label="音量" @input="onVolumeInput" @click.stop />
            <span class="volume-value">{{ Math.round((muted ? 0 : volume) * 100) }}</span>
          </div>
        </div>
        <button v-if="pipSupported" class="ctrl-btn" type="button" :title="pipActive ? '退出画中画' : '画中画'" :aria-label="pipActive ? '退出画中画' : '画中画'" @click.stop="togglePictureInPicture">
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M3 5h18v14H3V5zm2 2v10h14V7H5zm7 4h5v4h-5v-4z" /></svg>
        </button>
        <button class="ctrl-btn" type="button" :title="isFullscreen ? '退出全屏' : '全屏'" :aria-label="isFullscreen ? '退出全屏' : '全屏'" @click.stop="toggleFullscreen">
          <svg v-if="isFullscreen" viewBox="0 0 24 24" aria-hidden="true"><path d="M9 4v5H4V7h3V4h2zm6 0h2v3h3v2h-5V4zM4 15h5v5H7v-3H4v-2zm11 0h5v2h-3v3h-2v-5z" /></svg>
          <svg v-else viewBox="0 0 24 24" aria-hidden="true"><path d="M4 9V4h5v2H6v3H4zm11-5h5v5h-2V6h-3V4zM4 15h2v3h3v2H4v-5zm14 0h2v5h-5v-2h3v-3z" /></svg>
        </button>
      </div>
    </div>
    <TrackMenu v-if="isHls && menuOpen && trackState"
      :levels="trackState.levels" :current-level="trackState.currentLevel"
      :audio-tracks="trackState.audioTracks" :current-audio="trackState.currentAudio"
      :subtitle-tracks="trackState.subtitleTracks" :current-subtitle="trackState.currentSubtitle"
      :select-level="trackState.selectLevel" :select-audio="trackState.selectAudio"
      :select-subtitle="onSelectSubtitle" />
    <div v-if="showPauseBadge" class="pause-badge" role="status">已暂停</div>
    <div v-if="plan?.Backend === 'mpv'" class="mpv-status">正在使用 mpv 播放</div>
    <div v-else-if="!plan" class="playback-empty">{{ emptyText || '选择频道或剧集开始播放' }}</div>
  </div>
</template>
