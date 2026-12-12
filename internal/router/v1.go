package router

import (
	"github.com/gin-gonic/gin"
)

// registerV1 注册 /api/v1 下的业务路由。
// 业务模块按“用户、帖子、关注、互动、热榜、通知、Feed”顺序接入，
// 每个模块自行注册 handler 并复用 Deps 中的依赖。
func registerV1(v1 *gin.RouterGroup, deps Deps) {
	_ = v1
	_ = deps
}
