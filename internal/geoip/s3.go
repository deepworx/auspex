package geoip

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/deepworx/auspex/internal/config"
)

// maxS3ErrorBytes bounds how much of an S3 error document is read.
const maxS3ErrorBytes = 4096

// s3Source fetches one object with signed conditional GETs. The credentials
// are read for every request, so a rotated secret takes effect without a
// restart.
type s3Source struct {
	cfg    config.GeoIPS3
	url    string
	client *http.Client
	// etag is the object version last returned.
	etag string
}

func newS3Source(cfg config.GeoIPS3, key string) source {
	if key == "" {
		return nil
	}
	return &s3Source{cfg: cfg, url: objectURL(cfg, key), client: &http.Client{}}
}

// objectURL escapes everything but unreserved characters and slashes, which
// is the form S3 signatures are computed over.
func objectURL(cfg config.GeoIPS3, key string) string {
	escape := strings.NewReplacer("+", "%20", "%2F", "/")
	return strings.TrimRight(cfg.Endpoint, "/") + "/" +
		escape.Replace(url.QueryEscape(cfg.Bucket)) + "/" + escape.Replace(url.QueryEscape(key))
}

func (s *s3Source) latest(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, http.NoBody)
	if err != nil {
		return nil, err
	}
	if s.etag != "" {
		req.Header.Set("If-None-Match", s.etag)
	}
	creds, err := s.credentials()
	if err != nil {
		return nil, err
	}
	// Wall-clock time, whatever clock drives the polling: S3 rejects requests
	// more than minutes away from its own.
	sign(req, creds, s.cfg.Region, time.Now())

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotModified:
		return nil, nil
	default:
		return nil, s3Error(resp)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read object: %w", err)
	}
	s.etag = resp.Header.Get("ETag")
	if err := verify(data); err != nil {
		return nil, fmt.Errorf("verify object: %w", err)
	}
	return data, nil
}

// verify checks all of data. Opening alone only reads the metadata, which
// sits at the end and survives damage to the rest.
func verify(data []byte) error {
	reader, err := maxminddb.OpenBytes(data)
	if err != nil {
		return err
	}
	return reader.Verify()
}

func (s *s3Source) credentials() (s3Credentials, error) {
	accessKeyID, err := readSecret("geoip.s3.access_key_id_file", s.cfg.AccessKeyIDFile)
	if err != nil {
		return s3Credentials{}, err
	}
	secretAccessKey, err := readSecret("geoip.s3.secret_access_key_file", s.cfg.SecretAccessKeyFile)
	if err != nil {
		return s3Credentials{}, err
	}
	return s3Credentials{accessKeyID: accessKeyID, secretAccessKey: secretAccessKey}, nil
}

func readSecret(setting, path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", setting, err)
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}

// s3Error names the S3 error code, which says more than the HTTP status.
func s3Error(resp *http.Response) error {
	var document struct{ Code string }
	if err := xml.NewDecoder(io.LimitReader(resp.Body, maxS3ErrorBytes)).Decode(&document); err != nil {
		return fmt.Errorf("get object: %s", resp.Status)
	}
	return fmt.Errorf("get object: %s: %s", resp.Status, document.Code)
}
