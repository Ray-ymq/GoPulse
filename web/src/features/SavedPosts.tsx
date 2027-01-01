import type { Post } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { sessionKey } from '../auth/session'
import { PostCard } from '../components/PostCard'
import { Failure, Skeleton } from '../components/ui/UI'
import { Icon } from '../components/Icon'
import { resetPages, usePages } from './posts'
import { scrollMainToTop, unique } from '../lib/utils'

export function SavedPosts({ kind }: { kind: 'likes' | 'collects' }) {
  const auth = useAuth(),
    key = sessionKey(auth.snapshot.epoch, kind),
    path = kind === 'likes' ? '/users/me/likes' : '/users/me/collects',
    title = kind === 'likes' ? '我赞过' : '我收藏',
    kicker = kind === 'likes' ? 'MY LIKES' : 'MY COLLECTS',
    description = kind === 'likes' ? '你点过赞的帖子' : '你收藏的帖子',
    empty = kind === 'likes' ? '还没有赞过的帖子。' : '还没有收藏的帖子。'
  const query = usePages<Post>(key, path, true)
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? [])
  return (
    <div className="page-wrap">
      <div className="feed-layout is-single">
        <div className="feed-main">
          <header className="page-head">
            <div>
              <p className="kicker">{kicker}</p>
              <h1 tabIndex={-1}>{title}</h1>
              <p className="page-desc">{description}</p>
            </div>
            <div className="page-head-actions">
              <button
                type="button"
                className="btn btn--quiet"
                disabled={query.isFetching}
                onClick={() =>
                  void resetPages(key).then(() => scrollMainToTop())
                }
              >
                <Icon name="refresh" />
                {query.isFetching ? '更新中…' : '刷新'}
              </button>
            </div>
          </header>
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
            <div className="empty-state">{empty}</div>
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
      </div>
    </div>
  )
}
