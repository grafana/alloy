package otelcol

import (
	"fmt"
	"time"

	"github.com/grafana/alloy/syntax/alloytypes"
	"go.opentelemetry.io/collector/config/configopaque"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/config/configtls"
)

// TLSServerArguments holds shared TLS settings for components which launch
// servers with TLS.
type TLSServerArguments struct {
	TLSSetting TLSSetting `alloy:",squash"`

	ClientCAFile string `alloy:"client_ca_file,attr,optional"`
}

// Convert converts args into the upstream type.
func (args *TLSServerArguments) Convert() configoptional.Optional[configtls.ServerConfig] {
	if args == nil {
		return configoptional.None[configtls.ServerConfig]()
	}

	return configoptional.Some(configtls.ServerConfig{
		Config:       *args.TLSSetting.Convert(),
		ClientCAFile: args.ClientCAFile,
	})
}

// TLSClientArguments holds shared TLS settings for components which launch
// TLS clients.
type TLSClientArguments struct {
	TLSSetting TLSSetting `mapstructure:",squash"`

	Insecure           bool   `mapstructure:"insecure"`
	InsecureSkipVerify bool   `mapstructure:"insecure_skip_verify"`
	ServerName         string `mapstructure:"server_name"`
}

// Convert converts args into the upstream type.
func (args *TLSClientArguments) Convert() *configtls.ClientConfig {
	if args == nil {
		return nil
	}

	return &configtls.ClientConfig{
		Config:             *args.TLSSetting.Convert(),
		Insecure:           args.Insecure,
		InsecureSkipVerify: args.InsecureSkipVerify,
		ServerName:         args.ServerName,
	}
}

type TLSSetting struct {
	CA                          string            `mapstructure:"ca_pem"`
	CAFile                      string            `mapstructure:"ca_file"`
	Cert                        string            `mapstructure:"cert_pem"`
	CertFile                    string            `mapstructure:"cert_file"`
	Key                         alloytypes.Secret `mapstructure:"key_pem"`
	KeyFile                     string            `mapstructure:"key_file"`
	MinVersion                  string            `mapstructure:"min_version"`
	MaxVersion                  string            `mapstructure:"max_version"`
	ReloadInterval              time.Duration     `mapstructure:"reload_interval"`
	CipherSuites                []string          `mapstructure:"cipher_suites"`
	IncludeInsecureCipherSuites bool              `mapstructure:"include_insecure_cipher_suites"`
	IncludeSystemCACertsPool    bool              `mapstructure:"include_system_ca_certs_pool"`
	CurvePreferences            []string          `mapstructure:"curve_preferences"`
	TPMConfig                   *TPMConfig        `mapstructure:"tpm"`
}

func (args *TLSSetting) Convert() *configtls.Config {
	if args == nil {
		return nil
	}

	t := &configtls.Config{
		CAPem:                       configopaque.String(args.CA),
		CAFile:                      args.CAFile,
		CertPem:                     configopaque.String(args.Cert),
		CertFile:                    args.CertFile,
		KeyPem:                      configopaque.String(string(args.Key)),
		KeyFile:                     args.KeyFile,
		MinVersion:                  args.MinVersion,
		MaxVersion:                  args.MaxVersion,
		ReloadInterval:              args.ReloadInterval,
		CipherSuites:                args.CipherSuites,
		IncludeInsecureCipherSuites: args.IncludeInsecureCipherSuites,
		IncludeSystemCACertsPool:    args.IncludeSystemCACertsPool,
		CurvePreferences:            args.CurvePreferences,
		TPMConfig:                   args.TPMConfig.Convert(),
	}
	return t
}

// Validate implements syntax.Validator.
func (t *TLSSetting) Validate() error {
	if len(t.CA) > 0 && len(t.CAFile) > 0 {
		return fmt.Errorf("at most one of ca_pem and ca_file must be configured")
	}
	if len(t.Cert) > 0 && len(t.CertFile) > 0 {
		return fmt.Errorf("at most one of cert_pem and cert_file must be configured")
	}
	if len(t.Key) > 0 && len(t.KeyFile) > 0 {
		return fmt.Errorf("at most one of key_pem and key_file must be configured")
	}

	var (
		usingClientCert = len(t.Cert) > 0 || len(t.CertFile) > 0
		usingClientKey  = len(t.Key) > 0 || len(t.KeyFile) > 0
	)

	if usingClientCert && !usingClientKey {
		return fmt.Errorf("exactly one of key_pem or key_file must be configured when a client certificate is configured")
	} else if usingClientKey && !usingClientCert {
		return fmt.Errorf("exactly one of cert_pem or cert_file must be configured when a client key is configured")
	}

	return nil
}

type TPMConfig struct {
	Enabled   bool              `mapstructure:"enabled"`
	Path      string            `mapstructure:"path"`
	OwnerAuth alloytypes.Secret `mapstructure:"owner_auth"`
	Auth      alloytypes.Secret `mapstructure:"auth"`
}

func (t *TPMConfig) Convert() configtls.TPMConfig {
	if t == nil {
		return configtls.TPMConfig{}
	}

	return configtls.TPMConfig{
		Enabled:   t.Enabled,
		Path:      t.Path,
		OwnerAuth: string(t.OwnerAuth),
		Auth:      string(t.Auth),
	}
}
