package registry

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// S3Config 是 S3/MinIO 兼容对象存储的配置。Endpoint 形如 https://s3.example.com 或
// http://minio:9000；Bucket 必须已经存在；Prefix 为空时默认 blobs/。
type S3Config struct {
	Endpoint  string
	Bucket    string
	Region    string
	Prefix    string
	AccessKey string
	SecretKey string
}

type s3Remote struct {
	client *minio.Client
	bucket string
	prefix string
}

// NewS3Blobs 创建对象存储模式的 Blobs。和本地模式一样，它会在启动时扫一遍已存对象计算用量；
// bucket 不存在、凭据或端点不对时直接返回错误，避免启动后才发现写不进去。
func NewS3Blobs(ctx context.Context, cfg S3Config) (*Blobs, error) {
	u, err := url.Parse(strings.TrimSpace(cfg.Endpoint))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("S3 endpoint 必须是 http(s)://host[:port] 形式: %q", cfg.Endpoint)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, fmt.Errorf("S3 endpoint 不能带路径: %q", cfg.Endpoint)
	}
	if u.User != nil {
		return nil, fmt.Errorf("S3 endpoint 不能带用户名密码: %q", cfg.Endpoint)
	}
	if strings.TrimSpace(cfg.Bucket) == "" {
		return nil, fmt.Errorf("S3 bucket 不能为空")
	}
	if cfg.AccessKey == "" || cfg.SecretKey == "" {
		return nil, fmt.Errorf("S3 access key / secret key 不能为空")
	}
	if cfg.Region == "" {
		cfg.Region = "us-east-1"
	}
	prefix := strings.TrimPrefix(strings.TrimSpace(cfg.Prefix), "/")
	if prefix == "" {
		prefix = "blobs/"
	}
	if !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	client, err := minio.New(u.Host, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       u.Scheme == "https",
		Region:       cfg.Region,
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 S3 客户端: %w", err)
	}
	exists, err := client.BucketExists(ctx, cfg.Bucket)
	if err != nil {
		return nil, fmt.Errorf("检查 S3 bucket %q: %w", cfg.Bucket, err)
	}
	if !exists {
		return nil, fmt.Errorf("S3 bucket %q 不存在", cfg.Bucket)
	}
	remote := &s3Remote{client: client, bucket: cfg.Bucket, prefix: prefix}
	b := &Blobs{remote: remote, rescanEvery: defaultBlobRescanInterval}
	used, err := remote.scanUsage(ctx)
	if err != nil {
		return nil, fmt.Errorf("统计 S3 bucket %q 的 blob 用量: %w", cfg.Bucket, err)
	}
	b.used.Store(used)
	b.lastScan.Store(time.Now().UnixNano())
	return b, nil
}

func (r *s3Remote) key(key string) string {
	return r.prefix + key[:2] + "/" + key[2:4] + "/" + key
}

func (r *s3Remote) open(ctx context.Context, key string) (BlobFile, error) {
	obj, err := r.client.GetObject(ctx, r.bucket, r.key(key), minio.GetObjectOptions{})
	if err != nil {
		return nil, err
	}
	info, err := obj.Stat()
	if err != nil {
		_ = obj.Close()
		return nil, err
	}
	return &s3BlobFile{
		obj: obj,
		info: blobFileInfo{
			name:    path.Base(key),
			size:    info.Size,
			modTime: info.LastModified,
		},
	}, nil
}

func (r *s3Remote) has(ctx context.Context, key string) bool {
	_, err := r.client.StatObject(ctx, r.bucket, r.key(key), minio.StatObjectOptions{})
	return err == nil
}

func (r *s3Remote) put(ctx context.Context, key string, in io.Reader, size int64) error {
	_, err := r.client.PutObject(ctx, r.bucket, r.key(key), in, size, minio.PutObjectOptions{
		ContentType:          "application/octet-stream",
		DisableMultipart:     true,
		DisableContentSha256: true,
	})
	return err
}

func (r *s3Remote) scanUsage(ctx context.Context) (int64, error) {
	var total int64
	for obj := range r.client.ListObjects(ctx, r.bucket, minio.ListObjectsOptions{Prefix: r.prefix, Recursive: true}) {
		if obj.Err != nil {
			return 0, obj.Err
		}
		total += obj.Size
	}
	return total, nil
}

type s3BlobFile struct {
	obj  *minio.Object
	info blobFileInfo
}

func (f *s3BlobFile) Read(p []byte) (int, error) { return f.obj.Read(p) }
func (f *s3BlobFile) Seek(offset int64, whence int) (int64, error) {
	return f.obj.Seek(offset, whence)
}
func (f *s3BlobFile) Close() error               { return f.obj.Close() }
func (f *s3BlobFile) Stat() (os.FileInfo, error) { return f.info, nil }

type blobFileInfo struct {
	name    string
	size    int64
	modTime time.Time
}

func (i blobFileInfo) Name() string       { return i.name }
func (i blobFileInfo) Size() int64        { return i.size }
func (i blobFileInfo) Mode() os.FileMode  { return 0o444 }
func (i blobFileInfo) ModTime() time.Time { return i.modTime }
func (i blobFileInfo) IsDir() bool        { return false }
func (i blobFileInfo) Sys() any           { return nil }
