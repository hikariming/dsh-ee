package mfa

import (
	"bytes"
	"crypto/subtle"
	"image/png"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

const (
	// Period 是 TOTP 时间步长；Skew 允许前后各一个时间步，覆盖客户端时钟小幅偏差。
	Period = 30
	Skew   = 1
	Digits = 6
)

// Enrollment 是一次待确认的 TOTP 启用材料。
type Enrollment struct {
	Secret string
	URL    string
	QRPNG  []byte
}

// Enroll 生成新的 TOTP 密钥和二维码。issuer/account 只用于 otpauth URL 和二维码显示。
func Enroll(issuer, account string) (*Enrollment, error) {
	if strings.TrimSpace(issuer) == "" {
		issuer = "dsh-ee"
	}
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      issuer,
		AccountName: account,
		Period:      Period,
		Digits:      otp.DigitsSix,
		Algorithm:   otp.AlgorithmSHA1,
	})
	if err != nil {
		return nil, err
	}
	img, err := key.Image(220, 220)
	if err != nil {
		return nil, err
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		return nil, err
	}
	return &Enrollment{Secret: key.Secret(), URL: key.URL(), QRPNG: pngBuf.Bytes()}, nil
}

func opts() totp.ValidateOpts {
	return totp.ValidateOpts{Period: Period, Skew: Skew, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}
}

// Validate 校验验证码并返回命中的时间步。调用方用时间步做防重放，不能用布尔值直接放行。
func Validate(secret, code string, at time.Time) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != Digits || strings.Trim(code, "0123456789") != "" {
		return 0, false
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return 0, false
	}
	nowStep := at.UTC().Unix() / Period
	for _, step := range []int64{nowStep, nowStep + 1, nowStep - 1} {
		if step < 0 {
			continue
		}
		want, err := totp.GenerateCodeCustom(secret, time.Unix(step*Period, 0).UTC(), opts())
		if err != nil {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(code), []byte(want)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// Code 生成指定时间的验证码，供测试和诊断使用。
func Code(secret string, at time.Time) (string, error) {
	return totp.GenerateCodeCustom(secret, at.UTC(), opts())
}
