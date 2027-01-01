import { useState, type FormEvent } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { request, StaleSessionError } from '../api/http'
import type {
  FriendGroup,
  FriendGroupList,
  FriendItem,
  FriendRequestItem,
  RelationEntry,
} from '../api/types'
import { useAuth } from '../auth/AuthProvider'
import { session, sessionKey } from '../auth/session'
import { useFeedback } from '../app/Feedback'
import { Avatar, Dialog, Failure, Skeleton } from '../components/ui/UI'
import { Icon } from '../components/Icon'
import { usePages } from '../features/posts'
import { invalidateRelationQueries } from '../features/relations'
import { codepoints, time } from '../lib/utils'

function uniqueBy<T>(items: T[], key: (item: T) => string): T[] {
  return Array.from(new Map(items.map((item) => [key(item), item])).values())
}

const TABS = [
  { id: 'friends', label: '好友' },
  { id: 'requests', label: '好友申请' },
  { id: 'blocks', label: '拉黑' },
  { id: 'mutes', label: '屏蔽' },
] as const
type TabId = (typeof TABS)[number]['id']

function useRelationAction() {
  const { snapshot } = useAuth()
  const feedback = useFeedback()
  const [busy, setBusy] = useState(''),
    [error, setError] = useState<unknown>()
  async function run(
    key: string,
    action: () => Promise<unknown>,
    message: string,
    after?: () => void,
  ) {
    if (busy) return
    const captured = session.get()
    setBusy(key)
    setError(undefined)
    try {
      await action()
      if (!session.owns(captured)) return
      feedback(message)
      await invalidateRelationQueries(captured.epoch)
      if (session.owns(captured)) after?.()
    } catch (failure) {
      if (!session.owns(captured) || failure instanceof StaleSessionError)
        return
      setError(failure)
    } finally {
      if (session.owns(captured)) setBusy('')
    }
  }
  return { epoch: snapshot.epoch, busy, error, setError, run }
}

export default function RelationsPage() {
  const { snapshot } = useAuth()
  const [params, setParams] = useSearchParams()
  const requested = params.get('tab')
  const tab: TabId = TABS.some((item) => item.id === requested)
    ? (requested as TabId)
    : 'friends'
  return (
    <div key={snapshot.epoch} className="page-wrap page-wrap--narrow relation-page">
      <header className="page-head">
        <div>
          <p className="kicker">RELATIONS · NO. 05</p>
          <h1 tabIndex={-1}>好友与关系</h1>
          <p className="page-desc">
            互关好友、分组、好友申请，以及你拉黑或屏蔽的人。
          </p>
        </div>
      </header>
      <div className="relation-tabs" role="tablist" aria-label="关系管理">
        {TABS.map((item) => (
          <button
            key={item.id}
            type="button"
            role="tab"
            aria-selected={tab === item.id}
            className={`relation-tab${tab === item.id ? ' is-active' : ''}`}
            onClick={() => setParams({ tab: item.id }, { replace: true })}
          >
            {item.label}
          </button>
        ))}
      </div>
      {tab === 'friends' && <FriendsTab />}
      {tab === 'requests' && <RequestsTab />}
      {tab === 'blocks' && <RelationListTab kind="blocks" />}
      {tab === 'mutes' && <RelationListTab kind="mutes" />}
    </div>
  )
}

function FriendsTab() {
  const { epoch, busy, error, setError, run } = useRelationAction()
  const groups = useQuery({
    queryKey: sessionKey(epoch, 'relations', 'groups'),
    queryFn: ({ signal }) =>
      request<FriendGroupList>('/users/me/friend-groups', {
        auth: true,
        signal,
      }),
  })
  const [filter, setFilter] = useState('all')
  const [createName, setCreateName] = useState('')
  const [deleting, setDeleting] = useState<FriendGroup | null>(null)
  const path =
    filter === 'all'
      ? '/users/me/friends'
      : filter === 'ungrouped'
        ? '/users/me/friends?ungrouped=true'
        : `/users/me/friends?group_id=${filter}`
  const friends = usePages<FriendItem>(
    sessionKey(epoch, 'relations', 'friends', filter),
    path,
    true,
  )
  const items = uniqueBy(
    friends.data?.pages.flatMap((page) => page.items) ?? [],
    (item) => item.user.id,
  )
  const groupItems = groups.data?.items ?? []
  const selectedGroup = groupItems.find((group) => group.id === filter)

  function validateName(raw: string) {
    const name = raw.trim()
    if (!name) return '分组名称不能为空。'
    if (codepoints(name) > 16) return '分组名称最多 16 个字符。'
    return ''
  }

  async function createGroup(event: FormEvent) {
    event.preventDefault()
    const invalid = validateName(createName)
    if (invalid) {
      setError(new Error(invalid))
      return
    }
    await run(
      'create-group',
      () =>
        request('/users/me/friend-groups', {
          method: 'POST',
          body: { name: createName.trim() },
          auth: true,
        }),
      '分组已创建',
      () => setCreateName(''),
    )
  }

  async function renameGroup(name: string) {
    if (!selectedGroup) return
    const invalid = validateName(name)
    if (invalid) {
      setError(new Error(invalid))
      return
    }
    await run(
      `rename-${selectedGroup.id}`,
      () =>
        request(`/users/me/friend-groups/${selectedGroup.id}`, {
          method: 'PATCH',
          body: { name: name.trim() },
          auth: true,
        }),
      '分组已重命名',
    )
  }

  async function deleteGroup() {
    if (!deleting) return
    const target = deleting
    await run(
      `delete-${target.id}`,
      () =>
        request(`/users/me/friend-groups/${target.id}`, {
          method: 'DELETE',
          auth: true,
        }),
      '分组已删除，组内好友回到未分组',
      () => {
        setDeleting(null)
        setFilter((current) => (current === target.id ? 'all' : current))
      },
    )
  }

  async function assign(item: FriendItem, groupId: string) {
    const current = item.group?.id ?? ''
    if (groupId === current) return
    if (!groupId) {
      if (!item.group) return
      await run(
        `assign-${item.user.id}`,
        () =>
          request(
            `/users/me/friend-groups/${item.group!.id}/members/${item.user.id}`,
            { method: 'DELETE', auth: true },
          ),
        '已移出分组',
      )
      return
    }
    await run(
      `assign-${item.user.id}`,
      () =>
        request(`/users/me/friend-groups/${groupId}/members/${item.user.id}`, {
          method: 'PUT',
          auth: true,
        }),
      '分组已更新',
    )
  }

  return (
    <section className="relation-panel" aria-label="好友与分组">
      <div className="relation-card">
        <div className="relation-card-head">
          <h2>好友分组</h2>
          <span className="relation-hint">最多 20 个分组，每个好友最多属于一个分组</span>
        </div>
        {groups.isPending && <Skeleton />}
        {groups.isError && (
          <Failure error={groups.error} retry={() => void groups.refetch()} />
        )}
        {groups.data && (
          <>
            <div className="relation-group-chips" role="group" aria-label="筛选分组">
              <button
                type="button"
                className={`relation-chip${filter === 'all' ? ' is-active' : ''}`}
                onClick={() => setFilter('all')}
              >
                全部
              </button>
              <button
                type="button"
                className={`relation-chip${filter === 'ungrouped' ? ' is-active' : ''}`}
                onClick={() => setFilter('ungrouped')}
              >
                未分组 {groups.data.ungrouped_count}
              </button>
              {groupItems.map((group) => (
                <button
                  key={group.id}
                  type="button"
                  className={`relation-chip${filter === group.id ? ' is-active' : ''}`}
                  onClick={() => setFilter(group.id)}
                >
                  {group.name} {group.member_count}
                </button>
              ))}
            </div>
            {selectedGroup && (
              <RenameGroupToolbar
                key={`${selectedGroup.id}:${selectedGroup.name}`}
                group={selectedGroup}
                busy={!!busy}
                onRename={(name) => void renameGroup(name)}
                onDelete={() => setDeleting(selectedGroup)}
              />
            )}
            <form className="relation-inline-form" onSubmit={createGroup}>
              <label className="sr-only" htmlFor="new-group">
                新分组名称
              </label>
              <input
                id="new-group"
                className="input"
                placeholder="新分组名称（最多 16 个字符）"
                value={createName}
                maxLength={16}
                onChange={(event) => setCreateName(event.target.value)}
              />
              <button
                type="submit"
                className="btn btn--small btn--primary"
                disabled={!!busy || !createName.trim()}
              >
                <Icon name="plus" />
                新建分组
              </button>
            </form>
          </>
        )}
      </div>

      <div className="relation-card">
        <div className="relation-card-head">
          <h2>
            {filter === 'all'
              ? '全部好友'
              : filter === 'ungrouped'
                ? '未分组好友'
                : selectedGroup?.name ?? '分组好友'}
          </h2>
          <span className="relation-hint">互相关注后自动成为好友</span>
        </div>
        {!!error && <Failure error={error} />}
        {friends.isPending && <Skeleton />}
        {friends.isError && (
          <Failure
            error={friends.error}
            retry={() =>
              void (friends.isFetchNextPageError
                ? friends.fetchNextPage()
                : friends.refetch())
            }
          />
        )}
        {!friends.isPending && !friends.isError && !items.length && (
          <p className="relation-empty">
            这里还没有好友。互相关注，或接受好友申请后就会出现在这里。
          </p>
        )}
        <ul className="relation-list">
          {items.map((item) => (
            <li className="relation-row" key={item.user.id}>
              <Link className="relation-user" to={`/users/${item.user.id}`}>
                <Avatar user={item.user} />
                <span className="relation-user-copy">
                  <span className="relation-user-name">{item.user.nickname}</span>
                  <span className="relation-user-meta">@{item.user.username}</span>
                </span>
              </Link>
              <div className="relation-row-actions">
                <label className="sr-only" htmlFor={`group-${item.user.id}`}>
                  设置 {item.user.nickname} 的分组
                </label>
                <select
                  id={`group-${item.user.id}`}
                  className="input relation-select"
                  value={item.group?.id ?? ''}
                  disabled={!!busy || !groupItems.length}
                  onChange={(event) => void assign(item, event.target.value)}
                >
                  <option value="">未分组</option>
                  {groupItems.map((group) => (
                    <option key={group.id} value={group.id}>
                      {group.name}
                    </option>
                  ))}
                </select>
              </div>
            </li>
          ))}
        </ul>
        {friends.hasNextPage && (
          <button
            type="button"
            className="btn btn--quiet load-more"
            disabled={friends.isFetching}
            onClick={() => void friends.fetchNextPage()}
          >
            {friends.isFetchingNextPage ? '正在加载…' : '加载更多'}
          </button>
        )}
      </div>

      {deleting && (
        <Dialog
          title={`删除分组「${deleting.name}」？`}
          subtitle="组内好友不会被移除好友关系，只会回到未分组。"
          close={() => {
            if (!busy) setDeleting(null)
          }}
          kind="confirm"
        >
          {!!error && <Failure error={error} />}
          <div className="modal-actions">
            <button
              type="button"
              className="btn btn--quiet"
              disabled={!!busy}
              onClick={() => setDeleting(null)}
            >
              取消
            </button>
            <button
              type="button"
              className="btn btn--danger"
              disabled={!!busy}
              onClick={() => void deleteGroup()}
            >
              {busy ? '正在删除…' : '确认删除'}
            </button>
          </div>
        </Dialog>
      )}
    </section>
  )
}

function RenameGroupToolbar({
  group,
  busy,
  onRename,
  onDelete,
}: {
  group: FriendGroup
  busy: boolean
  onRename: (name: string) => void
  onDelete: () => void
}) {
  const [name, setName] = useState(group.name)
  function submit(event: FormEvent) {
    event.preventDefault()
    onRename(name)
  }
  return (
    <div className="relation-toolbar">
      <form className="relation-inline-form" onSubmit={submit}>
        <label className="sr-only" htmlFor="rename-group">
          重命名分组
        </label>
        <input
          id="rename-group"
          className="input"
          value={name}
          maxLength={16}
          onChange={(event) => setName(event.target.value)}
        />
        <button
          type="submit"
          className="btn btn--small"
          disabled={busy || name.trim() === group.name}
        >
          重命名
        </button>
      </form>
      <button
        type="button"
        className="btn btn--small btn--danger-quiet"
        disabled={busy}
        onClick={onDelete}
      >
        删除分组
      </button>
    </div>
  )
}

function RequestsTab() {
  const { epoch, busy, error, setError, run } = useRelationAction()
  const [direction, setDirection] = useState<'incoming' | 'outgoing'>('incoming')
  const query = usePages<FriendRequestItem>(
    sessionKey(epoch, 'relations', 'requests', direction),
    `/users/me/friend-requests?direction=${direction}`,
    true,
  )
  const items = uniqueBy(
    query.data?.pages.flatMap((page) => page.items) ?? [],
    (item) => item.id,
  )

  async function accept(item: FriendRequestItem) {
    await run(
      `accept-${item.id}`,
      () =>
        request(`/users/me/friend-requests/${item.id}/accept`, {
          method: 'POST',
          auth: true,
        }),
      `已接受 ${item.user.nickname} 的好友申请`,
    )
  }
  async function reject(item: FriendRequestItem) {
    await run(
      `reject-${item.id}`,
      () =>
        request(`/users/me/friend-requests/${item.id}/reject`, {
          method: 'POST',
          auth: true,
        }),
      '已拒绝好友申请',
    )
  }
  async function cancel(item: FriendRequestItem) {
    await run(
      `cancel-${item.id}`,
      () =>
        request(`/users/me/friend-requests/${item.id}`, {
          method: 'DELETE',
          auth: true,
        }),
      '已撤回好友申请',
    )
  }

  return (
    <section className="relation-panel" aria-label="好友申请">
      <div className="relation-card">
        <div className="relation-card-head">
          <h2>待处理好友申请</h2>
          <div className="relation-segment" role="group" aria-label="申请方向">
            <button
              type="button"
              className={direction === 'incoming' ? 'is-active' : ''}
              aria-pressed={direction === 'incoming'}
              onClick={() => {
                setDirection('incoming')
                setError(undefined)
              }}
            >
              收到的
            </button>
            <button
              type="button"
              className={direction === 'outgoing' ? 'is-active' : ''}
              aria-pressed={direction === 'outgoing'}
              onClick={() => {
                setDirection('outgoing')
                setError(undefined)
              }}
            >
              发出的
            </button>
          </div>
        </div>
        {!!error && <Failure error={error} />}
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
          <p className="relation-empty">
            {direction === 'incoming'
              ? '暂时没有收到好友申请。'
              : '暂时没有发出的好友申请。'}
          </p>
        )}
        <ul className="relation-list">
          {items.map((item) => (
            <li className="relation-row" key={item.id}>
              <Link className="relation-user" to={`/users/${item.user.id}`}>
                <Avatar user={item.user} />
                <span className="relation-user-copy">
                  <span className="relation-user-name">{item.user.nickname}</span>
                  <span className="relation-user-meta">
                    @{item.user.username} · {time(item.created_at)}
                  </span>
                </span>
              </Link>
              <div className="relation-row-actions">
                {item.direction === 'incoming' ? (
                  <>
                    <button
                      type="button"
                      className="btn btn--small btn--primary"
                      disabled={!!busy}
                      onClick={() => void accept(item)}
                    >
                      {busy === `accept-${item.id}` ? '处理中…' : '接受'}
                    </button>
                    <button
                      type="button"
                      className="btn btn--small btn--quiet"
                      disabled={!!busy}
                      onClick={() => void reject(item)}
                    >
                      拒绝
                    </button>
                  </>
                ) : (
                  <button
                    type="button"
                    className="btn btn--small btn--quiet"
                    disabled={!!busy}
                    onClick={() => void cancel(item)}
                  >
                    撤回
                  </button>
                )}
              </div>
            </li>
          ))}
        </ul>
        {query.hasNextPage && (
          <button
            type="button"
            className="btn btn--quiet load-more"
            disabled={query.isFetching}
            onClick={() => void query.fetchNextPage()}
          >
            {query.isFetchingNextPage ? '正在加载…' : '加载更多'}
          </button>
        )}
      </div>
    </section>
  )
}

function RelationListTab({ kind }: { kind: 'blocks' | 'mutes' }) {
  const { epoch, busy, error, run } = useRelationAction()
  const query = usePages<RelationEntry>(
    sessionKey(epoch, 'relations', kind),
    `/users/me/${kind}`,
    true,
  )
  const items = uniqueBy(
    query.data?.pages.flatMap((page) => page.items) ?? [],
    (item) => item.user.id,
  )
  const isBlock = kind === 'blocks'

  async function remove(item: RelationEntry) {
    await run(
      `remove-${item.user.id}`,
      () =>
        request(`/users/${item.user.id}/${isBlock ? 'block' : 'mute'}`, {
          method: 'DELETE',
          auth: true,
        }),
      isBlock ? '已解除拉黑' : '已取消屏蔽',
    )
  }

  return (
    <section className="relation-panel" aria-label={isBlock ? '拉黑列表' : '屏蔽列表'}>
      <div className="relation-card">
        <div className="relation-card-head">
          <h2>{isBlock ? '我拉黑的人' : '我屏蔽的人'}</h2>
          <span className="relation-hint">
            {isBlock
              ? '拉黑后双方无法查看主页、关注或互动；解除后不会自动恢复关注'
              : '屏蔽只隐藏对方的内容与通知，对方不会收到提示'}
          </span>
        </div>
        {!!error && <Failure error={error} />}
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
          <p className="relation-empty">
            {isBlock ? '你还没有拉黑任何人。' : '你还没有屏蔽任何人。'}
          </p>
        )}
        <ul className="relation-list">
          {items.map((item) => (
            <li className="relation-row" key={item.user.id}>
              <Link className="relation-user" to={`/users/${item.user.id}`}>
                <Avatar user={item.user} />
                <span className="relation-user-copy">
                  <span className="relation-user-name">{item.user.nickname}</span>
                  <span className="relation-user-meta">
                    @{item.user.username} · {time(item.created_at)}
                  </span>
                </span>
              </Link>
              <div className="relation-row-actions">
                <button
                  type="button"
                  className="btn btn--small"
                  disabled={!!busy}
                  onClick={() => void remove(item)}
                >
                  {busy === `remove-${item.user.id}`
                    ? '处理中…'
                    : isBlock
                      ? '解除拉黑'
                      : '取消屏蔽'}
                </button>
              </div>
            </li>
          ))}
        </ul>
        {query.hasNextPage && (
          <button
            type="button"
            className="btn btn--quiet load-more"
            disabled={query.isFetching}
            onClick={() => void query.fetchNextPage()}
          >
            {query.isFetchingNextPage ? '正在加载…' : '加载更多'}
          </button>
        )}
      </div>
    </section>
  )
}
