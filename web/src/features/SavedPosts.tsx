import { cx } from '../styles/classes'
import type { Post } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { sessionKey } from '../auth/session'
import { PostCard } from '../components/PostCard'
import { Failure, Skeleton } from '../components/ui/UI'
import { resetPages, usePages } from './posts'
import { unique } from '../lib/utils'
export function SavedPosts({ kind }: { kind: 'likes' | 'collects' }) {
  const auth = useAuth(),
    key = sessionKey(auth.snapshot.epoch, kind),
    path = kind === 'likes' ? '/users/me/likes' : '/users/me/collects',
    title = kind === 'likes' ? '我赞过' : '我收藏',
    description = kind === 'likes' ? '你点过赞的帖子' : '你收藏的帖子',
    empty = kind === 'likes' ? '还没有赞过的帖子。' : '还没有收藏的帖子。'
  const query = usePages<Post>(key, path, true)
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? [])
  return (
    <>
      <div className={cx('gp-page-heading')}>
        <div>
          <p className={cx('gp-eyebrow')}>我的足迹</p>
          <h1 tabIndex={-1}>{title}</h1>
          <p>{description}</p>
        </div>
        <button
          disabled={query.isFetching}
          onClick={() =>
            void resetPages(key).then(() => window.scrollTo(0, 0))
          }
        >
          {query.isFetching ? '更新中…' : '刷新'}
        </button>
      </div>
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
        <div className={cx('gp-card gp-empty')}>{empty}</div>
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
