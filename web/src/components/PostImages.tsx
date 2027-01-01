import { useState } from 'react'
import type { PostImage } from '../api/types'

function PostImageTile({
  image,
  index,
  single,
}: {
  image: PostImage
  index: number
  single: boolean
}) {
  const [failed, setFailed] = useState(false)
  if (failed) {
    return (
      <div
        className={`post-image post-image--failed${single ? ' is-single' : ''}`}
        role="img"
        aria-label={`图片 ${index + 1} 加载失败`}
      >
        图片不可用
      </div>
    )
  }
  return (
    <a
      className={`post-image${single ? ' is-single' : ''}`}
      href={image.url}
      target="_blank"
      rel="noreferrer"
      aria-label={`查看图片 ${index + 1}`}
      style={
        image.width > 0 && image.height > 0
          ? { aspectRatio: `${image.width} / ${image.height}` }
          : undefined
      }
    >
      <img
        src={image.url}
        width={image.width || undefined}
        height={image.height || undefined}
        alt={`帖子图片 ${index + 1}`}
        loading="lazy"
        decoding="async"
        onError={() => setFailed(true)}
      />
    </a>
  )
}

export function PostImages({
  images,
  className = '',
}: {
  images?: PostImage[]
  className?: string
}) {
  if (!images || images.length === 0) return null
  const layout =
    images.length === 1
      ? 'one'
      : images.length === 2
        ? 'two'
        : images.length <= 4
          ? 'four'
          : 'many'
  return (
    <div className={`post-images post-images--${layout} ${className}`.trim()}>
      {images.map((image, index) => (
        <PostImageTile
          key={image.id}
          image={image}
          index={index}
          single={images.length === 1}
        />
      ))}
    </div>
  )
}
