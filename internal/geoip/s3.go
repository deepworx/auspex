package geoip

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/oschwald/maxminddb-golang/v2"

	"github.com/deepworx/auspex/internal/config"
)

// s3Source fetches one object with conditional GETs.
type s3Source struct {
	client  *s3.Client
	bucket  string
	key     string
	timeout time.Duration
	// etag is the object version last returned.
	etag string
}

func newS3Source(cfg config.GeoIPS3, key string) source {
	if key == "" {
		return nil
	}
	client := s3.New(s3.Options{
		Region:       cfg.Region,
		BaseEndpoint: aws.String(cfg.Endpoint),
		UsePathStyle: true,
		Credentials:  fileCredentials(cfg),
		// database.watch retries, so a failure counts once and the request
		// timeout bounds one attempt.
		Retryer: aws.NopRetryer{},
		// S3-compatible servers needn't support object checksums.
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return &s3Source{client: client, bucket: cfg.Bucket, key: key, timeout: cfg.RequestTimeout}
}

// fileCredentials reads the credentials for every request, so a rotated
// secret takes effect without a restart.
func fileCredentials(cfg config.GeoIPS3) aws.CredentialsProviderFunc {
	return func(context.Context) (aws.Credentials, error) {
		accessKeyID, err := readSecret("geoip.s3.access_key_id_file", cfg.AccessKeyIDFile)
		if err != nil {
			return aws.Credentials{}, err
		}
		secretAccessKey, err := readSecret("geoip.s3.secret_access_key_file", cfg.SecretAccessKeyFile)
		if err != nil {
			return aws.Credentials{}, err
		}
		return aws.Credentials{AccessKeyID: accessKeyID, SecretAccessKey: secretAccessKey}, nil
	}
}

func readSecret(setting, path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", setting, err)
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}

func (s *s3Source) latest(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	input := &s3.GetObjectInput{Bucket: &s.bucket, Key: &s.key}
	if s.etag != "" {
		input.IfNoneMatch = aws.String(s.etag)
	}
	object, err := s.client.GetObject(ctx, input)
	if isNotModified(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer object.Body.Close()
	data, err := io.ReadAll(object.Body)
	if err != nil {
		return nil, fmt.Errorf("read object: %w", err)
	}
	s.etag = aws.ToString(object.ETag)
	if err := verify(data); err != nil {
		return nil, fmt.Errorf("verify object: %w", err)
	}
	return data, nil
}

func isNotModified(err error) bool {
	var response *smithyhttp.ResponseError
	return errors.As(err, &response) && response.HTTPStatusCode() == http.StatusNotModified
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
