import { useState, type FormEvent } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { request, StaleSessionError } from '../api/http'
import type { Post, User } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { queryClient } from '../app/queryClient'
import { useFeedback } from '../app/Feedback'
import { Avatar, Failure, Skeleton } from '../components/ui/UI'
import { Icon } from '../components/Icon'
import { usePages } from '../features/posts'
import { clearDrafts } from '../features/drafts'
import { codepoints, exactTime, time, unique } from '../lib/utils'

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
    'optional',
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
    <div className="page-wrap page-wrap--profile profile-page">
      <header className="page-head">
        <div>
          <p className="kicker">PROFILE · NO. 06</p>
          <h1 tabIndex={-1}>我的</h1>
          <p className="page-desc">资料与写下的文字。</p>
        </div>
        <div className="page-head-actions">
          <button
            type="button"
            className="btn btn--quiet"
            disabled={busy}
            onClick={() => void logout()}
          >
            退出登录
          </button>
        </div>
      </header>
      <div className="profile-grid">
        <section className="profile-card" aria-label="公开资料">
          <Avatar user={user} size="lg" me />
          <div className="profile-name">{user.nickname}</div>
          <div className="profile-handle">@{user.username}</div>
          <p className="profile-bio">{user.bio || '还没有填写简介。'}</p>
          <div className="profile-foot">
            <span>
              <span className="status-dot" aria-hidden="true" />
              账号正常
            </span>
            <span>资料显示在帖子与评论旁</span>
          </div>
          <nav className="profile-links" aria-label="我的内容">
            <Link to={`/users/${user.id}`}>我的主页 →</Link>
            <Link to="/relations">好友与关系 →</Link>
            <Link to="/me/likes">我赞过 →</Link>
            <Link to="/me/collects">我收藏 →</Link>
            <Link to="/settings/security">账号安全 →</Link>
          </nav>
        </section>
        <section className="form-card" aria-labelledby="profileFormTitle">
          <h2 className="form-card-title" id="profileFormTitle">
            编辑资料
          </h2>
          <form className="profile-form" onSubmit={save} noValidate>
            <div className="field">
              <label className="field-label" htmlFor="profile-nickname">
                昵称
              </label>
              <input
                className="input"
                id="profile-nickname"
                value={nickname}
                onChange={(event) => setNickname(event.target.value)}
                aria-describedby="nickname-error"
                aria-invalid={!!issues.nickname}
              />
              <span className="field-help">
                1～32 个字符，不能清空。
              </span>
              <p id="nickname-error" className="field-error">
                {issues.nickname}
              </p>
            </div>
            <div className="field">
              <label className="field-label" htmlFor="profile-avatar">
                头像地址
              </label>
              <input
                className="input"
                id="profile-avatar"
                type="url"
                placeholder="https://example.com/avatar.jpg"
                value={avatar}
                onChange={(event) => setAvatar(event.target.value)}
                aria-describedby="avatar-error"
                aria-invalid={!!issues.avatar}
              />
              <span className="field-help">
                非空时必须是带主机名的 HTTP(S) 绝对地址；清空可移除头像。
              </span>
              <p id="avatar-error" className="field-error">
                {issues.avatar}
              </p>
            </div>
            <div className="field">
              <div className="field-label-line">
                <label className="field-label" htmlFor="profile-bio">
                  简介
                </label>
                <span className="field-counter">
                  {codepoints(bio)} / 255
                </span>
              </div>
              <textarea
                className="textarea"
                id="profile-bio"
                rows={3}
                value={bio}
                onChange={(event) => setBio(event.target.value)}
                aria-describedby="bio-error"
                aria-invalid={!!issues.bio}
              />
              <p id="bio-error" className="field-error">
                {issues.bio}
              </p>
            </div>
            {!!error && <Failure error={error} />}
            <div className="profile-actions">
              <button
                type="submit"
                className="btn btn--primary"
                disabled={busy || !Object.keys(patch).length}
              >
                {busy ? '正在保存…' : '保存资料'}
              </button>
            </div>
          </form>
        </section>
      </div>

      <section className="my-posts-card" aria-labelledby="myPostsTitle">
        <div className="my-posts-head">
          <h2 id="myPostsTitle">我的帖子</h2>
          <button
            type="button"
            className="btn btn--quiet btn--small"
            disabled={posts.isFetching}
            onClick={() => void posts.refetch()}
          >
            <Icon name="refresh" />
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
        {!posts.isPending && !posts.isError && !items.length && (
          <p className="empty-state">还没有可见帖子。</p>
        )}
        {items.map((post) => (
          <Link
            key={post.id}
            className="my-post-row"
            to={`/posts/${post.id}`}
          >
            <span className="my-post-copy">
              <span className="my-post-title">{post.content}</span>
            </span>
            <span className="my-post-meta">
              <time
                dateTime={post.created_at}
                title={exactTime(post.created_at)}
              >
                {time(post.created_at)}
              </time>
              <span aria-hidden="true">·</span>
              <span>{post.like_count} 赞</span>
              <span>{post.comment_count} 评论</span>
            </span>
            <Icon name="chevron-right" />
          </Link>
        ))}
        {posts.hasNextPage && (
          <button
            type="button"
            className="btn btn--quiet load-more"
            disabled={posts.isFetching}
            onClick={() => void posts.fetchNextPage()}
          >
            {posts.isFetchingNextPage ? '正在加载…' : '加载更多'}
          </button>
        )}
      </section>
      <footer className="site-footer">
        <Link to="/about">关于 GoPulse</Link>
        <Link to="/status">服务状态</Link>
      </footer>
    </div>
  )
}
