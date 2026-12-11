package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/oldani/tj/internal/core"
)

type bucket struct {
	client  *s3.Client
	presign *s3.PresignClient
	name    string
}

func newS3(_ context.Context, s *core.Settings) (*bucket, error) {
	c := s.S3
	if c.Bucket == "" {
		return nil, errors.New("STORAGE=s3 needs S3_BUCKET")
	}
	region := c.Region
	if region == "" {
		region = "us-east-1"
	}
	cfg := aws.Config{Region: region}
	if c.AccessKey != "" {
		cfg.Credentials = credentials.NewStaticCredentialsProvider(c.AccessKey, c.SecretKey, "")
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		if c.Endpoint != "" {
			o.BaseEndpoint = aws.String(c.Endpoint)
			o.UsePathStyle = true
		}
	})
	return &bucket{client: client, presign: s3.NewPresignClient(client), name: c.Bucket}, nil
}

func (b *bucket) Put(ctx context.Context, key string, r io.Reader) error {
	if _, ok := r.(io.ReadSeeker); !ok {
		f, err := os.CreateTemp("", "tj-upload-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		defer f.Close()
		if _, err := io.Copy(f, r); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		r = f
	}
	in := &s3.PutObjectInput{Bucket: &b.name, Key: &key, Body: r, ContentType: aws.String(TypeFor(key))}
	if !inline(*in.ContentType) {
		in.ContentDisposition = aws.String("attachment")
	}
	_, err := b.client.PutObject(ctx, in)
	return err
}

var errUnsatisfiable = errors.New("storage: range not satisfiable")

type object struct {
	io.ReadCloser
	size         int64
	mod          time.Time
	contentRange string
}

func (o *object) Size() int64 { return o.size }

func (b *bucket) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	return b.open(ctx, key, "")
}

func (b *bucket) open(ctx context.Context, key, rng string) (*object, error) {
	in := &s3.GetObjectInput{Bucket: &b.name, Key: &key}
	if rng != "" {
		in.Range = &rng
	}
	out, err := b.client.GetObject(ctx, in)
	if isNotFound(err) {
		return nil, ErrNotFound
	}
	if rng != "" && isUnsatisfiable(err) {
		return nil, errUnsatisfiable
	}
	if err != nil {
		return nil, err
	}
	o := &object{ReadCloser: out.Body, size: -1, mod: aws.ToTime(out.LastModified)}
	if out.ContentLength != nil {
		o.size = *out.ContentLength
	}
	if rng != "" {
		o.contentRange = aws.ToString(out.ContentRange)
	}
	return o, nil
}

func (b *bucket) Delete(ctx context.Context, key string) error {
	_, err := b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &b.name, Key: &key})
	if isNotFound(err) {
		return nil
	}
	return err
}

func (b *bucket) Exists(ctx context.Context, key string) (bool, error) {
	_, err := b.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &b.name, Key: &key})
	if isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

func (b *bucket) URL(ctx context.Context, key string, ttl time.Duration, o URLOption) (string, error) {
	in := &s3.GetObjectInput{Bucket: &b.name, Key: &key}
	t := contentType(key, o.Name)
	if t != "application/octet-stream" {
		in.ResponseContentType = &t
	}
	switch {
	case o.Name != "":
		in.ResponseContentDisposition = aws.String(attachment(o.Name))
	case !inline(t):
		in.ResponseContentDisposition = aws.String("attachment")
	}
	req, err := b.presign.PresignGetObject(ctx, in, s3.WithPresignExpires(ttl))
	if err != nil {
		return "", fmt.Errorf("storage: presign: %w", err)
	}
	return req.URL, nil
}

func isUnsatisfiable(err error) bool {
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) && re.HTTPStatusCode() == http.StatusRequestedRangeNotSatisfiable {
		return true
	}
	var api smithy.APIError
	return errors.As(err, &api) && api.ErrorCode() == "InvalidRange"
}

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) && re.HTTPStatusCode() == http.StatusNotFound {
		return true
	}
	var api smithy.APIError
	if errors.As(err, &api) {
		switch api.ErrorCode() {
		case "NoSuchKey", "NotFound":
			return true
		}
	}
	return false
}
