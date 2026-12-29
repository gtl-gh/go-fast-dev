package s3store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// PostPolicyResult 表示锁定大小、MIME 与精确 Key 的 S3 Presigned POST 直传参数。
type PostPolicyResult struct {
	URL    string            `json:"url"`
	Fields map[string]string `json:"fields"`
}

// PresignGet 生成对象临时下载 URL；若配置 CustomDomain 则使用 signer/v4.PresignHTTP 执行无桶名签名。
func (s *Store) PresignGet(ctx context.Context, key string, expires time.Duration) (string, error) {
	if expires <= 0 {
		expires = 15 * time.Minute
	}
	if strings.TrimSpace(s.cfg.CustomDomain) != "" {
		base := strings.TrimRight(s.cfg.CustomDomain, "/")
		escapedKey := escapePathSegments(strings.TrimPrefix(key, "/"))
		rawURL := base + "/" + escapedKey
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return "", err
		}
		q := req.URL.Query()
		q.Set("X-Amz-Expires", fmt.Sprintf("%d", int64(expires.Seconds())))
		req.URL.RawQuery = q.Encode()

		signer := v4.NewSigner()
		creds := aws.Credentials{
			AccessKeyID:     s.cfg.AccessKey,
			SecretAccessKey: s.cfg.SecretKey,
		}
		// 空载荷 SHA-256。
		emptyHash := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
		signedURL, _, err := signer.PresignHTTP(ctx, creds, req, emptyHash, "s3", s.cfg.Region, time.Now().UTC())
		return signedURL, err
	}

	ps := s3.NewPresignClient(s.client)
	out, err := ps.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.cfg.Bucket),
		Key:    aws.String(key),
	}, s3.WithPresignExpires(expires))
	if err != nil {
		return "", err
	}
	return out.URL, nil
}

// PresignPostPolicy 生成符合 S3 SigV4 规范的直传 POST Policy，强制锁定精确 Key、Content-Type 与大小范围。
func (s *Store) PresignPostPolicy(key, contentType string, minBytes, maxBytes int64, expires time.Duration) (*PostPolicyResult, error) {
	if strings.TrimSpace(key) == "" || maxBytes <= 0 || minBytes < 0 || minBytes > maxBytes {
		return nil, errors.New("s3store: invalid post policy parameters")
	}
	if expires <= 0 {
		expires = 10 * time.Minute
	}
	now := time.Now().UTC()
	dateStamp := now.Format("20060102")
	amzDate := now.Format("20060102T150405Z")
	credential := fmt.Sprintf("%s/%s/%s/s3/aws4_request", s.cfg.AccessKey, dateStamp, s.cfg.Region)

	conditions := []any{
		map[string]string{"bucket": s.cfg.Bucket},
		map[string]string{"key": key},
		[]any{"content-length-range", minBytes, maxBytes},
		map[string]string{"x-amz-algorithm": "AWS4-HMAC-SHA256"},
		map[string]string{"x-amz-credential": credential},
		map[string]string{"x-amz-date": amzDate},
	}
	fields := map[string]string{
		"key":              key,
		"x-amz-algorithm":  "AWS4-HMAC-SHA256",
		"x-amz-credential": credential,
		"x-amz-date":       amzDate,
	}
	if contentType != "" {
		conditions = append(conditions, map[string]string{"Content-Type": contentType})
		fields["Content-Type"] = contentType
	}

	policyDoc := map[string]any{
		"expiration": now.Add(expires).Format("2006-01-02T15:04:05Z"),
		"conditions": conditions,
	}
	rawPolicy, err := json.Marshal(policyDoc)
	if err != nil {
		return nil, err
	}
	policyB64 := base64.StdEncoding.EncodeToString(rawPolicy)
	sig := signPostPolicy(s.cfg.SecretKey, dateStamp, s.cfg.Region, policyB64)
	fields["policy"] = policyB64
	fields["x-amz-signature"] = sig

	uploadURL := s.resolveBucketURL()
	return &PostPolicyResult{URL: uploadURL, Fields: fields}, nil
}

func (s *Store) resolveBucketURL() string {
	if strings.TrimSpace(s.cfg.CustomDomain) != "" {
		return strings.TrimRight(s.cfg.CustomDomain, "/")
	}
	ep := strings.TrimRight(s.cfg.Endpoint, "/")
	if ep == "" {
		return fmt.Sprintf("https://%s.s3.%s.amazonaws.com", s.cfg.Bucket, s.cfg.Region)
	}
	if s.cfg.ForcePathStyle {
		return ep + "/" + s.cfg.Bucket
	}
	u, err := url.Parse(ep)
	if err != nil {
		return ep + "/" + s.cfg.Bucket
	}
	u.Host = s.cfg.Bucket + "." + u.Host
	return u.String()
}

func signPostPolicy(secret, dateStamp, region, policyB64 string) string {
	kDate := hmacSHA256([]byte("AWS4"+secret), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	return hex.EncodeToString(hmacSHA256(kSigning, policyB64))
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func escapePathSegments(p string) string {
	parts := strings.Split(p, "/")
	for i, seg := range parts {
		parts[i] = url.PathEscape(seg)
	}
	return strings.Join(parts, "/")
}
