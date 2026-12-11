// Package config loads the Auspex YAML config over the defaults built into
// the binary and validates it.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v4"
)

// Config is the complete Auspex configuration. Each section lives in its own
// file next to this one.
type Config struct {
	Cluster         string          `yaml:"cluster"`
	ClickHouse      ClickHouse      `yaml:"clickhouse"`
	ALS             ALS             `yaml:"als"`
	Admin           Admin           `yaml:"admin"`
	GeoIP           GeoIP           `yaml:"geoip"`
	DynamicMetadata DynamicMetadata `yaml:"dynamic_metadata"`
	Kubernetes      Kubernetes      `yaml:"kubernetes"`
	Pipeline        Pipeline        `yaml:"pipeline"`
}

// Default returns the built-in defaults every config file is loaded over.
func Default() Config {
	return Config{
		ClickHouse: defaultClickHouse(),
		ALS:        defaultALS(),
		Admin:      defaultAdmin(),
		GeoIP:      defaultGeoIP(),
		Kubernetes: defaultKubernetes(),
		Pipeline:   defaultPipeline(),
	}
}

// Load reads the YAML file at path over the defaults and validates the result.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	return Parse(data)
}

// Parse decodes YAML over the defaults and validates the result. Unknown keys
// are rejected.
func Parse(data []byte) (Config, error) {
	cfg := Default()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, fmt.Errorf("parse config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate reports every problem in the config at once.
func (c Config) Validate() error {
	var errs []error
	if c.Cluster == "" {
		errs = append(errs, errors.New("cluster is required"))
	}
	errs = append(errs, c.ClickHouse.validate()...)
	errs = append(errs, c.ALS.validate()...)
	errs = append(errs, c.Admin.validate()...)
	errs = append(errs, c.GeoIP.validate()...)
	errs = append(errs, c.DynamicMetadata.validate()...)
	errs = append(errs, c.Kubernetes.validate()...)
	errs = append(errs, c.Pipeline.validate()...)
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("invalid config:\n%w", err)
	}
	return nil
}
