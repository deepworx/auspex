package config

import (
	"errors"
	"fmt"
	"net/url"
	"time"
)

// ClickHouse configures the warehouse sink.
type ClickHouse struct {
	// URL is the HTTPS endpoint of the ClickHouse HTTP interface.
	URL string `yaml:"url"`
	// Database is the database that holds Table.
	Database string `yaml:"database"`
	// Table is the Distributed table Auspex inserts into.
	Table    string `yaml:"table"`
	Username string `yaml:"username"`
	// UsernameFile, when set, holds the username and takes precedence over Username.
	UsernameFile string `yaml:"username_file"`
	// PasswordFile holds the password; secrets are only ever passed as files.
	PasswordFile string `yaml:"password_file"`
	// CAFile optionally points to a PEM bundle used instead of the system roots.
	CAFile string `yaml:"ca_file"`
	// InsertTimeout bounds each insert attempt.
	InsertTimeout time.Duration `yaml:"insert_timeout"`
	// Retries is how often a failed batch is resent before it is dropped.
	Retries int `yaml:"retries"`
}

func defaultClickHouse() ClickHouse {
	return ClickHouse{Database: "auspex", Table: "access_logs", Username: "default", InsertTimeout: 20 * time.Second, Retries: 3}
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
	if c.Table == "" {
		errs = append(errs, errors.New("clickhouse.table must not be empty"))
	}
	if c.InsertTimeout <= 0 {
		errs = append(errs, errors.New("clickhouse.insert_timeout must be positive"))
	}
	if c.Retries < 0 {
		errs = append(errs, errors.New("clickhouse.retries must not be negative"))
	}
	return errs
}
