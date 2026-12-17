import { cx } from '../styles/classes'
import { Link, useSearchParams } from 'react-router-dom'
import { useAuth } from '../auth/AuthProvider'
import { sessionKey } from '../auth/session'
import type { Post } from '../api/types'
import { PostCard } from '../components/PostCard'
import { Failure, Skeleton } from '../components/ui/UI'
import { resetPages, usePages } from '../features/posts'
import { unique } from '../lib/utils'
export default function FeedPage() {
  const auth = useAuth(),
    [params, setParams] = useSearchParams(),
    key = sessionKey(auth.snapshot.epoch, 'feed')
  const query = usePages<Post>(key, '/feed', true)
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? [])
  return (
    <>
      <div className={cx('gp-page-heading')}>
        <div>
          <p className={cx('gp-eyebrow')}>保持连接</p>
          <h1 tabIndex={-1}>关注</h1>
          <p>你关注的人发布的帖子</p>
        </div>
        <button
          disabled={query.isFetching}
          onClick={() => void resetPages(key).then(() => window.scrollTo(0, 0))}
        >
          {query.isFetching ? '更新中…' : '刷新'}
        </button>
      </div>
      <button
        className={cx('gp-card gp-compose-entry')}
        onClick={() => {
          const next = new URLSearchParams(params)
          next.set('compose', '1')
          setParams(next)
        }}
      >
        分享此刻的想法… <span>＋ 发帖</span>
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
        <div className={cx('gp-card gp-empty')}>
          <p>
            你的关注流还是空的。去热榜找到想关注的作者，关注后他们的帖子会出现在这里。
          </p>
          <Link to="/hot">去热榜看看</Link>
        </div>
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
          {' '}
          {query.isFetchingNextPage ? '正在加载…' : '加载更多'}
        </button>
      ) : (
        items.length > 0 && <p className={cx('gp-empty')}>没有更多了</p>
      )}
    </>
  )
}
