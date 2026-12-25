package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hikariming/dsh-ee/server/internal/rbac"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

const (
	scimContentType           = "application/scim+json"
	scimUserSchema            = "urn:ietf:params:scim:schemas:core:2.0:User"
	scimListSchema            = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	scimErrorSchema           = "urn:ietf:params:scim:api:messages:2.0:Error"
	scimPatchSchema           = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
	scimServiceProviderSchema = "urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"
	scimResourceTypeSchema    = "urn:ietf:params:scim:schemas:core:2.0:ResourceType"
	scimSchemaSchema          = "urn:ietf:params:scim:schemas:core:2.0:Schema"
	scimMaxPageSize           = 200
	scimDefaultPageSize       = 100
)

var scimFilterPattern = regexp.MustCompile(`(?i)^\s*(userName|externalId|id|active)\s+eq\s+(.+?)\s*$`)

func writeSCIM(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", scimContentType+"; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeSCIMError(w http.ResponseWriter, status int, scimType, detail string) {
	writeSCIM(w, status, map[string]any{
		"schemas":  []string{scimErrorSchema},
		"detail":   detail,
		"status":   strconv.Itoa(status),
		"scimType": scimType,
	})
}

func readSCIMBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != scimContentType && mt != "application/json" {
		writeSCIMError(w, http.StatusUnsupportedMediaType, "", "Content-Type must be application/scim+json")
		return false
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "Request body is not valid SCIM JSON")
		return false
	}
	return true
}

// requireSCIM 用独立的 SCIM Bearer 令牌认证；SCIM 不使用网页会话 cookie。
func (s *Server) requireSCIM(w http.ResponseWriter, r *http.Request) bool {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	token := ""
	if len(h) > len("Bearer ") && strings.EqualFold(h[:len("Bearer ")], "Bearer ") {
		token = strings.TrimSpace(h[len("Bearer "):])
	}
	if token == "" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="scim"`)
		writeSCIMError(w, http.StatusUnauthorized, "", "SCIM bearer token required")
		return false
	}
	ok, err := s.store.AuthenticateScimToken(r.Context(), secret.Hash(token))
	if err != nil {
		s.log.Warn("校验 SCIM 令牌失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return false
	}
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="scim"`)
		writeSCIMError(w, http.StatusUnauthorized, "", "Invalid or revoked SCIM bearer token")
		return false
	}
	return true
}

func (s *Server) scimBase(r *http.Request) string { return s.publicBase(r) + "/scim/v2" }

// ---- SCIM 发现接口 ----

func (s *Server) handleSCIMServiceProviderConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireSCIM(w, r) {
		return
	}
	writeSCIM(w, http.StatusOK, map[string]any{
		"schemas":        []string{scimServiceProviderSchema},
		"patch":          map[string]any{"supported": true},
		"bulk":           map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":         map[string]any{"supported": true, "maxResults": scimMaxPageSize},
		"changePassword": map[string]any{"supported": false},
		"sort":           map[string]any{"supported": false},
		"etag":           map[string]any{"supported": false},
		"authenticationSchemes": []map[string]any{{
			"type":        "oauthbearertoken",
			"name":        "SCIM bearer token",
			"description": "Bearer token generated in dsh-ee's authentication settings",
		}},
	})
}

func (s *Server) handleSCIMResourceTypes(w http.ResponseWriter, r *http.Request) {
	if !s.requireSCIM(w, r) {
		return
	}
	writeSCIM(w, http.StatusOK, []map[string]any{
		{
			"schemas":     []string{scimResourceTypeSchema},
			"id":          "User",
			"name":        "User",
			"endpoint":    "/Users",
			"description": "dsh-ee user (OIDC pre-provisioned account)",
			"schema":      scimUserSchema,
			"meta": map[string]any{
				"resourceType": "ResourceType",
				"location":     s.scimBase(r) + "/ResourceTypes/User",
			},
		},
		{
			"schemas":     []string{scimResourceTypeSchema},
			"id":          "Group",
			"name":        "Group",
			"endpoint":    "/Groups",
			"description": "dsh-ee group (membership; roles follow the OIDC group-to-role mapping)",
			"schema":      scimGroupSchema,
			"meta": map[string]any{
				"resourceType": "ResourceType",
				"location":     s.scimBase(r) + "/ResourceTypes/Group",
			},
		},
	})
}

func (s *Server) handleSCIMSchemas(w http.ResponseWriter, r *http.Request) {
	if !s.requireSCIM(w, r) {
		return
	}
	writeSCIM(w, http.StatusOK, []map[string]any{
		{
			"schemas":     []string{scimSchemaSchema},
			"id":          scimUserSchema,
			"name":        "User",
			"description": "dsh-ee SCIM user",
			"meta": map[string]any{
				"resourceType": "Schema",
				"location":     s.scimBase(r) + "/Schemas/" + scimUserSchema,
			},
			"attributes": []map[string]any{
				{"name": "userName", "type": "string", "multiValued": false, "required": true, "caseExact": false, "mutability": "readWrite", "returned": "default", "uniqueness": "server"},
				{"name": "externalId", "type": "string", "multiValued": false, "required": false, "caseExact": true, "mutability": "readWrite", "returned": "default", "uniqueness": "server"},
				{"name": "displayName", "type": "string", "multiValued": false, "required": false, "caseExact": false, "mutability": "readWrite", "returned": "default"},
				{"name": "active", "type": "boolean", "multiValued": false, "required": false, "mutability": "readWrite", "returned": "default"},
				{"name": "emails", "type": "complex", "multiValued": true, "required": false, "mutability": "readWrite", "returned": "default", "subAttributes": []map[string]any{
					{"name": "value", "type": "string", "multiValued": false, "required": false, "caseExact": false, "mutability": "readWrite", "returned": "default"},
					{"name": "type", "type": "string", "multiValued": false, "required": false, "caseExact": false, "mutability": "readWrite", "returned": "default"},
					{"name": "primary", "type": "boolean", "multiValued": false, "required": false, "mutability": "readWrite", "returned": "default"},
				}},
			},
		},
		{
			"schemas":     []string{scimSchemaSchema},
			"id":          scimGroupSchema,
			"name":        "Group",
			"description": "dsh-ee SCIM group",
			"meta": map[string]any{
				"resourceType": "Schema",
				"location":     s.scimBase(r) + "/Schemas/" + scimGroupSchema,
			},
			"attributes": []map[string]any{
				{"name": "displayName", "type": "string", "multiValued": false, "required": true, "caseExact": false, "mutability": "readWrite", "returned": "default", "uniqueness": "server"},
				{"name": "externalId", "type": "string", "multiValued": false, "required": false, "caseExact": true, "mutability": "readWrite", "returned": "default", "uniqueness": "server"},
				{"name": "members", "type": "complex", "multiValued": true, "required": false, "mutability": "readWrite", "returned": "default", "subAttributes": []map[string]any{
					{"name": "value", "type": "string", "multiValued": false, "required": false, "caseExact": false, "mutability": "immutable", "returned": "default"},
					{"name": "display", "type": "string", "multiValued": false, "required": false, "caseExact": false, "mutability": "readOnly", "returned": "default"},
					{"name": "$ref", "type": "reference", "multiValued": false, "required": false, "caseExact": false, "mutability": "immutable", "returned": "default"},
				}},
			},
		},
	})
}

// ---- SCIM 令牌管理（管理员会话） ----

func (s *Server) handleListSCIMTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.store.ListScimTokens(r.Context())
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if tokens == nil {
		tokens = []*store.ScimToken{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) handleCreateSCIMToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 128 {
		writeErr(w, http.StatusBadRequest, "令牌名称不能为空，且不能超过 128 个字符")
		return
	}
	me := currentUser(r)
	token := "scim_" + secret.Token()
	info, err := s.store.CreateScimToken(r.Context(), name, secret.Hash(token), me.ID)
	if err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			writeErr(w, http.StatusConflict, "令牌生成冲突，请重试")
			return
		}
		s.internalErr(w, r, err)
		return
	}
	s.audit(r, auditScimTokenCreate, name, map[string]any{"id": info.ID})
	writeJSON(w, http.StatusCreated, map[string]any{"token": token, "info": info})
}

func (s *Server) handleRevokeSCIMToken(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	revoked, err := s.store.RevokeScimToken(r.Context(), id)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if !revoked {
		writeErr(w, http.StatusNotFound, "SCIM 令牌不存在或已经撤销")
		return
	}
	s.audit(r, auditScimTokenRevoke, fmt.Sprintf("#%d", id), map[string]any{"id": id})
	w.WriteHeader(http.StatusNoContent)
}

// ---- SCIM Users ----

type scimUserName struct {
	GivenName  string `json:"givenName"`
	FamilyName string `json:"familyName"`
	Formatted  string `json:"formatted"`
}

type scimEmail struct {
	Value   string `json:"value"`
	Type    string `json:"type"`
	Primary bool   `json:"primary"`
}

type scimUserInput struct {
	Schemas     []string      `json:"schemas"`
	ExternalID  string        `json:"externalId"`
	UserName    string        `json:"userName"`
	Name        *scimUserName `json:"name"`
	DisplayName string        `json:"displayName"`
	Emails      []scimEmail   `json:"emails"`
	Active      *bool         `json:"active"`
}

type scimParsedUser struct {
	SCIMName    string
	UserName    string
	DisplayName string
	Email       string
	ExternalID  string
	Active      bool
}

func scimInputDisplayName(in *scimUserInput) string {
	if v := strings.TrimSpace(in.DisplayName); v != "" {
		return v
	}
	if in.Name != nil {
		if v := strings.TrimSpace(in.Name.Formatted); v != "" {
			return v
		}
		if v := strings.TrimSpace(strings.TrimSpace(in.Name.GivenName) + " " + strings.TrimSpace(in.Name.FamilyName)); v != "" {
			return v
		}
	}
	return ""
}

func scimInputEmail(emails []scimEmail) string {
	for _, e := range emails {
		if e.Primary && strings.TrimSpace(e.Value) != "" {
			return strings.TrimSpace(e.Value)
		}
	}
	for _, e := range emails {
		if strings.TrimSpace(e.Value) != "" {
			return strings.TrimSpace(e.Value)
		}
	}
	return ""
}

func parseSCIMUserInput(in *scimUserInput) (*scimParsedUser, string) {
	name := strings.ToLower(strings.TrimSpace(in.UserName))
	if name == "" {
		return nil, "userName is required"
	}
	if utf8.RuneCountInString(name) > 255 {
		return nil, "userName is too long"
	}
	dshName := oidcUsername(name)
	if dshName == "" {
		return nil, "userName cannot be mapped to a dsh-ee username"
	}
	external := strings.TrimSpace(in.ExternalID)
	if utf8.RuneCountInString(external) > 255 {
		return nil, "externalId is too long"
	}
	display := scimInputDisplayName(in)
	if display == "" {
		display = dshName
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	return &scimParsedUser{
		SCIMName: name, UserName: dshName, DisplayName: display,
		Email: scimInputEmail(in.Emails), ExternalID: external, Active: active,
	}, ""
}

func (s *Server) scimUserResource(r *http.Request, u *store.ScimUser) map[string]any {
	id := strconv.FormatInt(u.ID, 10)
	display := u.DisplayName
	if strings.TrimSpace(display) == "" {
		display = u.SCIMUsername
	}
	emails := []map[string]any{}
	if u.Email != "" {
		emails = append(emails, map[string]any{"value": u.Email, "type": "work", "primary": true})
	}
	res := map[string]any{
		"schemas":     []string{scimUserSchema},
		"id":          id,
		"userName":    u.SCIMUsername,
		"displayName": display,
		"name":        map[string]any{"formatted": display},
		"emails":      emails,
		"active":      !u.Disabled,
		"meta": map[string]any{
			"resourceType": "User",
			"created":      u.CreatedAt.UTC().Format(time.RFC3339),
			"lastModified": u.CreatedAt.UTC().Format(time.RFC3339),
			"location":     s.scimBase(r) + "/Users/" + id,
		},
	}
	if u.ExternalID != "" {
		res["externalId"] = u.ExternalID
	}
	return res
}

func parseSCIMFilter(raw string) (store.ScimUserFilter, error) {
	var f store.ScimUserFilter
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return f, nil
	}
	m := scimFilterPattern.FindStringSubmatch(raw)
	if m == nil {
		return f, errors.New("unsupported filter")
	}
	value := m[2]
	if strings.HasPrefix(value, `"`) {
		var decoded string
		if err := json.Unmarshal([]byte(value), &decoded); err != nil {
			return f, errors.New("invalid filter value")
		}
		value = decoded
	}
	switch strings.ToLower(m[1]) {
	case "username":
		f.UserName = strings.ToLower(strings.TrimSpace(value))
	case "externalid":
		f.ExternalID = strings.TrimSpace(value)
	case "id":
		id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || id <= 0 {
			return f, errors.New("invalid filter id")
		}
		f.ID = id
	case "active":
		active, err := strconv.ParseBool(strings.TrimSpace(value))
		if err != nil {
			return f, errors.New("invalid filter active value")
		}
		f.Active = &active
	default:
		return f, errors.New("unsupported filter")
	}
	return f, nil
}

func scimPage(r *http.Request) (start, count int, err error) {
	start, count = 1, scimDefaultPageSize
	if v := strings.TrimSpace(r.URL.Query().Get("startIndex")); v != "" {
		start, err = strconv.Atoi(v)
		if err != nil || start < 1 {
			return 0, 0, errors.New("startIndex must be a positive integer")
		}
	}
	if v := strings.TrimSpace(r.URL.Query().Get("count")); v != "" {
		count, err = strconv.Atoi(v)
		if err != nil || count < 0 {
			return 0, 0, errors.New("count must be a non-negative integer")
		}
		if count > scimMaxPageSize {
			count = scimMaxPageSize
		}
	}
	return start, count, nil
}

func (s *Server) handleSCIMUsers(w http.ResponseWriter, r *http.Request) {
	if !s.requireSCIM(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.handleSCIMListUsers(w, r)
	case http.MethodPost:
		s.handleSCIMCreateUser(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "Method not allowed")
	}
}

func (s *Server) handleSCIMListUsers(w http.ResponseWriter, r *http.Request) {
	f, err := parseSCIMFilter(r.URL.Query().Get("filter"))
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidFilter", err.Error())
		return
	}
	start, count, err := scimPage(r)
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", err.Error())
		return
	}
	users, total, err := s.store.ListScimUsers(r.Context(), f, start, count)
	if err != nil {
		s.log.Warn("读取 SCIM 用户失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	resources := make([]map[string]any, 0, len(users))
	for _, u := range users {
		resources = append(resources, s.scimUserResource(r, u))
	}
	writeSCIM(w, http.StatusOK, map[string]any{
		"schemas":      []string{scimListSchema},
		"totalResults": total,
		"startIndex":   start,
		"itemsPerPage": len(resources),
		"Resources":    resources,
	})
}

func (s *Server) scimCanDisable(ctx context.Context, u *store.User) (bool, error) {
	if u.Disabled {
		return true, nil
	}
	a, err := s.store.UserAccess(ctx, u.ID)
	if err != nil {
		return false, err
	}
	if !a.Super {
		return true, nil
	}
	n, err := s.store.CountSuperUsers(ctx, u.ID)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *Server) scimAudit(ctx context.Context, action, target string, parsed *scimParsedUser, extra map[string]any) {
	detail := map[string]any{
		"source":         "scim",
		"scim_user_name": parsed.SCIMName,
	}
	if parsed.ExternalID != "" {
		detail["external_id"] = parsed.ExternalID
	}
	for k, v := range extra {
		detail[k] = v
	}
	s.auditSystem(ctx, action, target, detail)
}

func (s *Server) handleSCIMCreateUser(w http.ResponseWriter, r *http.Request) {
	var in scimUserInput
	if !readSCIMBody(w, r, &in) {
		return
	}
	parsed, reason := parseSCIMUserInput(&in)
	if parsed == nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", reason)
		return
	}
	ctx := r.Context()
	existing, err := s.store.GetUserByUsername(ctx, parsed.UserName)
	switch {
	case err == nil:
		if existing.AccountType != store.AccountHuman || existing.AuthSource != store.AuthOIDC {
			writeSCIMError(w, http.StatusConflict, "uniqueness", "userName conflicts with a non-OIDC account")
			return
		}
		link, lerr := s.store.GetScimUserLink(ctx, existing.ID)
		if lerr != nil && !errors.Is(lerr, store.ErrNotFound) {
			s.log.Warn("读取 SCIM 绑定失败", "err", lerr)
			writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
			return
		}
		if link != nil && link.DeletedAt == nil {
			writeSCIMError(w, http.StatusConflict, "uniqueness", "userName already exists")
			return
		}
		if !parsed.Active {
			can, err := s.scimCanDisable(ctx, existing)
			if err != nil {
				s.log.Warn("检查 SCIM 停用条件失败", "err", err)
				writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
				return
			}
			if !can {
				writeSCIMError(w, http.StatusBadRequest, "invalidValue", "Cannot disable the last active super administrator")
				return
			}
		}
		patch := store.UserPatch{Disabled: ptrBool(!parsed.Active)}
		if parsed.DisplayName != "" {
			patch.DisplayName = &parsed.DisplayName
		}
		if parsed.Email != "" {
			patch.Email = &parsed.Email
		}
		if err := s.store.UpdateUser(ctx, existing.ID, patch); err != nil {
			if notFound(err) {
				writeSCIMError(w, http.StatusNotFound, "", "User not found")
				return
			}
			s.log.Warn("更新 SCIM 用户失败", "err", err)
			writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
			return
		}
		if err := s.store.SetScimUserLink(ctx, existing.ID, parsed.SCIMName, parsed.ExternalID); err != nil {
			if errors.Is(err, store.ErrDuplicate) {
				writeSCIMError(w, http.StatusConflict, "uniqueness", "userName or externalId already exists")
				return
			}
			s.log.Warn("绑定 SCIM 用户失败", "err", err)
			writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
			return
		}
		if !parsed.Active {
			s.scimAfterDisable(ctx, existing.ID)
		}
		s.scimAudit(ctx, auditUserUpdate, existing.Username, parsed, map[string]any{"disabled": !parsed.Active, "adopted": true})
		s.hub.notify()
		u, err := s.store.GetScimUser(ctx, existing.ID)
		if err != nil {
			s.log.Warn("读取 SCIM 用户失败", "err", err)
			writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
			return
		}
		res := s.scimUserResource(r, u)
		w.Header().Set("Location", res["meta"].(map[string]any)["location"].(string))
		writeSCIM(w, http.StatusCreated, res)

	case errors.Is(err, store.ErrNotFound):
		zero := int64(0)
		u := &store.User{
			Username: parsed.UserName, DisplayName: parsed.DisplayName, Email: parsed.Email,
			AuthSource: store.AuthOIDC, MonthlyTokenLimit: &zero, Disabled: !parsed.Active,
		}
		if err := s.store.CreateUser(ctx, u); err != nil {
			if errors.Is(err, store.ErrDuplicate) {
				writeSCIMError(w, http.StatusConflict, "uniqueness", "userName already exists")
				return
			}
			s.log.Warn("创建 SCIM 用户失败", "err", err)
			writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
			return
		}
		if member, err := s.store.GetRoleByCode(ctx, rbac.RoleMember); err != nil {
			if !notFound(err) {
				s.log.Warn("读取默认角色失败", "err", err)
			}
		} else if err := s.store.SetUserRoles(ctx, u.ID, []int64{member.ID}); err != nil {
			s.log.Warn("给 SCIM 用户设置默认角色失败", "err", err)
		}
		if err := s.store.SetScimUserLink(ctx, u.ID, parsed.SCIMName, parsed.ExternalID); err != nil {
			if errors.Is(err, store.ErrDuplicate) {
				_ = s.store.UpdateUser(ctx, u.ID, store.UserPatch{Disabled: ptrBool(true)})
				writeSCIMError(w, http.StatusConflict, "uniqueness", "userName or externalId already exists")
				return
			}
			s.log.Warn("绑定新建 SCIM 用户失败", "err", err)
			writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
			return
		}
		s.scimAudit(ctx, auditUserCreate, u.Username, parsed, map[string]any{"id": u.ID, "disabled": !parsed.Active})
		created, err := s.store.GetScimUser(ctx, u.ID)
		if err != nil {
			s.log.Warn("读取新建 SCIM 用户失败", "err", err)
			writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
			return
		}
		res := s.scimUserResource(r, created)
		w.Header().Set("Location", res["meta"].(map[string]any)["location"].(string))
		writeSCIM(w, http.StatusCreated, res)

	default:
		s.log.Warn("查询 SCIM 用户失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
	}
}

func ptrBool(v bool) *bool { return &v }

func (s *Server) scimAfterDisable(ctx context.Context, userID int64) {
	if err := s.store.DeleteUserSessions(ctx, userID); err != nil {
		s.log.Warn("SCIM 停用用户后删除会话失败", "err", err)
	}
	s.purgeUserCredentials(ctx, userID)
}

func (s *Server) handleSCIMUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireSCIM(w, r) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeSCIMError(w, http.StatusNotFound, "", "User not found")
		return
	}
	u, err := s.store.GetScimUser(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeSCIMError(w, http.StatusNotFound, "", "User not found")
		return
	}
	if err != nil {
		s.log.Warn("读取 SCIM 用户失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeSCIM(w, http.StatusOK, s.scimUserResource(r, u))
	case http.MethodPut:
		s.handleSCIMReplaceUser(w, r, u)
	case http.MethodPatch:
		s.handleSCIMPatchUser(w, r, u)
	case http.MethodDelete:
		s.handleSCIMDeleteUser(w, r, u)
	default:
		w.Header().Set("Allow", "GET, PUT, PATCH, DELETE")
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "Method not allowed")
	}
}

func (s *Server) handleSCIMReplaceUser(w http.ResponseWriter, r *http.Request, u *store.ScimUser) {
	var in scimUserInput
	if !readSCIMBody(w, r, &in) {
		return
	}
	parsed, reason := parseSCIMUserInput(&in)
	if parsed == nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", reason)
		return
	}
	if parsed.UserName != u.Username {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", "userName cannot change the dsh-ee username")
		return
	}
	s.handleSCIMUserUpdate(w, r, u, parsed, parsed.SCIMName, parsed.ExternalID, true)
}

type scimPatchRequest struct {
	Schemas    []string      `json:"schemas"`
	Operations []scimPatchOp `json:"Operations"`
}

type scimPatchOp struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

type scimPatchState struct {
	DisplayName *string
	Email       *string
	Active      *bool
	SCIMName    *string
	ExternalID  *string
}

func scimDecodeString(raw json.RawMessage) (string, error) {
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", err
	}
	return v, nil
}

func scimApplyPatchValue(state *scimPatchState, path string, raw json.RawMessage) error {
	path = strings.ToLower(strings.TrimSpace(path))
	switch {
	case path == "active":
		var v bool
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		state.Active = &v
	case path == "displayname" || path == "name.formatted":
		v, err := scimDecodeString(raw)
		if err != nil {
			return err
		}
		state.DisplayName = &v
	case path == "emails" || strings.HasPrefix(path, "emails["):
		var emails []scimEmail
		if err := json.Unmarshal(raw, &emails); err != nil {
			// Entra sometimes addresses emails[type eq "work"].value directly.
			v, err2 := scimDecodeString(raw)
			if err2 != nil {
				return err
			}
			state.Email = &v
			break
		}
		v := scimInputEmail(emails)
		state.Email = &v
	case path == "username":
		v, err := scimDecodeString(raw)
		if err != nil {
			return err
		}
		state.SCIMName = &v
	case path == "externalid":
		v, err := scimDecodeString(raw)
		if err != nil {
			return err
		}
		state.ExternalID = &v
	}
	// 未支持的属性忽略，避免 IdP 因 phoneNumbers/title 等映射字段反复失败。
	return nil
}

func (s *Server) handleSCIMPatchUser(w http.ResponseWriter, r *http.Request, u *store.ScimUser) {
	var req scimPatchRequest
	if !readSCIMBody(w, r, &req) {
		return
	}
	state := scimPatchState{}
	for _, op := range req.Operations {
		action := strings.ToLower(strings.TrimSpace(op.Op))
		if action != "replace" && action != "add" && action != "remove" {
			writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "Unsupported PATCH operation")
			return
		}
		path := strings.TrimSpace(op.Path)
		if path == "" {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(op.Value, &obj); err != nil {
				writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "PATCH value must be an object")
				return
			}
			for k, v := range obj {
				if err := scimApplyPatchValue(&state, k, v); err != nil {
					writeSCIMError(w, http.StatusBadRequest, "invalidValue", "Invalid PATCH value")
					return
				}
			}
			continue
		}
		if action == "remove" {
			// 只清空可空的资料字段；active/userName 等忽略 remove。
			switch strings.ToLower(path) {
			case "displayname", "name.formatted":
				empty := ""
				state.DisplayName = &empty
			case "emails", "externalid":
				empty := ""
				if strings.HasPrefix(strings.ToLower(path), "emails") {
					state.Email = &empty
				} else {
					state.ExternalID = &empty
				}
			}
			continue
		}
		if err := scimApplyPatchValue(&state, path, op.Value); err != nil {
			writeSCIMError(w, http.StatusBadRequest, "invalidValue", "Invalid PATCH value")
			return
		}
	}
	current := &scimParsedUser{
		SCIMName: u.SCIMUsername, UserName: u.Username, DisplayName: u.DisplayName,
		Email: u.Email, ExternalID: u.ExternalID, Active: !u.Disabled,
	}
	if state.DisplayName != nil {
		current.DisplayName = *state.DisplayName
	}
	if state.Email != nil {
		current.Email = *state.Email
	}
	if state.Active != nil {
		current.Active = *state.Active
	}
	if state.SCIMName != nil {
		next := strings.ToLower(strings.TrimSpace(*state.SCIMName))
		if next == "" || utf8.RuneCountInString(next) > 255 {
			writeSCIMError(w, http.StatusBadRequest, "invalidValue", "Invalid userName")
			return
		}
		if oidcUsername(next) != u.Username {
			writeSCIMError(w, http.StatusBadRequest, "invalidValue", "userName cannot change the dsh-ee username")
			return
		}
		current.SCIMName = next
	}
	if state.ExternalID != nil {
		next := strings.TrimSpace(*state.ExternalID)
		if utf8.RuneCountInString(next) > 255 {
			writeSCIMError(w, http.StatusBadRequest, "invalidValue", "externalId is too long")
			return
		}
		current.ExternalID = next
	}
	s.handleSCIMUserUpdate(w, r, u, current, current.SCIMName, current.ExternalID, false)
}

func (s *Server) handleSCIMUserUpdate(w http.ResponseWriter, r *http.Request, u *store.ScimUser, parsed *scimParsedUser, scimName, externalID string, replace bool) {
	ctx := r.Context()
	if !parsed.Active {
		can, err := s.scimCanDisable(ctx, u.User)
		if err != nil {
			s.log.Warn("检查 SCIM 停用条件失败", "err", err)
			writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
			return
		}
		if !can {
			writeSCIMError(w, http.StatusBadRequest, "invalidValue", "Cannot disable the last active super administrator")
			return
		}
	}
	oldDisabled := u.Disabled
	patch := store.UserPatch{Disabled: ptrBool(!parsed.Active)}
	if replace || parsed.DisplayName != "" {
		patch.DisplayName = &parsed.DisplayName
	}
	if replace || parsed.Email != "" {
		patch.Email = &parsed.Email
	}
	if err := s.store.UpdateUser(ctx, u.ID, patch); err != nil {
		if notFound(err) {
			writeSCIMError(w, http.StatusNotFound, "", "User not found")
			return
		}
		s.log.Warn("更新 SCIM 用户失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	parsed.SCIMName, parsed.ExternalID = scimName, externalID
	if err := s.store.SetScimUserLink(ctx, u.ID, scimName, externalID); err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			writeSCIMError(w, http.StatusConflict, "uniqueness", "userName or externalId already exists")
			return
		}
		s.log.Warn("更新 SCIM 绑定失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	if !parsed.Active && !oldDisabled {
		s.scimAfterDisable(ctx, u.ID)
	}
	action := auditUserUpdate
	extra := map[string]any{"disabled": !parsed.Active}
	if oldDisabled != !parsed.Active {
		extra["status_changed"] = true
	}
	s.scimAudit(ctx, action, u.Username, parsed, extra)
	s.hub.notify()
	fresh, err := s.store.GetScimUser(ctx, u.ID)
	if err != nil {
		s.log.Warn("读取 SCIM 用户失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	writeSCIM(w, http.StatusOK, s.scimUserResource(r, fresh))
}

func (s *Server) handleSCIMDeleteUser(w http.ResponseWriter, r *http.Request, u *store.ScimUser) {
	ctx := r.Context()
	can, err := s.scimCanDisable(ctx, u.User)
	if err != nil {
		s.log.Warn("检查 SCIM 删除条件失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	if !can {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", "Cannot disable the last active super administrator")
		return
	}
	if err := s.store.UpdateUser(ctx, u.ID, store.UserPatch{Disabled: ptrBool(true)}); err != nil {
		if notFound(err) {
			writeSCIMError(w, http.StatusNotFound, "", "User not found")
			return
		}
		s.log.Warn("停用 SCIM 用户失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	if _, err := s.store.DeleteScimUserLink(ctx, u.ID); err != nil {
		s.log.Warn("删除 SCIM 绑定失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	s.scimAfterDisable(ctx, u.ID)
	s.scimAudit(ctx, auditUserUpdate, u.Username, &scimParsedUser{SCIMName: u.SCIMUsername, ExternalID: u.ExternalID}, map[string]any{"disabled": true, "deprovisioned": true})
	s.hub.notify()
	w.WriteHeader(http.StatusNoContent)
}
