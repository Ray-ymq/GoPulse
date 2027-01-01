import { Link } from 'react-router-dom'
import type { Post } from '../api/types'
import { exactTime, time } from '../lib/utils'
import { Icon } from './Icon'
import { PostActions } from './PostActions'
import { PostImages } from './PostImages'
import { Avatar } from './ui/UI'

export function PostCard({ post }: { post: Post }) {
  return (
    <article className="post-card">
      <header className="post-head">
        <Link className="post-head-link" to={`/users/${post.author.id}`}>
          <Avatar user={post.author} />
          <div className="post-byline">
            <div className="post-author">{post.author.nickname}</div>
            <div className="post-handle">@{post.author.username}</div>
          </div>
        </Link>
        <time
          className="post-time"
          dateTime={post.created_at}
          title={exactTime(post.created_at)}
        >
          {time(post.created_at)}
        </time>
      </header>
      {post.content && <p className="post-text">{post.content}</p>}
      <PostImages images={post.images} />
      <Link className="post-more" to={`/posts/${post.id}`}>
        查看全文 <Icon name="arrow-right" />
      </Link>
      <PostActions post={post} />
    </article>
  )
}
