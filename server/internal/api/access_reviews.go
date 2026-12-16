package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// ---- 访问评审（特权角色） ----
//
// 评审的条目是创建时的角色分配快照；撤销会直接改 user_roles，复用角色分配接口的
// 越权、不能改自己、互斥角色、最后一个超级管理员等约束。保留只记录决定，不改权限。

type createAccessReviewReq struct {
	Title string `json:"title"`
	Scope string `json:"scope"`
}

type decideAccessReviewReq struct {
	Decision string `json:"decision"`
}

func (s *Server) handleListAccessReviews(w http.ResponseWriter, r *http.Request) {
	reviews, err := s.store.ListAccessReviews(r.Context(), 200)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"reviews": nonNil(reviews)})
}

func (s *Server) handleAccessReview(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	review, err := s.store.GetAccessReview(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "没有这个访问评审")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"review": review})
}

func (s *Server) handleCreateAccessReview(w http.ResponseWriter, r *http.Request) {
	var req createAccessReviewReq
	if !readJSON(w, r, &req) {
		return
	}
	title := strings.TrimSpace(req.Title)
	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = store.AccessReviewScopePrivileged
	}
	if title == "" || len([]rune(title)) > 128 {
		writeErr(w, http.StatusBadRequest, "评审要有标题，最多 128 个字")
		return
	}
	if scope != store.AccessReviewScopePrivileged && scope != store.AccessReviewScopeAll {
		writeErr(w, http.StatusBadRequest, "评审范围只能是 privileged（管理类角色）或 all（全部角色）")
		return
	}
	review, err := s.store.CreateAccessReview(r.Context(), title, scope, currentUser(r).ID)
	if errors.Is(err, store.ErrNoAccessReviewItems) {
		writeErr(w, http.StatusBadRequest, "这个范围里没有可评审的角色分配")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	s.audit(r, auditAccessReviewCreate, "access-review:"+itoa64(review.ID), map[string]any{
		"title": review.Title, "scope": review.Scope, "items": review.ItemCount,
	})
	writeJSON(w, http.StatusCreated, map[string]any{"review": review})
}

func (s *Server) handleDecideAccessReviewItem(w http.ResponseWriter, r *http.Request) {
	reviewID, ok := pathID(w, r)
	if !ok {
		return
	}
	itemID, err := strconv.ParseInt(r.PathValue("itemID"), 10, 64)
	if err != nil || itemID <= 0 {
		writeErr(w, http.StatusBadRequest, "非法的评审项 id")
		return
	}
	var req decideAccessReviewReq
	if !readJSON(w, r, &req) {
		return
	}
	if req.Decision != store.AccessReviewKeep && req.Decision != store.AccessReviewRevoke {
		writeErr(w, http.StatusBadRequest, "决定只能是 keep（保留）或 revoke（撤销）")
		return
	}
	item, err := s.store.AccessReviewItem(r.Context(), reviewID, itemID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "没有这个评审项")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if item.ReviewStatus != store.AccessReviewStatusOpen {
		writeErr(w, http.StatusConflict, "评审已关闭，不能再改决定")
		return
	}
	if item.Decision != store.AccessReviewPending {
		writeErr(w, http.StatusConflict, "这一项已经评审过了")
		return
	}
	if req.Decision == store.AccessReviewRevoke {
		if !s.canRevokeAccessReviewRole(w, r, item) {
			return
		}
	}
	if err := s.store.DecideAccessReviewItem(r.Context(), reviewID, itemID, currentUser(r).ID, req.Decision); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, http.StatusNotFound, "没有这个评审项")
		case errors.Is(err, store.ErrConflict):
			writeErr(w, http.StatusConflict, "评审已关闭、评审项已处理，或用户已不再持有这个角色")
		default:
			s.internalErr(w, r, err)
		}
		return
	}
	if req.Decision == store.AccessReviewRevoke {
		s.hub.notify()
	}
	s.audit(r, auditAccessReviewDecide, "access-review:"+itoa64(reviewID), map[string]any{
		"item": itemID, "user": item.Username, "role": item.RoleName, "decision": req.Decision,
	})
	review, err := s.store.AccessReviewSummary(r.Context(), reviewID)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"review": review})
}

// canRevokeAccessReviewRole 复用角色分配接口的安全检查；失败时已经写好响应。
func (s *Server) canRevokeAccessReviewRole(w http.ResponseWriter, r *http.Request, item *store.AccessReviewItem) bool {
	if _, err := s.store.GetUser(r.Context(), item.UserID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusConflict, "这个用户已经不存在")
		} else {
			s.internalErr(w, r, err)
		}
		return false
	}
	target, err := s.store.UserAccess(r.Context(), item.UserID)
	if err != nil {
		s.internalErr(w, r, err)
		return false
	}
	if !outranks(currentAccess(r), target) {
		writeErrCode(w, http.StatusForbidden, codeUserOutrankedRoles, nil, "不能修改权限比自己大的用户")
		return false
	}
	ids := make([]int64, 0, len(target.RoleIDs))
	for _, id := range target.RoleIDs {
		if id != item.RoleID {
			ids = append(ids, id)
		}
	}
	if len(ids) == len(target.RoleIDs) {
		writeErr(w, http.StatusConflict, "这个用户已经不再持有这个角色")
		return false
	}
	ids = dedupe(ids)
	if e, ok := s.checkGrantable(r, ids); !ok {
		writeErrCode(w, http.StatusForbidden, e.code, e.params, e.msg)
		return false
	}
	policy := s.adminPolicy(r.Context())
	if e, _, err := s.roleChangeProblem(r.Context(), policy, currentUser(r).ID, item.UserID, target, ids); err != nil {
		s.internalErr(w, r, err)
		return false
	} else if e != nil {
		writeErrCode(w, http.StatusForbidden, e.code, e.params, e.msg)
		return false
	}
	if target.Super {
		stillSuper := false
		for _, id := range ids {
			if role, err := s.store.GetRole(r.Context(), id); err == nil && role.IsSuper {
				stillSuper = true
				break
			}
		}
		if !stillSuper {
			n, err := s.store.CountSuperUsers(r.Context(), item.UserID)
			if err != nil {
				s.internalErr(w, r, err)
				return false
			}
			if n == 0 {
				writeErrCode(w, http.StatusBadRequest, codeUserLastSuperAdminUnassign, nil, "这是最后一个启用中的超级管理员，不能取消")
				return false
			}
		}
	}
	return true
}

func (s *Server) handleCloseAccessReview(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	review, err := s.store.AccessReviewSummary(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "没有这个访问评审")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if review.Status != store.AccessReviewStatusOpen {
		writeErr(w, http.StatusConflict, "评审已经关闭")
		return
	}
	if review.PendingCount > 0 {
		writeErr(w, http.StatusConflict, "还有未决定的评审项，全部处理完才能关闭")
		return
	}
	if err := s.store.CloseAccessReview(r.Context(), id, currentUser(r).ID); err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, http.StatusNotFound, "没有这个访问评审")
		case errors.Is(err, store.ErrConflict):
			writeErr(w, http.StatusConflict, "还有未决定的评审项，或评审已被关闭")
		default:
			s.internalErr(w, r, err)
		}
		return
	}
	review, err = s.store.AccessReviewSummary(r.Context(), id)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	s.audit(r, auditAccessReviewClose, "access-review:"+itoa64(id), map[string]any{
		"items": review.ItemCount, "kept": review.KeepCount, "revoked": review.RevokeCount,
	})
	writeJSON(w, http.StatusOK, map[string]any{"review": review})
}
