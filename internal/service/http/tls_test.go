package http

import (
	"crypto/tls"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTLSWindowsCertificate(t *testing.T) {
	cfg := &TLSArguments{
		Cert: "asdf",
		WindowsFilter: &WindowsCertificateFilter{
			Server: &WindowsServerFilter{},
			Client: &WindowsClientFilter{},
		},
	}
	err := cfg.validateWindowsCertificateFilterTLS()
	require.Error(t, err)
	require.Equal(t, "cannot specify any key, certificate or CA when using windows certificate filter", err.Error())
	cfg.Cert = ""
	cfg.CertFile = "asdf"
	err = cfg.validateWindowsCertificateFilterTLS()
	require.Error(t, err)
	require.Equal(t, "cannot specify any key, certificate or CA when using windows certificate filter", err.Error())
	cfg.Cert = ""
	cfg.CertFile = ""
	err = cfg.validateWindowsCertificateFilterTLS()
	require.NoError(t, err)
}

func TestTLSCurve(t *testing.T) {
	tt := []struct {
		name string
		id   tls.CurveID
	}{
		{"CurveP256", tls.CurveP256},
		{"CurveP384", tls.CurveP384},
		{"CurveP521", tls.CurveP521},
		{"X25519", tls.X25519},
		{"X25519MLKEM768", tls.X25519MLKEM768},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			var curve TLSCurve
			require.NoError(t, curve.UnmarshalText([]byte(tc.name)))
			require.Equal(t, tc.id, tls.CurveID(curve))

			text, err := curve.MarshalText()
			require.NoError(t, err)
			require.Equal(t, tc.name, string(text))
		})
	}

	var curve TLSCurve
	require.Error(t, curve.UnmarshalText([]byte("nope")))
}
