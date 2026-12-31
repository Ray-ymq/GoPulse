package relation

import (
	"errors"
	"io"

	"github.com/gin-gonic/gin"

	"gopulse/internal/auth"
	"gopulse/internal/response"
)

// Handler 处理关系扩展相关的 HTTP 请求。
type Handler struct {
	svc *Service
}

// NewHandler 创建关系扩展处理器。
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

func (h *Handler) identity(c *gin.Context) (auth.Identity, bool) {
	identity, ok := auth.IdentityFromContext(c.Request.Context())
	if !ok {
		response.Fail(c, response.ErrUnauthorized)
		return auth.Identity{}, false
	}
	return identity, true
}

func (h *Handler) target(c *gin.Context) (auth.Identity, int64, bool) {
	identity, ok := h.identity(c)
	if !ok {
		return auth.Identity{}, 0, false
	}
	targetID, err := parsePathID(c.Param("userId"), "userId")
	if err != nil {
		h.fail(c, err)
		return auth.Identity{}, 0, false
	}
	return identity, targetID, true
}

// Block 处理 PUT /api/v1/users/:userId/block。
func (h *Handler) Block(c *gin.Context) {
	identity, targetID, ok := h.target(c)
	if !ok {
		return
	}
	if err := h.svc.Block(c.Request.Context(), identity, targetID); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, blockState{Blocked: true})
}

// Unblock 处理 DELETE /api/v1/users/:userId/block。
func (h *Handler) Unblock(c *gin.Context) {
	identity, targetID, ok := h.target(c)
	if !ok {
		return
	}
	if err := h.svc.Unblock(c.Request.Context(), identity, targetID); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, blockState{Blocked: false})
}

// Mute 处理 PUT /api/v1/users/:userId/mute。
func (h *Handler) Mute(c *gin.Context) {
	identity, targetID, ok := h.target(c)
	if !ok {
		return
	}
	if err := h.svc.Mute(c.Request.Context(), identity, targetID); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, muteState{Muted: true})
}

// Unmute 处理 DELETE /api/v1/users/:userId/mute。
func (h *Handler) Unmute(c *gin.Context) {
	identity, targetID, ok := h.target(c)
	if !ok {
		return
	}
	if err := h.svc.Unmute(c.Request.Context(), identity, targetID); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, muteState{Muted: false})
}

// ListBlocks 处理 GET /api/v1/users/me/blocks。
func (h *Handler) ListBlocks(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	page, err := h.svc.ListBlocks(c.Request.Context(), identity.UserID, ListInput{
		Cursor: c.Query("cursor"), Limit: c.Query("limit"),
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newEntryPageResponse(page.Items, page.NextCursor))
}

// ListMutes 处理 GET /api/v1/users/me/mutes。
func (h *Handler) ListMutes(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	page, err := h.svc.ListMutes(c.Request.Context(), identity.UserID, ListInput{
		Cursor: c.Query("cursor"), Limit: c.Query("limit"),
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newEntryPageResponse(page.Items, page.NextCursor))
}

// Summary 处理 GET /api/v1/users/:userId/relation。
func (h *Handler) Summary(c *gin.Context) {
	identity, targetID, ok := h.target(c)
	if !ok {
		return
	}
	summary, err := h.svc.Summary(c.Request.Context(), identity.UserID, targetID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newSummaryResponse(*summary))
}

// SendFriendRequest 处理 POST /api/v1/users/:userId/friend-requests。
func (h *Handler) SendFriendRequest(c *gin.Context) {
	identity, targetID, ok := h.target(c)
	if !ok {
		return
	}
	item, err := h.svc.SendFriendRequest(c.Request.Context(), identity, targetID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newRequestItemResponse(*item))
}

// ListFriendRequests 处理 GET /api/v1/users/me/friend-requests。
func (h *Handler) ListFriendRequests(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	page, err := h.svc.ListFriendRequests(c.Request.Context(), identity.UserID, RequestListInput{
		Cursor: c.Query("cursor"), Limit: c.Query("limit"), Direction: c.Query("direction"),
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newRequestPageResponse(page.Items, page.NextCursor))
}

func (h *Handler) requestAction(c *gin.Context, action func(auth.Identity, int64) error) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	requestID, err := parsePathID(c.Param("requestId"), "requestId")
	if err != nil {
		h.fail(c, err)
		return
	}
	if err := action(identity, requestID); err != nil {
		h.fail(c, err)
		return
	}
}

// AcceptFriendRequest 处理 POST /api/v1/users/me/friend-requests/:requestId/accept。
func (h *Handler) AcceptFriendRequest(c *gin.Context) {
	h.requestAction(c, func(identity auth.Identity, requestID int64) error {
		if err := h.svc.AcceptFriendRequest(c.Request.Context(), identity, requestID); err != nil {
			return err
		}
		response.OK(c, requestState{Status: "accepted"})
		return nil
	})
}

// RejectFriendRequest 处理 POST /api/v1/users/me/friend-requests/:requestId/reject。
func (h *Handler) RejectFriendRequest(c *gin.Context) {
	h.requestAction(c, func(identity auth.Identity, requestID int64) error {
		if err := h.svc.RejectFriendRequest(c.Request.Context(), identity, requestID); err != nil {
			return err
		}
		response.OK(c, requestState{Status: "rejected"})
		return nil
	})
}

// CancelFriendRequest 处理 DELETE /api/v1/users/me/friend-requests/:requestId。
func (h *Handler) CancelFriendRequest(c *gin.Context) {
	h.requestAction(c, func(identity auth.Identity, requestID int64) error {
		if err := h.svc.CancelFriendRequest(c.Request.Context(), identity, requestID); err != nil {
			return err
		}
		response.OK(c, requestState{Status: "cancelled"})
		return nil
	})
}

// ListFriends 处理 GET /api/v1/users/me/friends。
func (h *Handler) ListFriends(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	page, err := h.svc.ListFriends(c.Request.Context(), identity.UserID, FriendListInput{
		Cursor: c.Query("cursor"), Limit: c.Query("limit"),
		GroupID: c.Query("group_id"), Ungrouped: c.Query("ungrouped"),
	})
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newFriendPageResponse(page.Items, page.NextCursor))
}

// ListGroups 处理 GET /api/v1/users/me/friend-groups。
func (h *Handler) ListGroups(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	list, err := h.svc.ListGroups(c.Request.Context(), identity.UserID)
	if err != nil {
		h.fail(c, err)
		return
	}
	resp := groupListResponse{
		Items:          make([]groupResponse, 0, len(list.Items)),
		UngroupedCount: list.UngroupedCount,
	}
	for _, g := range list.Items {
		resp.Items = append(resp.Items, newGroupResponse(g))
	}
	response.OK(c, resp)
}

func readGroupName(c *gin.Context) (string, error) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return "", invalid("读取请求体失败")
	}
	return decodeGroupName(body)
}

// CreateGroup 处理 POST /api/v1/users/me/friend-groups。
func (h *Handler) CreateGroup(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	name, err := readGroupName(c)
	if err != nil {
		h.fail(c, err)
		return
	}
	group, err := h.svc.CreateGroup(c.Request.Context(), identity, name)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newGroupResponse(*group))
}

// RenameGroup 处理 PATCH /api/v1/users/me/friend-groups/:groupId。
func (h *Handler) RenameGroup(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	groupID, err := parsePathID(c.Param("groupId"), "groupId")
	if err != nil {
		h.fail(c, err)
		return
	}
	name, err := readGroupName(c)
	if err != nil {
		h.fail(c, err)
		return
	}
	group, err := h.svc.RenameGroup(c.Request.Context(), identity, groupID, name)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, newGroupResponse(*group))
}

// DeleteGroup 处理 DELETE /api/v1/users/me/friend-groups/:groupId。
func (h *Handler) DeleteGroup(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	groupID, err := parsePathID(c.Param("groupId"), "groupId")
	if err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.DeleteGroup(c.Request.Context(), identity, groupID); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, deletedState{Deleted: true})
}

// AssignGroupMember 处理 PUT /api/v1/users/me/friend-groups/:groupId/members/:userId。
func (h *Handler) AssignGroupMember(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	groupID, err := parsePathID(c.Param("groupId"), "groupId")
	if err != nil {
		h.fail(c, err)
		return
	}
	friendID, err := parsePathID(c.Param("userId"), "userId")
	if err != nil {
		h.fail(c, err)
		return
	}
	group, err := h.svc.AssignFriendGroup(c.Request.Context(), identity, groupID, friendID)
	if err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, assignedState{Assigned: true, Group: newGroupRefResponse(group)})
}

// RemoveGroupMember 处理 DELETE /api/v1/users/me/friend-groups/:groupId/members/:userId。
func (h *Handler) RemoveGroupMember(c *gin.Context) {
	identity, ok := h.identity(c)
	if !ok {
		return
	}
	groupID, err := parsePathID(c.Param("groupId"), "groupId")
	if err != nil {
		h.fail(c, err)
		return
	}
	friendID, err := parsePathID(c.Param("userId"), "userId")
	if err != nil {
		h.fail(c, err)
		return
	}
	if err := h.svc.RemoveFriendGroupMember(c.Request.Context(), identity, groupID, friendID); err != nil {
		h.fail(c, err)
		return
	}
	response.OK(c, removedState{Removed: true})
}

type blockState struct {
	Blocked bool `json:"blocked"`
}

type muteState struct {
	Muted bool `json:"muted"`
}

type requestState struct {
	Status string `json:"status"`
}

type deletedState struct {
	Deleted bool `json:"deleted"`
}

type removedState struct {
	Removed bool `json:"removed"`
}

type assignedState struct {
	Assigned bool              `json:"assigned"`
	Group    *groupRefResponse `json:"group"`
}

func (h *Handler) fail(c *gin.Context, err error) {
	var validation *ValidationError
	switch {
	case errors.As(err, &validation):
		response.Fail(c, response.ErrBadRequest.WithMessage(validation.Message))
	case errors.Is(err, ErrNotFound):
		response.Fail(c, response.ErrNotFound.WithMessage("用户或关系不存在"))
	case errors.Is(err, ErrGroupNotFound):
		response.Fail(c, response.ErrNotFound.WithMessage("好友分组不存在"))
	case errors.Is(err, ErrForbidden):
		response.Fail(c, response.ErrForbidden.WithMessage("无权处理该好友申请"))
	case errors.Is(err, ErrBlocked):
		response.Fail(c, response.ErrForbidden.WithMessage("无法对该用户执行此操作"))
	case errors.Is(err, ErrAlreadyFriends):
		response.Fail(c, response.ErrConflict.WithMessage("你们已经是好友"))
	case errors.Is(err, ErrRequestPending):
		response.Fail(c, response.ErrConflict.WithMessage("对方已向你发送好友申请"))
	case errors.Is(err, ErrRequestHandled):
		response.Fail(c, response.ErrConflict.WithMessage("好友申请已处理"))
	case errors.Is(err, ErrGroupNameTaken):
		response.Fail(c, response.ErrConflict.WithMessage("分组名称已存在"))
	case errors.Is(err, ErrGroupLimit):
		response.Fail(c, response.ErrConflict.WithMessage("好友分组数量已达上限"))
	case errors.Is(err, ErrNotFriends):
		response.Fail(c, response.ErrConflict.WithMessage("只能将互关好友加入分组"))
	case errors.Is(err, ErrAccountChanged):
		response.Fail(c, response.ErrUnauthorized)
	case errors.Is(err, ErrCommitUncertain):
		response.Fail(c, response.ErrUnavailable.WithMessage("提交结果未知，请确认后再重试").WithCause(err))
	case errors.Is(err, ErrUnavailable):
		response.Fail(c, response.ErrUnavailable.WithCause(err))
	default:
		response.Fail(c, response.ErrInternal.WithCause(err))
	}
}
