import { cx } from '../styles/classes'
import { useState, type FormEvent } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { request, StaleSessionError } from '../api/http'
import type { Post, User } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { queryClient } from '../app/queryClient'
import { useFeedback } from '../app/Feedback'
import { PostCard } from '../components/PostCard'
import { Avatar, Failure, Skeleton } from '../components/ui/UI'
import { usePages } from '../features/posts'
import { clearDrafts } from '../features/drafts'
import { codepoints, unique } from '../lib/utils'
export default function ProfilePage() {
  const auth = useAuth()
  return auth.user ? (
    <Profile key={`${auth.snapshot.epoch}:${auth.user.id}`} user={auth.user} />
  ) : null
}
function Profile({ user }: { user: User }) {
  const auth = useAuth(),
    feedback = useFeedback(),
    navigate = useNavigate()
  const [nickname, setNickname] = useState(user.nickname),
    [avatar, setAvatar] = useState(user.avatar_url),
    [bio, setBio] = useState(user.bio),
    [error, setError] = useState<unknown>(),
    [busy, setBusy] = useState(false),
    [issues, setIssues] = useState<Record<string, string>>({})
  const posts = usePages<Post>(
    ['user-posts', user.id],
    `/users/${user.id}/posts`,
  )
  const items = unique(posts.data?.pages.flatMap((page) => page.items) ?? [])
  const patch = {
    ...(nickname !== user.nickname ? { nickname } : {}),
    ...(avatar !== user.avatar_url ? { avatar_url: avatar } : {}),
    ...(bio !== user.bio ? { bio } : {}),
  }
  async function save(event: FormEvent) {
    event.preventDefault()
    if (busy || !Object.keys(patch).length) return
    const errors: Record<string, string> = {}
    if (!nickname.trim() || codepoints(nickname) > 32)
      errors.nickname = '昵称需为 1～32 个 Unicode 码点。'
    try {
      if (avatar) {
        const url = new URL(avatar)
        if (!['http:', 'https:'].includes(url.protocol) || !url.hostname)
          throw new Error()
      }
    } catch {
      errors.avatar = '请输入带主机名的 HTTP(S) 绝对地址。'
    }
    if (codepoints(avatar) > 255) errors.avatar = '头像地址最多 255 个字符。'
    if (codepoints(bio) > 255) errors.bio = '简介最多 255 个字符。'
    setIssues(errors)
    if (Object.keys(errors).length) {
      document.getElementById(`profile-${Object.keys(errors)[0]}`)?.focus()
      return
    }
    const captured = session.get()
    setBusy(true)
    setError(undefined)
    try {
      const result = await request<User>('/users/me', {
        method: 'PATCH',
        body: patch,
        auth: true,
      })
      if (session.owns(captured)) {
        queryClient.setQueryData(sessionKey(auth.snapshot.epoch, 'me'), result)
        void queryClient.invalidateQueries({
          queryKey: ['user', result.id],
          exact: true,
        })
        void queryClient.invalidateQueries({
          queryKey: ['user-posts', result.id],
          exact: true,
        })
        feedback('资料已保存')
      }
    } catch (failure) {
      if (session.owns(captured) && !(failure instanceof StaleSessionError))
        setError(failure)
    } finally {
      if (session.owns(captured)) setBusy(false)
    }
  }
  async function logout() {
    const captured = session.get()
    setBusy(true)
    try {
      await request('/auth/logout', { method: 'POST', auth: true })
      if (session.owns(captured)) feedback('已退出登录')
    } catch (failure) {
      if (session.owns(captured) && !(failure instanceof StaleSessionError))
        feedback(
          '已清除本地登录状态；服务端退出未确认，原凭证可能仍有效至到期。',
        )
    } finally {
      if (session.owns(captured)) {
        clearDrafts()
        session.replace()
        navigate('/hot', { replace: true })
      }
    }
  }
  return (
    <>
      <div className={cx('gp-page-heading')}>
        <div>
          <p className={cx('gp-eyebrow')}>我的 GoPulse</p>
          <h1 tabIndex={-1}>资料</h1>
        </div>
        <button disabled={busy} onClick={() => void logout()}>
          退出登录
        </button>
      </div>
      <section className={cx('gp-card')}>
        <header>
          <Avatar user={user} />
          <div>
            <strong>{user.nickname}</strong>
            <p>@{user.username}</p>
          </div>
        </header>
        <form onSubmit={save}>
          <label htmlFor="profile-username">用户名（只读）</label>
          <input id="profile-username" readOnly value={user.username} />
          {(['nickname', 'avatar', 'bio'] as const).map((field) => (
            <div key={field}>
              <label htmlFor={`profile-${field}`}>
                {field === 'nickname'
                  ? '昵称'
                  : field === 'avatar'
                    ? '头像地址'
                    : '简介'}
              </label>
              <input
                id={`profile-${field}`}
                value={
                  field === 'nickname'
                    ? nickname
                    : field === 'avatar'
                      ? avatar
                      : bio
                }
                onChange={(event) =>
                  (field === 'nickname'
                    ? setNickname
                    : field === 'avatar'
                      ? setAvatar
                      : setBio)(event.target.value)
                }
                aria-describedby={`${field}-error`}
                aria-invalid={!!issues[field]}
              />
              <p id={`${field}-error`} className={cx('gp-field-error')}>
                {issues[field]}
              </p>
            </div>
          ))}
          {!!error && <Failure error={error} />}
          <button
            className={cx('gp-primary')}
            disabled={busy || !Object.keys(patch).length}
          >
            {busy ? '正在保存…' : '保存资料'}
          </button>
        </form>
      </section>
      <nav className={cx('gp-card gp-profile-links')} aria-label="我的内容">
        <Link to={`/users/${user.id}`}>我的主页 →</Link>
        <Link to="/me/likes">我赞过 →</Link>
        <Link to="/me/collects">我收藏 →</Link>
      </nav>
      <div className={cx('gp-page-heading')}>
        <h2>我的帖子</h2>
        <button
          disabled={posts.isFetching}
          onClick={() => void posts.refetch()}
        >
          刷新核对
        </button>
      </div>
      {posts.isPending && <Skeleton />}
      {posts.isError && (
        <Failure
          error={posts.error}
          retry={() =>
            void (posts.isFetchNextPageError
              ? posts.fetchNextPage()
              : posts.refetch())
          }
        />
      )}
      {!posts.isPending && !items.length && (
        <p className={cx('gp-card gp-empty')}>还没有可见帖子。</p>
      )}
      {items.map((post) => (
        <PostCard key={post.id} post={post} />
      ))}
      {posts.hasNextPage && (
        <button
          className={cx('gp-load')}
          disabled={posts.isFetching}
          onClick={() => void posts.fetchNextPage()}
        >
          加载更多
        </button>
      )}
      <footer className={cx('gp-page-heading')}>
        <Link to="/about">关于 GoPulse</Link>
        <Link to="/status">服务状态</Link>
      </footer>
    </>
  )
}
