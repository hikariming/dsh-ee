package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hikariming/dsh-ee/server/internal/oidc"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

const scimGroupSchema = "urn:ietf:params:scim:schemas:core:2.0:Group"

var (
	scimGroupFilterPattern  = regexp.MustCompile(`(?i)^\s*(displayName|externalId|id)\s+eq\s+(.+?)\s*$`)
	scimMemberFilterPattern = regexp.MustCompile(`(?i)^members\[value\s+eq\s+"?([0-9]+)"?\]$`)
)

type scimGroupMemberInput struct {
	Value   string `json:"value"`
	Display string `json:"display"`
	Ref     string `json:"$ref"`
}

type scimGroupInput struct {
	Schemas     []string               `json:"schemas"`
	DisplayName string                 `json:"displayName"`
	ExternalID  string                 `json:"externalId"`
	Members     []scimGroupMemberInput `json:"members"`
}

type scimParsedGroup struct {
	DisplayName string
	ExternalID  string
	MemberIDs   []int64
}

func parseSCIMGroupInput(in *scimGroupInput) (*scimParsedGroup, string) {
	display := strings.TrimSpace(in.DisplayName)
	if display == "" {
		return nil, "displayName is required"
	}
	if utf8.RuneCountInString(display) > 255 {
		return nil, "displayName is too long"
	}
	external := strings.TrimSpace(in.ExternalID)
	if utf8.RuneCountInString(external) > 255 {
		return nil, "externalId is too long"
	}
	ids := make([]int64, 0, len(in.Members))
	seen := map[int64]bool{}
	for _, m := range in.Members {
		raw := strings.TrimSpace(m.Value)
		if raw == "" {
			return nil, "member value is required"
		}
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			return nil, "member value must be a positive integer user id"
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return &scimParsedGroup{DisplayName: display, ExternalID: external, MemberIDs: ids}, ""
}

func (s *Server) scimGroupResource(r *http.Request, g *store.ScimGroup) map[string]any {
	id := strconv.FormatInt(g.ID, 10)
	members := make([]map[string]any, 0, len(g.Members))
	for _, m := range g.Members {
		display := m.DisplayName
		if strings.TrimSpace(display) == "" {
			display = m.SCIMUsername
		}
		mid := strconv.FormatInt(m.UserID, 10)
		members = append(members, map[string]any{
			"value":   mid,
			"display": display,
			"$ref":    s.scimBase(r) + "/Users/" + mid,
		})
	}
	res := map[string]any{
		"schemas":     []string{scimGroupSchema},
		"id":          id,
		"displayName": g.DisplayName,
		"members":     members,
		"meta": map[string]any{
			"resourceType": "Group",
			"created":      g.CreatedAt.UTC().Format(time.RFC3339),
			"lastModified": g.UpdatedAt.UTC().Format(time.RFC3339),
			"location":     s.scimBase(r) + "/Groups/" + id,
		},
	}
	if g.ExternalID != "" {
		res["externalId"] = g.ExternalID
	}
	return res
}

func parseSCIMGroupFilter(raw string) (store.ScimGroupFilter, error) {
	var f store.ScimGroupFilter
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return f, nil
	}
	m := scimGroupFilterPattern.FindStringSubmatch(raw)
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
	case "displayname":
		f.DisplayName = strings.TrimSpace(value)
	case "externalid":
		f.ExternalID = strings.TrimSpace(value)
	case "id":
		id, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
		if err != nil || id <= 0 {
			return f, errors.New("invalid filter id")
		}
		f.ID = id
	default:
		return f, errors.New("unsupported filter")
	}
	return f, nil
}

func (s *Server) handleSCIMGroups(w http.ResponseWriter, r *http.Request) {
	if !s.requireSCIM(w, r) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.handleSCIMListGroups(w, r)
	case http.MethodPost:
		s.handleSCIMCreateGroup(w, r)
	default:
		w.Header().Set("Allow", "GET, POST")
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "Method not allowed")
	}
}

func (s *Server) handleSCIMListGroups(w http.ResponseWriter, r *http.Request) {
	f, err := parseSCIMGroupFilter(r.URL.Query().Get("filter"))
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidFilter", err.Error())
		return
	}
	start, count, err := scimPage(r)
	if err != nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", err.Error())
		return
	}
	groups, total, err := s.store.ListScimGroups(r.Context(), f, start, count)
	if err != nil {
		s.log.Warn("读取 SCIM 组失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	resources := make([]map[string]any, 0, len(groups))
	for _, g := range groups {
		resources = append(resources, s.scimGroupResource(r, g))
	}
	writeSCIM(w, http.StatusOK, map[string]any{
		"schemas":      []string{scimListSchema},
		"totalResults": total,
		"startIndex":   start,
		"itemsPerPage": len(resources),
		"Resources":    resources,
	})
}

// scimGroupMembersError 验证成员都是 SCIM 绑定的用户；返回给 IdP 的 invalidValue 原因。
func (s *Server) scimGroupMembersReason(ctx context.Context, ids []int64) (string, error) {
	for _, id := range ids {
		if _, err := s.store.GetScimUser(ctx, id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return "member is not a SCIM user", nil
			}
			return "", err
		}
	}
	return "", nil
}

func (s *Server) scimGroupAudit(ctx context.Context, action string, g *store.ScimGroup, extra map[string]any) {
	detail := map[string]any{"source": "scim", "group_id": g.ID, "members": len(g.Members)}
	if g.ExternalID != "" {
		detail["external_id"] = g.ExternalID
	}
	for k, v := range extra {
		detail[k] = v
	}
	s.auditSystem(ctx, action, g.DisplayName, detail)
}

func (s *Server) handleSCIMCreateGroup(w http.ResponseWriter, r *http.Request) {
	var in scimGroupInput
	if !readSCIMBody(w, r, &in) {
		return
	}
	parsed, reason := parseSCIMGroupInput(&in)
	if parsed == nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", reason)
		return
	}
	ctx := r.Context()
	if reason, err := s.scimGroupMembersReason(ctx, parsed.MemberIDs); err != nil {
		s.log.Warn("检查 SCIM 组成员失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	} else if reason != "" {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", reason)
		return
	}
	g, err := s.store.CreateScimGroup(ctx, parsed.DisplayName, parsed.ExternalID, parsed.MemberIDs)
	if err != nil {
		if errors.Is(err, store.ErrDuplicate) {
			writeSCIMError(w, http.StatusConflict, "uniqueness", "displayName or externalId already exists")
			return
		}
		s.log.Warn("创建 SCIM 组失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	if err := s.scimSyncGroupRoles(ctx, "", nil, parsed.DisplayName, parsed.MemberIDs); err != nil {
		s.log.Warn("同步 SCIM 组角色失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	s.scimGroupAudit(ctx, auditScimGroupCreate, g, nil)
	res := s.scimGroupResource(r, g)
	w.Header().Set("Location", res["meta"].(map[string]any)["location"].(string))
	writeSCIM(w, http.StatusCreated, res)
}

func (s *Server) handleSCIMGroup(w http.ResponseWriter, r *http.Request) {
	if !s.requireSCIM(w, r) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeSCIMError(w, http.StatusNotFound, "", "Group not found")
		return
	}
	g, err := s.store.GetScimGroup(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeSCIMError(w, http.StatusNotFound, "", "Group not found")
		return
	}
	if err != nil {
		s.log.Warn("读取 SCIM 组失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeSCIM(w, http.StatusOK, s.scimGroupResource(r, g))
	case http.MethodPut:
		s.handleSCIMReplaceGroup(w, r, g)
	case http.MethodPatch:
		s.handleSCIMPatchGroup(w, r, g)
	case http.MethodDelete:
		s.handleSCIMDeleteGroup(w, r, g)
	default:
		w.Header().Set("Allow", "GET, PUT, PATCH, DELETE")
		writeSCIMError(w, http.StatusMethodNotAllowed, "", "Method not allowed")
	}
}

func scimGroupMemberIDs(g *store.ScimGroup) []int64 {
	out := make([]int64, 0, len(g.Members))
	for _, m := range g.Members {
		out = append(out, m.UserID)
	}
	return out
}

func (s *Server) handleSCIMReplaceGroup(w http.ResponseWriter, r *http.Request, old *store.ScimGroup) {
	var in scimGroupInput
	if !readSCIMBody(w, r, &in) {
		return
	}
	parsed, reason := parseSCIMGroupInput(&in)
	if parsed == nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", reason)
		return
	}
	s.handleSCIMGroupUpdate(w, r, old, parsed)
}

func (s *Server) handleSCIMGroupUpdate(w http.ResponseWriter, r *http.Request, old *store.ScimGroup, parsed *scimParsedGroup) {
	ctx := r.Context()
	if reason, err := s.scimGroupMembersReason(ctx, parsed.MemberIDs); err != nil {
		s.log.Warn("检查 SCIM 组成员失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	} else if reason != "" {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", reason)
		return
	}
	oldMembers := scimGroupMemberIDs(old)
	if err := s.store.UpdateScimGroup(ctx, old.ID, parsed.DisplayName, parsed.ExternalID, parsed.MemberIDs); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeSCIMError(w, http.StatusNotFound, "", "Group not found")
			return
		}
		if errors.Is(err, store.ErrDuplicate) {
			writeSCIMError(w, http.StatusConflict, "uniqueness", "displayName or externalId already exists")
			return
		}
		s.log.Warn("更新 SCIM 组失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	if err := s.scimSyncGroupRoles(ctx, old.DisplayName, oldMembers, parsed.DisplayName, parsed.MemberIDs); err != nil {
		s.log.Warn("同步 SCIM 组角色失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	g, err := s.store.GetScimGroup(ctx, old.ID)
	if err != nil {
		s.log.Warn("读取更新后的 SCIM 组失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	s.scimGroupAudit(ctx, auditScimGroupUpdate, g, map[string]any{"renamed": old.DisplayName != g.DisplayName})
	writeSCIM(w, http.StatusOK, s.scimGroupResource(r, g))
}

func (s *Server) handleSCIMPatchGroup(w http.ResponseWriter, r *http.Request, g *store.ScimGroup) {
	var req scimPatchRequest
	if !readSCIMBody(w, r, &req) {
		return
	}
	displayName := g.DisplayName
	externalID := g.ExternalID
	members := map[int64]bool{}
	for _, m := range g.Members {
		members[m.UserID] = true
	}
	parseMembers := func(raw json.RawMessage) ([]int64, error) {
		var list []scimGroupMemberInput
		if err := json.Unmarshal(raw, &list); err != nil {
			var one scimGroupMemberInput
			if err2 := json.Unmarshal(raw, &one); err2 != nil {
				return nil, err
			}
			list = []scimGroupMemberInput{one}
		}
		ids := make([]int64, 0, len(list))
		for _, m := range list {
			id, err := strconv.ParseInt(strings.TrimSpace(m.Value), 10, 64)
			if err != nil || id <= 0 {
				return nil, errors.New("invalid member value")
			}
			ids = append(ids, id)
		}
		return ids, nil
	}
	applyValue := func(key string, value json.RawMessage) error {
		switch strings.ToLower(strings.TrimPrefix(strings.TrimSpace(key), "/")) {
		case "displayname":
			var v string
			if err := json.Unmarshal(value, &v); err != nil {
				return err
			}
			displayName = v
		case "externalid":
			var v string
			if err := json.Unmarshal(value, &v); err != nil {
				return err
			}
			externalID = v
		case "members":
			ids, err := parseMembers(value)
			if err != nil {
				return err
			}
			for _, id := range ids {
				members[id] = true
			}
		}
		return nil
	}
	for _, op := range req.Operations {
		action := strings.ToLower(strings.TrimSpace(op.Op))
		if action != "replace" && action != "add" && action != "remove" {
			writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "Unsupported PATCH operation")
			return
		}
		path := strings.TrimPrefix(strings.TrimSpace(op.Path), "/")
		if path == "" {
			if action == "remove" {
				continue
			}
			var obj map[string]json.RawMessage
			if err := json.Unmarshal(op.Value, &obj); err != nil {
				writeSCIMError(w, http.StatusBadRequest, "invalidSyntax", "PATCH value must be an object")
				return
			}
			for k, v := range obj {
				if err := applyValue(k, v); err != nil {
					writeSCIMError(w, http.StatusBadRequest, "invalidValue", "Invalid PATCH value")
					return
				}
			}
			continue
		}
		switch strings.ToLower(path) {
		case "displayname", "externalid":
			if action == "remove" {
				if strings.EqualFold(path, "externalId") {
					externalID = ""
				}
				continue
			}
			if err := applyValue(path, op.Value); err != nil {
				writeSCIMError(w, http.StatusBadRequest, "invalidValue", "Invalid PATCH value")
				return
			}
		case "members":
			if action == "remove" {
				if len(op.Value) == 0 || string(op.Value) == "null" {
					members = map[int64]bool{}
					continue
				}
				ids, err := parseMembers(op.Value)
				if err != nil {
					writeSCIMError(w, http.StatusBadRequest, "invalidValue", "Invalid PATCH value")
					return
				}
				for _, id := range ids {
					delete(members, id)
				}
				continue
			}
			ids, err := parseMembers(op.Value)
			if err != nil {
				writeSCIMError(w, http.StatusBadRequest, "invalidValue", "Invalid PATCH value")
				return
			}
			if action == "replace" {
				members = map[int64]bool{}
			}
			for _, id := range ids {
				members[id] = true
			}
		default:
			if m := scimMemberFilterPattern.FindStringSubmatch(path); m != nil && action == "remove" {
				id, _ := strconv.ParseInt(m[1], 10, 64)
				delete(members, id)
			}
		}
	}
	ids := make([]int64, 0, len(members))
	for id := range members {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	in := &scimGroupInput{DisplayName: displayName, ExternalID: externalID, Members: make([]scimGroupMemberInput, 0, len(ids))}
	for _, id := range ids {
		in.Members = append(in.Members, scimGroupMemberInput{Value: strconv.FormatInt(id, 10)})
	}
	parsed, reason := parseSCIMGroupInput(in)
	if parsed == nil {
		writeSCIMError(w, http.StatusBadRequest, "invalidValue", reason)
		return
	}
	s.handleSCIMGroupUpdate(w, r, g, parsed)
}

func (s *Server) handleSCIMDeleteGroup(w http.ResponseWriter, r *http.Request, g *store.ScimGroup) {
	ctx := r.Context()
	oldMembers := scimGroupMemberIDs(g)
	if _, err := s.store.DeleteScimGroup(ctx, g.ID); err != nil {
		s.log.Warn("删除 SCIM 组失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	if err := s.scimSyncGroupRoles(ctx, g.DisplayName, oldMembers, "", nil); err != nil {
		s.log.Warn("删除 SCIM 组后同步角色失败", "err", err)
		writeSCIMError(w, http.StatusInternalServerError, "", "Temporary server error")
		return
	}
	s.scimGroupAudit(ctx, auditScimGroupDelete, g, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) scimGroupRoleConfig(ctx context.Context) (*oidc.Config, error) {
	cfg, err := s.loadOIDC(ctx)
	if err != nil {
		return nil, err
	}
	if !oidcSlotEnabled(cfg) {
		return nil, nil
	}
	return cfg, nil
}

func scimMappedRoles(cfg *oidc.Config, names []string) []int64 {
	if cfg == nil || len(names) == 0 {
		return nil
	}
	return dedupe(cfg.MatchRoles(names))
}

// scimSyncGroupRoles 在组创建/更新/删除后，按「登录方式」里的 OIDC 组→角色映射调整成员角色。
// 只处理本次变更组名映射到的角色；用户从 ID token 组或其它 SCIM 组得到的角色保留。
func (s *Server) scimSyncGroupRoles(ctx context.Context, oldName string, oldMembers []int64, newName string, newMembers []int64) error {
	cfg, err := s.scimGroupRoleConfig(ctx)
	if err != nil {
		return err
	}
	if cfg == nil {
		return nil
	}
	roles, err := s.store.ListRoles(ctx)
	if err != nil {
		return err
	}
	exists := map[int64]bool{}
	for _, r := range roles {
		exists[r.ID] = true
	}
	filter := func(ids []int64) []int64 {
		out := make([]int64, 0, len(ids))
		for _, id := range ids {
			if exists[id] {
				out = append(out, id)
			}
		}
		return out
	}
	oldMapped := []int64{}
	if oldName != "" {
		oldMapped = filter(scimMappedRoles(cfg, []string{oldName}))
	}
	newMapped := []int64{}
	if newName != "" {
		newMapped = filter(scimMappedRoles(cfg, []string{newName}))
	}
	if len(oldMapped) == 0 && len(newMapped) == 0 {
		return nil
	}
	newSet := map[int64]bool{}
	for _, id := range newMembers {
		newSet[id] = true
	}
	affected := map[int64]bool{}
	for _, id := range oldMembers {
		affected[id] = true
	}
	for _, id := range newMembers {
		affected[id] = true
	}
	for userID := range affected {
		a, err := s.store.UserAccess(ctx, userID)
		if err != nil {
			return err
		}
		current := dedupe(append([]int64{}, a.RoleIDs...))
		idpGroups, err := s.store.ListUserOIDCGroups(ctx, userID)
		if err != nil {
			return err
		}
		scimGroups, err := s.store.ScimGroupNamesByUser(ctx, userID)
		if err != nil {
			return err
		}
		keep := map[int64]bool{}
		for _, id := range filter(scimMappedRoles(cfg, append(idpGroups, scimGroups...))) {
			keep[id] = true
		}
		next := make([]int64, 0, len(current)+len(newMapped))
		for _, id := range current {
			if slices.Contains(oldMapped, id) && !keep[id] {
				continue
			}
			next = append(next, id)
		}
		if newSet[userID] {
			for _, id := range newMapped {
				if !slices.Contains(next, id) {
					next = append(next, id)
				}
			}
		}
		next, err = s.syncedRoles(ctx, "scim", s.usernameByID(ctx, userID), current, next)
		if err != nil {
			return err
		}
		cur := append([]int64{}, current...)
		slices.Sort(cur)
		slices.Sort(next)
		if slices.Equal(cur, next) {
			continue
		}
		if err := s.store.SetUserRoles(ctx, userID, next); err != nil {
			return err
		}
	}
	return nil
}
