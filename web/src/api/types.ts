export interface Author {
  id: string
  username: string
  nickname: string
  avatar_url: string
}
export interface User extends Author {
  bio: string
  created_at: string
  updated_at: string
}
export interface PublicUser extends User {
  post_count: number
  following_count: number
  follower_count: number
}
export interface FollowState {
  following: boolean
}
export interface Login {
  access_token: string
  expires_in: number
  user: User
}
export interface Post {
  id: string
  content: string
  author: Author
  like_count: number
  collect_count: number
  comment_count: number
  created_at: string
  updated_at: string
}
export interface Comment {
  id: string
  post_id: string
  content: string
  author: Author
  created_at: string
}
export interface Page<T> {
  items: T[]
  next_cursor: string | null
}
export interface Interaction {
  liked?: boolean
  collected?: boolean
}
export interface Notification {
  id: string
  type: 1 | 2 | 3
  actor: Author
  post_id?: string
  comment_id?: string
  is_read: boolean
  created_at: string
}
