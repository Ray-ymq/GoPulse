import { cx } from '../styles/classes'
import { useState } from 'react'
import { Link, useLocation, useParams } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { ApiError, request, StaleSessionError } from '../api/http'
import type { FollowState, Post, PublicUser } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { queryClient } from '../app/queryClient'
import { PostCard } from '../components/PostCard'
import { Avatar, Failure, Skeleton } from '../components/ui/UI'
import { usePages } from '../features/posts'
import { unique } from '../lib/utils'
export default function UserPage() {
  const { userId = '' } = useParams()
  if (!/^[1-9][0-9]*$/.test(userId)) return <Missing />
  return <UserProfile key={userId} id={userId} />
}
function Missing() {
  return (
    <div className={cx('gp-card gp-empty')}>
      <h1 tabIndex={-1}>用户不存在</h1>
      <Link to="/hot">返回热榜</Link>
    </div>
  )
}
function UserProfile({ id }: { id: string }) {
  const auth = useAuth(),
    location = useLocation()
  const query = useQuery({
    queryKey: ['user', id],
    queryFn: ({ signal }) =>
      request<PublicUser>(`/users/${id}`, { signal }),
  })
  if (query.error instanceof ApiError && query.error.status === 404)
    return <Missing />
  const profile = query.data
  return (
    <>
      {query.isPending && <Skeleton />}
      {query.isError && (
        <Failure error={query.error} retry={() => void query.refetch()} />
      )}
      {profile && (
        <>
          <div className={cx('gp-page-heading')}>
            <div>
              <p className={cx('gp-eyebrow')}>用户主页</p>
              <h1 tabIndex={-1}>{profile.nickname}</h1>
              <p>@{profile.username}</p>
            </div>
            {auth.user?.id === profile.id ? (
              <Link to="/settings/profile">编辑资料</Link>
            ) : auth.user ? (
              <FollowButton
                key={`${auth.snapshot.epoch}:${profile.id}`}
                user={profile}
              />
            ) : (
              <Link
                to={`/login?next=${encodeURIComponent(location.pathname)}`}
              >
                登录后关注
              </Link>
            )}
          </div>
          <section className={cx('gp-card')}>
            <header>
              <Avatar user={profile} />
              <div>
                <strong>{profile.nickname}</strong>
                <p>@{profile.username}</p>
              </div>
            </header>
            <p className={cx('gp-content')}>
              {profile.bio || '这个人还没有填写简介。'}
            </p>
            <p className={cx('gp-profile-stats')}>
              <span>帖子 {profile.post_count}</span>
              <span>关注 {profile.following_count}</span>
              <span>粉丝 {profile.follower_count}</span>
            </p>
          </section>
          <h2>帖子</h2>
          <UserPosts id={profile.id} />
        </>
      )}
    </>
  )
}
function FollowButton({ user }: { user: PublicUser }) {
  const auth = useAuth(),
    key = sessionKey(auth.snapshot.epoch, 'follow', user.id)
  const state = useQuery({
    queryKey: key,
    queryFn: ({ signal }) =>
      request<FollowState>(`/users/${user.id}/follow`, {
        auth: true,
        signal,
      }),
    staleTime: 0,
    retry: false,
  })
  const [busy, setBusy] = useState(false),
    [error, setError] = useState<unknown>()
  async function toggle() {
    if (busy || !state.data || !auth.user) return
    const captured = session.get(),
      following = state.data.following
    setBusy(true)
    setError(undefined)
    await queryClient.cancelQueries({ queryKey: key, exact: true })
    const old = queryClient.getQueryData<FollowState>(key)
    queryClient.setQueryData<FollowState>(key, { following: !following })
    try {
      const result = await request<FollowState>(`/users/${user.id}/follow`, {
        method: following ? 'DELETE' : 'PUT',
        auth: true,
      })
      if (!session.owns(captured)) return
      queryClient.setQueryData<FollowState>(key, result)
      // 关注关系影响双方的主页计数与关注流缓存。
      void queryClient.invalidateQueries({
        queryKey: ['user', user.id],
        exact: true,
      })
      void queryClient.invalidateQueries({
        queryKey: ['user', auth.user.id],
        exact: true,
      })
      void queryClient.invalidateQueries({
        queryKey: sessionKey(captured.epoch, 'feed'),
        exact: true,
      })
    } catch (failure) {
      if (!session.owns(captured) || failure instanceof StaleSessionError)
        return
      queryClient.setQueryData<FollowState>(key, old ?? { following })
      setError(failure)
    } finally {
      if (session.owns(captured)) setBusy(false)
    }
  }
  return (
    <div className={cx('gp-follow')}>
      <button
        className={cx(state.data?.following ? undefined : 'gp-primary')}
        disabled={busy || state.isPending || state.isError}
        aria-pressed={state.data?.following ?? false}
        onClick={() => void toggle()}
      >
        {state.isPending
          ? '读取关注状态…'
          : state.data?.following
            ? '已关注'
            : '关注'}
      </button>
      {state.isError && (
        <Failure error={state.error} retry={() => void state.refetch()} />
      )}
      {!!error && <Failure error={error} />}
    </div>
  )
}
function UserPosts({ id }: { id: string }) {
  const query = usePages<Post>(['user-posts', id], `/users/${id}/posts`)
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? [])
  return (
    <>
      {query.isPending && <Skeleton />}
      {query.isError && (
        <Failure
          error={query.error}
          retry={() =>
            void (query.isFetchNextPageError
              ? query.fetchNextPage()
              : query.refetch())
          }
        />
      )}
      {!query.isPending && !query.isError && !items.length && (
        <div className={cx('gp-card gp-empty')}>还没有发布帖子。</div>
      )}
      {items.map((post) => (
        <PostCard key={post.id} post={post} />
      ))}
      {query.hasNextPage ? (
        <button
          className={cx('gp-load')}
          disabled={query.isFetching}
          onClick={() => void query.fetchNextPage()}
        >
          {query.isFetchingNextPage ? '正在加载…' : '加载更多'}
        </button>
      ) : (
        items.length > 0 && <p className={cx('gp-empty')}>没有更多了</p>
      )}
    </>
  )
}
