package config

import "errors"

// ALS configures the Access Log Service gRPC listener.
type ALS struct {
	ListenAddress string `yaml:"listen_address"`
}

func defaultALS() ALS {
	return ALS{ListenAddress: ":8080"}
}

func (a ALS) validate() []error {
	if a.ListenAddress == "" {
		return []error{errors.New("als.listen_address must not be empty")}
	}
	return nil
}
