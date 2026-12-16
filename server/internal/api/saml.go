package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
	dsig "github.com/russellhaering/goxmldsig"

	"github.com/hikariming/dsh-ee/server/internal/rbac"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

// SAML 2.0 SP：与 OIDC 并列的企业统一登录方式。
// 当前支持 SP 发起的登录（HTTP-Redirect AuthnRequest、HTTP-POST Response）、
// 断言签名校验、自动建号 / 预建账号首次绑定；不支持 IdP 发起登录、SLO 和角色映射。

const (
	samlSettingsKey  = "saml"
	samlStateKind    = "saml_state"
	samlStateCookie  = "dsh_ee_saml"
	samlStateTTL     = 10 * time.Minute
	samlACSPath      = "/api/auth/saml/acs"
	samlMetadataPath = "/api/auth/saml/metadata"
)

type samlConfig struct {
	Enabled         bool   `json:"enabled"`
	Name            string `json:"name"`
	IdPMetadataXML  string `json:"idpMetadataXml"`
	UsernameAttr    string `json:"usernameAttr"`
	DisplayNameAttr string `json:"displayNameAttr"`
	EmailAttr       string `json:"emailAttr"`
	DepartmentAttr  string `json:"departmentAttr"`
	AutoCreate      bool   `json:"autoCreate"`
}

func defaultSAMLConfig() samlConfig {
	return samlConfig{
		Name:            "企业统一登录（SAML）",
		DisplayNameAttr: "displayName",
		EmailAttr:       "mail",
		DepartmentAttr:  "department",
		AutoCreate:      true,
	}
}

type samlStored struct {
	samlConfig
	SPKeyEnc  string `json:"spKeyEnc,omitempty"`
	SPCertPEM string `json:"spCertPem,omitempty"`
}

type samlView struct {
	samlConfig
	MetadataURL   string `json:"metadataUrl"`
	ACSURL        string `json:"acsUrl"`
	EntityID      string `json:"entityId"`
	IdPEntityID   string `json:"idpEntityId"`
	IdPSSOURL     string `json:"idpSsoUrl"`
	SPKeySet      bool   `json:"spKeySet"`
	SPMetadataXML string `json:"spMetadataXml"`
}

type samlIdentity struct {
	Subject     string
	Username    string
	DisplayName string
	Email       string
	Department  string
}

type samlPending struct {
	RequestID string `json:"requestId"`
	Next      string `json:"next"`
}

var (
	errSAMLConflict  = errors.New("dsh-ee 里已有同名的本地、LDAP 或 OIDC 账号，不能用 SAML 登录；请联系管理员")
	errSAMLIdentity  = errors.New("这个用户名在 dsh-ee 里已绑定另一个 SAML 身份；如果是你的账号在身份提供方重建过，请联系管理员解除绑定")
	errSAMLNoSubject = errors.New("SAML 断言没有返回 NameID，不能登录；请联系管理员")
)

func (s *Server) loadSAML(ctx context.Context) (*samlStored, error) {
	st := samlStored{samlConfig: defaultSAMLConfig()}
	if _, err := s.store.GetSettingJSON(ctx, samlSettingsKey, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (s *Server) samlEnabled(ctx context.Context) (*samlStored, bool) {
	st, err := s.loadSAML(ctx)
	if err != nil || !st.Enabled || st.IdPMetadataXML == "" || st.SPKeyEnc == "" || st.SPCertPEM == "" {
		return nil, false
	}
	return st, true
}

func (s *Server) saveSAML(ctx context.Context, st *samlStored, userID int64) error {
	return s.store.PutSettingJSON(ctx, samlSettingsKey, st, userID)
}

func samlMetadataProblem(md *saml.EntityDescriptor) string {
	if md == nil {
		return "缺少 IdP 元数据"
	}
	if strings.TrimSpace(md.EntityID) == "" {
		return "IdP 元数据缺少 entityID"
	}
	redirect, signing := false, false
	for _, d := range md.IDPSSODescriptors {
		for _, sso := range d.SingleSignOnServices {
			if sso.Binding == saml.HTTPRedirectBinding && sso.Location != "" {
				redirect = true
			}
		}
		for _, kd := range d.KeyDescriptors {
			if (kd.Use == "" || kd.Use == "signing") && len(kd.KeyInfo.X509Data.X509Certificates) > 0 {
				signing = true
			}
		}
	}
	if !redirect {
		return "IdP 元数据里没有 HTTP-Redirect 的 SingleSignOnService"
	}
	if !signing {
		return "IdP 元数据里没有签名证书"
	}
	return ""
}

// normalizeAndValidate 规范化配置并校验 IdP 元数据；开启时必须有可用元数据。
func (c *samlConfig) normalizeAndValidate() (*saml.EntityDescriptor, string) {
	c.Name = strings.TrimSpace(c.Name)
	c.IdPMetadataXML = strings.TrimSpace(c.IdPMetadataXML)
	c.UsernameAttr = strings.TrimSpace(c.UsernameAttr)
	c.DisplayNameAttr = strings.TrimSpace(c.DisplayNameAttr)
	c.EmailAttr = strings.TrimSpace(c.EmailAttr)
	c.DepartmentAttr = strings.TrimSpace(c.DepartmentAttr)
	if c.Name == "" {
		c.Name = defaultSAMLConfig().Name
	}
	if utf8.RuneCountInString(c.Name) > 32 {
		return nil, "登录按钮上的名字最多 32 个字符"
	}
	for _, v := range []string{c.UsernameAttr, c.DisplayNameAttr, c.EmailAttr, c.DepartmentAttr} {
		if len([]rune(v)) > 255 || strings.ContainsAny(v, "\r\n") {
			return nil, "属性名不能超过 255 个字符，也不能包含换行"
		}
	}
	if len(c.IdPMetadataXML) > 1<<20 {
		return nil, "IdP 元数据不能超过 1 MiB"
	}
	if c.IdPMetadataXML == "" {
		if c.Enabled {
			return nil, "开启 SAML 登录需要填写 IdP 元数据 XML"
		}
		return nil, ""
	}
	md, err := samlsp.ParseMetadata([]byte(c.IdPMetadataXML))
	if err != nil {
		return nil, "IdP 元数据解析失败：" + err.Error()
	}
	if msg := samlMetadataProblem(md); msg != "" {
		return nil, msg
	}
	if c.Enabled && md == nil {
		return nil, "开启 SAML 登录需要可用的 IdP 元数据"
	}
	return md, ""
}

func newSAMLSPKeyPair() (*rsa.PrivateKey, *x509.Certificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "dsh-ee SAML Service Provider"},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	return key, cert, nil
}

func (s *Server) ensureSAMLKeyPair(st *samlStored) error {
	if st.SPKeyEnc != "" && st.SPCertPEM != "" {
		return nil
	}
	if s.box == nil {
		return errors.New("主密钥未初始化，无法生成 SAML SP 密钥")
	}
	key, cert, err := newSAMLSPKeyPair()
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	sealed, err := s.box.Seal(keyPEM)
	if err != nil {
		return err
	}
	st.SPKeyEnc = base64.StdEncoding.EncodeToString(sealed)
	st.SPCertPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
	return nil
}

func (s *Server) samlKeyPair(st *samlStored) (*rsa.PrivateKey, *x509.Certificate, error) {
	if st.SPKeyEnc == "" || st.SPCertPEM == "" {
		return nil, nil, nil
	}
	if s.box == nil {
		return nil, nil, errors.New("主密钥未初始化，无法读取 SAML SP 密钥")
	}
	raw, err := base64.StdEncoding.DecodeString(st.SPKeyEnc)
	if err != nil {
		return nil, nil, err
	}
	keyPEM, err := s.box.Open(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("解密 SAML SP 密钥（主密钥是否换过？）: %w", err)
	}
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil || keyBlock.Type != "RSA PRIVATE KEY" {
		return nil, nil, errors.New("SAML SP 私钥格式不正确")
	}
	key, err := x509.ParsePKCS1PrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	certBlock, _ := pem.Decode([]byte(st.SPCertPEM))
	if certBlock == nil || certBlock.Type != "CERTIFICATE" {
		return nil, nil, errors.New("SAML SP 证书格式不正确")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	return key, cert, nil
}

func (s *Server) samlURLs(r *http.Request) (metadataURL, acsURL, entityID string) {
	base := s.publicBase(r)
	metadataURL = base + samlMetadataPath
	acsURL = base + samlACSPath
	entityID = metadataURL
	return
}

func (s *Server) samlServiceProvider(r *http.Request, st *samlStored, md *saml.EntityDescriptor) (*saml.ServiceProvider, error) {
	key, cert, err := s.samlKeyPair(st)
	if err != nil {
		return nil, err
	}
	if key == nil {
		return nil, errors.New("SAML SP 密钥尚未生成")
	}
	metadataURL, acsURL, entityID := s.samlURLs(r)
	mu, err := url.Parse(metadataURL)
	if err != nil {
		return nil, err
	}
	au, err := url.Parse(acsURL)
	if err != nil {
		return nil, err
	}
	return &saml.ServiceProvider{
		EntityID:                         entityID,
		Key:                              key,
		Certificate:                      cert,
		MetadataURL:                      *mu,
		AcsURL:                           *au,
		IDPMetadata:                      md,
		SignatureMethod:                  dsig.RSASHA256SignatureMethod,
		RejectSHA1Signatures:             true,
		AssertionConsumerServiceBindings: []string{saml.HTTPPostBinding},
		AllowIDPInitiated:                false,
	}, nil
}

func (s *Server) samlSPMetadata(r *http.Request, st *samlStored) (string, error) {
	if st.SPKeyEnc == "" || st.SPCertPEM == "" {
		return "", nil
	}
	sp, err := s.samlServiceProvider(r, st, nil)
	if err != nil {
		return "", err
	}
	out, err := xml.MarshalIndent(sp.Metadata(), "", "  ")
	if err != nil {
		return "", err
	}
	return xml.Header + string(out), nil
}

func (s *Server) samlViewFor(r *http.Request, st *samlStored) (samlView, error) {
	metadataURL, acsURL, entityID := s.samlURLs(r)
	v := samlView{
		samlConfig:  st.samlConfig,
		MetadataURL: metadataURL,
		ACSURL:      acsURL,
		EntityID:    entityID,
		SPKeySet:    st.SPKeyEnc != "" && st.SPCertPEM != "",
	}
	if st.IdPMetadataXML != "" {
		if md, err := samlsp.ParseMetadata([]byte(st.IdPMetadataXML)); err == nil {
			v.IdPEntityID = md.EntityID
			for _, d := range md.IDPSSODescriptors {
				for _, sso := range d.SingleSignOnServices {
					if sso.Binding == saml.HTTPRedirectBinding && sso.Location != "" {
						v.IdPSSOURL = sso.Location
						break
					}
				}
			}
		}
	}
	if v.SPKeySet {
		xmlText, err := s.samlSPMetadata(r, st)
		if err != nil {
			return v, err
		}
		v.SPMetadataXML = xmlText
	}
	return v, nil
}

// GET /api/admin/auth/saml
func (s *Server) handleGetSAML(w http.ResponseWriter, r *http.Request) {
	st, err := s.loadSAML(r.Context())
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	v, err := s.samlViewFor(r, st)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// PUT /api/admin/auth/saml
func (s *Server) handlePutSAML(w http.ResponseWriter, r *http.Request) {
	var req samlConfig
	if !readJSON(w, r, &req) {
		return
	}
	st, err := s.loadSAML(r.Context())
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	st.samlConfig = req
	md, msg := st.normalizeAndValidate()
	if msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	if err := s.ensureSAMLKeyPair(st); err != nil {
		s.internalErr(w, r, err)
		return
	}
	if err := s.saveSAML(r.Context(), st, currentUser(r).ID); err != nil {
		s.internalErr(w, r, err)
		return
	}
	idpEntity := ""
	if md != nil {
		idpEntity = md.EntityID
	}
	s.audit(r, auditSettingsUpdate, "saml", map[string]any{
		"enabled": st.Enabled, "name": st.Name, "auto_create": st.AutoCreate, "idp_entity_id": idpEntity,
	})
	v, err := s.samlViewFor(r, st)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// GET /api/auth/saml/start?next=…：生成 AuthnRequest 并跳到 IdP。
func (s *Server) handleSAMLStart(w http.ResponseWriter, r *http.Request) {
	st, ok := s.samlEnabled(r.Context())
	if !ok {
		samlLoginError(w, r, "没有开启 SAML 登录")
		return
	}
	md, err := samlsp.ParseMetadata([]byte(st.IdPMetadataXML))
	if err != nil {
		samlLoginError(w, r, "SAML 登录配置不完整，请联系管理员")
		return
	}
	sp, err := s.samlServiceProvider(r, st, md)
	if err != nil {
		s.log.Warn("准备 SAML SP 失败", "err", err)
		samlLoginError(w, r, "SAML 登录暂时不可用，请稍后再试或联系管理员")
		return
	}
	idpURL := sp.GetSSOBindingLocation(saml.HTTPRedirectBinding)
	if idpURL == "" {
		samlLoginError(w, r, "SAML 登录配置不完整，请联系管理员")
		return
	}
	authn, err := sp.MakeAuthenticationRequest(idpURL, saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		s.log.Warn("生成 SAML AuthnRequest 失败", "err", err)
		samlLoginError(w, r, "SAML 登录暂时不可用，请稍后再试或联系管理员")
		return
	}
	state := randString(24)
	next := safeNext(r.URL.Query().Get("next"))
	if err := s.putSAMLState(r.Context(), state, samlPending{RequestID: authn.ID, Next: next}, samlStateTTL); err != nil {
		s.log.Warn("保存 SAML 登录状态失败", "err", err)
		samlLoginError(w, r, "SAML 登录暂时不可用，请稍后再试或联系管理员")
		return
	}
	redirectURL, err := authn.Redirect(state, sp)
	if err != nil {
		s.log.Warn("生成 SAML 跳转地址失败", "err", err)
		samlLoginError(w, r, "SAML 登录暂时不可用，请稍后再试或联系管理员")
		return
	}
	s.setSAMLStateCookie(w, state, int(samlStateTTL.Seconds()))
	http.Redirect(w, r, redirectURL.String(), http.StatusFound)
}

// POST /api/auth/saml/acs：接收 IdP 的 SAMLResponse。
func (s *Server) handleSAMLACS(w http.ResponseWriter, r *http.Request) {
	s.clearSAMLStateCookie(w)
	if err := r.ParseForm(); err != nil {
		samlLoginError(w, r, "登录请求格式不正确，请重新登录")
		return
	}
	state := r.PostForm.Get("RelayState")
	c, err := r.Cookie(samlStateCookie)
	if state == "" || err != nil || c.Value != state {
		samlLoginError(w, r, "登录请求已失效，请重新登录")
		return
	}
	pending, err := s.takeSAMLState(r.Context(), state)
	switch {
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrEphemeralStateExpired):
		samlLoginError(w, r, "登录请求已失效，请重新登录")
		return
	case err != nil:
		s.log.Warn("读取 SAML 登录状态失败", "err", err)
		samlLoginError(w, r, "SAML 登录暂时不可用，请稍后再试或联系管理员")
		return
	}
	st, ok := s.samlEnabled(r.Context())
	if !ok {
		samlLoginError(w, r, "SAML 登录未开启或配置已变更")
		return
	}
	md, err := samlsp.ParseMetadata([]byte(st.IdPMetadataXML))
	if err != nil {
		samlLoginError(w, r, "SAML 登录配置不完整，请联系管理员")
		return
	}
	sp, err := s.samlServiceProvider(r, st, md)
	if err != nil {
		s.log.Warn("准备 SAML SP 失败", "err", err)
		samlLoginError(w, r, "SAML 登录暂时不可用，请稍后再试或联系管理员")
		return
	}
	assertion, err := sp.ParseResponse(r, []string{pending.RequestID})
	if err != nil {
		s.log.Warn("SAML 断言校验失败", "err", err)
		s.auditAs(r, nil, auditLoginFailed, "", map[string]any{"via": "saml", "reason": truncate(err.Error(), 200)})
		samlLoginError(w, r, "SAML 登录失败，请稍后再试或联系管理员")
		return
	}
	id, err := samlIdentityFromAssertion(assertion, &st.samlConfig)
	if err != nil {
		s.auditAs(r, nil, auditLoginFailed, "", map[string]any{"via": "saml", "reason": err.Error()})
		samlLoginError(w, r, err.Error())
		return
	}
	u, err := s.provisionSAML(r.Context(), id, st.AutoCreate)
	if err != nil {
		switch {
		case errors.Is(err, errNotProvisioned), errors.Is(err, errSAMLConflict), errors.Is(err, errSAMLIdentity), errors.Is(err, errSAMLNoSubject), errors.Is(err, errBadCredentials):
			s.auditAs(r, nil, auditLoginFailed, id.Username, map[string]any{"via": "saml", "reason": err.Error()})
			samlLoginError(w, r, err.Error())
		default:
			s.log.Error("SAML 建号失败", "err", err)
			samlLoginError(w, r, "登录失败，请联系管理员")
		}
		return
	}
	s.finishSAMLLogin(w, r, u, pending.Next)
}

// GET /api/auth/saml/metadata：SP 元数据（IdP 侧导入用）。
func (s *Server) handleSAMLMetadata(w http.ResponseWriter, r *http.Request) {
	st, err := s.loadSAML(r.Context())
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	md, err := s.samlSPMetadata(r, st)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if md == "" {
		writeErr(w, http.StatusNotFound, "SAML 尚未配置")
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml; charset=utf-8")
	_, _ = w.Write([]byte(md))
}

func samlIdentityFromAssertion(a *saml.Assertion, cfg *samlConfig) (samlIdentity, error) {
	if a == nil || a.Subject == nil || a.Subject.NameID == nil || strings.TrimSpace(a.Subject.NameID.Value) == "" {
		return samlIdentity{}, errSAMLNoSubject
	}
	id := samlIdentity{Subject: strings.TrimSpace(a.Subject.NameID.Value)}
	attrs := map[string]string{}
	for _, stmt := range a.AttributeStatements {
		for _, attr := range stmt.Attributes {
			val := ""
			for _, v := range attr.Values {
				if v.NameID != nil && strings.TrimSpace(v.NameID.Value) != "" {
					val = v.NameID.Value
					break
				}
				if strings.TrimSpace(v.Value) != "" {
					val = v.Value
					break
				}
			}
			if val == "" {
				continue
			}
			for _, k := range []string{attr.Name, attr.FriendlyName} {
				k = strings.ToLower(strings.TrimSpace(k))
				if k != "" {
					if _, exists := attrs[k]; !exists {
						attrs[k] = val
					}
				}
			}
		}
	}
	get := func(name string) string {
		return attrs[strings.ToLower(strings.TrimSpace(name))]
	}
	id.Username = get(cfg.UsernameAttr)
	if id.Username == "" {
		id.Username = id.Subject
	}
	id.DisplayName = get(cfg.DisplayNameAttr)
	id.Email = get(cfg.EmailAttr)
	id.Department = get(cfg.DepartmentAttr)
	if id.DisplayName == "" {
		id.DisplayName = id.Username
	}
	return id, nil
}

func samlUsername(raw, subject string) string {
	if name := oidcUsername(raw); name != "" {
		return name
	}
	sum := sha256.Sum256([]byte(subject))
	return "saml-" + hex.EncodeToString(sum[:8])
}

func (s *Server) provisionSAML(ctx context.Context, id samlIdentity, autoCreate bool) (*store.User, error) {
	if id.Subject == "" {
		return nil, errSAMLNoSubject
	}
	name := samlUsername(id.Username, id.Subject)
	var u *store.User
	if bySub, err := s.store.GetUserByExternalDN(ctx, store.AuthSAML, id.Subject); err != nil {
		if !notFound(err) {
			return nil, err
		}
	} else if bySub != nil {
		u = bySub
		if u.Username != name {
			s.log.Info("SAML 用户名声明已变化，沿用已绑定 NameID 的账号", "user", u.Username, "claim", name)
		}
	}
	if u == nil {
		var err error
		u, err = s.store.GetUserByUsername(ctx, name)
		if err != nil && !notFound(err) {
			return nil, err
		}
	}
	if u != nil && (u.AccountType != store.AccountHuman || u.AuthSource != store.AuthSAML) {
		return nil, errSAMLConflict
	}
	if u == nil {
		if !autoCreate {
			return nil, errNotProvisioned
		}
		zero := int64(0)
		u = &store.User{Username: name, DisplayName: id.DisplayName, Department: id.Department, Email: id.Email,
			AuthSource: store.AuthSAML, ExternalDN: id.Subject, MonthlyTokenLimit: &zero}
		if err := s.store.CreateUser(ctx, u); err != nil {
			if !errors.Is(err, store.ErrDuplicate) {
				return nil, err
			}
			if u, err = s.store.GetUserByUsername(ctx, name); err != nil {
				return nil, err
			}
			if u.AccountType != store.AccountHuman || u.AuthSource != store.AuthSAML {
				return nil, errSAMLConflict
			}
		} else {
			if member, err := s.store.GetRoleByCode(ctx, rbac.RoleMember); err == nil {
				if err := s.store.SetUserRoles(ctx, u.ID, []int64{member.ID}); err != nil {
					return nil, err
				}
			}
			s.log.Info("SAML 用户首次登录，已创建账号", "user", name)
			return s.store.GetUser(ctx, u.ID)
		}
	}
	if u.ExternalDN != "" && u.ExternalDN != id.Subject {
		s.log.Warn("SAML 用户名已绑定另一个 NameID，拒绝登录", "user", name)
		return nil, errSAMLIdentity
	}
	if u.Disabled {
		return nil, errBadCredentials
	}
	var p store.UserPatch
	changed := false
	set := func(dst **string, cur, next string) {
		if next != "" && next != cur {
			*dst = &next
			changed = true
		}
	}
	set(&p.DisplayName, u.DisplayName, id.DisplayName)
	set(&p.Department, u.Department, id.Department)
	set(&p.Email, u.Email, id.Email)
	set(&p.ExternalDN, u.ExternalDN, id.Subject)
	if changed {
		if err := s.store.UpdateUser(ctx, u.ID, p); err != nil {
			return nil, err
		}
	}
	return s.store.GetUser(ctx, u.ID)
}

func (s *Server) finishSAMLLogin(w http.ResponseWriter, r *http.Request, u *store.User, next string) {
	if err := s.store.TouchLogin(r.Context(), u.ID); err != nil {
		s.log.Warn("记录登录时间失败", "err", err)
	}
	s.auditAs(r, u, auditLogin, u.Username, map[string]any{"via": "saml", "source": u.AuthSource})
	token := secret.Token()
	if err := s.store.CreateSession(r.Context(), secret.Hash(token), u.ID, s.opts.SessionTTL); err != nil {
		s.internalErr(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: token, Path: "/", MaxAge: int(s.opts.SessionTTL.Seconds()), HttpOnly: true, Secure: s.opts.CookieSecure, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, next, http.StatusFound)
}

func (s *Server) putSAMLState(ctx context.Context, state string, p samlPending, ttl time.Duration) error {
	if s.box == nil {
		return errors.New("主密钥未初始化，无法保存 SAML 登录状态")
	}
	plain, err := json.Marshal(p)
	if err != nil {
		return err
	}
	sealed, err := s.box.Seal(plain)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(struct {
		Version int    `json:"v"`
		Enc     string `json:"enc"`
	}{Version: 1, Enc: base64.StdEncoding.EncodeToString(sealed)})
	if err != nil {
		return err
	}
	return s.store.PutEphemeralState(ctx, store.EphemeralState{
		Kind:      samlStateKind,
		StateHash: secret.Hash(state),
		Payload:   payload,
		ExpiresAt: time.Now().UTC().Add(ttl),
	})
}

func (s *Server) takeSAMLState(ctx context.Context, state string) (*samlPending, error) {
	if s.box == nil {
		return nil, errors.New("主密钥未初始化，无法读取 SAML 登录状态")
	}
	st, err := s.store.ConsumeEphemeralState(ctx, samlStateKind, secret.Hash(state))
	if err != nil {
		return nil, err
	}
	var sealed struct {
		Version int    `json:"v"`
		Enc     string `json:"enc"`
	}
	if err := json.Unmarshal(st.Payload, &sealed); err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(sealed.Enc)
	if err != nil {
		return nil, err
	}
	plain, err := s.box.Open(raw)
	if err != nil {
		return nil, fmt.Errorf("解密 SAML state（主密钥是否换过？）: %w", err)
	}
	var p samlPending
	if err := json.Unmarshal(plain, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Server) setSAMLStateCookie(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: samlStateCookie, Value: value, Path: "/api/auth/saml", MaxAge: maxAge,
		HttpOnly: true, Secure: s.opts.CookieSecure, SameSite: http.SameSiteNoneMode})
}

func (s *Server) clearSAMLStateCookie(w http.ResponseWriter) {
	s.setSAMLStateCookie(w, "", -1)
}

func samlLoginError(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/login?saml_error="+url.QueryEscape(msg), http.StatusFound)
}

func (s *Server) samlMethod(ctx context.Context) any {
	st, ok := s.samlEnabled(ctx)
	if !ok {
		return nil
	}
	return map[string]string{"name": st.Name}
}
