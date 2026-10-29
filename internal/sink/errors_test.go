package sink

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"syscall"
	"testing"

	"github.com/ClickHouse/clickhouse-go/v2"
)

func TestRetryable(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"insert timeout", fmt.Errorf("send batch: %w", context.DeadlineExceeded), true},
		{"canceled", context.Canceled, true},
		{"connection closed mid-answer", fmt.Errorf("send batch: %w", io.EOF), true},
		{"truncated answer", io.ErrUnexpectedEOF, true},
		{"connection refused", refused, true},
		{"connection refused behind the HTTP client", &url.Error{Op: "Post", URL: "http://ch:8123", Err: refused}, true},

		{"transient code mid-stream", &clickhouse.Exception{Code: 241, Name: "MEMORY_LIMIT_EXCEEDED"}, true},
		{"fatal code mid-stream", &clickhouse.Exception{Code: 60, Name: "UNKNOWN_TABLE"}, false},

		// cd24993: over HTTP every exception arrives inside an *HTTPError, and
		// its code decides over the status.
		{"transient code with 4xx status", &clickhouse.HTTPError{StatusCode: 403, Err: &clickhouse.Exception{Code: 516, Name: "AUTHENTICATION_FAILED"}}, true},
		{"fatal code with 5xx status", &clickhouse.HTTPError{StatusCode: 500, Err: &clickhouse.Exception{Code: 16, Name: "NO_SUCH_COLUMN_IN_TABLE"}}, false},
		{"wrapped transient code with 4xx status", fmt.Errorf("send batch: %w", &clickhouse.HTTPError{StatusCode: 403, Err: &clickhouse.Exception{Code: 194}}), true},

		{"5xx without code", &clickhouse.HTTPError{StatusCode: 502, Err: errors.New(`response body: "<html>Bad Gateway</html>"`)}, true},
		{"4xx without code", &clickhouse.HTTPError{StatusCode: 404, Err: errors.New(`response body: "not found"`)}, false},

		{"unencodable row", fmt.Errorf("append row: %w", errors.New("converting string to UInt16 is unsupported")), false},
		{"missing column", errors.New("column tls_ja3 is missing in auspex.access_logs"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := retryable(tc.err); got != tc.want {
				t.Errorf("retryable(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
