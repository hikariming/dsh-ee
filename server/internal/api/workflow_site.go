package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/embed"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
	"github.com/hikariming/dsh-ee/server/internal/workflow"
)

// 免登录网页（docs/workflow-engine.md §14）：任何拿到地址的人都能用，花的是所有者的额度，用的是所有者的权限。
// 所以要管理员批准，固定在批准的版本，有频率和每日上限；访客只看得到自己的对话和最终结果，看不到节点、模型和报错细节。

const (
	siteDefaultLimit = 500
	siteMaxLimit     = 100_000
	sitePerIP        = 20  // 每个 IP 每分钟发起的运行数，上传另算
	sitePerSite      = 120 // 每个网页每分钟发起的运行数
	siteFailed       = "运行失败，请稍后再试"
)

// 访客标识由浏览器随机生成，等于这个访客的凭据，不能短到能猜。
var siteVisitor = regexp.MustCompile(`^[A-Za-z0-9_-]{22,64}$`)

type siteCall struct {
	*Server
	site *store.WorkflowSite
	wf   *store.Workflow
	spec *workflow.Spec
	raw  json.RawMessage
	user string
}

func (s *Server) sitePublic(h func(*siteCall, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.workflowAvailable(w) {
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		c := &siteCall{Server: s}
		var err error
		if c.site, err = s.store.WorkflowSiteByToken(r.Context(), r.PathValue("token")); err == nil {
			c.wf, err = s.store.Workflow(r.Context(), c.site.WorkflowID)
		}
		if err == nil {
			c.raw, c.spec, err = s.callerSpec(r.Context(), workflowCaller{wf: c.wf, version: c.site.Version})
		}
		if notFound(err) {
			writeErr(w, http.StatusNotFound, "这个页面不存在或已关闭")
			return
		}
		if err != nil {
			s.internalErr(w, r, err)
			return
		}
		if !c.open(w, r) {
			return
		}
		if c.user != "" { // 登录的人按账号认，不看访客标识
			h(c, w, r)
			return
		}
		if visitor := r.Header.Get("X-Visitor"); visitor != "" {
			if !siteVisitor.MatchString(visitor) {
				writeErr(w, http.StatusBadRequest, "访客标识无效")
				return
			}
			c.user = "site:" + secret.Hash(visitor)
		}
		h(c, w, r)
	}
}

// open 判断这个人能不能打开网页。每个请求都检查，范围一改马上生效；要登录的网页顺便认出是谁。
func (c *siteCall) open(w http.ResponseWriter, r *http.Request) bool {
	if c.wf.Suspended {
		writeErr(w, http.StatusForbidden, "这个页面已被管理员停用")
		return false
	}
	if c.site.Access == store.SitePublic {
		p, err := c.workflowPolicy(r.Context())
		if err != nil {
			c.internalErr(w, r, err)
			return false
		}
		if !p.PublicSites {
			writeErr(w, http.StatusForbidden, "管理员关闭了免登录网页")
			return false
		}
		return true
	}
	u := c.sessionUser(r)
	if u == nil {
		writeErrCode(w, http.StatusUnauthorized, "site.login_required", nil, "要登录后才能打开")
		return false
	}
	access, err := c.store.UserAccess(r.Context(), u.ID)
	if err != nil {
		c.internalErr(w, r, err)
		return false
	}
	if c.site.Access != store.SiteOrg && !(viewer{user: u, access: access}).inScope(c.site.Scope) {
		writeErr(w, http.StatusForbidden, "这个页面没有开放给你，请联系提供方")
		return false
	}
	c.user = "user:" + formatID(u.ID)
	return true
}

func (s *Server) workflowSiteRoutes() []route {
	pub := func(pattern string, h func(*siteCall, http.ResponseWriter, *http.Request)) route {
		return route{pattern: pattern, h: s.sitePublic(h)}
	}
	// 下面这些要有访客标识，只能碰自己的内容。
	own := func(pattern string, h func(*siteCall, http.ResponseWriter, *http.Request)) route {
		return pub(pattern, func(c *siteCall, w http.ResponseWriter, r *http.Request) {
			if c.user == "" {
				writeErr(w, http.StatusBadRequest, "缺少访客标识")
				return
			}
			h(c, w, r)
		})
	}
	const base = "/api/public/workflow/{token}"
	return []route{
		pub("GET "+base, (*siteCall).info),
		pub("GET "+base+"/files/{key}", (*siteCall).download),
		own("POST "+base+"/files", (*siteCall).upload),
		own("POST "+base+"/run", (*siteCall).run),
		own("POST "+base+"/chat", (*siteCall).chat),
		own("GET "+base+"/runs/{id}/events", (*siteCall).events),
		own("POST "+base+"/runs/{id}/cancel", (*siteCall).cancel),
		own("GET "+base+"/conversations", (*siteCall).conversations),
		own("GET "+base+"/conversations/{conversation}", (*siteCall).messages),
		own("DELETE "+base+"/conversations/{conversation}", (*siteCall).remove),
		own("POST "+base+"/conversations/{conversation}/messages/{message}/feedback", (*siteCall).feedback),
		own("GET "+base+"/conversations/{conversation}/messages/{message}/suggested", (*siteCall).suggested),
	}
}

func init() {
	for _, r := range (&Server{}).workflowSiteRoutes() {
		agentExcluded[r.pattern] = "给没有账号的访客用的网页接口"
		demoSiteBlocked[r.pattern] = true
	}
}

func (c *siteCall) info(w http.ResponseWriter, _ *http.Request) {
	start := c.spec.Start()
	writeJSON(w, http.StatusOK, map[string]any{"name": c.wf.Name, "description": c.wf.Description, "mode": c.wf.Mode,
		"fields": start.Fields, "opening": start.Opening, "suggestions": start.Suggestions, "follow_up": start.FollowUp != nil})
}

func (c *siteCall) error(w http.ResponseWriter, r *http.Request, err error) {
	var invalid workflow.ValidationError
	switch {
	case errors.As(err, &invalid):
		writeErr(w, http.StatusBadRequest, invalid.Error())
	case notFound(err):
		writeErr(w, http.StatusNotFound, "内容不存在或已删除")
	case errors.Is(err, store.ErrWorkflowSuspended):
		writeErr(w, http.StatusForbidden, "这个页面已被管理员停用")
	case errors.Is(err, store.ErrWorkflowMoved):
		writeErr(w, http.StatusConflict, "请再试一次")
	case errors.Is(err, errChatBusy), errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "上一条还没有答完")
	case errors.Is(err, store.ErrWorkflowQueueFull):
		writeErr(w, http.StatusTooManyRequests, "现在使用的人太多，请稍后再试")
	case errors.Is(err, errWorkflowOwner):
		writeErr(w, http.StatusServiceUnavailable, "这个页面暂时不能用，请联系提供方")
	default:
		c.internalErr(w, r, err)
	}
}

// allow 检查频率；出错时拒绝，匿名入口不能因为限流坏了就敞开。
func (c *siteCall) allow(w http.ResponseWriter, r *http.Request, kind string, runs bool) bool {
	window := time.Now().UTC().Truncate(time.Minute)
	checks := []struct {
		key   string
		limit int
	}{{"site-" + kind + "-ip:" + secret.Hash(c.site.Token+c.clientIP(r)), sitePerIP}, {"site-" + kind + ":" + formatID(c.wf.ID), sitePerSite}}
	for _, x := range checks {
		got, err := c.store.TakeSharedRateLimit(r.Context(), x.key, window, time.Minute, x.limit)
		if err != nil {
			c.internalErr(w, r, err)
			return false
		}
		if !got.Allowed {
			w.Header().Set("Retry-After", "60")
			writeErr(w, http.StatusTooManyRequests, "操作太频繁，请一分钟后再试")
			return false
		}
	}
	if !runs {
		return true
	}
	n, err := c.store.WorkflowSiteRuns(r.Context(), c.wf.ID, c.wf.OwnerID, time.Now().UTC().Truncate(24*time.Hour))
	if err != nil {
		c.internalErr(w, r, err)
		return false
	}
	if n >= c.site.DailyLimit {
		writeErr(w, http.StatusTooManyRequests, "今天的使用次数已经用完，请明天再来")
		return false
	}
	return true
}

func siteFile(f *store.WorkflowFile) map[string]any {
	return map[string]any{"key": f.Key, "name": f.Name, "mime": f.Mime, "size": f.Size}
}

func (c *siteCall) upload(w http.ResponseWriter, r *http.Request) {
	if !c.allow(w, r, "upload", false) {
		return
	}
	if f, ok := c.readUploadedFile(w, r, c.wf.OwnerID); ok {
		writeJSON(w, http.StatusCreated, siteFile(f))
	}
}

// download 凭随机标识取文件：标识只出现在上传者的响应和运行结果里。
func (c *siteCall) download(w http.ResponseWriter, r *http.Request) {
	f, err := c.store.WorkflowFileByKey(r.Context(), r.PathValue("key"), c.wf.OwnerID)
	if err != nil {
		c.error(w, r, err)
		return
	}
	c.sendWorkflowFile(w, r, f.ID, c.wf.OwnerID)
}

func (c *siteCall) fileRefs(ctx context.Context, keys []string) ([]workflow.File, error) {
	if len(keys) > 10 {
		return nil, workflow.ValidationError{{Field: "files", Message: "最多 10 个文件"}}
	}
	out := []workflow.File{}
	for _, key := range keys {
		f, err := c.store.WorkflowFileByKey(ctx, key, c.wf.OwnerID)
		if notFound(err) {
			return nil, workflow.ValidationError{{Field: "files", Message: "没有上传过这个文件"}}
		}
		if err != nil {
			return nil, err
		}
		out = append(out, workflowFileRef(f))
	}
	return out, nil
}

// inputs 把文件字段里的标识换成文件引用。访客直接写内部编号会被拒绝，否则能读到所有者的其他文件。
func (c *siteCall) inputs(ctx context.Context, in map[string]any) (json.RawMessage, error) {
	if in == nil {
		in = map[string]any{}
	}
	in = startedInputs(c.spec, in)
	for _, f := range c.spec.Fields() {
		v := in[f.Name]
		if v == nil || f.Type != "file" && f.Type != "files" {
			if err := rejectFileRefs(f.Name, v); err != nil {
				return nil, err
			}
			continue
		}
		list, many := v.([]any)
		if !many {
			list = []any{v}
		}
		keys := []string{}
		for _, item := range list {
			m, _ := item.(map[string]any)
			key, _ := m["key"].(string)
			keys = append(keys, key)
		}
		refs, err := c.fileRefs(ctx, keys)
		switch {
		case err != nil:
			return nil, err
		case f.Type == "files":
			in[f.Name] = refs
		case len(refs) == 1:
			in[f.Name] = refs[0]
		default:
			return nil, workflow.ValidationError{{Field: f.Name, Message: "只能是一个文件"}}
		}
	}
	return json.Marshal(in)
}

func (c *siteCall) run(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Inputs map[string]any `json:"inputs"`
	}
	if !readJSONLimit(w, r, &in, 1<<20) {
		return
	}
	if c.wf.Mode != store.WorkflowModeFlow {
		writeErr(w, http.StatusBadRequest, "这是对话页面")
		return
	}
	if !c.allow(w, r, "run", true) {
		return
	}
	inputs, err := c.inputs(r.Context(), in.Inputs)
	var run *store.WorkflowRun
	if err == nil {
		run, err = c.enqueueWorkflow(r.Context(), store.WorkflowRun{OwnerID: c.wf.OwnerID, WorkflowID: c.wf.ID, Version: c.site.Version,
			Source: store.WorkflowSourceSite, EndUser: c.user, Spec: c.raw, Inputs: inputs})
	}
	if err != nil {
		c.error(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": run.ID})
}

func (c *siteCall) chat(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Conversation string         `json:"conversation_id"`
		Query        string         `json:"query"`
		Inputs       map[string]any `json:"inputs"`
		Files        []string       `json:"files"`
	}
	if !readJSONLimit(w, r, &in, 1<<20) {
		return
	}
	if !c.allow(w, r, "run", true) {
		return
	}
	inputs, err := c.inputs(r.Context(), in.Inputs)
	var files []workflow.File
	if err == nil {
		files, err = c.fileRefs(r.Context(), in.Files)
	}
	if err != nil {
		c.error(w, r, err)
		return
	}
	conv, m, err := c.sendChat(r.Context(), workflowCaller{wf: c.wf, owner: c.wf.OwnerID, endUser: c.user, source: store.WorkflowSourceSite, version: c.site.Version},
		chatInput{Query: in.Query, Inputs: inputs, Files: files, Conversation: in.Conversation})
	if err != nil {
		c.error(w, r, err)
		return
	}
	view, err := c.message(r.Context(), m)
	if err != nil {
		c.error(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"conversation": siteConversation(conv), "message": view})
}

func siteConversation(c *store.WorkflowConversation) map[string]any {
	return map[string]any{"id": c.PublicID, "title": c.Title, "draft": false, "updated_at": c.UpdatedAt}
}

// message 去掉报错细节，并把文件换成访客能下载的标识。
func (c *siteCall) message(ctx context.Context, m *store.WorkflowMessage) (map[string]any, error) {
	files, err := c.public(ctx, m.Files)
	if err != nil {
		return nil, err
	}
	fault := ""
	if m.Error != "" {
		fault = siteFailed
	}
	return map[string]any{"id": m.PublicID, "run_id": m.RunID, "query": m.Query, "files": files, "answer": m.Answer, "status": m.Status, "error": fault, "feedback": m.Feedback}, nil
}

// public 把 JSON 里的内部文件引用换成带标识的，不属于所有者的去掉。
func (c *siteCall) public(ctx context.Context, raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var v any
	if err := workflow.Decode(raw, &v); err != nil {
		return nil, err
	}
	var walk func(v any) (any, error)
	walk = func(v any) (any, error) {
		var err error
		switch v := v.(type) {
		case []any:
			for i := range v {
				if v[i], err = walk(v[i]); err != nil {
					return nil, err
				}
			}
		case map[string]any:
			if v["file_id"] != nil {
				ids, err := workflow.Files(v)
				if err != nil {
					return nil, nil
				}
				f, err := c.store.WorkflowFile(ctx, ids[0], c.wf.OwnerID)
				// 名称和大小也要对得上：流程解析访客写的文本，也能拼出一个只有编号的引用。
				if notFound(err) || err == nil && (v["name"] != f.Name || fmt.Sprint(v["size"]) != fmt.Sprint(f.Size)) {
					return nil, nil
				}
				if err != nil {
					return nil, err
				}
				return siteFile(f), nil
			}
			for k := range v {
				if v[k], err = walk(v[k]); err != nil {
					return nil, err
				}
			}
		}
		return v, nil
	}
	return walk(v)
}

func (c *siteCall) ownRun(r *http.Request) (*store.WorkflowRun, error) {
	run, err := c.store.WorkflowRun(r.Context(), runtimeID(r, "id"), c.wf.OwnerID)
	if err == nil && (run.WorkflowID != c.wf.ID || run.Source != store.WorkflowSourceSite || run.EndUser != c.user) {
		err = store.ErrNotFound
	}
	return run, err
}

func (c *siteCall) events(w http.ResponseWriter, r *http.Request) {
	run, err := c.ownRun(r)
	if err != nil {
		c.error(w, r, err)
		return
	}
	out := newEventStream(w)
	err = c.watchRun(r.Context(), run.ID, run.OwnerID, func(u runUpdate) error {
		switch {
		case u.node != nil:
			return nil
		case u.idle:
			return out.send("ping", struct{}{})
		case u.run != nil:
			outputs, err := c.public(r.Context(), u.run.Outputs)
			if err != nil {
				return err
			}
			fault := ""
			if u.run.Status == store.WorkflowFailed {
				fault = siteFailed
			}
			return out.send("done", map[string]any{"status": u.run.Status, "error": fault, "outputs": outputs})
		}
		return out.send("answer", map[string]any{"text": u.text, "replace": u.replace})
	})
	if err != nil && r.Context().Err() == nil {
		c.log.Info("公开页实时查看中断", "workflow_run", run.ID, "err", err)
	}
}

func (c *siteCall) cancel(w http.ResponseWriter, r *http.Request) {
	run, err := c.ownRun(r)
	if err == nil {
		err = c.stopWorkflow(r.Context(), run.ID, run.OwnerID)
	}
	if err != nil && !errors.Is(err, store.ErrConflict) { // 已经结束的也算成功
		c.error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *siteCall) conversations(w http.ResponseWriter, r *http.Request) {
	list, err := c.store.WorkflowConversations(r.Context(), c.wf.ID, c.wf.OwnerID, c.user, time.Time{}, 50)
	if err != nil {
		c.error(w, r, err)
		return
	}
	out := []any{}
	for _, one := range list {
		out = append(out, siteConversation(one))
	}
	writeJSON(w, http.StatusOK, map[string]any{"conversations": out})
}

func (c *siteCall) conversation(w http.ResponseWriter, r *http.Request) (*store.WorkflowConversation, bool) {
	conv, err := c.store.WorkflowConversation(r.Context(), r.PathValue("conversation"), c.wf.ID, c.wf.OwnerID, c.user)
	if err != nil {
		c.error(w, r, err)
	}
	return conv, err == nil
}

func (c *siteCall) messages(w http.ResponseWriter, r *http.Request) {
	conv, ok := c.conversation(w, r)
	if !ok {
		return
	}
	list, err := c.conversationMessages(r.Context(), conv, 0, 200)
	out := []any{}
	for _, m := range list {
		var view map[string]any
		if view, err = c.message(r.Context(), m); err != nil {
			break
		}
		out = append(out, view)
	}
	if err != nil {
		c.error(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": out})
}

func (c *siteCall) remove(w http.ResponseWriter, r *http.Request) {
	conv, ok := c.conversation(w, r)
	if !ok {
		return
	}
	if err := c.store.DeleteWorkflowConversation(r.Context(), conv.ID); err != nil {
		c.error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *siteCall) ownMessage(w http.ResponseWriter, r *http.Request) (*store.WorkflowConversation, *store.WorkflowMessage, bool) {
	conv, ok := c.conversation(w, r)
	if !ok {
		return nil, nil, false
	}
	m, owner, err := c.store.WorkflowMessage(r.Context(), r.PathValue("message"))
	if err == nil && owner != conv.ID {
		err = store.ErrNotFound
	}
	if err != nil {
		c.error(w, r, err)
	}
	return conv, m, err == nil
}

func (c *siteCall) feedback(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Rating string `json:"rating"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !slices.Contains([]string{"", "like", "dislike"}, in.Rating) {
		writeErr(w, http.StatusBadRequest, "rating 只能是 like、dislike 或空")
		return
	}
	_, m, ok := c.ownMessage(w, r)
	if !ok {
		return
	}
	if err := c.store.SetWorkflowFeedback(r.Context(), m.ID, in.Rating); err != nil {
		c.error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// suggested 会调用一次模型，但结果会存下来：每条回答最多一次，数量受发消息的上限约束。
func (c *siteCall) suggested(w http.ResponseWriter, r *http.Request) {
	conv, m, ok := c.ownMessage(w, r)
	if ok && c.allow(w, r, "suggested", false) { // 生成失败时不会存，反复请求要限频
		writeJSON(w, http.StatusOK, map[string]any{"questions": c.suggest(r.Context(), conv, m)})
	}
}

// siteAncestors 是批准过可以嵌入这个公开页的网站；不是公开页时返回空。
func (s *Server) siteAncestors(r *http.Request) []string {
	token, ok := strings.CutPrefix(r.URL.Path, "/w/")
	if !ok || token == "" || strings.Contains(token, "/") || !s.workflowEnabled() {
		return nil
	}
	site, err := s.store.WorkflowSiteByToken(r.Context(), token)
	if err != nil {
		return nil
	}
	return site.Origins
}

// ---- 开通和审批 ----

func (s *Server) handleWorkflowSite(w http.ResponseWriter, r *http.Request) {
	wf, ok := s.ownWorkflow(w, r)
	if !ok {
		return
	}
	site, err := s.store.WorkflowSite(r.Context(), wf.ID)
	if err != nil && !notFound(err) {
		s.workflowError(w, r, err)
		return
	}
	out := map[string]any{"site": nil}
	if err == nil {
		out["site"] = site
		out["url"] = strings.TrimSuffix(s.publicBase(r), "/") + "/w/" + site.Token
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleWorkflowSiteRequest(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Version    int      `json:"version"`
		Origins    []string `json:"origins"`
		DailyLimit int      `json:"daily_limit"`
		// Access 不填时是免登录。
		Access string      `json:"access"`
		Scope  store.Scope `json:"scope"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	wf, ok := s.ownWorkflow(w, r)
	if !ok {
		return
	}
	if in.DailyLimit == 0 {
		in.DailyLimit = siteDefaultLimit
	}
	if in.DailyLimit < 1 || in.DailyLimit > siteMaxLimit || len(in.Origins) > 20 {
		writeErr(w, http.StatusBadRequest, "每日次数要在 1–100000 之间，允许嵌入的网站最多 20 个")
		return
	}
	if in.Access == "" {
		in.Access = store.SitePublic
	}
	in.Scope = in.Scope.Normalize()
	switch in.Access {
	case store.SitePublic:
		p, err := s.workflowPolicy(r.Context())
		if err != nil {
			s.workflowError(w, r, err)
			return
		}
		if !p.PublicSites {
			writeErr(w, http.StatusForbidden, "管理员关闭了免登录网页，请改成登录后可见")
			return
		}
	case store.SiteOrg, store.SiteScope:
		if sc := in.Scope; in.Access == store.SiteScope && !sc.All && len(sc.Departments)+len(sc.Roles)+len(sc.Users) == 0 {
			writeErr(w, http.StatusBadRequest, "请选择谁能打开")
			return
		}
		if len(in.Origins) > 0 { // 别的网站里的 iframe 带不上登录状态
			writeErr(w, http.StatusBadRequest, "要登录的网页不能嵌入别的网站")
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, "access 只能是 public、org 或 scope")
		return
	}
	if in.Access != store.SiteScope {
		in.Scope = store.Scope{}.Normalize()
	}
	origins := []string{}
	for _, raw := range in.Origins {
		origin, err := embed.NormalizeOrigin(raw)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "网站地址 "+raw+" 不对："+err.Error())
			return
		}
		origins = append(origins, origin)
	}
	version, err := s.store.WorkflowVersion(r.Context(), wf.ID, in.Version)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	spec, err := workflow.Parse(version.Spec)
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	human := false
	spec.Each(func(n *workflow.Node) { human = human || n.Type == workflow.TypeHuman })
	if human {
		writeErr(w, http.StatusBadRequest, "流程里有人工节点，访客没法处理，不能做成公开网页")
		return
	}
	if _, subs := spec.Writes(); len(subs) > 0 {
		writeErr(w, http.StatusBadRequest, "公开网页固定在管理员批准的内容，而它调用的其他工作流以后还会变。请把那部分合并进来再申请")
		return
	}
	if err := s.store.RequestWorkflowSite(r.Context(), wf.OwnerID, store.WorkflowSite{WorkflowID: wf.ID, Token: secret.Token(), PendingVersion: in.Version, PendingOrigins: origins, PendingLimit: in.DailyLimit, PendingAccess: in.Access, PendingScope: in.Scope}); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.site.request", formatID(wf.ID), map[string]any{"version": in.Version, "origins": origins, "daily_limit": in.DailyLimit, "access": in.Access, "scope": in.Scope})
	s.handleWorkflowSite(w, r)
}

func (s *Server) handleWorkflowSiteClose(w http.ResponseWriter, r *http.Request) {
	id := runtimeID(r, "id")
	if err := s.store.DeleteWorkflowSite(r.Context(), id, currentUser(r).ID); err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.site.close", formatID(id), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleWorkflowSites(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.PendingWorkflowSites(r.Context())
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	type item struct {
		*store.WorkflowSite
		Name      string          `json:"name"`
		OwnerName string          `json:"owner_name"`
		Mode      string          `json:"mode"`
		Spec      json.RawMessage `json:"spec"`
		Current   json.RawMessage `json:"current,omitempty"`
	}
	out := []item{}
	for _, site := range list {
		wf, err := s.store.Workflow(r.Context(), site.WorkflowID)
		if err != nil {
			s.workflowError(w, r, err)
			return
		}
		one := item{WorkflowSite: site, Name: wf.Name, OwnerName: wf.OwnerName, Mode: wf.Mode}
		for version, to := range map[int]*json.RawMessage{site.Version: &one.Current, site.PendingVersion: &one.Spec} {
			if version == 0 {
				continue
			}
			v, err := s.store.WorkflowVersion(r.Context(), wf.ID, version)
			if err != nil {
				s.workflowError(w, r, err)
				return
			}
			*to = v.Spec
		}
		if one.Spec == nil { // 申请的就是现在这个版本
			one.Spec = one.Current
		}
		out = append(out, one)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sites": out})
}

func (s *Server) handleWorkflowSiteResolve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PendingVersion int       `json:"pending_version"`
		UpdatedAt      time.Time `json:"updated_at"`
		Approve        bool      `json:"approve"`
		Note           string    `json:"note"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if len([]rune(in.Note)) > 1024 || in.PendingVersion <= 0 {
		writeErr(w, http.StatusBadRequest, "申请无效，或说明超过 1024 个字")
		return
	}
	id := runtimeID(r, "id")
	err := s.store.ResolveWorkflowSite(r.Context(), &store.WorkflowSite{WorkflowID: id, PendingVersion: in.PendingVersion, UpdatedAt: in.UpdatedAt}, in.Approve, in.Note)
	if errors.Is(err, store.ErrConflict) {
		writeErr(w, http.StatusConflict, "申请已变化或已处理，请刷新")
		return
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	s.audit(r, "workflow.site.resolve", strconv.FormatInt(id, 10), map[string]any{"version": in.PendingVersion, "approve": in.Approve})
	w.WriteHeader(http.StatusNoContent)
}
