export interface SlideshowDelays {
  fastMs: number
  slowMs: number
}

export const SLIDESHOW_FAST_KEY = 'browse_slideshow_fast_ms'
export const SLIDESHOW_SLOW_KEY = 'browse_slideshow_slow_ms'
export const DEFAULT_SLIDESHOW_DELAYS: SlideshowDelays = {
  fastMs: 1000,
  slowMs: 2000,
}
export const SLIDESHOW_MIN_MS = 100
export const SLIDESHOW_MAX_MS = 60000
export const SLIDESHOW_STEP_MS = 100

/** 解析服务端保存的整数毫秒。缺失、损坏或非法时返回 null。 */
export function parseSlideshowDelaySetting(raw: string | undefined): number | null {
  if (raw === undefined || !/^\d+$/.test(raw)) return null
  const value = Number(raw)
  if (!Number.isSafeInteger(value)) return null
  if (value < SLIDESHOW_MIN_MS || value > SLIDESHOW_MAX_MS) return null
  if (value % SLIDESHOW_STEP_MS !== 0) return null
  return value
}

/** 读取浏览页使用的两档速度；缺失或非法配置整体回退默认值。 */
export function readSlideshowDelays(
  settings: Record<string, string | undefined>,
): SlideshowDelays {
  const fastMs = parseSlideshowDelaySetting(settings[SLIDESHOW_FAST_KEY])
  const slowMs = parseSlideshowDelaySetting(settings[SLIDESHOW_SLOW_KEY])
  if (fastMs === null || slowMs === null || fastMs >= slowMs) {
    return { ...DEFAULT_SLIDESHOW_DELAYS }
  }
  return { fastMs, slowMs }
}

/** 把设置页输入的秒转换为整数毫秒；只接受最多一位小数。 */
export function secondsInputToMs(raw: string | number): number | null {
  const text = String(raw).trim()
  if (!/^\d+(?:\.\d)?$/.test(text)) return null
  const value = Math.round(Number(text) * 1000)
  if (value < SLIDESHOW_MIN_MS || value > SLIDESHOW_MAX_MS) return null
  return value
}

export function slideshowMsToSecondsInput(ms: number): string {
  return String(ms / 1000)
}
