package api

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/registry"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

// 员工 DSH 上报已装插件（装机统计，#379）。接入插件在清单变化时、以及每隔几小时上报一次全量清单；
// 服务端按设备（令牌族）整体替换。只收名字、版本、是否启用、是否 DSH 官方自带和来源类别，
// 不收安装来源原文。

const (
	maxInventoryPlugins   = 500
	maxInventoryBodyBytes = 256 << 10
)

var inventorySourceKinds = map[string]bool{"official": true, "registry": true, "git": true, "path": true, "url": true, "other": true}

func (s *Server) handleDshPluginInventory(w http.ResponseWriter, r *http.Request) {
	v, ok := s.dshAuth(w, r)
	if !ok {
		return
	}
	if v.tokenID == 0 {
		writeErr(w, http.StatusBadRequest, "只接受 DSH 接入令牌上报")
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "请求体必须是 application/json")
		return
	}
	// 不拒绝未知字段：新版接入插件可能多报几项，旧服务端照收已知的部分。
	var req struct {
		Plugins []store.DshPluginEntry `json:"plugins"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxInventoryBodyBytes)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求体格式错误："+err.Error())
		return
	}
	if len(req.Plugins) > maxInventoryPlugins {
		writeErr(w, http.StatusBadRequest, "插件太多，最多 "+strconv.Itoa(maxInventoryPlugins)+" 个")
		return
	}
	items := normalizeInventory(req.Plugins)
	err := s.store.ReplaceDshPluginInventory(context.WithoutCancel(r.Context()), v.tokenID, v.user.ID, items)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusUnauthorized, "令牌已失效")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	resp := map[string]any{"ok": true, "accepted": len(items)}
	// 私装名单只用来提醒员工（#378），查不到不影响上报
	if unmanaged, err := s.unmanagedPlugins(r.Context(), items); err != nil {
		s.log.Warn("查私装插件失败", "err", err)
	} else {
		resp["unmanaged"] = unmanaged
	}
	writeJSON(w, http.StatusOK, resp)
}

// unmanagedPlugins 挑出既不在企业插件源上架、也不是 DSH 官方自带的插件，口径和管理端的「私装」相同。
func (s *Server) unmanagedPlugins(ctx context.Context, items []store.DshPluginEntry) ([]string, error) {
	out := []string{}
	if !slices.ContainsFunc(items, func(p store.DshPluginEntry) bool { return !p.Official }) {
		return out, nil
	}
	published, err := s.store.PublishedPluginVersions(ctx)
	if err != nil {
		return nil, err
	}
	managed := map[string]bool{}
	for _, v := range published {
		managed[v.Name] = true
	}
	for _, p := range items {
		if !p.Official && !managed[p.Name] {
			out = append(out, p.Name)
		}
	}
	return out, nil
}

// normalizeInventory 丢掉非法包名、按名字去重，截短版本号，未知来源类别记为 other。
func normalizeInventory(in []store.DshPluginEntry) []store.DshPluginEntry {
	seen := map[string]bool{}
	out := make([]store.DshPluginEntry, 0, len(in))
	for _, p := range in {
		p.Name = strings.TrimSpace(p.Name)
		if !registry.ValidName(p.Name) || seen[p.Name] {
			continue
		}
		seen[p.Name] = true
		p.Version = strings.TrimSpace(p.Version)
		if len(p.Version) > 64 {
			p.Version = p.Version[:64]
		}
		// DSH 自己的基础包（@deepseek-ai/dsh-base 等）不带官方标记。只认从 npm 源来的：本机目录里的包可以随便起这个名字
		if strings.HasPrefix(p.Name, "@deepseek-ai/") && p.SourceKind == "registry" {
			p.Official = true
		}
		if p.Official {
			p.SourceKind = "official"
		} else if !inventorySourceKinds[p.SourceKind] || p.SourceKind == "official" {
			p.SourceKind = "other"
		}
		out = append(out, p)
	}
	return out
}

type pluginInstallVersion struct {
	Version string `json:"version"`
	Devices int    `json:"devices"`
}

type pluginInstallSummary struct {
	Name string `json:"name"`
	// 企业 npm 源里有已上架版本（企业托管或审核通过的上游插件）
	Managed       bool   `json:"managed"`
	Official      bool   `json:"official"`
	LatestVersion string `json:"latest_version"`
	// 能力管理里的下发方式：auto / optional，没设策略为空
	Delivery        string                 `json:"delivery"`
	Devices         int                    `json:"devices"`
	Users           int                    `json:"users"`
	EnabledDevices  int                    `json:"enabled_devices"`
	OutdatedDevices int                    `json:"outdated_devices"`
	SourceKinds     map[string]int         `json:"source_kinds"`
	Versions        []pluginInstallVersion `json:"versions"`
}

type pluginInstallRow struct {
	store.DshPluginInstall
	Outdated bool `json:"outdated"`
}

// handleAdminPluginInstalls 汇总最近 days 天（默认 30，最多 90）上报过的装机情况。
// 带 name 时再返回这个插件逐台设备的明细；带 department 时只统计该部门。
func (s *Server) handleAdminPluginInstalls(w http.ResponseWriter, r *http.Request) {
	days := 30
	if d := r.URL.Query().Get("days"); d != "" {
		n, err := strconv.Atoi(d)
		if err != nil || n < 1 || n > 90 {
			writeErr(w, http.StatusBadRequest, "days 取 1 到 90")
			return
		}
		days = n
	}
	department := strings.TrimSpace(r.URL.Query().Get("department"))
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	ctx := r.Context()
	rows, err := s.store.ListDshPluginInstalls(ctx, time.Now().Add(-time.Duration(days)*24*time.Hour), department)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	published, err := s.store.PublishedPluginVersions(ctx)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	latest := map[string]string{}
	for _, pv := range published {
		if cur, ok := latest[pv.Name]; !ok || registry.CompareVersions(pv.Version, cur) > 0 {
			latest[pv.Name] = pv.Version
		}
	}
	policies, err := s.store.PluginPolicies(ctx)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}

	byName := map[string]*pluginInstallSummary{}
	usersOf := map[string]map[int64]bool{}
	versionsOf := map[string]map[string]int{}
	devices := map[string]bool{}
	users := map[int64]bool{}
	var detail []pluginInstallRow
	for _, row := range rows {
		devices[row.DeviceKey] = true
		users[row.UserID] = true
		sum := byName[row.Name]
		if sum == nil {
			_, managed := latest[row.Name]
			sum = &pluginInstallSummary{Name: row.Name, Managed: managed, LatestVersion: latest[row.Name],
				Official: true, Delivery: policies[row.Name].Delivery, SourceKinds: map[string]int{}}
			byName[row.Name] = sum
			usersOf[row.Name] = map[int64]bool{}
			versionsOf[row.Name] = map[string]int{}
		}
		outdated := sum.LatestVersion != "" && row.Version != "" && registry.CompareVersions(row.Version, sum.LatestVersion) < 0
		sum.Devices++
		usersOf[row.Name][row.UserID] = true
		versionsOf[row.Name][row.Version]++
		sum.SourceKinds[row.SourceKind]++
		if row.Enabled {
			sum.EnabledDevices++
		}
		// 每台设备都是官方自带才算官方：有一台从本机目录装了同名的包，也要让管理员看到
		if !row.Official {
			sum.Official = false
		}
		if outdated {
			sum.OutdatedDevices++
		}
		if name != "" && row.Name == name {
			detail = append(detail, pluginInstallRow{DshPluginInstall: *row, Outdated: outdated})
		}
	}
	plugins := make([]*pluginInstallSummary, 0, len(byName))
	unmanaged := 0
	for n, sum := range byName {
		sum.Users = len(usersOf[n])
		for ver, c := range versionsOf[n] {
			sum.Versions = append(sum.Versions, pluginInstallVersion{Version: ver, Devices: c})
		}
		slices.SortFunc(sum.Versions, func(a, b pluginInstallVersion) int { return registry.CompareVersions(b.Version, a.Version) })
		if !sum.Managed && !sum.Official {
			unmanaged++
		}
		plugins = append(plugins, sum)
	}
	slices.SortFunc(plugins, func(a, b *pluginInstallSummary) int {
		if a.Devices != b.Devices {
			return b.Devices - a.Devices
		}
		return strings.Compare(a.Name, b.Name)
	})
	resp := map[string]any{
		"days": days,
		"summary": map[string]int{
			"devices":           len(devices),
			"users":             len(users),
			"plugins":           len(plugins),
			"unmanaged_plugins": unmanaged,
		},
		"plugins": plugins,
	}
	if name != "" {
		if detail == nil {
			detail = []pluginInstallRow{}
		}
		resp["installs"] = detail
	}
	writeJSON(w, http.StatusOK, resp)
}
