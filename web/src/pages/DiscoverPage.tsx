import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Link, useLocation, useSearchParams } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { request } from '../api/http'
import type { HotSearchTerm, Post, SearchUser } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { PostCard } from '../components/PostCard'
import { Avatar, Failure, Skeleton } from '../components/ui/UI'
import { Icon } from '../components/Icon'
import { resetPages, usePages } from '../features/posts'
import { scrollMainToTop, unique } from '../lib/utils'

type SearchType = 'posts' | 'users'

export default function DiscoverPage() {
  const auth = useAuth()
  const location = useLocation()
  const [params, setParams] = useSearchParams()
  const searchOperation = useRef(0)
  const epoch = auth.snapshot.epoch
  const rawQ = params.get('q') ?? ''
  const q = rawQ.trim()
  const type: SearchType = params.get('type') === 'users' ? 'users' : 'posts'
  const [input, setInput] = useState(rawQ)
  const [hint, setHint] = useState('')

  useEffect(() => {
    setInput(rawQ)
  }, [rawQ])

  useEffect(() => () => {
    searchOperation.current++
  }, [location.key])

  async function runSearch(rawKeyword: string, targetType: SearchType) {
    const operation = ++searchOperation.current
    const keyword = rawKeyword.split(/\p{White_Space}+/u).filter(Boolean).join(' ')
    if (!keyword) {
      setHint('请输入搜索关键词')
      return
    }
    if (Array.from(keyword).length > 50) {
      setHint('搜索关键词不能超过 50 个字符')
      return
    }
    setHint('')
    const captured = session.get()
    const targetKey = sessionKey(
      captured.epoch,
      'search',
      targetType,
      keyword,
    )
    const baseParams = new URLSearchParams(params)
    await resetPages(targetKey)
    if (operation !== searchOperation.current || !session.owns(captured)) return
    baseParams.set('q', keyword)
    if (targetType === 'posts') baseParams.delete('type')
    else baseParams.set('type', targetType)
    setParams(baseParams)
  }

  async function switchType(nextType: SearchType) {
    const operation = ++searchOperation.current
    if (nextType === type || !q) return
    const captured = session.get()
    const targetKey = sessionKey(captured.epoch, 'search', nextType, q)
    const baseParams = new URLSearchParams(params)
    await resetPages(targetKey)
    if (operation !== searchOperation.current || !session.owns(captured)) return
    if (nextType === 'posts') baseParams.delete('type')
    else baseParams.set('type', nextType)
    setParams(baseParams)
  }

  function submit(event: FormEvent) {
    event.preventDefault()
    void runSearch(input, type)
  }

  function clearSearch() {
    searchOperation.current++
    setHint('')
    const next = new URLSearchParams(params)
    next.delete('q')
    next.delete('type')
    setParams(next)
  }

  return (
    <div className="page-wrap page-wrap--medium discover-page">
      <header className="page-head discover-head">
        <div>
          <p className="kicker">DISCOVER · SEARCH</p>
          <h1 tabIndex={-1}>发现</h1>
          <p className="page-desc">
            搜索用户与帖子，或浏览按近期互动与新鲜度推荐的帖子。
          </p>
        </div>
        <div className="page-head-actions">
          <Link className="btn btn--quiet" to="/hot">
            热榜 <Icon name="arrow-right" />
          </Link>
        </div>
      </header>
      <form className="discover-search" role="search" onSubmit={submit}>
        <label className="sr-only" htmlFor="discover-q">
          搜索帖子或用户
        </label>
        <div className="discover-search-row">
          <span className="discover-search-icon" aria-hidden="true">
            <Icon name="search" />
          </span>
          <input
            id="discover-q"
            className="discover-search-input"
            type="search"
            value={input}
            onChange={(event) => setInput(event.target.value)}
            placeholder="搜索帖子正文、用户名或昵称"
            aria-describedby={hint ? 'discover-search-hint' : undefined}
          />
          {q && (
            <button
              type="button"
              className="btn btn--quiet btn--small"
              onClick={clearSearch}
            >
              清除
            </button>
          )}
          <button type="submit" className="btn btn--primary">
            搜索
          </button>
        </div>
      </form>
      {hint && (
        <p className="discover-hint" id="discover-search-hint" role="alert">
          {hint}
        </p>
      )}
      {q ? (
        <>
          <div className="discover-tabs" role="tablist" aria-label="搜索类型">
            <button
              type="button"
              role="tab"
              aria-selected={type === 'posts'}
              className={`discover-tab${type === 'posts' ? ' is-active' : ''}`}
              onClick={() => void switchType('posts')}
            >
              帖子
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={type === 'users'}
              className={`discover-tab${type === 'users' ? ' is-active' : ''}`}
              onClick={() => void switchType('users')}
            >
              用户
            </button>
          </div>
          {type === 'posts' ? (
            <PostSearchResults epoch={epoch} q={q} />
          ) : (
            <UserSearchResults epoch={epoch} q={q} />
          )}
        </>
      ) : (
        <DiscoverHome
          epoch={epoch}
          onHot={(keyword) => void runSearch(keyword, 'posts')}
        />
      )}
    </div>
  )
}

function PostSearchResults({ epoch, q }: { epoch: number; q: string }) {
  const key = sessionKey(epoch, 'search', 'posts', q)
  const query = usePages<Post>(
    key,
    `/search/posts?q=${encodeURIComponent(q)}`,
    'optional',
  )
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? [])
  return (
    <section className="discover-section" aria-label="帖子搜索结果">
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
          <p>没有找到相关帖子</p>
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
    </section>
  )
}

function UserSearchResults({ epoch, q }: { epoch: number; q: string }) {
  const key = sessionKey(epoch, 'search', 'users', q)
  const query = usePages<SearchUser>(
    key,
    `/search/users?q=${encodeURIComponent(q)}`,
    'optional',
  )
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? [])
  return (
    <section className="discover-section" aria-label="用户搜索结果">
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
          <p>没有找到相关用户</p>
        </div>
      )}
      {items.length > 0 && (
        <div className="search-user-list">
          {items.map((user) => (
            <Link
              className="search-user-row"
              key={user.id}
              to={`/users/${user.id}`}
            >
              <Avatar user={user} />
              <span className="search-user-copy">
                <span className="search-user-name">{user.nickname}</span>
                <span className="search-user-handle">@{user.username}</span>
                {user.bio && <span className="search-user-bio">{user.bio}</span>}
              </span>
              <Icon name="chevron-right" />
            </Link>
          ))}
        </div>
      )}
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
    </section>
  )
}

function DiscoverHome({
  epoch,
  onHot,
}: {
  epoch: number
  onHot: (keyword: string) => void
}) {
  return (
    <>
      <HotTerms onHot={onHot} />
      <DiscoverFeed epoch={epoch} />
    </>
  )
}

function HotTerms({ onHot }: { onHot: (keyword: string) => void }) {
  const query = useQuery({
    queryKey: ['hot-search'],
    queryFn: ({ signal }) =>
      request<{ items: HotSearchTerm[] }>('/search/hot', { signal }),
    staleTime: 60_000,
    refetchInterval: 60_000,
    refetchOnMount: true,
    refetchOnWindowFocus: true,
    retry: false,
  })
  const items = query.data?.items ?? []
  return (
    <section className="discover-section" aria-labelledby="hot-search-title">
      <div className="discover-section-head">
        <div>
          <p className="kicker">TRENDING SEARCHES</p>
          <h2 id="hot-search-title">热搜词</h2>
        </div>
      </div>
      {query.isPending && <Skeleton />}
      {query.isError && (
        <p className="discover-note">热搜暂时不可用</p>
      )}
      {!query.isPending && !query.isError && items.length === 0 && (
        <p className="discover-note">暂时没有热搜词。</p>
      )}
      {items.length > 0 && (
        <ol className="hot-search-list">
          {items.slice(0, 10).map((term, index) => (
            <li key={term.keyword}>
              <button
                type="button"
                className="hot-search-chip"
                onClick={() => onHot(term.keyword)}
              >
                <span className="hot-search-rank">
                  {String(index + 1).padStart(2, '0')}
                </span>
                <span className="hot-search-keyword">{term.keyword}</span>
                <span className="hot-search-count">{term.search_count} 次</span>
              </button>
            </li>
          ))}
        </ol>
      )}
    </section>
  )
}

function DiscoverFeed({ epoch }: { epoch: number }) {
  const key = sessionKey(epoch, 'discover')
  const query = usePages<Post>(key, '/discover', 'optional')
  const items = unique(query.data?.pages.flatMap((page) => page.items) ?? [])
  return (
    <section className="discover-section" aria-labelledby="discover-feed-title">
      <div className="discover-section-head">
        <div>
          <p className="kicker">FOR YOU</p>
          <h2 id="discover-feed-title">推荐</h2>
          <p className="discover-section-desc">
            按近期互动与新鲜度推荐；登录后会排除已关注作者与已互动内容
          </p>
        </div>
        <button
          type="button"
          className="btn btn--quiet btn--small"
          disabled={query.isFetching}
          onClick={() =>
            void resetPages(key).then(() => scrollMainToTop())
          }
        >
          <Icon name="refresh" />
          刷新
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
        <div className="empty-state">
          <p>暂时没有推荐内容，去热榜或搜索看看</p>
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
    </section>
  )
}
