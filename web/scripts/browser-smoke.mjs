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
  username: 'w'.repeat(32),
  nickname: 'W'.repeat(32),
  avatar_url: '',
  bio: '记录日常，也记录新的想法。',
}
const other = {
  ...author,
  id: '2131807509009141798',
  username: 'm'.repeat(32),
  nickname: 'M'.repeat(32),
}
const post = {
  id: '2131807509009141761',
  author,
  content: '今天留一点时间给自己。\n走一条没走过的路，读几页喜欢的书。',
  like_count: 23,
  collect_count: 5,
  comment_count: 1,
  created_at: '2026-12-15T10:00:00Z',
  updated_at: '2026-12-15T10:00:00Z',
}
const errors = []
const feed = Array.from({ length: 24 }, (_, index) => ({
  ...post,
  id: String(BigInt(post.id) + BigInt(index)),
}))
const longContent = post.content + '\n浏览器长帖正文。'.repeat(60)

async function checkScroll(page, expected, label) {
  try {
    await page.waitForFunction(
      (top) => Math.abs(document.getElementById('mainScroll').scrollTop - top) < 1,
      expected,
      { timeout: 3000 },
    )
  } catch {
    errors.push(`${label}：未恢复到 ${expected}px`)
  }
}

async function checkComments(page, label) {
  await page.locator('#comments').waitFor()
  try {
    await page.waitForFunction(() => {
      const scroll = document.getElementById('mainScroll')
      const viewport = scroll.getBoundingClientRect()
      const comments = document.getElementById('comments').getBoundingClientRect()
      return (
        scroll.scrollTop > 0 &&
        comments.top >= viewport.top - 1 &&
        comments.top < viewport.bottom - 40
      )
    }, undefined, { timeout: 3000 })
  } catch {
    errors.push(`${label}：评论区未进入视口`)
  }
}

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
            : path.endsWith('/comments')
              ? {
                  items: [
                    {
                      ...post,
                      author: other,
                      content: '浏览器评论',
                      root_id: null,
                      parent_id: null,
                      reply_to_user: null,
                      reply_count: 0,
                      like_count: 0,
                      liked: false,
                      preview_replies: [],
                      relation: null,
                    },
                  ],
                  next_cursor: null,
                }
              : path.endsWith('/notifications')
                ? { items: [], next_cursor: null }
                : path.endsWith('/feed')
                  ? { items: feed, next_cursor: null }
                  : path.endsWith('/posts') ||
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
                        : { ...post, id: path.split('/').at(-1), content: longContent }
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
    const overflow = await page.evaluate(() => {
      const scroll = document.getElementById('mainScroll')
      return (
        document.documentElement.scrollWidth > innerWidth ||
        scroll.scrollWidth > scroll.clientWidth
      )
    })
    if (overflow) errors.push(`${width} ${path} 横向溢出`)
    const authorOverlap = await page.locator('.post-head').evaluateAll((heads) =>
      heads.some((head) => {
        const time = head.querySelector('.post-time').getBoundingClientRect()
        return [...head.querySelectorAll('.post-author, .post-handle')].some(
          (text) => text.scrollWidth > text.clientWidth ||
            text.getBoundingClientRect().right > time.left,
        )
      }),
    )
    if (authorOverlap) errors.push(`${width} ${path} 作者信息覆盖相邻内容`)
  }

  await page.goto(baseURL + '/feed')
  await page.locator('.post-card').first().waitFor()
  await page.locator('#mainScroll').evaluate((scroll) => { scroll.scrollTop = 1800 })
  await page.waitForTimeout(100)
  await page.locator('.post-more').first().evaluate((link) => link.click())
  await page.locator('#comments').waitFor()
  await page.locator('#mainScroll').evaluate((scroll) => { scroll.scrollTop = 500 })
  await page.waitForTimeout(100)
  await page.goBack()
  await page.locator('.post-card').first().waitFor()
  await checkScroll(page, 1800, `${width} 关注流返回`)
  await page.locator('.post-card .comment-link').first().evaluate((link) => link.click())
  await checkComments(page, `${width} 关注流缓存长帖`)
  await page.goBack()
  await page.locator('.post-card').first().waitFor()
  await checkScroll(page, 1800, `${width} 评论返回关注流`)
  await page.locator('.rail-link[href="/hot"]').evaluate((link) => link.click())
  await page.locator('.hot-row').first().waitFor()
  await page.locator('.hot-row .comment-link').first().click()
  await checkComments(page, `${width} 热榜缓存长帖`)
  await page.goto(baseURL + `/posts/${post.id}#comments`)
  await checkComments(page, `${width} 直接打开长帖评论`)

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
