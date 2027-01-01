import { useInfiniteQuery, type InfiniteData } from '@tanstack/react-query'
import { request } from '../api/http'
import type { Page, Post } from '../api/types'
import { queryClient } from '../app/queryClient'
import { session } from '../auth/session'
export function usePages<T>(
  key: readonly unknown[],
  path: string,
  auth: boolean | 'optional' = false,
) {
  return useInfiniteQuery({
    queryKey: key,
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      request<Page<T>>(
        `${path}${pageParam ? `${path.includes('?') ? '&' : '?'}cursor=${encodeURIComponent(pageParam)}` : ''}`,
        { signal, auth },
      ),
    getNextPageParam: (page) => page.next_cursor ?? undefined,
    ...(path === '/feed' ? { retry: false } : {}),
  })
}
export async function resetPages(key: readonly unknown[]) {
  await queryClient.cancelQueries({ queryKey: key, exact: true })
  queryClient.setQueryData<InfiniteData<Page<unknown>>>(key, (old) =>
    old ? { pages: old.pages.slice(0, 1), pageParams: [undefined] } : old,
  )
  await queryClient.invalidateQueries({ queryKey: key, exact: true })
}
export function patchPost(id: string, patch: Partial<Post>) {
  const epoch = session.get().epoch
  queryClient.setQueriesData<Post>({ queryKey: ['post', id] }, (old) =>
    old ? { ...old, ...patch } : old,
  )
  queryClient.setQueriesData<{ items: Post[] }>({ queryKey: ['hot'] }, (old) =>
    old
      ? {
          ...old,
          items: old.items.map((post) =>
            post.id === id ? { ...post, ...patch } : post,
          ),
        }
      : old,
  )
  for (const query of queryClient.getQueryCache().getAll()) {
    const key = query.queryKey
    if (
      key[0] !== 'user-posts' &&
      !(
        key[0] === 'session' &&
        (key[2] === 'feed' ||
          key[2] === 'likes' ||
          key[2] === 'collects' ||
          (key[1] === epoch &&
            (key[2] === 'discover' ||
              (key[2] === 'search' && key[3] === 'posts'))))
      )
    )
      continue
    const old = queryClient.getQueryData<InfiniteData<Page<Post>>>(key)
    if (!old) continue
    const data = {
      ...old,
      pages: old.pages.map((page) => ({
        ...page,
        items: page.items.map((post) =>
          post.id === id ? { ...post, ...patch } : post,
        ),
      })),
    }
    if (query.state.isInvalidated) {
      // 保留失效标记及请求取消时的恢复状态。
      query.setState({ data })
    } else queryClient.setQueryData(key, data)
  }
}

export function removePost(id: string) {
  const epoch = session.get().epoch
  queryClient.removeQueries({ queryKey: ['post', id], exact: true })
  queryClient.setQueriesData<{ items: Post[] }>({ queryKey: ['hot'] }, (old) =>
    old ? { ...old, items: old.items.filter((post) => post.id !== id) } : old,
  )
  for (const query of queryClient.getQueryCache().getAll()) {
    const key = query.queryKey
    if (
      key[0] !== 'user-posts' &&
      !(
        key[0] === 'session' &&
        (key[2] === 'feed' ||
          key[2] === 'likes' ||
          key[2] === 'collects' ||
          (key[1] === epoch &&
            (key[2] === 'discover' ||
              (key[2] === 'search' && key[3] === 'posts'))))
      )
    )
      continue
    const old = queryClient.getQueryData<InfiniteData<Page<Post>>>(key)
    if (!old) continue
    const data = {
      ...old,
      pages: old.pages.map((page) => ({
        ...page,
        items: page.items.filter((post) => post.id !== id),
      })),
    }
    if (query.state.isInvalidated) {
      query.setState({ data })
    } else queryClient.setQueryData(key, data)
  }
}
