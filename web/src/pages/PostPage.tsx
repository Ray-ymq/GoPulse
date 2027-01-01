import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { queryClient } from '../app/queryClient'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { ApiError, request, StaleSessionError, unknownResult } from '../api/http'
import type { Post } from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { patchPost, removePost } from '../features/posts'
import { EditPost } from '../features/EditPost'
import { PostActions } from '../components/PostActions'
import { FollowButton } from '../components/FollowButton'
import { PostImages } from '../components/PostImages'
import { CommentsSection } from '../components/Comments'
import { Avatar, Dialog, Failure, Skeleton } from '../components/ui/UI'
import { Icon } from '../components/Icon'
import { exactTime, time } from '../lib/utils'
import { useFeedback } from '../app/Feedback'

export default function PostPage() {
  const { postId = '' } = useParams()
  if (!/^[1-9][0-9]*$/.test(postId)) return <Missing />
  return <PostDetail key={postId} id={postId} />
}

function Missing() {
  return (
    <div className="page-wrap page-wrap--narrow post-detail-empty">
      <div className="empty-state">
        <h1 tabIndex={-1}>帖子不存在或已被删除</h1>
        <Link className="btn btn--primary" to="/hot">
          返回热榜
        </Link>
      </div>
    </div>
  )
}

function PostDetail({ id }: { id: string }) {
  const navigate = useNavigate(),
    auth = useAuth(),
    feedback = useFeedback(),
    [copy, setCopy] = useState(false),
    [editing, setEditing] = useState(false),
    [confirmDelete, setConfirmDelete] = useState(false),
    [deleting, setDeleting] = useState(false),
    [deleteError, setDeleteError] = useState<unknown>(),
    [deleteUnknown, setDeleteUnknown] = useState(false)
  const query = useQuery({
    queryKey: ['post', id],
    queryFn: ({ signal }) =>
      request<Post>(`/posts/${id}`, { signal, auth: 'optional' }),
  })
  if (!editing && query.error instanceof ApiError && query.error.status === 404)
    return <Missing />
  function closeDelete() {
    if (deleting) return
    setConfirmDelete(false)
    setDeleteError(undefined)
    setDeleteUnknown(false)
  }
  function finishDelete(epoch: number) {
    const authorId = query.data?.author.id
    removePost(id)
    void queryClient.invalidateQueries({
      queryKey: sessionKey(epoch, 'discover'),
    })
    void queryClient.invalidateQueries({
      queryKey: sessionKey(epoch, 'search'),
    })
    if (authorId) {
      void queryClient.invalidateQueries({
        queryKey: ['user', authorId],
        exact: true,
      })
      void queryClient.invalidateQueries({
        queryKey: ['user-posts', authorId],
        exact: true,
      })
    }
    setConfirmDelete(false)
    feedback('帖子已删除')
    navigate(authorId ? `/users/${authorId}` : '/hot', { replace: true })
  }
  async function deletePost() {
    if (deleting) return
    const captured = session.get()
    setDeleting(true)
    setDeleteError(undefined)
    setDeleteUnknown(false)
    try {
      await request(`/posts/${id}`, { method: 'DELETE', auth: true })
      if (!session.owns(captured)) return
      finishDelete(captured.epoch)
    } catch (failure) {
      if (
        !session.owns(captured) ||
        failure instanceof StaleSessionError
      )
        return
      if (failure instanceof ApiError && failure.status === 404) {
        finishDelete(captured.epoch)
        return
      }
      if (unknownResult(failure)) {
        try {
          await request<Post>(`/posts/${id}`, { auth: 'optional' })
          if (!session.owns(captured)) return
          setDeleteError(failure)
          setDeleteUnknown(true)
        } catch (checkFailure) {
          if (!session.owns(captured)) return
          if (
            checkFailure instanceof ApiError &&
            checkFailure.status === 404
          ) {
            finishDelete(captured.epoch)
            return
          }
          setDeleteError(failure)
          setDeleteUnknown(true)
        }
      } else setDeleteError(failure)
    } finally {
      if (session.owns(captured)) setDeleting(false)
    }
  }
  async function copyLink() {
    try {
      await navigator.clipboard.writeText(window.location.href)
      feedback('链接已复制')
    } catch {
      setCopy(true)
    }
  }
  return (
    <div className="page-wrap page-wrap--narrow">
      <div className="detail-top">
        <button type="button" className="text-btn" onClick={() => navigate(-1)}>
          <Icon name="arrow-left" />
          返回
        </button>
        <button
          type="button"
          className="text-btn"
          onClick={() => void copyLink()}
        >
          <Icon name="link" />
          复制链接
        </button>
      </div>
      {copy && (
        <label className="copy-link-field">
          请手动复制链接
          <input
            readOnly
            value={window.location.href}
            onFocus={(event) => event.target.select()}
          />
        </label>
      )}
      {query.isPending && <Skeleton />}
      {query.isError && (
        <Failure error={query.error} retry={() => void query.refetch()} />
      )}
      {query.data && (
        <>
          <h1 className="sr-only" tabIndex={-1}>
            帖子详情
          </h1>
          <article className="detail-card">
            <header className="detail-author-row">
              <Link
                className="detail-author-link"
                to={`/users/${query.data.author.id}`}
              >
                <Avatar user={query.data.author} size="md" />
                <div className="detail-byline">
                  <div className="detail-author-name">
                    {query.data.author.nickname}
                  </div>
                  <div className="detail-author-meta">
                    @{query.data.author.username}
                    <span aria-hidden="true"> · </span>
                    <time
                      dateTime={query.data.created_at}
                      title={exactTime(query.data.created_at)}
                    >
                      {time(query.data.created_at)}
                    </time>
                    {query.data.edited_at && (
                      <>
                        <span aria-hidden="true"> · </span>
                        <span title={exactTime(query.data.edited_at)}>
                          已编辑
                        </span>
                      </>
                    )}
                  </div>
                </div>
              </Link>
              {auth.user?.id === query.data.author.id ? (
                <div className="detail-owner-actions">
                  <button
                    type="button"
                    className="btn btn--quiet btn--small"
                    onClick={() => setEditing(true)}
                  >
                    编辑
                  </button>
                  <button
                    type="button"
                    className="btn btn--quiet btn--small"
                    onClick={() => setConfirmDelete(true)}
                  >
                    删除
                  </button>
                </div>
              ) : auth.user ? (
                <FollowButton userId={query.data.author.id} />
              ) : null}
            </header>
            {query.data.content && (
              <p className="detail-content">{query.data.content}</p>
            )}
            <PostImages
              images={query.data.images}
              className="detail-images"
            />
            <PostActions
              post={query.data}
              className="detail-actions"
              detail
            >
              <button
                type="button"
                className="copy-btn"
                onClick={() => void copyLink()}
              >
                <Icon name="link" />
                复制链接
              </button>
            </PostActions>
          </article>
          <CommentsWrapper
            id={id}
            count={query.data.comment_count}
            refreshPost={async () => {
              await query.refetch()
            }}
          />
          {editing && (
            <EditPost
              post={query.data}
              onClose={() => setEditing(false)}
              onReload={async () => {
                const result = await query.refetch({ throwOnError: true })
                if (result.data) patchPost(id, result.data)
              }}
            />
          )}
          {confirmDelete && (
            <Dialog
              title="删除这条帖子？"
              subtitle="删除后帖子及其图片将不可访问，且无法恢复。"
              close={closeDelete}
              kind="confirm"
            >
              <p className="confirm-copy">
                评论、点赞和收藏记录会保留在系统内部，但帖子不会再出现在任何列表或通知跳转中。
              </p>
              {!!deleteError && <Failure error={deleteError} />}
              {deleteUnknown ? (
                <div role="alert" className="warning-box">
                  <p>删除结果可能未生效，请重新读取帖子确认当前状态。</p>
                  <div className="modal-actions">
                    <button
                      type="button"
                      className="btn btn--primary"
                      onClick={() => {
                        closeDelete()
                        void query.refetch()
                      }}
                    >
                      重新读取帖子
                    </button>
                  </div>
                </div>
              ) : (
                <div className="modal-actions">
                  <button
                    type="button"
                    className="btn btn--quiet"
                    onClick={closeDelete}
                    disabled={deleting}
                  >
                    取消
                  </button>
                  <button
                    type="button"
                    className="btn btn--danger"
                    onClick={() => void deletePost()}
                    disabled={deleting}
                  >
                    {deleting ? '正在删除…' : '确认删除'}
                  </button>
                </div>
              )}
            </Dialog>
          )}
        </>
      )}
    </div>
  )
}

function CommentsWrapper(props: {
  id: string
  count: number
  refreshPost: () => Promise<void>
}) {
  const auth = useAuth()
  return (
    <CommentsSection
      key={`${auth.snapshot.epoch}:${auth.user?.id}`}
      {...props}
    />
  )
}
