package api

import "testing"

func TestMaskSecrets(t *testing.T) {
	secrets := map[string]string{"KEY": `abc"<def&`}
	for in, want := range map[string]string{`x abc"<def& y`: `x [KEY] y`, `{"a":"abc\"<def&"}`: `{"a":"[KEY]"}`} {
		if got := maskSecrets(in, secrets); got != want {
			t.Errorf("maskSecrets(%s) = %s", in, got)
		}
	}
}
