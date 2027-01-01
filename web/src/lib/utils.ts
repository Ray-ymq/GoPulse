export const codepoints = (text: string) => Array.from(text).length
export const passwordBytes = (text: string) =>
  new TextEncoder().encode(text).length
export const normalizeUsername = (text: string) => text.trim().toLowerCase()
const hasControl = (value: string) =>
  Array.from(value).some(
    (char) => char.codePointAt(0)! <= 32 || char.codePointAt(0) === 127,
  )
export function safeNext(value: string | null, fallback = '/feed'): string {
  if (
    !value ||
    !value.startsWith('/') ||
    value.startsWith('//') ||
    hasControl(value) ||
    /[\\]|[a-z]+:/i.test(value)
  )
    return fallback
  try {
    const decoded = decodeURIComponent(value)
    if (
      hasControl(decoded) ||
      /[\\]|[a-z]+:/i.test(decoded) ||
      decoded.startsWith('//') ||
      /^\/(login|register)(?:[/?#]|$)/i.test(decoded)
    )
      return fallback
  } catch {
    return fallback
  }
  return value
}
export function contentError(text: string, max: number, allowEmpty = false) {
  const count = codepoints(text.trim())
  return text.includes('\0')
    ? '内容不能包含 NUL 字符。'
    : (!allowEmpty && count < 1) || count > max
      ? allowEmpty
        ? `最多输入 ${max} 个 Unicode 码点。`
        : `请输入 1～${max} 个 Unicode 码点。`
      : ''
}
export const unique = <T extends { id: string }>(items: T[]) => [
  ...new Map(items.map((item) => [item.id, item])).values(),
]
export const exactTime = (value: string) =>
  new Date(value).toLocaleString('zh-CN', { hour12: false })
export function time(value: string) {
  const minutes = Math.max(
    0,
    Math.floor((Date.now() - Date.parse(value)) / 60000),
  )
  return minutes < 1
    ? '刚刚'
    : minutes < 60
      ? `${minutes} 分钟前`
      : minutes < 1440
        ? `${Math.floor(minutes / 60)} 小时前`
        : new Date(value).toLocaleDateString('zh-CN')
}
export const number = (value: number) =>
  Intl.NumberFormat('zh-CN', {
    notation: 'compact',
    maximumFractionDigits: 1,
  }).format(value)

export function scrollMainToTop() {
  const main = document.getElementById('mainScroll')
  if (main) main.scrollTop = 0
  else window.scrollTo(0, 0)
}
