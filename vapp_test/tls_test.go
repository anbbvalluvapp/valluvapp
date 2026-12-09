package vapp_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"valluvapp/thesvcs"
)

type testPKI struct {
	caCertPath     string
	serverCertPath string
	serverKeyPath  string
	clientCertPath string
	clientKeyPath  string
	caPool         *x509.CertPool
	clientCert     tls.Certificate
}

func writePEM(t *testing.T, path, blockType string, der []byte) {
	t.Helper()
	err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}), 0600)
	require.NoError(t, err)
}

func generateTestPKI(t *testing.T) testPKI {
	t.Helper()
	dir := t.TempDir()

	caKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Valluvapp-Test-CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	caCertPath := filepath.Join(dir, "ca.crt")
	writePEM(t, caCertPath, "CERTIFICATE", caDER)

	// Server leaf cert
	srvKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	srvTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "localhost"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	require.NoError(t, err)
	srvKeyDER, err := x509.MarshalECPrivateKey(srvKey)
	require.NoError(t, err)
	srvCertPath := filepath.Join(dir, "server.crt")
	srvKeyPath := filepath.Join(dir, "server.key")
	writePEM(t, srvCertPath, "CERTIFICATE", srvDER)
	writePEM(t, srvKeyPath, "EC PRIVATE KEY", srvKeyDER)

	// Client mTLS leaf cert
	cliKey, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	cliTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(3),
		Subject:               pkix.Name{CommonName: "nginx-proxy"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	cliDER, err := x509.CreateCertificate(rand.Reader, cliTmpl, caCert, &cliKey.PublicKey, caKey)
	require.NoError(t, err)
	cliKeyDER, err := x509.MarshalECPrivateKey(cliKey)
	require.NoError(t, err)
	cliCertPath := filepath.Join(dir, "client.crt")
	cliKeyPath := filepath.Join(dir, "client.key")
	writePEM(t, cliCertPath, "CERTIFICATE", cliDER)
	writePEM(t, cliKeyPath, "EC PRIVATE KEY", cliKeyDER)

	caPool := x509.NewCertPool()
	caPool.AddCert(caCert)
	clientPair, err := tls.LoadX509KeyPair(cliCertPath, cliKeyPath)
	require.NoError(t, err)

	return testPKI{
		caCertPath:     caCertPath,
		serverCertPath: srvCertPath,
		serverKeyPath:  srvKeyPath,
		clientCertPath: cliCertPath,
		clientKeyPath:  cliKeyPath,
		caPool:         caPool,
		clientCert:     clientPair,
	}
}

func clearTLSEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"VAPP_TLS_CERT_FILE",
		"VAPP_TLS_KEY_FILE",
		"VAPP_TLS_CLIENT_CA_FILE",
		"VAPP_TLS_PQC_STRICT",
		"VAPP_TLS_CA_FILE",
		"VAPP_TLS_HEALTH_CERT_FILE",
		"VAPP_TLS_HEALTH_KEY_FILE",
		"VAPP_TLS_CLIENT_CERT_FILE",
		"VAPP_TLS_CLIENT_KEY_FILE",
	} {
		t.Setenv(k, "")
	}
}

func TestTLS_BuildServerTLSConfigDefaultsAndValidation(t *testing.T) {
	clearTLSEnv(t)

	opts, err := thesvcs.BuildServerTLSConfig()
	require.NoError(t, err)
	require.False(t, opts.Enabled)

	// Partial cert/key fails closed
	t.Setenv("VAPP_TLS_CERT_FILE", "/tmp/cert.pem")
	_, err = thesvcs.BuildServerTLSConfig()
	require.Error(t, err)

	t.Setenv("VAPP_TLS_CERT_FILE", "")
	t.Setenv("VAPP_TLS_KEY_FILE", "/tmp/key.pem")
	_, err = thesvcs.BuildServerTLSConfig()
	require.Error(t, err)

	// Client CA without server cert/key fails closed
	t.Setenv("VAPP_TLS_KEY_FILE", "")
	t.Setenv("VAPP_TLS_CLIENT_CA_FILE", "/tmp/ca.pem")
	_, err = thesvcs.BuildServerTLSConfig()
	require.Error(t, err)

	// Invalid CA PEM fails closed
	pki := generateTestPKI(t)
	badCA := filepath.Join(t.TempDir(), "bad-ca.crt")
	require.NoError(t, os.WriteFile(badCA, []byte("not-a-pem"), 0600))
	t.Setenv("VAPP_TLS_CERT_FILE", pki.serverCertPath)
	t.Setenv("VAPP_TLS_KEY_FILE", pki.serverKeyPath)
	t.Setenv("VAPP_TLS_CLIENT_CA_FILE", badCA)
	_, err = thesvcs.BuildServerTLSConfig()
	require.Error(t, err)
}

func TestTLS_HandshakePQCAndMTLS(t *testing.T) {
	clearTLSEnv(t)
	pki := generateTestPKI(t)

	t.Setenv("VAPP_TLS_CERT_FILE", pki.serverCertPath)
	t.Setenv("VAPP_TLS_KEY_FILE", pki.serverKeyPath)
	t.Setenv("VAPP_TLS_CLIENT_CA_FILE", pki.caCertPath)
	t.Setenv("VAPP_TLS_PQC_STRICT", "true")

	opts, err := thesvcs.BuildServerTLSConfig()
	require.NoError(t, err)
	require.True(t, opts.Enabled)
	require.True(t, opts.PQCStrict)
	require.True(t, opts.MTLSEnabled)

	serverPair, err := tls.LoadX509KeyPair(opts.CertFile, opts.KeyFile)
	require.NoError(t, err)
	tlsCfg := opts.Config.Clone()
	tlsCfg.Certificates = []tls.Certificate{serverPair}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NotNil(t, r.TLS)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "OK")
	}))
	srv.TLS = tlsCfg
	srv.StartTLS()
	defer srv.Close()

	// 1. Positive: TLS 1.3 + SecP384r1MLKEM1024 (CNSA 2.0 preferred) + valid mTLS client cert
	pqc1024Client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion:       tls.VersionTLS13,
				RootCAs:          pki.caPool,
				Certificates:     []tls.Certificate{pki.clientCert},
				CurvePreferences: []tls.CurveID{tls.SecP384r1MLKEM1024},
			},
		},
	}
	resp, err := pqc1024Client.Get(srv.URL)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NotNil(t, resp.TLS)
	require.Equal(t, uint16(tls.VersionTLS13), resp.TLS.Version)
	require.Equal(t, tls.SecP384r1MLKEM1024, resp.TLS.CurveID)

	// 1b. Positive: TLS 1.3 + X25519MLKEM768 + valid mTLS client cert (modern browser compat)
	pqcClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion:       tls.VersionTLS13,
				RootCAs:          pki.caPool,
				Certificates:     []tls.Certificate{pki.clientCert},
				CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
			},
		},
	}
	resp768, err := pqcClient.Get(srv.URL)
	require.NoError(t, err)
	resp768.Body.Close()
	require.Equal(t, http.StatusOK, resp768.StatusCode)
	require.NotNil(t, resp768.TLS)
	require.Equal(t, uint16(tls.VersionTLS13), resp768.TLS.Version)
	require.Equal(t, tls.X25519MLKEM768, resp768.TLS.CurveID)

	// 2. Negative: classical-only X25519 rejected under VAPP_TLS_PQC_STRICT=true
	classicalClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion:       tls.VersionTLS13,
				RootCAs:          pki.caPool,
				Certificates:     []tls.Certificate{pki.clientCert},
				CurvePreferences: []tls.CurveID{tls.X25519},
			},
		},
	}
	_, err = classicalClient.Get(srv.URL)
	require.Error(t, err)

	// 3. Negative: missing client cert rejected under mTLS
	noCertClient := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion:       tls.VersionTLS13,
				RootCAs:          pki.caPool,
				CurvePreferences: []tls.CurveID{tls.X25519MLKEM768},
			},
		},
	}
	_, err = noCertClient.Get(srv.URL)
	require.Error(t, err)

	// 4. Positive: VAPP_TLS_PQC_STRICT=false permits classical X25519
	t.Setenv("VAPP_TLS_PQC_STRICT", "false")
	relaxedOpts, err := thesvcs.BuildServerTLSConfig()
	require.NoError(t, err)
	require.False(t, relaxedOpts.PQCStrict)
	relaxedCfg := relaxedOpts.Config.Clone()
	relaxedCfg.Certificates = []tls.Certificate{serverPair}

	relaxedSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	relaxedSrv.TLS = relaxedCfg
	relaxedSrv.StartTLS()
	defer relaxedSrv.Close()

	resp2, err := classicalClient.Get(relaxedSrv.URL)
	require.NoError(t, err)
	resp2.Body.Close()
	require.Equal(t, http.StatusOK, resp2.StatusCode)
}

func TestTLS_RunHealthCheck(t *testing.T) {
	// 1. Plain HTTP healthcheck
	clearTLSEnv(t)
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "OK")
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer httpSrv.Close()

	_, httpPort, err := net.SplitHostPort(httpSrv.Listener.Addr().String())
	require.NoError(t, err)
	require.NoError(t, thesvcs.RunHealthCheck(httpPort, true))

	// 2. TLS 1.3 + strict PQC + mTLS healthcheck
	pki := generateTestPKI(t)
	t.Setenv("VAPP_TLS_CERT_FILE", pki.serverCertPath)
	t.Setenv("VAPP_TLS_KEY_FILE", pki.serverKeyPath)
	t.Setenv("VAPP_TLS_CLIENT_CA_FILE", pki.caCertPath)
	t.Setenv("VAPP_TLS_PQC_STRICT", "true")
	t.Setenv("VAPP_TLS_HEALTH_CERT_FILE", pki.clientCertPath)
	t.Setenv("VAPP_TLS_HEALTH_KEY_FILE", pki.clientKeyPath)

	opts, err := thesvcs.BuildServerTLSConfig()
	require.NoError(t, err)
	serverPair, err := tls.LoadX509KeyPair(opts.CertFile, opts.KeyFile)
	require.NoError(t, err)
	tlsCfg := opts.Config.Clone()
	tlsCfg.Certificates = []tls.Certificate{serverPair}

	tlsSrv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "OK")
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	tlsSrv.TLS = tlsCfg
	tlsSrv.StartTLS()
	defer tlsSrv.Close()

	_, tlsPort, err := net.SplitHostPort(tlsSrv.Listener.Addr().String())
	require.NoError(t, err)
	require.NoError(t, thesvcs.RunHealthCheck(tlsPort, true))

	// 3. Negative: missing healthcheck client cert fails mTLS
	t.Setenv("VAPP_TLS_HEALTH_CERT_FILE", "")
	t.Setenv("VAPP_TLS_HEALTH_KEY_FILE", "")
	require.Error(t, thesvcs.RunHealthCheck(tlsPort, false))
}
