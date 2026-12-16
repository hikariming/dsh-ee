package registry

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeS3 是一个只实现 PUT/GET/HEAD/列表所需子集的 S3 端点，用来测试 MinIO 客户端的真实请求路径。
type fakeS3 struct {
	mu      sync.Mutex
	bucket  string
	objects map[string][]byte
	modTime map[string]time.Time
}

func newFakeS3(t *testing.T, bucket string) (*fakeS3, *httptest.Server) {
	t.Helper()
	f := &fakeS3{bucket: bucket, objects: map[string][]byte{}, modTime: map[string]time.Time{}}
	ts := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(ts.Close)
	return f, ts
}

func (f *fakeS3) serveHTTP(w http.ResponseWriter, r *http.Request) {
	base := "/" + f.bucket
	if r.URL.Path == base || r.URL.Path == base+"/" {
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
			f.list(w, r)
			return
		}
		http.Error(w, "unsupported bucket request", http.StatusMethodNotAllowed)
		return
	}
	if !strings.HasPrefix(r.URL.Path, base+"/") {
		http.NotFound(w, r)
		return
	}
	key, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, base+"/"))
	switch r.Method {
	case http.MethodHead:
		f.headObject(w, key)
	case http.MethodGet:
		f.getObject(w, r, key)
	case http.MethodPut:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		f.mu.Lock()
		f.objects[key] = body
		f.modTime[key] = time.Now().UTC()
		f.mu.Unlock()
		w.Header().Set("ETag", `"`+fmt.Sprintf("%x", len(body))+`"`)
		w.WriteHeader(http.StatusOK)
	default:
		http.Error(w, "unsupported object request", http.StatusMethodNotAllowed)
	}
}

func (f *fakeS3) headObject(w http.ResponseWriter, key string) {
	f.mu.Lock()
	body, ok := f.objects[key]
	mod := f.modTime[key]
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Last-Modified", mod.UTC().Format(http.TimeFormat))
	w.Header().Set("ETag", `"`+fmt.Sprintf("%x", len(body))+`"`)
	w.WriteHeader(http.StatusOK)
}

func (f *fakeS3) getObject(w http.ResponseWriter, r *http.Request, key string) {
	f.mu.Lock()
	body, ok := f.objects[key]
	mod := f.modTime[key]
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Last-Modified", mod.UTC().Format(http.TimeFormat))
	w.Header().Set("ETag", `"`+fmt.Sprintf("%x", len(body))+`"`)
	if rng := r.Header.Get("Range"); rng != "" {
		start, end, ok := parseFakeRange(rng, int64(len(body)))
		if !ok {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(body)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		part := body[start : end+1]
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(body)))
		w.Header().Set("Content-Length", strconv.Itoa(len(part)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(part)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func parseFakeRange(header string, size int64) (int64, int64, bool) {
	if !strings.HasPrefix(header, "bytes=") || strings.Contains(header, ",") {
		return 0, 0, false
	}
	startText, endText, found := strings.Cut(strings.TrimPrefix(header, "bytes="), "-")
	if !found {
		return 0, 0, false
	}
	start := int64(0)
	var err error
	if startText != "" {
		start, err = strconv.ParseInt(startText, 10, 64)
		if err != nil {
			return 0, 0, false
		}
	}
	end := size - 1
	if endText != "" {
		end, err = strconv.ParseInt(endText, 10, 64)
		if err != nil {
			return 0, 0, false
		}
	}
	if start < 0 || end < start || start >= size {
		return 0, 0, false
	}
	if end >= size {
		end = size - 1
	}
	return start, end, true
}

type fakeListResult struct {
	XMLName     xml.Name          `xml:"ListBucketResult"`
	Xmlns       string            `xml:"xmlns,attr"`
	Name        string            `xml:"Name"`
	Prefix      string            `xml:"Prefix"`
	KeyCount    int               `xml:"KeyCount"`
	MaxKeys     int               `xml:"MaxKeys"`
	IsTruncated bool              `xml:"IsTruncated"`
	Contents    []fakeListContent `xml:"Contents"`
}

type fakeListContent struct {
	Key          string `xml:"Key"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
	Size         int64  `xml:"Size"`
	StorageClass string `xml:"StorageClass"`
}

func (f *fakeS3) list(w http.ResponseWriter, r *http.Request) {
	prefix := r.URL.Query().Get("prefix")
	f.mu.Lock()
	defer f.mu.Unlock()
	out := fakeListResult{
		Xmlns:    "http://s3.amazonaws.com/doc/2006-03-01/",
		Name:     f.bucket,
		Prefix:   prefix,
		MaxKeys:  1000,
		Contents: []fakeListContent{},
	}
	for key, body := range f.objects {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		out.Contents = append(out.Contents, fakeListContent{
			Key:          key,
			LastModified: f.modTime[key].UTC().Format("2006-01-02T15:04:05.000Z"),
			ETag:         `"` + fmt.Sprintf("%x", len(body)) + `"`,
			Size:         int64(len(body)),
			StorageClass: "STANDARD",
		})
	}
	out.KeyCount = len(out.Contents)
	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(out)
}

func TestObjectStorageBlobsRoundTrip(t *testing.T) {
	fake, ts := newFakeS3(t, "dsh-ee")
	blobs, err := NewS3Blobs(context.Background(), S3Config{
		Endpoint:  ts.URL,
		Bucket:    "dsh-ee",
		Region:    "us-east-1",
		Prefix:    "blobs/",
		AccessKey: "access",
		SecretKey: "secret",
	})
	if err != nil {
		t.Fatalf("NewS3Blobs: %v", err)
	}
	raw := []byte("object-storage-tarball-content")
	d, err := blobs.Put(bytes.NewReader(raw), int64(len(raw))+1)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if !blobs.Has(d.Key) {
		t.Fatal("Put 后 Has 应为 true")
	}
	if blobs.Usage() != int64(len(raw)) {
		t.Fatalf("Usage = %d，期望 %d", blobs.Usage(), len(raw))
	}
	if _, err := blobs.Put(bytes.NewReader(raw), int64(len(raw))+1); err != nil {
		t.Fatalf("重复 Put: %v", err)
	}
	if blobs.Usage() != int64(len(raw)) {
		t.Fatalf("重复 Put 不应增加用量：%d", blobs.Usage())
	}
	missingKey := strings.Repeat("0", 128)
	if blobs.Has(missingKey) {
		t.Fatal("不存在的 key 不应被报告为存在")
	}
	if _, err := blobs.Open(missingKey); err == nil {
		t.Fatal("不存在的 key 应打开失败")
	}

	f, err := blobs.Open(d.Key)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer f.Close()
	got, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("读取内容不一致：%q", got)
	}
	if st, err := f.Stat(); err != nil || st.Size() != int64(len(raw)) {
		t.Fatalf("Stat 不对：%v %v", st, err)
	}
	if n, err := f.Seek(0, io.SeekEnd); err != nil || n != int64(len(raw)) {
		t.Fatalf("Seek 到末尾不对：%d %v", n, err)
	}
	if n, err := f.Seek(0, io.SeekStart); err != nil || n != 0 {
		t.Fatalf("Seek: %v", err)
	}
	got, err = io.ReadAll(f)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("Seek 后读取不对：%v %q", err, got)
	}
	if used, err := blobs.Rescan(); err != nil || used != int64(len(raw)) {
		t.Fatalf("Rescan = %d, %v", used, err)
	}

	fake.mu.Lock()
	if _, ok := fake.objects["blobs/"+d.Key[:2]+"/"+d.Key[2:4]+"/"+d.Key]; !ok {
		fake.mu.Unlock()
		t.Fatal("对象没有写到预期的前缀布局")
	}
	fake.mu.Unlock()
}

func TestNewS3BlobsRejectsInvalidConfig(t *testing.T) {
	for _, cfg := range []S3Config{
		{},
		{Endpoint: "not-a-url", Bucket: "b", AccessKey: "a", SecretKey: "s"},
		{Endpoint: "http://example.com/path", Bucket: "b", AccessKey: "a", SecretKey: "s"},
		{Endpoint: "http://example.com", Bucket: "b", AccessKey: "a"},
		{Endpoint: "http://user:pass@example.com", Bucket: "b", AccessKey: "a", SecretKey: "s"},
	} {
		if _, err := NewS3Blobs(context.Background(), cfg); err == nil {
			t.Fatalf("配置应被拒绝：%+v", cfg)
		}
	}
}
