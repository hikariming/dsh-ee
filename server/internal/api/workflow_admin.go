package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// 协作、转让和管控（docs/workflow-engine.md §15）。流程总是以某个人的权限运行，所以：
// 协作者只能改草稿，发布由所有者决定；接手别人的流程要本人看过再接受；停用在创建运行的那一步拦住，所有入口都绕不过去。

const (
	workflowPolicySetting    = "workflow_policy"
	maxWorkflowCollaborators = 20
)

// workflowPolicy 是全公司的工作流规则。
type workflowPolicy struct {
	// Creators 是谁能新建和导入工作流。
	Creators store.Scope `json:"creators"`
	// PublicSites 关掉后，免登录网页马上打不开；要登录的网页不受影响。
	PublicSites bool `json:"public_sites"`
	// APIKeys 关掉后，所有密钥马上不能用。
	APIKeys bool `json:"api_keys"`
	// KeyMaxDays 是新密钥最长有效期，0 表示不限。
	KeyMaxDays int `json:"key_max_days"`
}

func (s *Server) workflowPolicy(ctx context.Context) (workflowPolicy, error) {
	p := workflowPolicy{Creators: store.Scope{All: true}.Normalize(), PublicSites: true, APIKeys: true}
	_, err := s.store.GetSettingJSON(ctx, workflowPolicySetting, &p)
	return p, err
}

func (s *Server) handleWorkflowPolicy(w http.ResponseWriter, r *http.Request) {
	p, err := s.workflowPolicy(r.Context())
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleWorkflowPolicySave(w http.ResponseWriter, r *http.Request) {
	var p workflowPolicy
	if !readJSON(w, r, &p) {
		return
	}
	if p.KeyMaxDays < 0 || p.KeyMaxDays > 3650 {
		writeErr(w, http.StatusBadRequest, "密钥有效期要在 0–3650 天之间")
		return
	}
	p.Creators = p.Creators.Normalize()
	if err := s.store.PutSettingJSON(r.Context(), workflowPolicySetting, p, currentUser(r).ID); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.policy.save", "", map[string]any{"creators": p.Creators, "public_sites": p.PublicSites, "api_keys": p.APIKeys, "key_max_days": p.KeyMaxDays})
	w.WriteHeader(http.StatusNoContent)
}

// canCreateWorkflow 确认当前用户在允许新建的范围内。
func (s *Server) canCreateWorkflow(w http.ResponseWriter, r *http.Request) bool {
	p, err := s.workflowPolicy(r.Context())
	if err != nil {
		s.workflowError(w, r, err)
		return false
	}
	if !viewerOf(r).inScope(p.Creators) {
		writeErr(w, http.StatusForbidden, "管理员没有开放给你新建工作流，需要的话请联系管理员")
		return false
	}
	return true
}

// ---- 协作者 ----

func canEditWorkflow(wf *store.Workflow, user int64) bool {
	return wf.OwnerID == user || slices.Contains(wf.Editors, user)
}

// editableWorkflow 读取自己的或协作的工作流；其他按不存在处理。发布、密钥、触发器和对外开放用 ownWorkflow。
func (s *Server) editableWorkflow(w http.ResponseWriter, r *http.Request) (*store.Workflow, bool) {
	wf, err := s.store.Workflow(r.Context(), runtimeID(r, "id"))
	if err == nil && !canEditWorkflow(wf, currentUser(r).ID) {
		err = store.ErrNotFound
	}
	if err != nil {
		s.workflowError(w, r, err)
		return nil, false
	}
	return wf, true
}

// colleague 按用户名找一个能用工作流的员工。
func (s *Server) colleague(w http.ResponseWriter, r *http.Request) (*store.User, bool) {
	var in struct {
		Username string `json:"username"`
	}
	if !readJSON(w, r, &in) {
		return nil, false
	}
	u, err := s.store.GetUserByUsername(r.Context(), strings.TrimSpace(in.Username))
	if err == nil {
		u, err = s.runtimeEmployee(r.Context(), u.ID)
	}
	if notFound(err) {
		writeErr(w, http.StatusBadRequest, "没有这个账号，或者它不是能使用模型的普通员工账号")
		return nil, false
	}
	if err != nil {
		s.workflowError(w, r, err)
		return nil, false
	}
	return u, true
}

func (s *Server) handleWorkflowMembers(w http.ResponseWriter, r *http.Request) {
	wf, ok := s.ownWorkflow(w, r)
	if !ok {
		return
	}
	list, err := s.store.WorkflowCollaborators(r.Context(), wf.ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	out := map[string]any{"collaborators": list, "pending_owner": nil}
	if wf.PendingOwner > 0 {
		if u, err := s.store.GetUser(r.Context(), wf.PendingOwner); err == nil {
			out["pending_owner"] = store.WorkflowMember{ID: u.ID, Name: u.DisplayName, Username: u.Username}
		} else if !notFound(err) {
			s.workflowError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleWorkflowMemberAdd(w http.ResponseWriter, r *http.Request) {
	wf, ok := s.ownWorkflow(w, r)
	if !ok {
		return
	}
	u, ok := s.colleague(w, r)
	if !ok {
		return
	}
	if u.ID == wf.OwnerID {
		writeErr(w, http.StatusBadRequest, "你已经是所有者")
		return
	}
	err := s.store.AddWorkflowCollaborator(r.Context(), wf.ID, wf.OwnerID, u.ID, maxWorkflowCollaborators)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "最多 20 个协作者")
		return
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.collaborator.add", formatID(wf.ID), map[string]any{"user": u.Username})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleWorkflowMemberRemove(w http.ResponseWriter, r *http.Request) {
	id, user := runtimeID(r, "id"), runtimeID(r, "user")
	if err := s.store.RemoveWorkflowCollaborator(r.Context(), id, currentUser(r).ID, user); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.collaborator.remove", formatID(id), map[string]any{"user_id": user})
	w.WriteHeader(http.StatusNoContent)
}

// ---- 转让 ----

func (s *Server) handleWorkflowOffer(w http.ResponseWriter, r *http.Request) {
	if wf, ok := s.ownWorkflow(w, r); ok {
		s.offerWorkflow(w, r, wf)
	}
}

// handleWorkflowAdminOffer 给离职等情况用：管理员替所有者提出转让，仍然要对方接受。
func (s *Server) handleWorkflowAdminOffer(w http.ResponseWriter, r *http.Request) {
	wf, err := s.store.Workflow(r.Context(), runtimeID(r, "id"))
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.offerWorkflow(w, r, wf)
}

func (s *Server) offerWorkflow(w http.ResponseWriter, r *http.Request, wf *store.Workflow) {
	u, ok := s.colleague(w, r)
	if !ok {
		return
	}
	if u.ID == wf.OwnerID {
		writeErr(w, http.StatusBadRequest, "对方已经是所有者")
		return
	}
	if err := s.store.OfferWorkflow(r.Context(), wf.ID, wf.OwnerID, u.ID); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.transfer.offer", formatID(wf.ID), map[string]any{"to": u.Username, "from_id": wf.OwnerID})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleWorkflowOfferCancel(w http.ResponseWriter, r *http.Request) {
	id := runtimeID(r, "id")
	if err := s.store.OfferWorkflow(r.Context(), id, currentUser(r).ID, 0); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.transfer.cancel", formatID(id), nil)
	w.WriteHeader(http.StatusNoContent)
}

// liveVersion 是接手后会以新所有者的权限运行的一个版本。
type liveVersion struct {
	Version int             `json:"version"`
	Use     string          `json:"use"`
	Spec    json.RawMessage `json:"spec"`
}

// handleWorkflowTransfer 给被转让的人看清要接手什么：正式版本、网页版本、触发器和密钥数量。
func (s *Server) handleWorkflowTransfer(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	wf, err := s.store.Workflow(ctx, runtimeID(r, "id"))
	if err == nil && wf.PendingOwner != currentUser(r).ID {
		err = store.ErrNotFound
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	siteVersion, access := 0, ""
	if site, err := s.store.WorkflowSite(ctx, wf.ID); err == nil {
		if siteVersion = site.Version; siteVersion > 0 {
			access = site.Access
		}
	} else if !notFound(err) {
		s.workflowError(w, r, err)
		return
	}
	versions := []liveVersion{}
	for _, x := range []liveVersion{{Version: wf.PublishedVersion, Use: "published"}, {Version: siteVersion, Use: "site"}} {
		if x.Version == 0 || x.Use == "site" && siteVersion == wf.PublishedVersion {
			continue
		}
		v, err := s.store.WorkflowVersion(ctx, wf.ID, x.Version)
		if err != nil {
			s.workflowError(w, r, err)
			return
		}
		x.Spec = v.Spec
		versions = append(versions, x)
	}
	keys, err := s.store.WorkflowKeys(ctx, wf.ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	triggers, err := s.store.WorkflowTriggers(ctx, wf.ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	enabled := 0
	for _, t := range triggers {
		if t.Enabled {
			enabled++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": wf.ID, "name": wf.Name, "owner_name": wf.OwnerName, "published_version": wf.PublishedVersion,
		"site_version": siteVersion, "site_access": access, "keys": len(keys), "triggers": enabled, "versions": versions})
}

func (s *Server) handleWorkflowTransferResolve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Accept    bool `json:"accept"`
		Published int  `json:"published_version"`
		Site      int  `json:"site_version"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	id, user := runtimeID(r, "id"), currentUser(r).ID
	var err error
	if !in.Accept {
		err = s.store.DeclineWorkflow(r.Context(), id, user)
		if errors.Is(err, store.ErrConflict) {
			err = store.ErrNotFound
		}
	} else if _, err = s.runtimeEmployee(r.Context(), user); notFound(err) {
		err = errWorkflowOwner
	} else if err == nil {
		err = s.store.AcceptWorkflow(r.Context(), id, user, in.Published, in.Site)
	}
	switch {
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "流程刚刚变了，请刷新后再看一遍")
	case errors.Is(err, store.ErrWorkflowBusy):
		writeErr(w, http.StatusConflict, "外部系统发起的运行还没结束，请稍后再接受")
	case err != nil:
		s.workflowError(w, r, err)
	default:
		s.audit(r, "workflow.transfer.resolve", formatID(id), map[string]any{"accept": in.Accept, "published_version": in.Published})
		w.WriteHeader(http.StatusNoContent)
	}
}

// ---- 管理员 ----

const workflowUsageDays = 30

func (s *Server) handleWorkflowAdminList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	const size = 50
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	list, err := s.store.WorkflowSummaries(r.Context(), cutRunes(strings.TrimSpace(q.Get("q")), 100), before, time.Now().AddDate(0, 0, -workflowUsageDays), size+1)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	more := len(list) > size
	if more {
		list = list[:size]
	}
	writeJSON(w, http.StatusOK, map[string]any{"workflows": list, "more": more, "days": workflowUsageDays})
}

// handleWorkflowAdminSpec 给管理员看正式版本的内容，用来判断要不要停用；草稿、运行数据和密钥看不到。
func (s *Server) handleWorkflowAdminSpec(w http.ResponseWriter, r *http.Request) {
	wf, err := s.store.Workflow(r.Context(), runtimeID(r, "id"))
	if err == nil && wf.PublishedVersion == 0 {
		err = store.ErrNotFound
	}
	var v *store.WorkflowVersion
	if err == nil {
		v, err = s.store.WorkflowVersion(r.Context(), wf.ID, wf.PublishedVersion)
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.admin.view", formatID(wf.ID), map[string]any{"version": v.Version})
	writeJSON(w, http.StatusOK, map[string]any{"version": v.Version, "spec": v.Spec})
}

func (s *Server) handleWorkflowSuspend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Suspended bool   `json:"suspended"`
		Note      string `json:"note"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Note = strings.TrimSpace(in.Note); len([]rune(in.Note)) > 1024 {
		writeErr(w, http.StatusBadRequest, "说明最长 1024 个字")
		return
	}
	if !in.Suspended {
		in.Note = ""
	}
	id := runtimeID(r, "id")
	active, err := s.store.SuspendWorkflow(r.Context(), id, in.Suspended, in.Note)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	failed := 0
	for _, run := range active {
		// 刚好自己结束的不算失败
		if err := s.stopWorkflow(r.Context(), run.ID, run.OwnerID); err != nil && !errors.Is(err, store.ErrConflict) && !notFound(err) {
			failed++
			s.log.Error("停用工作流时取消运行失败", "run", run.ID, "err", err)
		}
	}
	s.audit(r, "workflow.suspend", formatID(id), map[string]any{"suspended": in.Suspended, "note": in.Note, "cancelled": len(active) - failed, "failed": failed})
	if failed > 0 {
		writeErr(w, http.StatusInternalServerError, "已停用，但有几次运行没能取消，请再点一次停用")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- API 密钥的限制 ----

// keyLimits 检查新密钥的期限、频率和来源地址。
func (s *Server) keyLimits(ctx context.Context, k *store.WorkflowKey, days int, ips []string) error {
	bad := func(field, message string) error {
		return workflow.ValidationError{{Field: field, Message: message}}
	}
	p, err := s.workflowPolicy(ctx)
	if err != nil {
		return err
	}
	switch {
	case !p.APIKeys:
		return bad("name", "管理员关闭了 API 调用")
	case days < 0 || days > 3650:
		return bad("days", "有效期要在 0–3650 天之间")
	case p.KeyMaxDays > 0 && (days == 0 || days > p.KeyMaxDays):
		return bad("days", "管理员要求密钥最多用 "+formatID(int64(p.KeyMaxDays))+" 天")
	case k.PerMinute < 0 || k.PerMinute > 100_000:
		return bad("per_minute", "每分钟次数要在 0–100000 之间")
	case len(ips) > 20:
		return bad("allow_ips", "最多 20 个来源地址")
	}
	if days > 0 {
		t := time.Now().UTC().AddDate(0, 0, days).Truncate(time.Millisecond)
		k.ExpiresAt = &t
	}
	k.AllowIPs = []string{}
	for _, raw := range ips {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		prefix, ok := parsePrefix(raw)
		if !ok {
			return bad("allow_ips", raw+" 不是 IP 或网段")
		}
		k.AllowIPs = append(k.AllowIPs, prefix.String())
	}
	return nil
}

func parsePrefix(raw string) (netip.Prefix, bool) {
	if a, err := netip.ParseAddr(raw); err == nil && a.Zone() == "" {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	p, err := netip.ParsePrefix(raw)
	return p.Masked(), err == nil && !p.Addr().Is4In6()
}

func ipAllowed(list []string, ip string) bool {
	if len(list) == 0 {
		return true
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap().WithZone("")
	return slices.ContainsFunc(list, func(raw string) bool {
		p, ok := parsePrefix(raw)
		return ok && p.Contains(a)
	})
}
