package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/hikariming/dsh-ee/server/internal/rbac"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// 工作流定义的接口（docs/workflow-engine.md §8）。
//
// 别人运行共享的流程时，用的是运行者自己的权限（知识库、模型、云任务），而流程内容由所有者决定，
// 还能往外发请求。所以共享要管理员批准，并固定在批准的那个版本，所有者之后的改动不会自动生效。

const emptyWorkflow = `{"version":1,"nodes":[{"id":"start","type":"start"},{"id":"end","type":"end"}],"edges":[{"from":"start","to":"end"}]}`

var workflowSecretName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (s *Server) workflowRoutes() []route {
	usr := func(pattern string, h http.HandlerFunc) route {
		return route{pattern: pattern, auth: authUser, h: func(w http.ResponseWriter, r *http.Request) {
			if s.workflowAvailable(w) {
				h(w, r)
			}
		}}
	}
	adm := func(pattern string, h http.HandlerFunc) route {
		r := usr(pattern, h)
		r.perms = []string{rbac.PluginsManage}
		return r
	}
	return []route{
		usr("POST /api/workflow/runs", s.handleWorkflowSubmit),
		usr("GET /api/workflow/runs", s.handleWorkflowRuns),
		usr("GET /api/workflow/runs/{id}", s.handleWorkflowRun),
		usr("GET /api/workflow/runs/{id}/events", s.handleWorkflowEvents),
		usr("POST /api/workflow/runs/{id}/nodes/{node}/respond", s.handleWorkflowRespond),
		usr("GET /api/workflow/tasks", s.handleWorkflowTasks),
		usr("POST /api/workflow/files", s.handleWorkflowUpload),
		usr("GET /api/workflow/files/{id}", s.handleWorkflowDownload),
		usr("POST /api/workflow/runs/{id}/cancel", s.handleWorkflowCancel),
		usr("POST /api/workflow/runs/{id}/nodes/{node}/resolve", s.handleWorkflowResolve),

		usr("GET /api/workflows", s.handleWorkflowList),
		usr("POST /api/workflows", s.handleWorkflowCreate),
		usr("GET /api/workflows/{id}", s.handleWorkflowGet),
		usr("PUT /api/workflows/{id}", s.handleWorkflowSave),
		usr("DELETE /api/workflows/{id}", s.handleWorkflowDelete),
		usr("POST /api/workflows/{id}/publish", s.handleWorkflowPublish),
		usr("GET /api/workflows/{id}/versions", s.handleWorkflowVersions),
		usr("GET /api/workflows/{id}/versions/{version}", s.handleWorkflowVersion),
		usr("POST /api/workflows/{id}/run", s.handleWorkflowStart),
		usr("POST /api/workflows/{id}/debug", s.handleWorkflowDebug),
		usr("GET /api/workflows/{id}/secrets", s.handleWorkflowSecrets),
		usr("PUT /api/workflows/{id}/secrets/{name}", s.handleWorkflowSecretSave),
		usr("DELETE /api/workflows/{id}/secrets/{name}", s.handleWorkflowSecretDelete),
		usr("GET /api/workflow/catalog", s.handleWorkflowCatalog),
		usr("POST /api/workflow/import", s.handleWorkflowImport),
		usr("POST /api/workflows/{id}/assist", s.handleWorkflowAssist),
		usr("GET /api/workflows/{id}/triggers", s.handleWorkflowTriggers),
		usr("POST /api/workflows/{id}/triggers", s.handleWorkflowTriggerSave),
		usr("PUT /api/workflows/{id}/triggers/{trigger}", s.handleWorkflowTriggerSave),
		usr("DELETE /api/workflows/{id}/triggers/{trigger}", s.handleWorkflowTriggerDelete),
		usr("GET /api/workflows/{id}/keys", s.handleWorkflowKeys),
		usr("POST /api/workflows/{id}/keys", s.handleWorkflowKeyCreate),
		usr("DELETE /api/workflows/{id}/keys/{key}", s.handleWorkflowKeyDelete),
		usr("POST /api/workflows/{id}/chat", s.handleWorkflowChat),
		usr("GET /api/workflows/{id}/conversations", s.handleWorkflowConversations),
		usr("GET /api/workflows/{id}/conversations/{conversation}", s.handleWorkflowMessages),
		usr("DELETE /api/workflows/{id}/conversations/{conversation}", s.handleWorkflowConversationDelete),
		usr("POST /api/workflows/{id}/conversations/{conversation}/messages/{message}/feedback", s.handleWorkflowFeedback),
		usr("GET /api/workflows/{id}/conversations/{conversation}/messages/{message}/suggested", s.handleWorkflowSuggested),
		usr("GET /api/workflows/{id}/site", s.handleWorkflowSite),
		usr("POST /api/workflows/{id}/site", s.handleWorkflowSiteRequest),
		usr("DELETE /api/workflows/{id}/site", s.handleWorkflowSiteClose),
		usr("GET /api/workflows/{id}/members", s.handleWorkflowMembers),
		usr("POST /api/workflows/{id}/members", s.handleWorkflowMemberAdd),
		usr("DELETE /api/workflows/{id}/members/{user}", s.handleWorkflowMemberRemove),
		usr("GET /api/workflows/{id}/transfer", s.handleWorkflowTransfer),
		usr("POST /api/workflows/{id}/transfer", s.handleWorkflowOffer),
		usr("DELETE /api/workflows/{id}/transfer", s.handleWorkflowOfferCancel),
		usr("POST /api/workflows/{id}/transfer/resolve", s.handleWorkflowTransferResolve),
		adm("GET /api/admin/workflows", s.handleWorkflowAdminList),
		adm("GET /api/admin/workflows/{id}/spec", s.handleWorkflowAdminSpec),
		adm("POST /api/admin/workflows/{id}/suspend", s.handleWorkflowSuspend),
		adm("POST /api/admin/workflows/{id}/transfer", s.handleWorkflowAdminOffer),
		adm("GET /api/admin/workflow-policy", s.handleWorkflowPolicy),
		adm("PUT /api/admin/workflow-policy", s.handleWorkflowPolicySave),
		usr("POST /api/workflows/{id}/share", s.handleWorkflowShare),
		usr("DELETE /api/workflows/{id}/share", s.handleWorkflowUnshare),
		adm("GET /api/admin/workflow-sites", s.handleWorkflowSites),
		adm("POST /api/admin/workflow-sites/{id}", s.handleWorkflowSiteResolve),
		adm("GET /api/admin/workflow-shares", s.handleWorkflowShares),
		adm("POST /api/admin/workflow-shares/{id}", s.handleWorkflowShareResolve),
	}
}

func init() {
	for _, r := range (&Server{}).workflowRoutes() {
		agentExcluded[r.pattern] = "工作流由员工在网页上编辑和运行，不让模型改流程、读密钥或替人批准"
		demoSiteBlocked[r.pattern] = true
	}
}

// ownWorkflow 读取自己的工作流；不是自己的按不存在处理。
func (s *Server) ownWorkflow(w http.ResponseWriter, r *http.Request) (*store.Workflow, bool) {
	wf, err := s.store.Workflow(r.Context(), runtimeID(r, "id"))
	if err == nil && wf.OwnerID != currentUser(r).ID {
		err = store.ErrNotFound
	}
	if err != nil {
		s.workflowError(w, r, err)
		return nil, false
	}
	return wf, true
}

// usableVersion 是这个人能运行的正式版本；0 表示不能运行。
func usableVersion(v viewer, wf *store.Workflow) int {
	if canEditWorkflow(wf, v.user.ID) {
		return wf.PublishedVersion
	}
	if wf.SharedVersion > 0 && v.inScope(wf.Scope) {
		return wf.SharedVersion
	}
	return 0
}

type workflowView struct {
	*store.Workflow
	CanEdit bool `json:"can_edit"`
	// IsOwner 为真才能发布、管理密钥和触发器、对外开放、转让和删除。
	IsOwner bool `json:"is_owner"`
	// Offered 表示所有者想把它转给当前用户。
	Offered bool `json:"offered,omitempty"`
	// RunVersion 是点「运行」时用的版本。
	RunVersion  int                `json:"run_version"`
	Fields      []workflow.Field   `json:"fields,omitempty"`
	Opening     string             `json:"opening,omitempty"`
	Suggestions []string           `json:"suggestions,omitempty"`
	FollowUp    bool               `json:"follow_up,omitempty"`
	Problems    []workflow.Problem `json:"problems,omitempty"`
}

// viewWorkflow 去掉使用者不该看到的内容：流程本身、共享范围和申请状态只给所有者。
func viewWorkflow(v viewer, wf *store.Workflow, full bool) workflowView {
	out := *wf
	view := workflowView{Workflow: &out, CanEdit: canEditWorkflow(wf, v.user.ID), IsOwner: wf.OwnerID == v.user.ID, Offered: wf.PendingOwner == v.user.ID, RunVersion: usableVersion(v, wf)}
	if !view.CanEdit {
		out.Scope, out.PendingScope, out.PendingVersion, out.ShareNote = store.Scope{}, nil, 0, ""
		out.PublishedVersion, out.Revision, out.DraftEditor = 0, 0, ""
	}
	if !full || !view.CanEdit {
		out.Draft, out.Layout = nil, nil
	}
	return view
}

func (s *Server) handleWorkflowList(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.Workflows(r.Context(), currentUser(r).ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	v, out := viewerOf(r), []workflowView{}
	for _, wf := range list {
		if canEditWorkflow(wf, v.user.ID) || wf.PendingOwner == v.user.ID || usableVersion(v, wf) > 0 {
			out = append(out, viewWorkflow(v, wf, false))
		}
	}
	p, err := s.workflowPolicy(r.Context())
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workflows": out, "can_create": v.inScope(p.Creators)})
}

type workflowInput struct {
	// Mode 只在新建时有效。
	Mode        string          `json:"mode"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Draft       json.RawMessage `json:"draft"`
	Layout      json.RawMessage `json:"layout"`
	Revision    int64           `json:"revision"`
}

// clean 只检查能不能存；流程写没写完不管。
func (in *workflowInput) clean() string {
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	if in.Name == "" || len([]rune(in.Name)) > 128 {
		return "名称要在 1–128 个字之间"
	}
	if len([]rune(in.Description)) > 1024 {
		return "说明最长 1024 个字"
	}
	if in.Mode != "" && in.Mode != store.WorkflowModeFlow && in.Mode != store.WorkflowModeChat {
		return "mode 只能是 workflow 或 chat"
	}
	for _, f := range []*json.RawMessage{&in.Draft, &in.Layout} {
		var object map[string]json.RawMessage
		if len(*f) > workflow.MaxSpecBytes || json.Unmarshal(*f, &object) != nil || object == nil {
			return "流程和布局必须是 JSON 对象，且不超过 256 KiB"
		}
		*f = compactJSON(*f)
	}
	return ""
}

func (s *Server) handleWorkflowCreate(w http.ResponseWriter, r *http.Request) {
	var in workflowInput
	if !readJSONLimit(w, r, &in, 1<<20) {
		return
	}
	if !s.canCreateWorkflow(w, r) {
		return
	}
	if in.Mode == "" {
		in.Mode = store.WorkflowModeFlow
	}
	if in.Draft == nil {
		in.Draft = json.RawMessage(emptyWorkflow)
	}
	if in.Layout == nil {
		in.Layout = json.RawMessage(`{}`)
	}
	if msg := in.clean(); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	wf, err := s.store.CreateWorkflow(r.Context(), store.Workflow{OwnerID: currentUser(r).ID, Mode: in.Mode, Name: in.Name, Description: in.Description, Draft: in.Draft, Layout: in.Layout})
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.create", strconv.FormatInt(wf.ID, 10), map[string]any{"name": wf.Name})
	writeJSON(w, http.StatusCreated, s.fullWorkflow(viewerOf(r), wf))
}

// fullWorkflow 给所有者看的完整定义，带上草稿现有的问题。
func (s *Server) fullWorkflow(v viewer, wf *store.Workflow) workflowView {
	view := viewWorkflow(v, wf, true)
	var problems workflow.ValidationError
	spec, err := workflow.Parse(wf.Draft)
	if spec != nil {
		start := spec.Start()
		view.Fields, view.Opening, view.Suggestions, view.FollowUp = start.Fields, start.Opening, start.Suggestions, start.FollowUp != nil
	}
	if errors.As(err, &problems) {
		view.Problems = problems
	} else if err == nil {
		view.Problems = s.runtimeProblems(spec)
	}
	return view
}

func (s *Server) handleWorkflowGet(w http.ResponseWriter, r *http.Request) {
	wf, err := s.store.Workflow(r.Context(), runtimeID(r, "id"))
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	v := viewerOf(r)
	if canEditWorkflow(wf, v.user.ID) {
		writeJSON(w, http.StatusOK, s.fullWorkflow(v, wf))
		return
	}
	view := viewWorkflow(v, wf, true)
	if view.RunVersion == 0 {
		s.workflowError(w, r, store.ErrNotFound)
		return
	}
	version, err := s.store.WorkflowVersion(r.Context(), wf.ID, view.RunVersion)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	spec, err := workflow.Parse(version.Spec)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	start := spec.Start()
	view.Fields, view.Opening, view.Suggestions, view.FollowUp = start.Fields, start.Opening, start.Suggestions, start.FollowUp != nil
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleWorkflowSave(w http.ResponseWriter, r *http.Request) {
	var in workflowInput
	if !readJSONLimit(w, r, &in, 1<<20) {
		return
	}
	if msg := in.clean(); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	id := runtimeID(r, "id")
	wf, ok := s.editableWorkflow(w, r)
	if !ok {
		return
	}
	wf.Name, wf.Description, wf.Draft, wf.Layout, wf.Revision = in.Name, in.Description, in.Draft, in.Layout, in.Revision
	err := s.store.SaveWorkflow(r.Context(), wf, currentUser(r).ID)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "草稿已在别处修改，请刷新后再保存")
		return
	}
	if err == nil {
		if wf, err = s.store.Workflow(r.Context(), id); err == nil {
			wf.Revision = in.Revision + 1 // 重新读取前别人可能又存了一次，版本号只认自己这次的，下次保存才会发现冲突
		}
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.fullWorkflow(viewerOf(r), wf))
}

func (s *Server) handleWorkflowDelete(w http.ResponseWriter, r *http.Request) {
	id := runtimeID(r, "id")
	err := s.store.DeleteWorkflow(r.Context(), id, currentUser(r).ID)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "还有未结束的运行，请先取消")
		return
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.delete", strconv.FormatInt(id, 10), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleWorkflowPublish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Revision int64  `json:"revision"`
		Note     string `json:"note"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if len([]rune(in.Note)) > 512 {
		writeErr(w, http.StatusBadRequest, "版本说明最长 512 个字")
		return
	}
	wf, ok := s.ownWorkflow(w, r)
	if !ok {
		return
	}
	if wf.Revision != in.Revision {
		writeErr(w, http.StatusConflict, "草稿已在别处修改，请刷新后再发布")
		return
	}
	spec, err := workflow.Parse(wf.Draft)
	if err == nil {
		err = s.checkWorkflowSecrets(r.Context(), wf.ID, spec)
	}
	if err == nil {
		if problems := s.runtimeProblems(spec); problems != nil {
			err = problems
		}
	}
	version := 0
	if err == nil {
		version, err = s.store.PublishWorkflow(r.Context(), wf.ID, wf.OwnerID, in.Revision, strings.TrimSpace(in.Note))
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.publish", strconv.FormatInt(wf.ID, 10), map[string]any{"version": version})
	writeJSON(w, http.StatusOK, map[string]int{"version": version})
}

func (s *Server) checkWorkflowSecrets(ctx context.Context, id int64, spec *workflow.Spec) error {
	names := spec.Secrets()
	if len(names) == 0 {
		return nil
	}
	saved := map[string]string{}
	if id > 0 {
		var err error
		if saved, err = s.workflowSecretValues(ctx, id); err != nil {
			return err
		}
	}
	var problems workflow.ValidationError
	for _, name := range names {
		if _, ok := saved[name]; !ok {
			problems = append(problems, workflow.Problem{Field: "secret." + name, Message: "还没有设置这个密钥"})
		}
	}
	if problems != nil {
		return problems
	}
	return nil
}

func (s *Server) handleWorkflowVersions(w http.ResponseWriter, r *http.Request) {
	wf, ok := s.editableWorkflow(w, r)
	if !ok {
		return
	}
	list, err := s.store.WorkflowVersions(r.Context(), wf.ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": list})
}

func (s *Server) handleWorkflowVersion(w http.ResponseWriter, r *http.Request) {
	wf, ok := s.editableWorkflow(w, r)
	if !ok {
		return
	}
	v, err := s.store.WorkflowVersion(r.Context(), wf.ID, int(runtimeID(r, "version")))
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) handleWorkflowStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Inputs json.RawMessage `json:"inputs"`
		// Draft 为真时试运行草稿，只有所有者可以。
		Draft          bool   `json:"draft"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if !readJSONLimit(w, r, &in, 2<<20) {
		return
	}
	wf, err := s.store.Workflow(r.Context(), runtimeID(r, "id"))
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	v := viewerOf(r)
	run := store.WorkflowRun{WorkflowID: wf.ID, Inputs: in.Inputs, IdempotencyKey: in.IdempotencyKey, Source: store.WorkflowSourceWeb}
	if in.Draft && canEditWorkflow(wf, v.user.ID) {
		run.Spec, run.Source = wf.Draft, store.WorkflowSourceDebug
	} else {
		run.Version = usableVersion(v, wf)
		if in.Draft || run.Version == 0 {
			if canEditWorkflow(wf, v.user.ID) {
				writeErr(w, http.StatusConflict, "还没有发布过版本")
				return
			}
			s.workflowError(w, r, store.ErrNotFound)
			return
		}
		version, err := s.store.WorkflowVersion(r.Context(), wf.ID, run.Version)
		if err != nil {
			s.workflowError(w, r, err)
			return
		}
		run.Spec = version.Spec
	}
	s.startWorkflow(w, r, run)
}

func (s *Server) handleWorkflowDebug(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node  string                     `json:"node"`
		Mocks map[string]json.RawMessage `json:"mocks"`
	}
	if !readJSONLimit(w, r, &in, 2<<20) {
		return
	}
	wf, ok := s.editableWorkflow(w, r)
	if !ok {
		return
	}
	spec, inputs, mocks, err := workflow.DebugNode(wf.Draft, in.Node, in.Mocks)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.startWorkflow(w, r, store.WorkflowRun{WorkflowID: wf.ID, Spec: spec, Inputs: inputs, Mocks: mocks, Source: store.WorkflowSourceDebug})
}

func (s *Server) handleWorkflowRuns(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	number := func(name string) int64 { n, _ := strconv.ParseInt(q.Get(name), 10, 64); return n }
	limit := int(number("limit"))
	if limit < 1 || limit > 100 {
		limit = 30
	}
	runs, err := s.store.WorkflowRuns(r.Context(), currentUser(r).ID, number("workflow_id"), q.Get("status"), number("before"), limit)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

// ---- 密钥 ----

func (s *Server) workflowSecretValues(ctx context.Context, id int64) (map[string]string, error) {
	list, err := s.store.WorkflowSecrets(ctx, id)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, v := range list {
		plain, err := s.box.Open(v.ValueEnc)
		if err != nil {
			return nil, errors.New("密钥 " + v.Name + " 解密失败，主密钥可能已更换")
		}
		out[v.Name] = string(plain)
	}
	return out, nil
}

func (s *Server) handleWorkflowSecrets(w http.ResponseWriter, r *http.Request) {
	wf, ok := s.editableWorkflow(w, r)
	if !ok {
		return
	}
	list, err := s.store.WorkflowSecrets(r.Context(), wf.ID)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"secrets": list})
}

func (s *Server) handleWorkflowSecretSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Value string `json:"value"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	name := r.PathValue("name")
	if !workflowSecretName.MatchString(name) || in.Value == "" || len(in.Value) > 8000 {
		writeErr(w, http.StatusBadRequest, "名称只含字母、数字、下划线和连字符，最长 64；值不能为空，最长 8000 字节")
		return
	}
	sealed, err := s.box.Seal([]byte(in.Value))
	if err == nil {
		err = s.store.SaveWorkflowSecret(r.Context(), runtimeID(r, "id"), currentUser(r).ID, store.WorkflowSecret{Name: name, ValueEnc: sealed, Hint: secret.Hint(in.Value)})
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.secret.save", r.PathValue("id"), map[string]any{"name": name})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleWorkflowSecretDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteWorkflowSecret(r.Context(), runtimeID(r, "id"), currentUser(r).ID, r.PathValue("name")); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.secret.delete", r.PathValue("id"), map[string]any{"name": r.PathValue("name")})
	w.WriteHeader(http.StatusNoContent)
}

// ---- 共享 ----

func (s *Server) handleWorkflowShare(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Version int         `json:"version"`
		Scope   store.Scope `json:"scope"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	sc := in.Scope.Normalize()
	if !sc.All && len(sc.Departments)+len(sc.Roles)+len(sc.Users) == 0 {
		writeErr(w, http.StatusBadRequest, "请选择共享给谁")
		return
	}
	if err := s.store.RequestWorkflowShare(r.Context(), runtimeID(r, "id"), currentUser(r).ID, in.Version, sc); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.share.request", r.PathValue("id"), map[string]any{"version": in.Version, "scope": sc})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleWorkflowUnshare(w http.ResponseWriter, r *http.Request) {
	if err := s.store.StopWorkflowShare(r.Context(), runtimeID(r, "id"), currentUser(r).ID); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.share.stop", r.PathValue("id"), nil)
	w.WriteHeader(http.StatusNoContent)
}

// handleWorkflowShares 列出待批准的共享，带上申请的版本和现在共享着的版本，方便对比。
func (s *Server) handleWorkflowShares(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.PendingWorkflowShares(r.Context())
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	type item struct {
		*store.Workflow
		Spec    json.RawMessage `json:"spec"`
		Current json.RawMessage `json:"current,omitempty"`
	}
	out := []item{}
	for _, wf := range list {
		v, err := s.store.WorkflowVersion(r.Context(), wf.ID, wf.PendingVersion)
		if err != nil {
			s.workflowError(w, r, err)
			return
		}
		one := item{Workflow: wf, Spec: v.Spec}
		wf.Draft, wf.Layout = nil, nil // 草稿是所有者还没公开的内容
		if wf.SharedVersion > 0 {
			current, err := s.store.WorkflowVersion(r.Context(), wf.ID, wf.SharedVersion)
			if err != nil {
				s.workflowError(w, r, err)
				return
			}
			one.Current = current.Spec
		}
		out = append(out, one)
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": out})
}

func (s *Server) handleWorkflowShareResolve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Version int         `json:"version"`
		Scope   store.Scope `json:"scope"`
		Approve bool        `json:"approve"`
		Note    string      `json:"note"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if len([]rune(in.Note)) > 1024 {
		writeErr(w, http.StatusBadRequest, "说明最长 1024 个字")
		return
	}
	err := s.store.ResolveWorkflowShare(r.Context(), runtimeID(r, "id"), in.Version, in.Scope, in.Approve, in.Note)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "申请已变化或已处理，请刷新")
		return
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.share.resolve", r.PathValue("id"), map[string]any{"version": in.Version, "scope": in.Scope, "approve": in.Approve})
	w.WriteHeader(http.StatusNoContent)
}
