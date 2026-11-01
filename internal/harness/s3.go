package harness

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

const (
	// S3ServerImage is the S3 implementation StartS3Server runs.
	S3ServerImage = "chrislusf/seaweedfs:4.50"
	s3Port        = "8333/tcp"

	// FakeS3Bucket is the only bucket FakeS3 and S3Server serve.
	FakeS3Bucket = "geoip"
)

// FakeS3 is an S3 endpoint for GeoIP tests. It serves objects path-style with
// ETags and conditional GETs, and it can drop connections or hang. It checks
// that requests are signed, not that the signature is right.
type FakeS3 struct {
	server *httptest.Server

	mu          sync.Mutex
	objects     map[string]fakeS3Object
	down        bool
	hanging     map[string]bool
	downloads   map[string]int
	notModified map[string]int
	accessKeyID string
}

type fakeS3Object struct {
	data []byte
	etag string
}

// NewFakeS3 starts an empty FakeS3 that stops when the test ends.
func NewFakeS3(t testing.TB) *FakeS3 {
	t.Helper()
	s := &FakeS3{
		objects:     map[string]fakeS3Object{},
		hanging:     map[string]bool{},
		downloads:   map[string]int{},
		notModified: map[string]int{},
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.server.Close)
	return s
}

// URL is the endpoint for geoip.s3.endpoint.
func (s *FakeS3) URL() string { return s.server.URL }

// Put stores data as a new version of the object at key.
func (s *FakeS3) Put(key string, data []byte) {
	sum := md5.Sum(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = fakeS3Object{data: data, etag: `"` + hex.EncodeToString(sum[:]) + `"`}
}

// SetDown makes every request fail at the connection level, as if the
// bucket were unreachable.
func (s *FakeS3) SetDown(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

// Hang makes requests for key wait until the client gives up.
func (s *FakeS3) Hang(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hanging[key] = true
}

// Downloads counts the requests for key that returned the object.
func (s *FakeS3) Downloads(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.downloads[key]
}

// NotModified counts the conditional requests for key answered with 304.
func (s *FakeS3) NotModified(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notModified[key]
}

// AccessKeyID is the access key of the last signed request.
func (s *FakeS3) AccessKeyID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.accessKeyID
}

func (s *FakeS3) serve(w http.ResponseWriter, r *http.Request) {
	key, inBucket := strings.CutPrefix(r.URL.Path, "/"+FakeS3Bucket+"/")

	s.mu.Lock()
	down, hanging := s.down, s.hanging[key]
	s.mu.Unlock()
	if down {
		panic(http.ErrAbortHandler)
	}
	if hanging {
		<-r.Context().Done()
		return
	}

	accessKeyID, signed := signedAccessKeyID(r)
	if !signed {
		writeS3Error(w, http.StatusForbidden, "AccessDenied")
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.accessKeyID = accessKeyID
	object, found := s.objects[key]
	switch {
	case !inBucket:
		writeS3Error(w, http.StatusNotFound, "NoSuchBucket")
	case !found:
		writeS3Error(w, http.StatusNotFound, "NoSuchKey")
	case r.Header.Get("If-None-Match") == object.etag:
		s.notModified[key]++
		w.WriteHeader(http.StatusNotModified)
	default:
		s.downloads[key]++
		w.Header().Set("ETag", object.etag)
		w.Write(object.data)
	}
}

func signedAccessKeyID(r *http.Request) (string, bool) {
	credential, signed := strings.CutPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=")
	if !signed {
		return "", false
	}
	accessKeyID, _, signed := strings.Cut(credential, "/")
	return accessKeyID, signed
}

func writeS3Error(w http.ResponseWriter, status int, code string) {
	w.WriteHeader(status)
	fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
}

// S3 credentials the S3Server accepts.
const (
	S3AccessKeyID     = "auspex-access-key"
	S3SecretAccessKey = "auspex-secret-key"
)

// s3ServerConfig lets anonymous requests set up the bucket, so tests need no
// signing of their own, and gives the S3 credentials read access. A request
// that claims those credentials must carry a valid signature.
const s3ServerConfig = `{"identities": [
  {"name": "anonymous", "actions": ["Admin"]},
  {"name": "auspex", "actions": ["Read:geoip"], "credentials": [
    {"accessKey": "` + S3AccessKeyID + `", "secretKey": "` + S3SecretAccessKey + `"}
  ]}
]}`

// S3Server is a real S3 implementation, to show what FakeS3 can't: that an
// S3-compatible server accepts Auspex's signed conditional GETs.
type S3Server struct {
	// Endpoint is the URL for geoip.s3.endpoint.
	Endpoint string
}

// StartS3Server starts a container holding an empty FakeS3Bucket that stops
// when the test ends.
func StartS3Server(t testing.TB) *S3Server {
	t.Helper()
	ctx := t.Context()
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        S3ServerImage,
			ExposedPorts: []string{s3Port},
			Cmd:          []string{"server", "-dir=/tmp", "-s3", "-s3.port=8333", "-s3.config=/etc/s3.json", "-master.volumeSizeLimitMB=64"},
			Files: []testcontainers.ContainerFile{
				{Reader: strings.NewReader(s3ServerConfig), ContainerFilePath: "/etc/s3.json", FileMode: 0o644},
			},
			WaitingFor: wait.ForListeningPort(s3Port).WithStartupTimeout(time.Minute),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("start S3 container: %v", err)
	}
	t.Cleanup(func() {
		if err := container.Terminate(context.Background()); err != nil {
			t.Errorf("terminate S3 container: %v", err)
		}
	})
	port, err := container.MappedPort(ctx, s3Port)
	if err != nil {
		t.Fatal(err)
	}
	s := &S3Server{Endpoint: "http://localhost:" + port.Port()}

	deadline := time.Now().Add(time.Minute)
	for s.put(t, "/"+FakeS3Bucket, nil) != http.StatusOK {
		if time.Now().After(deadline) {
			t.Fatal("timed out creating the S3 bucket")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return s
}

// Put stores data at the URL-escaped key.
func (s *S3Server) Put(t testing.TB, key string, data []byte) {
	t.Helper()
	if status := s.put(t, "/"+FakeS3Bucket+"/"+key, data); status != http.StatusOK {
		t.Fatalf("PUT %s = %d", key, status)
	}
}

// put returns 0 if the server can't be reached yet.
func (s *S3Server) put(t testing.TB, path string, data []byte) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, s.Endpoint+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	return resp.StatusCode
}
