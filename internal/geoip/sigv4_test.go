package geoip

import (
	"net/http"
	"testing"
	"time"

	"github.com/deepworx/auspex/internal/config"
)

// TestSignMatchesTheAWSExample reproduces the "GET Object" example of
// https://docs.aws.amazon.com/AmazonS3/latest/API/sig-v4-header-based-auth.html.
func TestSignMatchesTheAWSExample(t *testing.T) {
	req, err := http.NewRequest(http.MethodGet, "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=0-9")

	sign(req, s3Credentials{
		accessKeyID:     "AKIAIOSFODNN7EXAMPLE",
		secretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
	}, "us-east-1", time.Date(2013, time.May, 24, 0, 0, 0, 0, time.UTC))

	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request," +
		"SignedHeaders=host;range;x-amz-content-sha256;x-amz-date," +
		"Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := req.Header.Get("Authorization"); got != want {
		t.Errorf("Authorization = %s\nwant %s", got, want)
	}
}

func TestObjectURLUsesTheFormS3Signs(t *testing.T) {
	cfg := config.GeoIPS3{Endpoint: "https://s3.example/", Bucket: "geoip"}

	got := objectURL(cfg, "maxmind/GeoLite2 City+v1=(new).mmdb")

	want := "https://s3.example/geoip/maxmind/GeoLite2%20City%2Bv1%3D%28new%29.mmdb"
	if got != want {
		t.Errorf("objectURL = %s, want %s", got, want)
	}
}
