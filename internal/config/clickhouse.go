package config

import (
	"errors"
	"fmt"
	"net/url"
)

// ClickHouse configures the warehouse sink.
type ClickHouse struct {
	// URL is the HTTPS endpoint of the ClickHouse HTTP interface.
	URL string `yaml:"url"`
	// Database holds the access_logs table.
	Database string `yaml:"database"`
	Username string `yaml:"username"`
	// UsernameFile, when set, holds the username and takes precedence over Username.
	UsernameFile string `yaml:"username_file"`
	// PasswordFile holds the password; secrets are only ever passed as files.
	PasswordFile string `yaml:"password_file"`
	// CAFile optionally points to a PEM bundle used instead of the system roots.
	CAFile string `yaml:"ca_file"`
}

func defaultClickHouse() ClickHouse {
	return ClickHouse{Database: "auspex", Username: "default"}
}

func (c ClickHouse) validate() []error {
	var errs []error
	if c.URL == "" {
		errs = append(errs, errors.New("clickhouse.url is required"))
	} else if u, err := url.Parse(c.URL); err != nil {
		errs = append(errs, fmt.Errorf("clickhouse.url: %w", err))
	} else if u.Scheme != "https" || u.Host == "" {
		errs = append(errs, fmt.Errorf("clickhouse.url must use https, got %q", c.URL))
	}
	if c.Database == "" {
		errs = append(errs, errors.New("clickhouse.database must not be empty"))
	}
	return errs
}
