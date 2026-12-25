package mfa

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
)

const (
	// RecoveryCodeCount 是每次生成/重置的恢复码数量。
	RecoveryCodeCount = 10
	// RecoveryCodeLength 是去掉分隔符后的恢复码长度。10 字节随机数转 hex 为 20 位，共 80 bit。
	RecoveryCodeLength = 20
)

// NewRecoveryCodes 生成一组一次性恢复码，返回带连字符的显示形式（例如 XXXXX-XXXXX-XXXXX-XXXXX）。
// 调用方只应展示一次，数据库里只保存 RecoveryCodeHash 的结果。
func NewRecoveryCodes() ([]string, error) {
	codes := make([]string, 0, RecoveryCodeCount)
	seen := map[string]bool{}
	for len(codes) < RecoveryCodeCount {
		var raw [RecoveryCodeLength / 2]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return nil, err
		}
		normalized := strings.ToUpper(hex.EncodeToString(raw[:]))
		if seen[normalized] {
			continue
		}
		seen[normalized] = true
		codes = append(codes, formatRecoveryCode(normalized))
	}
	return codes, nil
}

func formatRecoveryCode(normalized string) string {
	parts := make([]string, 0, len(normalized)/5)
	for i := 0; i < len(normalized); i += 5 {
		end := i + 5
		if end > len(normalized) {
			end = len(normalized)
		}
		parts = append(parts, normalized[i:end])
	}
	return strings.Join(parts, "-")
}

// NormalizeRecoveryCode 去掉连字符和空白并转大写，方便用户粘贴带格式的恢复码。
func NormalizeRecoveryCode(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		if r == '-' || unicode.IsSpace(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ValidRecoveryCode 判断规范化后的恢复码是否为 20 位十六进制。
func ValidRecoveryCode(normalized string) bool {
	if len(normalized) != RecoveryCodeLength {
		return false
	}
	for _, r := range normalized {
		if (r < '0' || r > '9') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}

// RecoveryCodeHash 返回规范化恢复码的 SHA-256。恢复码有 80 bit 随机熵，数据库不存明文。
func RecoveryCodeHash(normalized string) []byte {
	sum := sha256.Sum256([]byte(normalized))
	return sum[:]
}
