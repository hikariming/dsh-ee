package api

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hikariming/dsh-ee/server/internal/mfa"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

const mfaChallengeTTL = 5 * time.Minute

// userMFAEnabled 返回账号是否已启用并确认 TOTP。
func (s *Server) userMFAEnabled(ctx context.Context, userID int64) (bool, error) {
	m, err := s.store.GetUserMFA(ctx, userID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return m.Confirmed, nil
}

func (s *Server) openMFASecret(secretEnc []byte) (string, error) {
	plain, err := s.box.Open(secretEnc)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (s *Server) writeMFAChallenge(w http.ResponseWriter, r *http.Request, u *store.User) {
	raw := fmt.Sprintf("%d:%d", u.ID, time.Now().Add(mfaChallengeTTL).Unix())
	sealed, err := s.box.Seal([]byte(raw))
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mfa_required": true,
		"mfa_token":    base64.RawURLEncoding.EncodeToString(sealed),
	})
}

func (s *Server) parseMFAChallenge(token string) (int64, time.Time, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(token))
	if err != nil {
		return 0, time.Time{}, errors.New("invalid MFA challenge")
	}
	plain, err := s.box.Open(raw)
	if err != nil {
		return 0, time.Time{}, errors.New("invalid MFA challenge")
	}
	parts := strings.Split(string(plain), ":")
	if len(parts) != 2 {
		return 0, time.Time{}, errors.New("invalid MFA challenge")
	}
	userID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || userID <= 0 {
		return 0, time.Time{}, errors.New("invalid MFA challenge")
	}
	expiresUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, time.Time{}, errors.New("invalid MFA challenge")
	}
	return userID, time.Unix(expiresUnix, 0), nil
}

func mfaRateKey(userID int64, ip string) string {
	return fmt.Sprintf("mfa:%d:%s", userID, ip)
}

func (s *Server) mfaLocked(w http.ResponseWriter, key string) bool {
	remaining := s.mfaLimiter.lockRemaining(key)
	if remaining <= 0 {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(remaining)))
	writeErrCode(w, http.StatusTooManyRequests, codeAuthTooManyAttempts,
		map[string]any{"minutes": int(lockFor / time.Minute)}, "失败次数过多，请 15 分钟后再试")
	return true
}

var errMFAPasswordManaged = errors.New("MFA is managed by the external identity provider")

// verifyAccountPassword 再次确认当前账号的密码。本地账号走 bcrypt；LDAP 账号走目录校验；
// OIDC 账号没有本地密码，MFA 由身份提供方管理。
func (s *Server) verifyAccountPassword(ctx context.Context, u *store.User, password string) error {
	switch u.AuthSource {
	case store.AuthOIDC:
		return errMFAPasswordManaged
	case store.AuthLDAP:
		got, err := s.authenticate(ctx, u.Username, password)
		if err != nil {
			return err
		}
		if got.ID != u.ID {
			return errBadCredentials
		}
		return nil
	default:
		if !verifyLocalPassword(u, password) {
			return errBadCredentials
		}
		return nil
	}
}

func (s *Server) writeAccountPasswordError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errMFAPasswordManaged):
		writeErr(w, http.StatusBadRequest, "统一登录账号的多因素认证由企业身份提供方管理")
	case errors.Is(err, errBadCredentials):
		writeErrCode(w, http.StatusBadRequest, codeAuthBadOldPassword, nil, "当前密码不正确")
	case errors.Is(err, errNotProvisioned):
		writeErrCode(w, http.StatusForbidden, codeAuthNotProvisioned, nil, err.Error())
	case errors.Is(err, errDirectory):
		writeErrCode(w, http.StatusBadGateway, codeAuthDirectoryUnavailable, nil, err.Error())
	default:
		s.internalErr(w, r, err)
	}
}

type mfaCodeReq struct {
	Code string `json:"code"`
}

// POST /api/me/mfa/setup：生成待确认的 TOTP 密钥和二维码；用户输入验证码后调用 enable 才真正启用。
func (s *Server) handleMFASetup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u := currentUser(r)
	if u == nil {
		writeErr(w, http.StatusUnauthorized, "请先登录")
		return
	}
	cur, err := s.store.GetUserMFA(r.Context(), u.ID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.internalErr(w, r, err)
		return
	}
	if cur != nil && cur.Confirmed {
		writeErrCode(w, http.StatusConflict, codeAuthMFAAlreadyEnabled, nil, "已经启用多因素认证")
		return
	}
	if err := s.verifyAccountPassword(r.Context(), u, req.Password); err != nil {
		s.writeAccountPasswordError(w, r, err)
		return
	}
	issuer := "dsh-ee"
	if settings, err := s.appSettings(r.Context()); err == nil && strings.TrimSpace(settings.OrgName) != "" {
		issuer = strings.TrimSpace(settings.OrgName)
	}
	enrollment, err := mfa.Enroll(issuer, u.Username)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	sealed, err := s.box.Seal([]byte(enrollment.Secret))
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if err := s.store.SavePendingUserMFA(r.Context(), u.ID, sealed); err != nil {
		s.internalErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"secret":      enrollment.Secret,
		"otpauth_url": enrollment.URL,
		"qr_png":      "data:image/png;base64," + base64.StdEncoding.EncodeToString(enrollment.QRPNG),
	})
}

// POST /api/me/mfa/enable：确认待启用密钥，启用 TOTP 并记下已使用的时间步。
func (s *Server) handleMFAEnable(w http.ResponseWriter, r *http.Request) {
	var req mfaCodeReq
	if !readJSON(w, r, &req) {
		return
	}
	u := currentUser(r)
	if u == nil {
		writeErr(w, http.StatusUnauthorized, "请先登录")
		return
	}
	m, err := s.store.GetUserMFA(r.Context(), u.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusBadRequest, "请先生成多因素认证密钥")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if m.Confirmed {
		writeErrCode(w, http.StatusConflict, codeAuthMFAAlreadyEnabled, nil, "已经启用多因素认证")
		return
	}
	key := mfaRateKey(u.ID, s.clientIP(r))
	if s.mfaLocked(w, key) {
		return
	}
	secret, err := s.openMFASecret(m.SecretEnc)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	step, ok := mfa.Validate(secret, req.Code, time.Now())
	if !ok {
		s.mfaLimiter.fail(key)
		writeErrCode(w, http.StatusBadRequest, codeAuthMFAInvalid, nil, "验证码不正确")
		return
	}
	s.mfaLimiter.reset(key)
	confirmed, err := s.store.ConfirmUserMFA(r.Context(), u.ID, step)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if !confirmed {
		writeErrCode(w, http.StatusConflict, codeAuthMFAAlreadyEnabled, nil, "已经启用多因素认证")
		return
	}
	s.audit(r, auditMFAEnable, u.Username, map[string]any{"method": "totp"})
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true})
}

// POST /api/me/mfa/disable：密码 + 验证码关闭 TOTP。
func (s *Server) handleMFADisable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u := currentUser(r)
	if u == nil {
		writeErr(w, http.StatusUnauthorized, "请先登录")
		return
	}
	m, err := s.store.GetUserMFA(r.Context(), u.ID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusBadRequest, "当前账号没有启用多因素认证")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if !m.Confirmed {
		writeErr(w, http.StatusBadRequest, "多因素认证还没有启用")
		return
	}
	if err := s.verifyAccountPassword(r.Context(), u, req.Password); err != nil {
		s.writeAccountPasswordError(w, r, err)
		return
	}
	key := mfaRateKey(u.ID, s.clientIP(r))
	if s.mfaLocked(w, key) {
		return
	}
	secret, err := s.openMFASecret(m.SecretEnc)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	step, ok := mfa.Validate(secret, req.Code, time.Now())
	if !ok || step <= m.LastUsedStep {
		s.mfaLimiter.fail(key)
		writeErrCode(w, http.StatusBadRequest, codeAuthMFAInvalid, nil, "验证码不正确")
		return
	}
	consumed, err := s.store.ConsumeUserMFAStep(r.Context(), u.ID, step)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if !consumed {
		s.mfaLimiter.fail(key)
		writeErrCode(w, http.StatusBadRequest, codeAuthMFAInvalid, nil, "验证码不正确")
		return
	}
	if err := s.store.DeleteUserMFA(r.Context(), u.ID); err != nil {
		s.internalErr(w, r, err)
		return
	}
	s.mfaLimiter.reset(key)
	s.audit(r, auditMFADisable, u.Username, map[string]any{"method": "totp"})
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/me/mfa/recovery-codes：输入当前密码后生成一组新的恢复码，旧的立即作废。
// 恢复码只在这次响应里显示一次，数据库只保存哈希。
func (s *Server) handleMFARecoveryCodes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	u := currentUser(r)
	if u == nil {
		writeErr(w, http.StatusUnauthorized, "请先登录")
		return
	}
	m, err := s.store.GetUserMFA(r.Context(), u.ID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !m.Confirmed) {
		writeErr(w, http.StatusBadRequest, "当前账号没有启用多因素认证")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if err := s.verifyAccountPassword(r.Context(), u, req.Password); err != nil {
		s.writeAccountPasswordError(w, r, err)
		return
	}
	codes, err := mfa.NewRecoveryCodes()
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	hashes := make([][]byte, 0, len(codes))
	for _, code := range codes {
		hashes = append(hashes, mfa.RecoveryCodeHash(mfa.NormalizeRecoveryCode(code)))
	}
	if err := s.store.ReplaceMFARecoveryCodes(r.Context(), u.ID, hashes); err != nil {
		s.internalErr(w, r, err)
		return
	}
	s.audit(r, auditMFARecoveryGenerate, u.Username, map[string]any{"count": len(codes)})
	writeJSON(w, http.StatusOK, map[string]any{"codes": codes, "remaining": len(codes)})
}

// POST /api/auth/login/mfa：用密码登录时拿到的 mfa_token 和验证码完成第二步。
func (s *Server) handleLoginMFA(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MFAToken     string `json:"mfa_token"`
		Code         string `json:"code"`
		RecoveryCode string `json:"recovery_code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	userID, expires, err := s.parseMFAChallenge(req.MFAToken)
	if err != nil || !time.Now().Before(expires) {
		writeErrCode(w, http.StatusUnauthorized, codeAuthMFAInvalid, nil, "验证码不正确或已过期")
		return
	}
	u, err := s.store.GetUser(r.Context(), userID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && (u.Disabled || u.AccountType != store.AccountHuman)) {
		writeErrCode(w, http.StatusUnauthorized, codeAuthMFAInvalid, nil, "验证码不正确或已过期")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	m, err := s.store.GetUserMFA(r.Context(), userID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && !m.Confirmed) {
		writeErrCode(w, http.StatusUnauthorized, codeAuthMFAInvalid, nil, "验证码不正确或已过期")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	key := mfaRateKey(userID, s.clientIP(r))
	if s.mfaLocked(w, key) {
		return
	}
	// 恢复码是一次性的长码；优先按 recovery_code 字段处理，避免和 6 位 TOTP 混淆。
	if strings.TrimSpace(req.RecoveryCode) != "" {
		normalized := mfa.NormalizeRecoveryCode(req.RecoveryCode)
		consumed := false
		if mfa.ValidRecoveryCode(normalized) {
			var err error
			consumed, err = s.store.ConsumeMFARecoveryCode(r.Context(), userID, mfa.RecoveryCodeHash(normalized))
			if err != nil {
				s.internalErr(w, r, err)
				return
			}
		}
		if !consumed {
			s.mfaLimiter.fail(key)
			s.loginFailures.Add(1)
			s.auditAs(r, nil, auditLoginFailed, u.Username, map[string]any{"via": "web", "reason": "mfa"})
			writeErrCode(w, http.StatusUnauthorized, codeAuthMFAInvalid, nil, "恢复码不正确或已使用")
			return
		}
		s.mfaLimiter.reset(key)
		s.finishLogin(r, u, "web", map[string]any{"mfa": true, "method": "recovery"})
		s.startWebSession(w, r, u)
		return
	}
	secret, err := s.openMFASecret(m.SecretEnc)
	if err != nil {
		s.log.Warn("解密 MFA 密钥失败", "err", err)
		writeErrCode(w, http.StatusUnauthorized, codeAuthMFAInvalid, nil, "验证码不正确或已过期")
		return
	}
	step, ok := mfa.Validate(secret, req.Code, time.Now())
	if !ok || step <= m.LastUsedStep {
		s.mfaLimiter.fail(key)
		s.loginFailures.Add(1)
		s.auditAs(r, nil, auditLoginFailed, u.Username, map[string]any{"via": "web", "reason": "mfa"})
		writeErrCode(w, http.StatusUnauthorized, codeAuthMFAInvalid, nil, "验证码不正确或已过期")
		return
	}
	consumed, err := s.store.ConsumeUserMFAStep(r.Context(), userID, step)
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if !consumed {
		s.mfaLimiter.fail(key)
		s.loginFailures.Add(1)
		s.auditAs(r, nil, auditLoginFailed, u.Username, map[string]any{"via": "web", "reason": "mfa"})
		writeErrCode(w, http.StatusUnauthorized, codeAuthMFAInvalid, nil, "验证码不正确或已过期")
		return
	}
	s.mfaLimiter.reset(key)
	s.finishLogin(r, u, "web", map[string]any{"mfa": true})
	s.startWebSession(w, r, u)
}

// DELETE /api/admin/users/{id}/mfa：管理员为丢失设备的员工重置 MFA。
func (s *Server) handleAdminResetMFA(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "用户 ID 不对")
		return
	}
	u, err := s.store.GetUser(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "用户不存在")
		return
	}
	if err != nil {
		s.internalErr(w, r, err)
		return
	}
	if err := s.store.DeleteUserMFA(r.Context(), u.ID); err != nil {
		s.internalErr(w, r, err)
		return
	}
	if err := s.store.DeleteUserSessions(r.Context(), u.ID); err != nil {
		s.log.Warn("重置 MFA 后删除会话失败", "user", u.Username, "err", err)
	}
	s.audit(r, auditMFAReset, u.Username, nil)
	w.WriteHeader(http.StatusNoContent)
}
