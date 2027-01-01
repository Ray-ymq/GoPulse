import { queryClient } from '../app/queryClient'
import { session } from '../auth/session'

const publicQueries = new Set(['user', 'user-posts', 'post', 'hot'])
const sessionQueries = new Set([
  'comments',
  'comment-replies',
  'relations',
  'user-relation',
  'follow',
  'feed',
  'likes',
  'collects',
  'interaction',
  'notifications',
  'unread-count',
  'search',
  'discover',
])

export async function invalidateRelationQueries(epoch: number) {
  const filters = {
    predicate: ({ queryKey }: { queryKey: readonly unknown[] }) =>
      publicQueries.has(queryKey[0] as string) ||
      (queryKey[0] === 'session' &&
        queryKey[1] === epoch &&
        sessionQueries.has(queryKey[2] as string)),
  }
  await queryClient.cancelQueries(filters)
  if (session.get().epoch !== epoch) return
  await queryClient.invalidateQueries(filters)
}
