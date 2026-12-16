package api

import (
	"io"
	"log/slog"
	"testing"

	"github.com/hikariming/dsh-ee/server/internal/registry"
)

// New 传入的 Blobs 必须被 npm 源直接使用，不再偷偷建本地目录。
func TestNewUsesConfiguredBlobs(t *testing.T) {
	blobs, err := registry.NewBlobs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := New(nil, nil, Options{DataDir: t.TempDir(), Blobs: blobs}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if s.registry == nil || s.registry.Blobs() != blobs {
		t.Fatal("api.New 没有使用 Options.Blobs")
	}
}
