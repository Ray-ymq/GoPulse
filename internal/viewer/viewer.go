// Package viewer 在请求上下文中携带可选的浏览者 ID。
//
// 公开读接口允许匿名访问；已登录用户通过可选鉴权后把用户 ID 放入上下文，
// 数据访问层据此应用拉黑、屏蔽等“对当前浏览者不可见”的过滤，不改变各模块的公开方法签名。
package viewer

import "context"

type viewerKey struct{}

// WithID 把浏览者用户 ID 写入上下文。
func WithID(ctx context.Context, userID int64) context.Context {
	return context.WithValue(ctx, viewerKey{}, userID)
}

// ID 读取当前浏览者用户 ID；匿名访问或未设置时返回 0。
func ID(ctx context.Context) int64 {
	id, _ := ctx.Value(viewerKey{}).(int64)
	return id
}
