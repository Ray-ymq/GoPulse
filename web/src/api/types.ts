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
export interface SearchUser extends Author {
  bio: string
}
export interface HotSearchTerm {
  keyword: string
  search_count: number
}
export interface PublicUser extends User {
  post_count: number
  following_count: number
  follower_count: number
}
export interface FollowState {
  following: boolean
  followed_by: boolean
  mutual: boolean
}
export interface GroupRef {
  id: string
  name: string
}
export interface RelationSummary {
  user: Author
  following: boolean
  followed_by: boolean
  mutual: boolean
  muted: boolean
  friend_status: 'none' | 'incoming' | 'outgoing' | 'friends'
  friend_request_id: string | null
  group: GroupRef | null
}
export interface BlockState {
  blocked: boolean
}
export interface MuteState {
  muted: boolean
}
export interface RelationEntry {
  user: Author
  created_at: string
}
export interface FriendGroup {
  id: string
  name: string
  member_count: number
  created_at: string
  updated_at: string
}
export interface FriendGroupList {
  items: FriendGroup[]
  ungrouped_count: number
}
export interface FriendItem {
  user: Author
  group: GroupRef | null
}
export interface FriendRequestItem {
  id: string
  user: Author
  direction: 'incoming' | 'outgoing'
  status: 'pending' | 'accepted' | 'rejected' | 'cancelled'
  created_at: string
}
export interface Login {
  access_token: string
  expires_in: number
  user: User
}
export interface PostImage {
  id: string
  url: string
  width: number
  height: number
}
export interface UploadedImage {
  id: string
  width: number
  height: number
  size: number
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
  edited_at?: string | null
  images?: PostImage[]
}
export interface CommentRelation {
  mutual: boolean
  friend_status: 'none' | 'incoming' | 'outgoing' | 'friends'
  group: GroupRef | null
}
export interface Comment {
  id: string
  post_id: string
  content: string
  author: Author
  root_id: string | null
  parent_id: string | null
  reply_to_user: Author | null
  reply_count: number
  like_count: number
  liked: boolean
  preview_replies: Comment[]
  relation: CommentRelation | null
  created_at: string
}
export interface CreateCommentResult {
  comment: Comment
  comment_count: number
  root: { id: string; reply_count: number } | null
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
  type: 1 | 2 | 3 | 4 | 5
  actor: Author
  post_id?: string
  comment_id?: string
  root_id?: string
  is_read: boolean
  created_at: string
}

export interface OAuthProviderOption {
  id: string
  name: string
}
export interface LoginMethods {
  password: boolean
  email_code: boolean
  qr: boolean
  oauth_providers: OAuthProviderOption[]
}
export interface LinkedIdentity {
  provider: string
  linked_at: string
}
export interface SecurityInfo {
  email: string | null
  email_verified_at: string | null
  has_password: boolean
  identities: LinkedIdentity[]
}
export interface QRCreate {
  qr_id: string
  poll_token: string
  qr_url: string
  expires_in: number
}
export interface QRScanResult {
  status: string
  expires_in: number
  requester: { ip: string; user_agent: string }
}
export interface QRPollResult {
  status: string
  expires_in: number
  login?: Login & { token_type?: string }
}
