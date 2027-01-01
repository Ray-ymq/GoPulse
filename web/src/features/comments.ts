import type { InfiniteData } from '@tanstack/react-query'
import { request } from '../api/http'
import type { Comment, Page } from '../api/types'
import { queryClient } from '../app/queryClient'
import { session, sessionKey } from '../auth/session'

export const commentsKey = (postId: string) =>
  sessionKey(session.get().epoch, 'comments', postId)
export const repliesKey = (postId: string, rootId: string) =>
  sessionKey(session.get().epoch, 'comment-replies', postId, rootId)

export function compareCommentIDs(a: string, b: string) {
  return a.length === b.length ? a.localeCompare(b) : a.length - b.length
}

export function sortComments(items: Comment[]) {
  return [...items].sort((a, b) => compareCommentIDs(a.id, b.id))
}

export function mergeComments(...lists: Comment[][]) {
  const map = new Map<string, Comment>()
  for (const list of lists) {
    for (const item of list) map.set(item.id, item)
  }
  return sortComments([...map.values()])
}

function setDataPreservingInvalidation(
  key: readonly unknown[],
  updater: (old: InfiniteData<Page<Comment>>) => InfiniteData<Page<Comment>>,
) {
  const query = queryClient.getQueryCache().find({ queryKey: key, exact: true })
  if (!query) return
  const old = queryClient.getQueryData<InfiniteData<Page<Comment>>>(key)
  if (!old) return
  const next = updater(old)
  if (query.state.isInvalidated) query.setState({ data: next })
  else queryClient.setQueryData(key, next)
}

export function patchCommentInCaches(
  postId: string,
  commentId: string,
  patch: Partial<Comment>,
) {
  setDataPreservingInvalidation(commentsKey(postId), (old) => ({
    ...old,
    pages: old.pages.map((page) => ({
      ...page,
      items: page.items.map((comment) => {
        let changed = false
        let next = comment
        if (comment.id === commentId) {
          next = { ...comment, ...patch }
          changed = true
        }
        const previews = comment.preview_replies ?? []
        if (previews.some((item) => item.id === commentId)) {
          next = {
            ...next,
            preview_replies: previews.map((item) =>
              item.id === commentId ? { ...item, ...patch } : item,
            ),
          }
          changed = true
        }
        return changed ? next : comment
      }),
    })),
  }))
  for (const query of queryClient.getQueryCache().getAll()) {
    const key = query.queryKey
    if (
      key[0] !== 'session' ||
      key[1] !== session.get().epoch ||
      key[2] !== 'comment-replies' ||
      key[3] !== postId
    )
      continue
    setDataPreservingInvalidation(key, (old) => ({
      ...old,
      pages: old.pages.map((page) => ({
        ...page,
        items: page.items.map((item) =>
          item.id === commentId ? { ...item, ...patch } : item,
        ),
      })),
    }))
  }
}

export function patchRootAfterReply(
  postId: string,
  rootId: string,
  replyCount: number,
  reply: Comment,
) {
  setDataPreservingInvalidation(commentsKey(postId), (old) => ({
    ...old,
    pages: old.pages.map((page) => ({
      ...page,
      items: page.items.map((root) => {
        if (root.id !== rootId) return root
        const previews = root.preview_replies ?? []
        const merged = mergeComments(previews, [reply]).slice(0, 2)
        return {
          ...root,
          reply_count: replyCount,
          preview_replies: merged,
        }
      }),
    })),
  }))
}

export function isCompleteReplyCache(
  data: InfiniteData<Page<Comment>> | undefined,
) {
  if (!data || data.pages.length === 0 || data.pageParams.length !== data.pages.length)
    return false
  if (data.pageParams[0] !== undefined) return false
  for (let index = 0; index < data.pages.length; index++) {
    const page = data.pages[index]
    if (index < data.pages.length - 1) {
      if (page.next_cursor === null) return false
      if (data.pageParams[index + 1] !== page.next_cursor) return false
    } else if (page.next_cursor !== null) {
      return false
    }
  }
  return true
}

export async function applyPublishedReply(
  postId: string,
  rootId: string,
  reply: Comment,
  capturedEpoch: number,
) {
  if (session.get().epoch !== capturedEpoch) return
  const key = repliesKey(postId, rootId)
  await queryClient.cancelQueries({ queryKey: key, exact: true })
  if (session.get().epoch !== capturedEpoch) return
  const data = queryClient.getQueryData<InfiniteData<Page<Comment>>>(key)
  const query = queryClient.getQueryCache().find({ queryKey: key, exact: true })
  // 缓存不存在时不创建只含新回复的伪完整列表，首次展开仍从第一页读取；
  // 若查询已存在（例如正在进行的首屏请求被取消），标记失效让活跃查询重新读取。
  if (!data) {
    if (query) await queryClient.invalidateQueries({ queryKey: key, exact: true })
    return
  }
  if (query?.state.isInvalidated || !isCompleteReplyCache(data)) {
    await queryClient.invalidateQueries({ queryKey: key, exact: true })
    return
  }
  const lastIndex = data.pages.length - 1
  const next: InfiniteData<Page<Comment>> = {
    ...data,
    pages: data.pages.map((page, index) =>
      index === lastIndex
        ? { ...page, items: mergeComments(page.items, [reply]) }
        : page,
    ),
  }
  if (session.get().epoch !== capturedEpoch) return
  const current = queryClient.getQueryCache().find({ queryKey: key, exact: true })
  if (current?.state.isInvalidated) {
    current.setState({ data: next })
    await queryClient.invalidateQueries({ queryKey: key, exact: true })
  } else {
    queryClient.setQueryData(key, next)
  }
}

export async function fetchAllReplies(postId: string, rootId: string) {
  const pages: Page<Comment>[] = []
  const pageParams: (string | undefined)[] = []
  let cursor: string | undefined
  do {
    const query = cursor ? `?cursor=${encodeURIComponent(cursor)}` : ''
    const page = await request<Page<Comment>>(
      `/posts/${postId}/comments/${rootId}/replies${query}`,
      { auth: 'optional' },
    )
    pages.push(page)
    pageParams.push(cursor)
    cursor = page.next_cursor ?? undefined
  } while (cursor)
  return { pages, pageParams }
}

export function setReplyCacheComplete(
  postId: string,
  rootId: string,
  pages: Page<Comment>[],
  pageParams: (string | undefined)[],
) {
  const key = repliesKey(postId, rootId)
  queryClient.setQueryData<InfiniteData<Page<Comment>>>(key, {
    pages,
    pageParams,
  })
  const query = queryClient.getQueryCache().find({ queryKey: key, exact: true })
  if (query) query.setState({ isInvalidated: false })
}

export function findReplyInPages(
  pages: Page<Comment>[],
  userId: string,
  parentId: string,
  content: string,
) {
  for (const page of pages) {
    for (const item of page.items) {
      if (
        item.author.id === userId &&
        item.parent_id === parentId &&
        item.content === content
      )
        return item
    }
  }
  return undefined
}
