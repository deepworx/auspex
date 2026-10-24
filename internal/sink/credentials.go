package sink

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/deepworx/auspex/internal/config"
)

// credentials authenticates every HTTP request with the username and
// password read from their files at that moment, so a rotated secret takes
// effect on the next request without a restart.
type credentials struct {
	cfg config.ClickHouse
}

func (c credentials) read() (username, password string, err error) {
	username = c.cfg.Username
	if c.cfg.UsernameFile != "" {
		if username, err = readSecret("clickhouse.username_file", c.cfg.UsernameFile); err != nil {
			return "", "", err
		}
	}
	password, err = readSecret("clickhouse.password_file", c.cfg.PasswordFile)
	return username, password, err
}

// transport is a clickhouse.Options.TransportFunc.
func (c credentials) transport(base *http.Transport) (http.RoundTripper, error) {
	return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		username, password, err := c.read()
		if err != nil {
			return nil, err
		}
		req = req.Clone(req.Context())
		// The same headers clickhouse-go sets for static credentials.
		req.Header.Set("X-ClickHouse-User", username)
		if password != "" {
			req.Header.Set("X-ClickHouse-Key", password)
			req.Header.Set("X-ClickHouse-SSL-Certificate-Auth", "off")
		} else {
			req.Header.Set("X-ClickHouse-SSL-Certificate-Auth", "on")
		}
		return base.RoundTrip(req)
	}), nil
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func readSecret(key, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", key, err)
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}
