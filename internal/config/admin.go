package config

import "errors"

// Admin configures the plain-HTTP admin listener (/metrics, /healthz, /readyz).
type Admin struct {
	ListenAddress string `yaml:"listen_address"`
}

func defaultAdmin() Admin {
	return Admin{ListenAddress: ":8081"}
}

func (a Admin) validate() []error {
	if a.ListenAddress == "" {
		return []error{errors.New("admin.listen_address must not be empty")}
	}
	return nil
}
