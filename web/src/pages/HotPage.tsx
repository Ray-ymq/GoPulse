import { cx } from '../styles/classes'
import { useQuery } from '@tanstack/react-query'
import { request } from '../api/http'
import type { Post } from '../api/types'
import { PostCard } from '../components/PostCard'
import { Failure, Skeleton } from '../components/ui/UI'
export default function HotPage() {
  const query = useQuery({
    queryKey: ['hot'],
    queryFn: ({ signal }) =>
      request<{
        items: Post[]
      }>('/hot', { signal }),
    retry: false,
  })
  return (
    <>
      <div className={cx('gp-page-heading')}>
        <div>
          <p className={cx('gp-eyebrow')}>社区此刻</p>
          <h1 tabIndex={-1}>热榜</h1>
          <p>当前全站热度高的帖子</p>
        </div>
        <button
          disabled={query.isFetching}
          onClick={() =>
            void query.refetch().then((result) => {
              if (result.isSuccess) window.scrollTo(0, 0)
            })
          }
        >
          {query.isFetching ? '更新中…' : '刷新'}
        </button>
      </div>
      {query.isPending && <Skeleton />}
      {query.isError && (
        <Failure error={query.error} retry={() => void query.refetch()} />
      )}
      {query.data?.items.length === 0 && (
        <div className={cx('gp-card gp-empty')}>
          暂时没有上榜的内容，稍后再来看看。
        </div>
      )}
      {query.data?.items.map((post, index) => (
        <PostCard key={post.id} post={post} rank={index + 1} />
      ))}
    </>
  )
}
