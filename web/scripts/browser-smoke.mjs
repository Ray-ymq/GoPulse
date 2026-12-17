import { chromium } from 'playwright'
const browser = await chromium.launch({
  headless: true,
  ...(process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE
    ? { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE }
    : {}),
})
const baseURL = process.env.GOPULSE_WEB_URL ?? 'http://127.0.0.1:3000'

const author = {
  id: '2131807509009141760',
  username: 'alice',
  nickname: '林间来信',
  avatar_url: '',
  bio: '记录日常，也记录新的想法。',
}
const other = {
  ...author,
  id: '2131807509009141798',
  username: 'bob',
  nickname: '小北',
}
const post = {
  id: '2131807509009141761',
  author,
  content: '今天留一点时间给自己。\n走一条没走过的路，读几页喜欢的书。',
  like_count: 23,
  collect_count: 5,
  comment_count: 0,
  created_at: '2026-12-15T10:00:00Z',
  updated_at: '2026-12-15T10:00:00Z',
}
const errors = []
for (const width of [375, 768, 1440]) {
  const page = await browser.newPage({ viewport: { width, height: 900 } })
  page.on('pageerror', (error) => errors.push(error.message))
  await page.addInitScript(() =>
    localStorage.setItem(
      'gopulse.auth.v1',
      JSON.stringify({
        accessToken: 'browser-fixture',
        expiresAt: Date.now() + 60000,
      }),
    ),
  )
  await page.route('**/api/v1/**', async (route) => {
    const path = new URL(route.request().url()).pathname
    const data = path.endsWith('/users/me')
      ? author
      : path.endsWith('/unread-count')
        ? { unread_count: 2 }
        : path.endsWith('/interaction')
          ? { liked: false, collected: false }
          : path.endsWith('/hot')
            ? { items: [post] }
            : path.endsWith('/comments') || path.endsWith('/notifications')
              ? { items: [], next_cursor: null }
              : path.endsWith('/feed') ||
                  path.endsWith('/posts') ||
                  path.endsWith('/likes') ||
                  path.endsWith('/collects')
                ? { items: [post], next_cursor: null }
                : path.endsWith('/follow')
                  ? { following: false }
                  : path.match(/\/users\/[^/]+$/)
                    ? {
                        ...(path.endsWith(`/${other.id}`) ? other : author),
                        post_count: 1,
                        following_count: 1,
                        follower_count: 2,
                      }
                    : post
    await route.fulfill({ json: { code: 0, message: 'ok', data } })
  })
  for (const path of [
    '/hot',
    '/feed',
    `/posts/${post.id}`,
    '/notifications',
    '/settings/profile',
    `/users/${author.id}`,
    `/users/${other.id}`,
    '/me/likes',
    '/me/collects',
  ]) {
    await page.goto(baseURL + path)
    await page.locator('main h1').waitFor()
    await page.waitForTimeout(200)
    const overflow = await page.evaluate(
      () => document.documentElement.scrollWidth > innerWidth,
    )
    if (overflow) errors.push(`${width} ${path} 横向溢出`)
  }
  await page.goto(baseURL + '/feed?compose=1')
  await page.getByRole('dialog').waitFor()
  await page.getByLabel('分享此刻的想法', { exact: true }).fill('浏览器草稿')
  const dialogInput = await page
    .getByLabel('分享此刻的想法', { exact: true })
    .inputValue()
  if (dialogInput !== '浏览器草稿') errors.push('输入失败')
  for (let i = 0; i < 8; i++) {
    await page.keyboard.press('Tab')
    if (
      !(await page.evaluate(() => !!document.activeElement.closest('dialog')))
    )
      errors.push('焦点离开对话框')
  }
  page.on('dialog', (dialog) => dialog.accept())
  await page.keyboard.press('Escape')
  await page.getByRole('dialog').waitFor({ state: 'detached' })
  await page.goto(baseURL + '/hot')
  await page.getByText('今天留一点时间给自己。', { exact: false }).waitFor()

  await page.close()
}
await browser.close()
console.log(JSON.stringify({ errors }))
if (errors.length) process.exitCode = 1
