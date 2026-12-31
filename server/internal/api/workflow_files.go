package api

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hikariming/dsh-ee/server/internal/secret"
	"github.com/hikariming/dsh-ee/server/internal/store"
)

const workflowMaxFile = 20 << 20

var storageKey = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func (s *Server) workflowFilePath(key string) (string, error) {
	if !storageKey.MatchString(key) {
		return "", errors.New("文件存储标识无效")
	}
	return filepath.Join(s.opts.DataDir, "workflow-files", key), nil
}

// readUploadedFile 读出表单里的 file 字段并保存；出错时已经写好响应。
func (s *Server) readUploadedFile(w http.ResponseWriter, r *http.Request, ownerID int64) (*store.WorkflowFile, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, workflowMaxFile+1<<20)
	in, header, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请用 multipart 表单的 file 字段上传，单个文件不超过 20 MB")
		return nil, false
	}
	defer in.Close()
	if header.Size > workflowMaxFile {
		writeErr(w, http.StatusRequestEntityTooLarge, "单个文件不超过 20 MB")
		return nil, false
	}
	f, err := s.saveWorkflowFile(r.Context(), ownerID, header.Filename, in)
	if err != nil {
		s.workflowError(w, r, err)
		return nil, false
	}
	return f, true
}

func (s *Server) saveWorkflowFile(ctx context.Context, ownerID int64, name string, in io.Reader) (*store.WorkflowFile, error) {
	f := &store.WorkflowFile{OwnerID: ownerID, Key: secret.Token(), Name: truncateStr(filepath.Base(strings.ReplaceAll(name, "\\", "/")), 255)}
	path, err := s.workflowFilePath(f.Key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(path)
		}
	}()
	// 类型按内容和扩展名判断，不信上传方声明的。
	head := make([]byte, 512)
	n, err := io.ReadFull(in, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		_ = out.Close()
		return nil, err
	}
	head = head[:n]
	f.Mime = http.DetectContentType(head)
	if strings.HasPrefix(f.Mime, "text/") || f.Mime == "application/octet-stream" || f.Mime == "application/zip" {
		if byName := mime.TypeByExtension(strings.ToLower(filepath.Ext(f.Name))); byName != "" && !strings.HasPrefix(byName, "image/") {
			f.Mime = byName
		}
	}
	if _, err = out.Write(head); err == nil {
		f.Size, err = io.Copy(out, in)
		f.Size += int64(n)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	if err := s.store.CreateWorkflowFile(ctx, f); err != nil {
		return nil, err
	}
	keep = true
	return f, nil
}

func (s *Server) readWorkflowFile(ctx context.Context, id, ownerID int64) (*store.WorkflowFile, []byte, error) {
	f, err := s.store.WorkflowFile(ctx, id, ownerID)
	if notFound(err) {
		return nil, nil, errNoWorkflowFile
	}
	if err != nil {
		return nil, nil, err
	}
	path, err := s.workflowFilePath(f.Key)
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, errNoWorkflowFile
	}
	return f, data, err
}

func (s *Server) handleWorkflowUpload(w http.ResponseWriter, r *http.Request) {
	f, ok := s.readUploadedFile(w, r, currentUser(r).ID)
	if ok {
		writeJSON(w, http.StatusCreated, workflowFileRef(f))
	}
}

func (s *Server) handleWorkflowDownload(w http.ResponseWriter, r *http.Request) {
	s.sendWorkflowFile(w, r, runtimeID(r, "id"), currentUser(r).ID)
}

func (s *Server) sendWorkflowFile(w http.ResponseWriter, r *http.Request, id, owner int64) {
	f, data, err := s.readWorkflowFile(r.Context(), id, owner)
	if errors.Is(err, errNoWorkflowFile) {
		err = store.ErrNotFound
	}
	if err != nil {
		s.workflowError(w, r, err)
		return
	}
	// 只当附件下载：上传的 HTML、SVG 不能在本站的来源下打开。
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
	_, _ = w.Write(data)
}
