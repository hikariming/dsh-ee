package api_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlidp"
	"github.com/crewjam/saml/samlsp"

	"github.com/hikariming/dsh-ee/server/internal/api"
	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

func testSAMLKeyPair(t *testing.T) (*rsa.PrivateKey, *x509.Certificate) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "test SAML IdP"},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(1, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return key, cert
}

type staticSAMLSP struct{ md *saml.EntityDescriptor }

func (p staticSAMLSP) GetServiceProvider(*http.Request, string) (*saml.EntityDescriptor, error) {
	return p.md, nil
}

type staticSAMLSession struct{ s *saml.Session }

func (p staticSAMLSession) GetSession(http.ResponseWriter, *http.Request, *saml.IdpAuthnRequest) *saml.Session {
	return p.s
}

type captureSAMLResponse struct{ req *saml.IdpAuthnRequest }

func (w *captureSAMLResponse) WriteResponse(_ http.ResponseWriter, req *saml.IdpAuthnRequest) error {
	w.req = req
	return nil
}

type samlSettingsView struct {
	Enabled         bool   `json:"enabled"`
	Name            string `json:"name"`
	UsernameAttr    string `json:"usernameAttr"`
	DisplayNameAttr string `json:"displayNameAttr"`
	EmailAttr       string `json:"emailAttr"`
	DepartmentAttr  string `json:"departmentAttr"`
	AutoCreate      bool   `json:"autoCreate"`
	MetadataURL     string `json:"metadataUrl"`
	ACSURL          string `json:"acsUrl"`
	EntityID        string `json:"entityId"`
	IdPEntityID     string `json:"idpEntityId"`
	IdPSSOURL       string `json:"idpSsoUrl"`
	SPKeySet        bool   `json:"spKeySet"`
	SPMetadataXML   string `json:"spMetadataXml"`
}

func TestSAMLLoginFlow(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	if _, err := api.Bootstrap(ctx, st, "admin", "admin-password-123"); err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := secret.NewBox(key)
	if err != nil {
		t.Fatal(err)
	}
	srv := api.New(st, box, api.Options{DataDir: t.TempDir()}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	admin := newClient(t, ts.URL)
	code, body := admin.do("POST", "/api/auth/login", map[string]string{"username": "admin", "password": "admin-password-123"}, nil)
	expect(t, "管理员登录", code, 200, body)

	idpKey, idpCert := testSAMLKeyPair(t)
	idpURL, _ := url.Parse("http://idp.test")
	idp, err := samlidp.New(samlidp.Options{URL: *idpURL, Key: idpKey, Certificate: idpCert, Store: &samlidp.MemoryStore{}})
	if err != nil {
		t.Fatal(err)
	}
	idpMetadataXML, err := xml.MarshalIndent(idp.IDP.Metadata(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}

	// 未配置时没有SP密钥，metadata 端点也不可用。
	code, body = admin.do("GET", "/api/admin/auth/saml", nil, nil)
	expect(t, "读取 SAML 配置", code, 200, body)
	var view samlSettingsView
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatal(err)
	}
	if view.SPKeySet || view.SPMetadataXML != "" {
		t.Fatalf("默认不应生成 SP 密钥：%s", body)
	}
	code, body = admin.do("GET", "/api/auth/saml/metadata", nil, nil)
	expect(t, "未配置时 metadata", code, 404, body)

	code, body = admin.do("PUT", "/api/admin/auth/saml", map[string]any{"enabled": true, "name": "SAML 登录", "idpMetadataXml": "not xml"}, nil)
	expect(t, "非法元数据应拒绝", code, 400, body)
	code, body = admin.do("PUT", "/api/admin/auth/saml", map[string]any{
		"enabled": true, "name": "SAML 登录", "idpMetadataXml": string(idpMetadataXML),
		"usernameAttr": "", "displayNameAttr": "displayName", "emailAttr": "mail", "departmentAttr": "department", "autoCreate": true,
	}, nil)
	expect(t, "保存 SAML 配置", code, 200, body)
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatal(err)
	}
	if !view.Enabled || !view.SPKeySet || view.SPMetadataXML == "" || view.IdPEntityID != idp.IDP.Metadata().EntityID || view.IdPSSOURL == "" {
		t.Fatalf("保存后返回不完整：%s", body)
	}
	code, body = admin.do("GET", "/api/auth/saml/metadata", nil, nil)
	expect(t, "读取 SP metadata", code, 200, body)
	if !strings.Contains(string(body), "<EntityDescriptor") || !strings.Contains(string(body), "AssertionConsumerService") {
		t.Fatalf("SP metadata 不完整：%s", body)
	}
	code, body = admin.do("GET", "/api/auth/methods", nil, nil)
	expect(t, "登录方式", code, 200, body)
	if !strings.Contains(string(body), `"saml":{"name":"SAML 登录"}`) {
		t.Fatalf("登录方式里没有 SAML：%s", body)
	}

	spMetadata, err := samlsp.ParseMetadata([]byte(view.SPMetadataXML))
	if err != nil {
		t.Fatal(err)
	}
	idp.IDP.ServiceProviderProvider = staticSAMLSP{md: spMetadata}
	idp.IDP.SessionProvider = staticSAMLSession{s: &saml.Session{
		ID: "session-1", CreateTime: time.Now().Add(-time.Hour), ExpireTime: time.Now().Add(time.Hour), Index: "index-1",
		NameID: "alice@example.com", NameIDFormat: string(saml.EmailAddressNameIDFormat),
		UserName: "alice", UserEmail: "alice@example.com", UserCommonName: "Alice",
		CustomAttributes: []saml.Attribute{
			{FriendlyName: "displayName", Name: "displayName", Values: []saml.AttributeValue{{Type: "xs:string", Value: "Alice"}}},
			{FriendlyName: "department", Name: "department", Values: []saml.AttributeValue{{Type: "xs:string", Value: "研发部"}}},
		},
	}}
	capture := &captureSAMLResponse{}
	idp.IDP.ResponseWriter = capture

	newBrowser := func() *http.Client {
		jar, _ := cookiejar.New(nil)
		return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	start := func(hc *http.Client) (form saml.IdpAuthnRequestForm, loc string) {
		t.Helper()
		res, err := hc.Get(ts.URL + "/api/auth/saml/start?next=%2Fgo")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusFound {
			t.Fatalf("SAML start 状态 %d", res.StatusCode)
		}
		loc = res.Header.Get("Location")
		idpReq, err := http.NewRequest("GET", loc, nil)
		if err != nil {
			t.Fatal(err)
		}
		capture.req = nil
		rec := httptest.NewRecorder()
		idp.IDP.ServeSSO(rec, idpReq)
		if capture.req == nil {
			t.Fatalf("测试 IdP 未生成响应：%s", rec.Body.String())
		}
		form, err = capture.req.PostBinding()
		if err != nil {
			t.Fatal(err)
		}
		return form, loc
	}
	hc := newBrowser()
	form, _ := start(hc)
	res, err := hc.PostForm(ts.URL+"/api/auth/saml/acs", url.Values{"SAMLResponse": {form.SAMLResponse}, "RelayState": {form.RelayState}})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusFound || res.Header.Get("Location") != "/go" {
		t.Fatalf("SAML 登录应跳回 /go，得到 %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	u, err := st.GetUserByUsername(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if u.AuthSource != store.AuthSAML || u.ExternalDN != "alice@example.com" || u.DisplayName != "Alice" || u.Department != "研发部" || u.Email != "alice@example.com" {
		t.Fatalf("SAML 建号/同步资料不对：%+v", u)
	}
	meRes, err := hc.Get(ts.URL + "/api/auth/me")
	if err != nil {
		t.Fatal(err)
	}
	var me struct {
		Username   string `json:"username"`
		AuthSource string `json:"auth_source"`
	}
	if err := json.NewDecoder(meRes.Body).Decode(&me); err != nil {
		t.Fatal(err)
	}
	meRes.Body.Close()
	if meRes.StatusCode != 200 || me.Username != "alice" || me.AuthSource != store.AuthSAML {
		t.Fatalf("SAML 会话不可用：%d %+v", meRes.StatusCode, me)
	}

	// 篡改断言后，签名校验必须拒绝。
	form2, _ := start(hc)
	raw, err := base64.StdEncoding.DecodeString(form2.SAMLResponse)
	if err != nil {
		t.Fatal(err)
	}
	tampered := append([]byte(nil), raw...)
	// SP 元数据带加密证书时，测试 IdP 会把断言加密；有明文就改显示名，否则改密文中段。
	if i := strings.Index(string(tampered), "Alice"); i >= 0 {
		tampered[i] = 'M'
	} else {
		tampered[len(tampered)/2] ^= 0x01
	}
	bad, err := hc.PostForm(ts.URL+"/api/auth/saml/acs", url.Values{
		"SAMLResponse": {base64.StdEncoding.EncodeToString(tampered)},
		"RelayState":   {form2.RelayState},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, bad.Body)
	bad.Body.Close()
	if bad.StatusCode != http.StatusFound || !strings.Contains(bad.Header.Get("Location"), "/login?saml_error=") {
		t.Fatalf("篡改断言应被拒绝，得到 %d %q", bad.StatusCode, bad.Header.Get("Location"))
	}

	// 关闭自动建号：未开通的用户被拒绝；管理员预建的 SAML 账号首次登录时绑定 NameID。
	code, body = admin.do("PUT", "/api/admin/auth/saml", map[string]any{
		"enabled": true, "name": view.Name, "idpMetadataXml": string(idpMetadataXML),
		"usernameAttr": view.UsernameAttr, "displayNameAttr": view.DisplayNameAttr,
		"emailAttr": view.EmailAttr, "departmentAttr": view.DepartmentAttr, "autoCreate": false,
	}, nil)
	expect(t, "关闭 SAML 自动建号", code, 200, body)
	idp.IDP.SessionProvider = staticSAMLSession{s: &saml.Session{
		ID: "session-bob", CreateTime: time.Now().Add(-time.Hour), ExpireTime: time.Now().Add(time.Hour), Index: "index-bob",
		NameID: "bob@example.com", NameIDFormat: string(saml.EmailAddressNameIDFormat),
		UserName: "bob", UserEmail: "bob@example.com", UserCommonName: "Bob",
		CustomAttributes: []saml.Attribute{
			{FriendlyName: "displayName", Name: "displayName", Values: []saml.AttributeValue{{Type: "xs:string", Value: "Bob"}}},
			{FriendlyName: "department", Name: "department", Values: []saml.AttributeValue{{Type: "xs:string", Value: "财务部"}}},
		},
	}}
	bobBrowser := newBrowser()
	bobForm, _ := start(bobBrowser)
	bobRes, err := bobBrowser.PostForm(ts.URL+"/api/auth/saml/acs", url.Values{"SAMLResponse": {bobForm.SAMLResponse}, "RelayState": {bobForm.RelayState}})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, bobRes.Body)
	bobRes.Body.Close()
	if bobRes.StatusCode != http.StatusFound || !strings.Contains(bobRes.Header.Get("Location"), "/login?saml_error=") {
		t.Fatalf("关闭自动建号后未开通用户应被拒绝，得到 %d %q", bobRes.StatusCode, bobRes.Header.Get("Location"))
	}
	if _, err := st.GetUserByUsername(ctx, "bob"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("未开通的 SAML 用户不应被自动创建：%v", err)
	}
	code, body = admin.do("POST", "/api/admin/users", map[string]any{
		"username": "bob", "display_name": "Bob", "department": "财务部", "auth_source": "saml",
	}, nil)
	expect(t, "预建 SAML 用户", code, 201, body)
	bobForm, _ = start(bobBrowser)
	bobRes, err = bobBrowser.PostForm(ts.URL+"/api/auth/saml/acs", url.Values{"SAMLResponse": {bobForm.SAMLResponse}, "RelayState": {bobForm.RelayState}})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, bobRes.Body)
	bobRes.Body.Close()
	if bobRes.StatusCode != http.StatusFound || bobRes.Header.Get("Location") != "/go" {
		t.Fatalf("预建 SAML 用户登录应成功，得到 %d %q", bobRes.StatusCode, bobRes.Header.Get("Location"))
	}
	bob, err := st.GetUserByUsername(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if bob.AuthSource != store.AuthSAML || bob.ExternalDN != "bob@example.com" {
		t.Fatalf("预建 SAML 用户未绑定 NameID：%+v", bob)
	}
}
