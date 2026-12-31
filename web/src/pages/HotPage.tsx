import { Link } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { request } from '../api/http'
import type { Post } from '../api/types'
import { PostActions } from '../components/PostActions'
import { PostImages } from '../components/PostImages'
import { Avatar, Failure, Skeleton } from '../components/ui/UI'
import { Icon } from '../components/Icon'
import { exactTime, scrollMainToTop, time } from '../lib/utils'

export default function HotPage() {
  const query = useQuery({
    queryKey: ['hot'],
    queryFn: ({ signal }) =>
      request<{ items: Post[] }>('/hot', { signal, auth: 'optional' }),
    retry: false,
  })
  const items = query.data?.items ?? []
  const updated = query.dataUpdatedAt
    ? new Date(query.dataUpdatedAt).toLocaleTimeString('zh-CN', {
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hour12: false,
      })
    : ''
  return (
    <div className="page-wrap page-wrap--medium">
      <header className="page-head">
        <div>
          <p className="kicker">TRENDING · ALL</p>
          <h1 tabIndex={-1}>热榜</h1>
          <p className="page-desc">全站此刻最受关注的文字。</p>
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
              void query.refetch().then((result) => {
                if (result.isSuccess) scrollMainToTop()
              })
            }
          >
            <Icon name="refresh" />
            刷新
          </button>
        </div>
      </header>
      {query.isPending && <Skeleton />}
      {query.isError && (
        <Failure error={query.error} retry={() => void query.refetch()} />
      )}
      {!query.isPending && !query.isError && items.length === 0 && (
        <div className="empty-state">
          <p>暂时没有上榜的内容，稍后再来看看。</p>
        </div>
      )}
      {items.length > 0 && (
        <div className="hot-board">
          {items.map((post, index) => (
            <article className="hot-row" key={post.id}>
              <div className="hot-rank" aria-label={`第 ${index + 1} 名`}>
                {String(index + 1).padStart(2, '0')}
              </div>
              <div className="hot-body">
                <Link className="hot-title" to={`/posts/${post.id}`}>
                  {post.content || '图片帖子'}
                </Link>
                <PostImages images={post.images} className="hot-images" />
                <div className="hot-meta">
                  <Link
                    className="hot-author-link"
                    to={`/users/${post.author.id}`}
                  >
                    <Avatar user={post.author} size="sm" />
                    <span className="hot-author">{post.author.nickname}</span>
                  </Link>
                  <span className="hot-handle">@{post.author.username}</span>
                  <span className="hot-dot" aria-hidden="true">
                    ·
                  </span>
                  <time
                    className="hot-time"
                    dateTime={post.created_at}
                    title={exactTime(post.created_at)}
                  >
                    {time(post.created_at)}
                  </time>
                </div>
                <PostActions post={post} className="hot-actions" />
              </div>
            </article>
          ))}
        </div>
      )}
      {items.length > 0 && (
        <div className="hot-footnote">
          <span>全站榜单，不含个性化推荐。</span>
          <span>数据由后台定期生成；刷新只更新当前页面。</span>
        </div>
      )}
    </div>
  )
}
