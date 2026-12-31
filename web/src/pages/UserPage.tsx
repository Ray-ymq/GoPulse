import { Link, useLocation, useParams } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { ApiError, request } from '../api/http'
import type { Post, PublicUser } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { FollowButton } from '../components/FollowButton'
import { RelationActions } from '../components/RelationActions'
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
    <div className="page-wrap page-wrap--narrow">
      <div className="empty-state">
        <h1 tabIndex={-1}>用户不存在</h1>
        <Link className="btn btn--primary" to="/hot">
          返回热榜
        </Link>
      </div>
    </div>
  )
}

function UserProfile({ id }: { id: string }) {
  const auth = useAuth(),
    location = useLocation()
  const query = useQuery({
    queryKey: ['user', id],
    queryFn: ({ signal }) =>
      request<PublicUser>(`/users/${id}`, { signal, auth: 'optional' }),
  })
  if (query.error instanceof ApiError && query.error.status === 404)
    return <Missing />
  const profile = query.data
  return (
    <div className="page-wrap page-wrap--profile">
      {query.isPending && <Skeleton />}
      {query.isError && (
        <Failure error={query.error} retry={() => void query.refetch()} />
      )}
      {profile && (
        <>
          <header className="page-head user-profile-head">
            <div>
              <p className="kicker">USER PROFILE</p>
              <h1 tabIndex={-1}>{profile.nickname}</h1>
              <p className="page-desc">@{profile.username}</p>
            </div>
            <div className="user-profile-actions">
              {auth.user?.id === profile.id ? (
                <Link className="btn btn--primary" to="/settings/profile">
                  编辑资料
                </Link>
              ) : auth.user ? (
                <>
                  <FollowButton userId={profile.id} />
                  <RelationActions userId={profile.id} />
                </>
              ) : (
                <Link
                  className="btn btn--primary login-follow-link"
                  to={`/login?next=${encodeURIComponent(location.pathname)}`}
                >
                  登录后关注
                </Link>
              )}
            </div>
          </header>
          <div className="user-profile-layout">
            <section className="profile-card" aria-label="公开资料">
              <Avatar
                user={profile}
                size="lg"
                me={auth.user?.id === profile.id}
              />
              <div className="profile-name">{profile.nickname}</div>
              <div className="profile-handle">@{profile.username}</div>
              <p className="profile-bio user-profile-bio">
                {profile.bio || '这个人还没有填写简介。'}
              </p>
              <div className="profile-stats user-profile-stats">
                <span>帖子 {profile.post_count}</span>
                <span>关注 {profile.following_count}</span>
                <span>粉丝 {profile.follower_count}</span>
              </div>
            </section>
            <section
              className="user-profile-posts"
              aria-labelledby="userPostsTitle"
            >
              <div className="section-head">
                <h2 id="userPostsTitle">帖子</h2>
              </div>
              <UserPosts id={profile.id} />
            </section>
          </div>
        </>
      )}
    </div>
  )
}

function UserPosts({ id }: { id: string }) {
  const query = usePages<Post>(
    ['user-posts', id],
    `/users/${id}/posts`,
    'optional',
  )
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
        <div className="empty-state">还没有发布帖子。</div>
      )}
      {items.map((post) => (
        <PostCard key={post.id} post={post} />
      ))}
      {query.hasNextPage ? (
        <button
          type="button"
          className="load-more"
          disabled={query.isFetching}
          onClick={() => void query.fetchNextPage()}
        >
          {query.isFetchingNextPage ? '正在加载…' : '加载更多'}
        </button>
      ) : (
        items.length > 0 && <p className="list-end">没有更多了</p>
      )}
    </>
  )
}
