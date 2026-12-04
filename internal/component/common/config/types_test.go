package config

import (
	"crypto/tls"
	"fmt"
	"net/url"
	"testing"

	"github.com/grafana/alloy/internal/component/common/config/testdata"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
	"github.com/grafana/alloy/syntax/syntaxtest"
	"github.com/stretchr/testify/require"
)

func TestHTTPClientConfigBearerToken(t *testing.T) {
	var exampleAlloyConfig = `
	bearer_token = "token"
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true

	tls_config {
		ca_file = "/path/to/file.ca"
		cert_file = "/path/to/file.cert"
		key_file = "/path/to/file.key"
		server_name = "server_name"
		insecure_skip_verify = false
		min_version = "TLS13"
	}
`

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
}

func TestHTTPClientConfigBearerTokenFile(t *testing.T) {
	var exampleAlloyConfig = `
	bearer_token_file = "/path/to/file.token"
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true
`

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
}

func TestHTTPClientConfigBasicAuthPassword(t *testing.T) {
	var exampleAlloyConfig = `
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true

	basic_auth {
		username = "user"
		password = "password"
	}
`

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
}

func TestHTTPClientConfigBasicAuthPasswordFile(t *testing.T) {
	var exampleAlloyConfig = `
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true

	basic_auth {
		username = "user"
		password_file = "/path/to/file.password"
	}
`

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
}

func TestHTTPClientConfigAuthorizationCredentials(t *testing.T) {
	var exampleAlloyConfig = `
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true

	authorization {
		type = "Bearer"
		credentials = "credential"
	}
`

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
}

func TestHTTPClientConfigAuthorizationCredentialsFile(t *testing.T) {
	var exampleAlloyConfig = `
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true

	authorization {
		type = "Bearer"
		credentials_file = "/path/to/file.credentials"
	}
`

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
}

func TestHTTPClientConfigOath2ClientSecret(t *testing.T) {
	var exampleAlloyConfig = `
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true

	oauth2 {
		client_id = "client_id"
		grant_type = "client_credentials"
		client_secret = "client_secret"
		scopes = ["scope1", "scope2"]
		token_url = "token_url"
		endpoint_params = {"param1" = "value1", "param2" = "value2"}
		proxy_url = "http://0.0.0.0:11111"
		tls_config {
			ca_file = "/path/to/file.ca"
			cert_file = "/path/to/file.cert"
			key_file = "/path/to/file.key"
			server_name = "server_name"
			insecure_skip_verify = false
			min_version = "TLS13"
		}
	}
`

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
}

func TestHTTPClientConfigOath2ClientSecretFile(t *testing.T) {
	var exampleAlloyConfig = `
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true

	oauth2 {
		client_id = "client_id"
		grant_type = "client_credentials"
		client_secret_file = "/path/to/file.oath2"
		scopes = ["scope1", "scope2"]
		token_url = "token_url"
		endpoint_params = {"param1" = "value1", "param2" = "value2"}
		proxy_url = "http://0.0.0.0:11111"
	}
`

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
}

func TestHTTPClientConfigOath2ClientCertificateKey(t *testing.T) {
	var exampleAlloyConfig = fmt.Sprintf(`
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true

	oauth2 {
		client_id = "client_id"
		grant_type = "urn:ietf:params:oauth:grant-type:jwt-bearer"
		client_certificate_key = %q
		scopes = ["scope1", "scope2"]
		token_url = "token_url"
		endpoint_params = {"param1" = "value1", "param2" = "value2"}
		proxy_url = "http://0.0.0.0:11111"
		tls_config {
			ca_file = "/path/to/file.ca"
			cert_file = "/path/to/file.cert"
			key_file = "/path/to/file.key"
			server_name = "server_name"
			insecure_skip_verify = false
			min_version = "TLS13"
		}
	}
`, testdata.ClientKeyContent)

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
}

func TestHTTPClientConfigOath2ClientCertificateKeyFile(t *testing.T) {
	clientKeyNoPassPath := testdata.ClientKeyNoPassPath(t)

	var exampleAlloyConfig = fmt.Sprintf(`
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true

	oauth2 {
		client_id = "client_id"
		grant_type = "urn:ietf:params:oauth:grant-type:jwt-bearer"
		client_certificate_key_file = %q
		scopes = ["scope1", "scope2"]
		token_url = "token_url"
		endpoint_params = {"param1" = "value1", "param2" = "value2"}
		proxy_url = "http://0.0.0.0:11111"
	}
`, clientKeyNoPassPath)

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
}

func TestHTTPClientConfigOath2ClientCertificateMissingOptions(t *testing.T) {
	var exampleAlloyConfig = `
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true
	oauth2 {
		client_id = "client_id"
		grant_type = "urn:ietf:params:oauth:grant-type:jwt-bearer"
		scopes = ["scope1", "scope2"]
		token_url = "token_url"
		endpoint_params = {"param1" = "value1", "param2" = "value2"}
		proxy_url = "http://0.0.0.0:11111"
	}
`
	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.ErrorContains(t, err, "either oauth2 client_certificate_key or client_certificate_key_file must be configured")
}

func TestHTTPClientConfigOath2ClientCertificateMultipleOptions(t *testing.T) {
	clientKeyNoPassPath := testdata.ClientKeyNoPassPath(t)

	var exampleAlloyConfig = fmt.Sprintf(`
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true
	oauth2 {
		client_id = "client_id"
		grant_type = "urn:ietf:params:oauth:grant-type:jwt-bearer"
		client_certificate_key = %q
		client_certificate_key_file = %q
		scopes = ["scope1", "scope2"]
		token_url = "token_url"
		endpoint_params = {"param1" = "value1", "param2" = "value2"}
		proxy_url = "http://0.0.0.0:11111"
	}
`, testdata.ClientKeyContent, clientKeyNoPassPath)
	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.ErrorContains(t, err, "at most one of oauth2 client_certificate_key and client_certificate_key_file must be configured")
}

func TestHTTPClientConfigOath2ClientInvalidGrantType(t *testing.T) {
	var exampleAlloyConfig = `
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true
	oauth2 {
		client_id = "client_id"
		grant_type = "not_supported_grant"
		client_secret_file = "/path/to/file.oath2"
		scopes = ["scope1", "scope2"]
		token_url = "token_url"
		endpoint_params = {"param1" = "value1", "param2" = "value2"}
		proxy_url = "http://0.0.0.0:11111"
	}
`
	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.ErrorContains(t, err, "unsupported oauth2 grant_type \"not_supported_grant\"")
}

func TestOath2TLSConvert(t *testing.T) {
	var exampleAlloyConfig = `
	oauth2 {
		client_id = "client_id"
		client_secret_file = "/path/to/file.oath2"
		scopes = ["scope1", "scope2"]
		token_url = "token_url"
		endpoint_params = {"param1" = "value1", "param2" = "value2"}
	}
`

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.NoError(t, err)
	newCfg := httpClientConfig.Convert()
	require.NotNil(t, newCfg)
}

func TestHTTPClientBadConfig(t *testing.T) {
	var exampleAlloyConfig = `
	bearer_token = "token"
	bearer_token_file = "/path/to/file.token"
	proxy_url = "http://0.0.0.0:11111"
	follow_redirects = true
	enable_http2 = true

	basic_auth {
		username = "user"
		password = "password"
		password_file = "/path/to/file.password"
	}

	authorization {
		type = "Bearer"
		credentials = "credential"
		credentials_file = "/path/to/file.credentials"
	}

	oauth2 {
		client_id = "client_id"
		client_secret = "client_secret"
		client_secret_file = "/path/to/file.oath2"
		scopes = ["scope1", "scope2"]
		token_url = "token_url"
		endpoint_params = {"param1" = "value1", "param2" = "value2"}
		proxy_url = "http://0.0.0.0:11111"
		tls_config {
			ca_file = "/path/to/file.ca"
			cert_file = "/path/to/file.cert"
			key_file = "/path/to/file.key"
			server_name = "server_name"
			insecure_skip_verify = false
			min_version = "TLS13"
		}
	}

	tls_config {
		ca_file = "/path/to/file.ca"
		cert_file = "/path/to/file.cert"
		key_file = "/path/to/file.key"
		server_name = "server_name"
		insecure_skip_verify = false
		min_version = "TLS13"
	}
`

	var httpClientConfig HTTPClientConfig
	err := syntax.Unmarshal([]byte(exampleAlloyConfig), &httpClientConfig)
	require.ErrorContains(t, err, "at most one of basic_auth password & password_file must be configured")
}

// TestDecodeHTTPClientConfig checks that every setting of HTTPClientConfig
// decodes into the expected value. Components that squash HTTPClientConfig
// leave its settings to this test with syntaxtest.IgnoreType.
func TestDecodeHTTPClientConfig(t *testing.T) {
	proxyURL := URL{URL: mustParseURL(t, "http://proxy:8080")}

	// withDefaults returns the default config changed by set.
	withDefaults := func(set func(*HTTPClientConfig)) HTTPClientConfig {
		c := DefaultHTTPClientConfig
		set(&c)
		return c
	}
	oauth2 := func(set func(*OAuth2Config)) *OAuth2Config {
		c := DefaultOAuth2Config()
		set(&c)
		return &c
	}

	syntaxtest.TestDecode(t, []syntaxtest.Case[HTTPClientConfig]{
		{
			Name: "basic auth with a password, proxy, headers and TLS files",
			Config: `
				basic_auth {
					username = "user"
					password = "pass"
				}
				proxy_url            = "http://proxy:8080"
				no_proxy             = "localhost"
				proxy_connect_header = { "X-Proxy" = ["p"] }
				http_headers         = { "X-Header" = ["h"] }
				follow_redirects     = false
				enable_http2         = false

				tls_config {
					ca_file              = "ca.pem"
					cert_file            = "cert.pem"
					key_file             = "key.pem"
					server_name          = "server"
					insecure_skip_verify = true
					min_version          = "TLS12"
				}
			`,
			Expected: HTTPClientConfig{
				BasicAuth: &BasicAuth{Username: "user", Password: "pass"},
				ProxyConfig: &ProxyConfig{
					ProxyURL:           proxyURL,
					NoProxy:            "localhost",
					ProxyConnectHeader: ProxyHeader{Header: map[string][]alloytypes.Secret{"X-Proxy": {"p"}}},
				},
				HTTPHeaders: &Headers{Headers: map[string][]alloytypes.Secret{"X-Header": {"h"}}},
				TLSConfig: TLSConfig{
					CAFile:             "ca.pem",
					CertFile:           "cert.pem",
					KeyFile:            "key.pem",
					ServerName:         "server",
					InsecureSkipVerify: true,
					MinVersion:         TLSVersion(tls.VersionTLS12),
				},
			},
		},
		{
			Name: "basic auth with a password file and inline TLS",
			Config: `
				basic_auth {
					username      = "user"
					password_file = "/pass"
				}

				tls_config {
					ca_pem   = "CA"
					cert_pem = "CERT"
					key_pem  = "KEY"
				}
			`,
			Expected: withDefaults(func(c *HTTPClientConfig) {
				c.BasicAuth = &BasicAuth{Username: "user", PasswordFile: "/pass"}
				c.TLSConfig = TLSConfig{CA: "CA", Cert: "CERT", Key: "KEY"}
			}),
		},
		{
			Name: "authorization with credentials",
			Config: `
				authorization {
					type        = "Token"
					credentials = "secret"
				}
			`,
			Expected: withDefaults(func(c *HTTPClientConfig) {
				c.Authorization = &Authorization{Type: "Token", Credentials: "secret"}
			}),
		},
		{
			Name: "authorization with a credentials file, proxy from the environment",
			Config: `
				authorization {
					credentials_file = "/token"
				}
				proxy_from_environment = true
			`,
			Expected: withDefaults(func(c *HTTPClientConfig) {
				c.Authorization = &Authorization{Type: "Bearer", CredentialsFile: "/token"}
				c.ProxyConfig = &ProxyConfig{ProxyFromEnvironment: true}
			}),
		},
		{
			Name:   "a bearer token becomes authorization",
			Config: `bearer_token = "secret"`,
			Expected: withDefaults(func(c *HTTPClientConfig) {
				c.Authorization = &Authorization{Type: "Bearer", Credentials: "secret"}
			}),
		},
		{
			Name:   "a bearer token file becomes authorization",
			Config: `bearer_token_file = "/token"`,
			Expected: withDefaults(func(c *HTTPClientConfig) {
				c.Authorization = &Authorization{Type: "Bearer", CredentialsFile: "/token"}
			}),
		},
		{
			Name: "OAuth2 with client credentials",
			Config: `
				oauth2 {
					client_id            = "id"
					client_secret        = "secret"
					scopes               = ["a", "b"]
					token_url            = "https://auth/token"
					endpoint_params      = { "audience" = "x" }
					proxy_url            = "http://proxy:8080"
					no_proxy             = "localhost"
					proxy_connect_header = { "X-Proxy" = ["p"] }

					tls_config {
						ca_file              = "ca.pem"
						cert_file            = "cert.pem"
						key_file             = "key.pem"
						server_name          = "server"
						insecure_skip_verify = true
						min_version          = "TLS13"
					}
				}
			`,
			Expected: withDefaults(func(c *HTTPClientConfig) {
				c.OAuth2 = oauth2(func(o *OAuth2Config) {
					o.ClientID = "id"
					o.ClientSecret = "secret"
					o.Scopes = []string{"a", "b"}
					o.TokenURL = "https://auth/token"
					o.EndpointParams = map[string]string{"audience": "x"}
					o.ProxyConfig = &ProxyConfig{
						ProxyURL:           proxyURL,
						NoProxy:            "localhost",
						ProxyConnectHeader: ProxyHeader{Header: map[string][]alloytypes.Secret{"X-Proxy": {"p"}}},
					}
					o.TLSConfig = &TLSConfig{
						CAFile:             "ca.pem",
						CertFile:           "cert.pem",
						KeyFile:            "key.pem",
						ServerName:         "server",
						InsecureSkipVerify: true,
						MinVersion:         TLSVersion(tls.VersionTLS13),
					}
				})
			}),
		},
		{
			Name: "OAuth2 with a client secret file and inline TLS",
			Config: `
				oauth2 {
					client_id              = "id"
					client_secret_file     = "/secret"
					token_url              = "https://auth/token"
					proxy_from_environment = true

					tls_config {
						ca_pem   = "CA"
						cert_pem = "CERT"
						key_pem  = "KEY"
					}
				}
			`,
			Expected: withDefaults(func(c *HTTPClientConfig) {
				c.OAuth2 = oauth2(func(o *OAuth2Config) {
					o.ClientID = "id"
					o.ClientSecretFile = "/secret"
					o.TokenURL = "https://auth/token"
					o.ProxyConfig = &ProxyConfig{ProxyFromEnvironment: true}
					o.TLSConfig = &TLSConfig{CA: "CA", Cert: "CERT", Key: "KEY"}
				})
			}),
		},
		{
			Name: "OAuth2 with a JWT bearer grant",
			Config: `
				oauth2 {
					client_id                 = "id"
					grant_type                = "urn:ietf:params:oauth:grant-type:jwt-bearer"
					client_certificate_key_id = "kid"
					client_certificate_key    = "KEY"
					signature_algorithm       = "RS384"
					iss                       = "issuer"
					audience                  = "aud"
					claims                    = { "team" = "a" }
					token_url                 = "https://auth/token"
				}
			`,
			Expected: withDefaults(func(c *HTTPClientConfig) {
				c.OAuth2 = &OAuth2Config{
					ClientID:               "id",
					GrantType:              grantTypeJWTBearer,
					ClientCertificateKeyID: "kid",
					ClientCertificateKey:   "KEY",
					SignatureAlgorithm:     "RS384",
					Iss:                    "issuer",
					Audience:               "aud",
					Claims:                 map[string]any{"team": "a"},
					TokenURL:               "https://auth/token",
				}
			}),
		},
		{
			Name: "OAuth2 with a JWT bearer grant and a key file",
			Config: `
				oauth2 {
					client_id                   = "id"
					grant_type                  = "urn:ietf:params:oauth:grant-type:jwt-bearer"
					client_certificate_key_file = "/key"
					token_url                   = "https://auth/token"
				}
			`,
			Expected: withDefaults(func(c *HTTPClientConfig) {
				c.OAuth2 = oauth2(func(o *OAuth2Config) {
					o.ClientID = "id"
					o.GrantType = grantTypeJWTBearer
					o.ClientCertificateKeyFile = "/key"
					o.TokenURL = "https://auth/token"
				})
			}),
		},
		{
			Name:   "two authentication methods",
			Config: `bearer_token = "a"` + "\n" + `bearer_token_file = "/b"`,
			Error:  "at most one of basic_auth, authorization, oauth2, bearer_token & bearer_token_file must be configured",
		},
		{
			Name:   "no_proxy without proxy_url",
			Config: `no_proxy = "localhost"`,
			Error:  "if no_proxy is configured, proxy_url must also be configured",
		},
	})
}

func mustParseURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
