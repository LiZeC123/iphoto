/** 相册名上限，按 trim 后的 Unicode 字符（码点）计数，与后端校验保持一致。 */
export const ALBUM_NAME_MAX_LENGTH = 100

/** 去掉相册名首尾空白。 */
export function normalizeAlbumName(name: string): string {
  return name.trim()
}

/**
 * 校验相册名：去首尾空白后不能为空，且不超过 100 个 Unicode 字符。
 * 返回可直接展示的错误文案，校验通过时返回空字符串。
 */
export function albumNameError(name: string): string {
  const normalized = normalizeAlbumName(name)
  if (!normalized) return '请输入相册名'
  // 用码点计数，避免 emoji 等代理对字符被算成两个字符。
  if ([...normalized].length > ALBUM_NAME_MAX_LENGTH) {
    return `相册名最多 ${ALBUM_NAME_MAX_LENGTH} 个字符`
  }
  return ''
}
