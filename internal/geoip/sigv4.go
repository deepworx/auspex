package geoip

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	sigV4Algorithm = "AWS4-HMAC-SHA256"
	// emptyPayloadHash is the SHA-256 of the empty body of a GET.
	emptyPayloadHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

type s3Credentials struct {
	accessKeyID, secretAccessKey string
}

// sign adds the AWS Signature Version 4 headers to a request without a body.
// It covers the host and every header set on req so far.
func sign(req *http.Request, creds s3Credentials, region string, now time.Time) {
	now = now.UTC()
	date := now.Format("20060102")
	timestamp := now.Format("20060102T150405Z")
	req.Header.Set("X-Amz-Date", timestamp)
	req.Header.Set("X-Amz-Content-Sha256", emptyPayloadHash)

	headers := map[string]string{"host": req.Host}
	for name, values := range req.Header {
		headers[strings.ToLower(name)] = strings.Join(values, ",")
	}
	signedHeaders := slices.Sorted(maps.Keys(headers))
	var canonicalHeaders strings.Builder
	for _, name := range signedHeaders {
		fmt.Fprintf(&canonicalHeaders, "%s:%s\n", name, strings.TrimSpace(headers[name]))
	}

	canonicalRequest := strings.Join([]string{
		req.Method,
		req.URL.EscapedPath(),
		req.URL.RawQuery,
		canonicalHeaders.String(),
		strings.Join(signedHeaders, ";"),
		emptyPayloadHash,
	}, "\n")
	canonicalHash := sha256.Sum256([]byte(canonicalRequest))

	scope := date + "/" + region + "/s3/aws4_request"
	stringToSign := strings.Join([]string{sigV4Algorithm, timestamp, scope, hex.EncodeToString(canonicalHash[:])}, "\n")

	key := []byte("AWS4" + creds.secretAccessKey)
	for _, part := range []string{date, region, "s3", "aws4_request"} {
		key = hmacSHA256(key, part)
	}
	req.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s,SignedHeaders=%s,Signature=%s",
		sigV4Algorithm, creds.accessKeyID, scope, strings.Join(signedHeaders, ";"),
		hex.EncodeToString(hmacSHA256(key, stringToSign))))
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}
