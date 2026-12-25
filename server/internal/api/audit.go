package api

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 审计动作。前端按动作名翻译（audit.actions.*），新增动作时两边一起加。
const (
	auditLogin          = "auth.login"
	auditLoginFailed    = "auth.login_failed"
	auditPasswordChange = "auth.password_change"
	// 管理员导出审计记录：导出本身也属于审计动作，便于事后回答「谁在何时导出了什么范围」。
	auditExport          = "audit.export"
	auditMFAEnable       = "auth.mfa_enable"
	auditMFADisable      = "auth.mfa_disable"
	auditMFAReset        = "auth.mfa_reset"
	auditScimTokenCreate = "scim.token_create"
	auditScimTokenRevoke = "scim.token_revoke"
	auditScimGroupCreate = "scim.group_create"
	auditScimGroupUpdate = "scim.group_update"
	auditScimGroupDelete = "scim.group_delete"

	// 跨站嵌入 v1（embed.go）：签发一次性 code、撤销 ee_emb_ 会话、拒绝来源/应用等
	auditEmbedCreate = "embed.session_create"
	auditEmbedRevoke = "embed.revoke"
	auditEmbedDeny   = "embed.deny"

	auditUserCreate = "user.create"
	auditUserUpdate = "user.update"
	auditUserRoles  = "user.roles"
	auditUserQuota  = "user.quota"
	// 访问评审：创建快照、逐项保留 / 撤销、关闭。
	auditAccessReviewCreate = "access_review.create"
	auditAccessReviewDecide = "access_review.decide"
	auditAccessReviewClose  = "access_review.close"
	// 登录 / 目录同步时组映射会造成互斥角色，跳过了冲突的映射角色（admin_policy.go syncedRoles）
	auditUserRolesMappingDropped = "user.roles_mapping_dropped"

	auditRoleCreate       = "role.create"
	auditRoleUpdate       = "role.update"
	auditRoleDelete       = "role.delete"
	auditPermissionCreate = "permission.create"
	auditPermissionDelete = "permission.delete"
	auditMenuChange       = "menu.change"

	auditProviderCreate = "provider.create"
	auditProviderUpdate = "provider.update"
	auditProviderDelete = "provider.delete"
	auditModelChange    = "model.change"
	auditKeyCreate      = "key.create"
	auditKeyRevoke      = "key.revoke"

	auditSettingsUpdate = "settings.update"
	auditBrandUpdate    = "brand.update"
	auditLDAPUpdate     = "ldap.update"
	auditLDAPSync       = "ldap.sync"
	auditOIDCUpdate     = "oidc.update"
	auditOIDCBind       = "oidc.bind"
	auditFeishuSync     = "oidc.feishu_sync"
	auditDingTalkSync   = "oidc.dingtalk_sync"
	auditIdentityLink   = "oidc.identity_link"
	auditIdentityUnlink = "oidc.identity_unlink"

	auditPackagePublish         = "package.publish"
	auditPackageStatus          = "package.status"
	auditPackageEdit            = "package.edit"
	auditReviewApprove          = "review.approve"
	auditReviewReject           = "review.reject"
	auditImportRequest          = "package.import_request"
	auditUpstreamSync           = "upstream.sync"
	auditUpstreamImport         = "upstream.import"
	auditUpstreamExport         = "upstream.export"
	auditAssetCreate            = "asset.create"
	auditAssetVersion           = "asset.version"
	auditAssetEdit              = "asset.edit"
	auditAssetDelete            = "asset.delete"
	auditScopeRequest           = "asset.scope_request"
	auditConnTool               = "connection.tool"
	auditSharedCredentialSet    = "connection.shared_credential_set"
	auditSharedCredentialDelete = "connection.shared_credential_delete"
	auditCredentialSet          = "connection.credential_set"
	auditCredentialDelete       = "connection.credential_delete"
	auditCredentialRevoke       = "connection.credential_revoke"
	auditEEJWTRotate            = "connection.ee_jwt_rotate"
	auditAppDataInsert          = "app_data.insert"
	auditAppDataUpdate          = "app_data.update"
	auditAppDataDelete          = "app_data.delete"
	auditAppDataExport          = "app_data.export"
	auditDataUpload             = "data.upload"
	auditDataDrop               = "data.drop"
	auditDataSetCreate          = "data.dataset_create"
	auditDataSetUpdate          = "data.dataset_update"
	auditDataSetDelete          = "data.dataset_delete"
	auditConnRequest            = "connection.request"
	auditAccessRequest          = "access.request"
	auditAppExport              = "app.export"
	auditAppImport              = "app.import"
	auditConnectPublish         = "connect.publish"
	auditDshReleaseMirrorFailed = "dsh_release.mirror_failed"
	auditDshReleaseCheck        = "dsh_release.check"
	auditDshReleaseImport       = "dsh_release.import"
	auditDshReleaseMirror       = "dsh_release.mirror"
	auditDshReleaseRecommend    = "dsh_release.recommend"
	auditDshReleasePush         = "dsh_release.push"
	auditDshReleaseDelete       = "dsh_release.delete"

	// 刷新令牌（refresh.go）：轮换成功、检测到旧令牌复用（后者会吊销整族，高危）
	auditTokenRefresh      = "token.refresh"
	auditTokenRefreshReuse = "token.refresh_reuse"

	auditNpmTokenCreate = "npm_token.create"
	auditNpmTokenRevoke = "npm_token.revoke"

	// 统一令牌（tokens.go）与 API 客户端（clients.go，client_credentials）
	auditTokenIssue = "token.issue"
	// API 客户端注册：client.create 创建 / client.revoke 禁用（docs/token-lifecycle.md）
	auditAPIClientCreate = "client.create"
	auditAPIClientRevoke = "client.revoke"
	// DeepSeek 文件/工具代理（deepseek_tools.go）：文件属于上游共享账号，上传/删除/列出
	// 记录操作人与 file_id（只记 id，不记文件名/内容），便于事后追溯。
	auditFilesUpload = "files.upload"
	auditFilesDelete = "files.delete"
	auditFilesList   = "files.list"

	// 团队对话里的附件传递（runtime_chat_uploads.go）：个人对话的附件和消息内容一样不审计，
	// 但团队对话的附件是部门共享文件，事后要能回答谁在何时上传/删除了哪个文件。
	// 只记元数据（文件名、大小、格式），不记文件内容和磁盘路径。
	auditRuntimeChatUpload       = "runtime.chat.upload"
	auditRuntimeChatUploadDelete = "runtime.chat.upload_delete"
	// 云任务产物（runtime.go handleRuntimeArtifacts）：列表 / 下载是读操作，但团队文件库对部门成员开放，
	// 事后要能回答谁看过、下载了哪一轮的哪个文件。只记来源、归属与文件 id / 名字，不记内容、路径或 storage key。
	auditRuntimeArtifactList     = "runtime.artifact.list"
	auditRuntimeArtifactDownload = "runtime.artifact.download"
)

// audit 以当前登录用户的身份记一条操作。写失败只记日志，不影响请求本身。
func (s *Server) audit(r *http.Request, action, target string, detail map[string]any) {
	s.auditAs(r, currentUser(r), action, target, detail)
}

// auditAs 指定操作人（npm 令牌、登录这类没有会话的请求）；u 为 nil 表示匿名。
func (s *Server) auditAs(r *http.Request, u *store.User, action, target string, detail map[string]any) {
	a := &store.AuditLog{Action: action, Target: target, Detail: detail, IP: s.clientIP(r)}
	if info, ok := agentFrom(r.Context()); ok {
		// 经 Agent 的操作：来源记 agent，并带上是哪个工具调的
		a.Via, a.Client = "agent", info.Principal.Client
		if info.Principal.TokenID > 0 {
			a.TokenID = &info.Principal.TokenID
		}
		a.Detail = map[string]any{"tool": info.Tool}
		for k, v := range detail {
			a.Detail[k] = v
		}
	} else if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		if p, err := s.resolveBearer(r.Context(), token, s.clientIP(r), r.Header.Get("X-DshEE-Client"), r.Header.Get("X-DshEE-Host")); err == nil {
			a.Via = "token"
			a.Client = p.Client
			if p.TokenID > 0 {
				a.TokenID = &p.TokenID
			}
		}
	}
	if u != nil {
		id := u.ID
		a.ActorID, a.ActorName = &id, u.Username
	}
	// 请求可能已经结束（客户端断开），记录不随之取消
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	if err := s.store.InsertAudit(ctx, a); err != nil {
		s.log.Warn("写审计日志失败", "action", action, "err", err)
	}
}

// auditToken 记录经协议面令牌发起的操作（/v1 没有会话中间件，principal 已由 handler 解析）：
// 直接写操作人与令牌信息，不再按 Authorization 二次解析。写失败只记日志，不影响请求。
func (s *Server) auditToken(r *http.Request, p *Principal, action, target string, detail map[string]any) {
	a := &store.AuditLog{Action: action, Target: target, Detail: detail, IP: s.clientIP(r), Via: "token"}
	if p != nil {
		if p.User != nil {
			id := p.User.ID
			a.ActorID, a.ActorName = &id, p.User.Username
		}
		if p.TokenID > 0 {
			a.TokenID = &p.TokenID
		}
		a.Client = p.Client
	}
	// 请求可能已经结束（客户端断开），记录不随之取消
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	if err := s.store.InsertAudit(ctx, a); err != nil {
		s.log.Warn("写审计日志失败", "action", action, "err", err)
	}
}

// auditSystem 记录后台任务（如目录同步）的操作，没有请求。
func (s *Server) auditSystem(ctx context.Context, action, target string, detail map[string]any) {
	if err := s.store.InsertAudit(context.WithoutCancel(ctx), &store.AuditLog{Action: action, Target: target, Detail: detail, Via: "system"}); err != nil {
		s.log.Warn("写审计日志失败", "action", action, "err", err)
	}
}

// parseAuditFilter 解析列表与导出共用的筛选参数。
func parseAuditFilter(r *http.Request) (store.AuditFilter, error) {
	q := r.URL.Query()
	f := store.AuditFilter{
		Action: strings.TrimSpace(q.Get("action")),
		Query:  strings.TrimSpace(q.Get("q")),
		Via:    strings.TrimSpace(q.Get("via")),
	}
	f.Before, _ = strconv.ParseInt(q.Get("before"), 10, 64)
	f.ActorID, _ = strconv.ParseInt(q.Get("actor"), 10, 64)
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	for key, dst := range map[string]*time.Time{"since": &f.Since, "until": &f.Until} {
		if v := q.Get(key); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return f, fmt.Errorf("%s 必须是 RFC 3339 时间", key)
			}
			*dst = t.UTC()
		}
	}
	if q := []rune(f.Query); len(q) > 100 {
		f.Query = string(q[:100])
	}
	return f, nil
}

// GET /api/admin/audit?before=&limit=&action=&actor=&q=&since=&until=
func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request) {
	f, err := parseAuditFilter(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	logs, err := s.store.ListAudit(r.Context(), f)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func auditIDString(v *int64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatInt(*v, 10)
}

func auditCSVRow(a *store.AuditLog) []string {
	detail := ""
	if len(a.Detail) > 0 {
		if b, err := json.Marshal(a.Detail); err == nil {
			detail = string(b)
		}
	}
	return []string{
		strconv.FormatInt(a.ID, 10),
		a.CreatedAt.UTC().Format(time.RFC3339Nano),
		auditIDString(a.ActorID),
		csvCell(a.ActorName),
		csvCell(a.ActorDisplayName),
		csvCell(a.ActorDepartment),
		csvCell(a.Action),
		csvCell(a.Target),
		csvCell(a.Via),
		auditIDString(a.TokenID),
		csvCell(a.Client),
		csvCell(a.IP),
		csvCell(detail),
	}
}

// GET /api/admin/audit/export?format=csv|jsonl&<与列表相同的筛选条件>
// 按 id 升序导出全部命中记录。分页参数不生效，时间范围请用 since / until。
func (s *Server) handleExportAudit(w http.ResponseWriter, r *http.Request) {
	f, err := parseAuditFilter(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "jsonl" {
		writeErr(w, http.StatusBadRequest, "format 只能是 csv 或 jsonl")
		return
	}
	f.Before, f.Limit = 0, 0

	stamp := time.Now().UTC().Format("20060102-150405")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="audit-%s.%s"`, stamp, format))

	count := 0
	var exportErr error
	switch format {
	case "csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		// 带 BOM，Excel 打开中文不乱码。
		_, _ = w.Write([]byte("\xEF\xBB\xBF"))
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"id", "created_at", "actor_id", "actor_name", "actor_display_name", "actor_department", "action", "target", "via", "token_id", "client", "ip", "detail"})
		exportErr = s.store.ExportAudit(r.Context(), f, func(a *store.AuditLog) error {
			if err := cw.Write(auditCSVRow(a)); err != nil {
				return err
			}
			count++
			return nil
		})
		cw.Flush()
		if exportErr == nil {
			exportErr = cw.Error()
		}
	case "jsonl":
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		bw := bufio.NewWriter(w)
		enc := json.NewEncoder(bw)
		exportErr = s.store.ExportAudit(r.Context(), f, func(a *store.AuditLog) error {
			if err := enc.Encode(a); err != nil {
				return err
			}
			count++
			return nil
		})
		if flushErr := bw.Flush(); exportErr == nil {
			exportErr = flushErr
		}
	}

	detail := map[string]any{"format": format, "count": count}
	if f.Action != "" {
		detail["action"] = f.Action
	}
	if f.Via != "" {
		detail["via"] = f.Via
	}
	if !f.Since.IsZero() {
		detail["since"] = f.Since.Format(time.RFC3339)
	}
	if !f.Until.IsZero() {
		detail["until"] = f.Until.Format(time.RFC3339)
	}
	if exportErr != nil {
		s.log.Warn("导出审计日志失败", "format", format, "err", exportErr)
		detail["error"] = exportErr.Error()
		s.audit(r, auditExport, "audit", detail)
		return
	}
	s.audit(r, auditExport, "audit", detail)
}

// runAuditRetention 每小时按系统设置清理一次过期审计记录；多实例下用租约选主。
func (s *Server) runAuditRetention(ctx context.Context) {
	for {
		s.runLeased(ctx, leaseAuditRetention, func(ctx context.Context) {
			s.pruneAudit(ctx)
		})
		timer := time.NewTimer(time.Hour)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (s *Server) pruneAudit(ctx context.Context) {
	settings, err := s.appSettings(ctx)
	if err != nil {
		s.log.Warn("读取审计保留设置失败", "err", err)
		return
	}
	days := settings.Audit.RetentionDays
	if days <= 0 {
		return
	}
	before := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	n, err := s.store.PurgeAudit(ctx, before)
	if err != nil {
		s.log.Warn("清理过期审计日志失败", "err", err)
		return
	}
	if n > 0 {
		s.log.Info("清理过期审计日志", "days", days, "deleted", n, "before", before.Format(time.RFC3339))
	}
}
