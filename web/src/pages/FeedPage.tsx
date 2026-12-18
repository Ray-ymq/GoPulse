import { Link, useOutletContext } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { request } from '../api/http'
import type { Post } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { sessionKey } from '../auth/session'
import { PostCard } from '../components/PostCard'
import { Avatar, Failure, Skeleton } from '../components/ui/UI'
import { Icon } from '../components/Icon'
import { useComposeOpen } from '../features/compose'
import { resetPages, usePages } from '../features/posts'
import { scrollMainToTop, unique } from '../lib/utils'

export default function FeedPage() {
  const auth = useAuth(),
    openCompose = useComposeOpen(),
    inShell = !!useOutletContext<{ inShell?: boolean } | undefined>()?.inShell,
    key = sessionKey(auth.snapshot.epoch, 'feed')
  const query = usePages<Post>(key, '/feed', true)
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? [])
  const updated = query.dataUpdatedAt
    ? new Date(query.dataUpdatedAt).toLocaleTimeString('zh-CN', {
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hour12: false,
      })
    : ''
  return (
    <div className="page-wrap">
      <div className="feed-layout">
        <div className="feed-main">
          <header className="page-head">
            <div>
              <p className="kicker">FOLLOWING · NO. 01</p>
              <h1 tabIndex={-1}>关注</h1>
              <p className="page-desc">你关注的人，正在写下什么。</p>
            </div>
            <div className="page-head-actions">
              <span className="updated-note">
                {query.isFetching
                  ? '正在更新…'
                  : updated
                    ? `更新于 ${updated}`
                    : ''}
              </span>
              <button
                type="button"
                className="btn btn--quiet"
                disabled={query.isFetching}
                onClick={() =>
                  void resetPages(key).then(() => scrollMainToTop())
                }
              >
                <Icon name="refresh" />
                刷新
              </button>
            </div>
          </header>
          <button
            type="button"
            className="composer-entry"
            onClick={openCompose}
            aria-label="发一条新帖子"
          >
            {auth.user && <Avatar user={auth.user} me />}
            <span className="composer-placeholder">分享此刻的想法……</span>
            <span className="composer-chip">
              <Icon name="plus" />
              发帖
            </span>
          </button>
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
            <div className="empty-state">
              <p>
                你的关注流还是空的。去热榜找到想关注的作者，关注后他们的帖子会出现在这里。
              </p>
              <Link className="btn btn--primary" to="/hot">
                去热榜看看
              </Link>
            </div>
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
        </div>
        {inShell && <FeedAside />}
      </div>
    </div>
  )
}

function FeedAside() {
  const auth = useAuth()
  const hot = useQuery({
    queryKey: ['hot'],
    queryFn: ({ signal }) => request<{ items: Post[] }>('/hot', { signal }),
    retry: false,
  })
  return (
    <aside className="feed-aside" aria-label="侧边信息">
      <div className="aside-card">
        <div className="aside-label">SIGNED IN</div>
        {auth.user && (
          <>
            <div className="aside-profile-row">
              <Avatar user={auth.user} me />
              <div>
                <div className="aside-profile-name">{auth.user.nickname}</div>
                <div className="aside-profile-handle">
                  @{auth.user.username}
                </div>
              </div>
            </div>
            <p className="aside-profile-bio">
              {auth.user.bio || '把想说的话写下来，就是对此刻的回应。'}
            </p>
          </>
        )}
        <div className="aside-profile-foot">
          <span className="aside-label">当前账号</span>
          <Link className="btn" to="/settings/profile">
            资料设置
          </Link>
        </div>
      </div>
      <section className="aside-block" aria-labelledby="asideHotTitle">
        <div className="aside-heading">
          <span className="kicker" id="asideHotTitle">
            TRENDING TOP 5
          </span>
          <Link className="aside-link" to="/hot">
            全部热榜 <Icon name="arrow-right" />
          </Link>
        </div>
        {hot.isPending && <Skeleton />}
        {hot.isError && (
          <p className="aside-note">热榜暂时不可用，稍后再试。</p>
        )}
        {hot.data && hot.data.items.length > 0 && (
          <ol className="mini-hot">
            {hot.data.items.slice(0, 5).map((post, index) => (
              <li key={post.id}>
                <Link className="mini-post-link" to={`/posts/${post.id}`}>
                  <span className="mini-rank">
                    {String(index + 1).padStart(2, '0')}
                  </span>
                  <span className="mini-title">
                    {post.content || '图片帖子'}
                  </span>
                </Link>
              </li>
            ))}
          </ol>
        )}
        {hot.data && hot.data.items.length === 0 && (
          <p className="aside-note">暂时没有上榜的内容。</p>
        )}
        <p className="aside-note">
          全站榜单，不含个性化推荐。名次由后台按热度生成。
        </p>
      </section>
    </aside>
  )
}
