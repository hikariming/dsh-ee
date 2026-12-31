package api

import (
	"encoding/base64"
	"slices"
	"testing"
)

func TestSecretForms(t *testing.T) {
	got := secretForms(base64.StdEncoding.EncodeToString([]byte(`me:p"w`)))
	for _, want := range []string{`me:p"w`, `me:p\"w`} {
		if !slices.Contains(got, want) {
			t.Errorf("缺少写法 %s：%v", want, got)
		}
	}
}
