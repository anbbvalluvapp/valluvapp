package thesvcs

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"valluvapp/core"
)

// ServerTLSOptions captures the resolved TLS 1.3 / PQC / mTLS configuration for the HTTP server.
type ServerTLSOptions struct {
	Enabled     bool
	CertFile    string
	KeyFile     string
	ClientCAFile string
	PQCStrict   bool
	MTLSEnabled bool
	Config      *tls.Config
}

// BuildServerTLSConfig constructs opt-in TLS 1.3 (+ PQC + optional mTLS) settings from environment variables.
// Returns Enabled=false when no TLS env vars are set so plain HTTP remains the default.
// Fails closed if partial TLS settings or invalid CA PEMs are provided.
func BuildServerTLSConfig() (*ServerTLSOptions, error) {
	certFile := core.GetEnv("VAPP_TLS_CERT_FILE", "")
	keyFile := core.GetEnv("VAPP_TLS_KEY_FILE", "")
	clientCAFile := core.GetEnv("VAPP_TLS_CLIENT_CA_FILE", "")

	if certFile == "" && keyFile == "" {
		if clientCAFile != "" {
			return nil, errors.New("VAPP_TLS_CLIENT_CA_FILE requires VAPP_TLS_CERT_FILE and VAPP_TLS_KEY_FILE")
		}
		return &ServerTLSOptions{Enabled: false}, nil
	}
	if certFile == "" || keyFile == "" {
		return nil, errors.New("both VAPP_TLS_CERT_FILE and VAPP_TLS_KEY_FILE must be set to enable TLS")
	}

	pqcStrict := core.GetEnvAsBool("VAPP_TLS_PQC_STRICT", true)
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
	}
	if pqcStrict {
		tlsCfg.CurvePreferences = []tls.CurveID{
			tls.SecP384r1MLKEM1024,
			tls.X25519MLKEM768,
			tls.SecP256r1MLKEM768,
		}
	}

	mtlsEnabled := false
	if clientCAFile != "" {
		caPEM, err := os.ReadFile(clientCAFile)
		if err != nil {
			return nil, fmt.Errorf("failed to read VAPP_TLS_CLIENT_CA_FILE %q: %w", clientCAFile, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("no valid CA certificates found in VAPP_TLS_CLIENT_CA_FILE %q", clientCAFile)
		}
		tlsCfg.ClientCAs = pool
		tlsCfg.ClientAuth = tls.RequireAndVerifyClientCert
		mtlsEnabled = true
	}

	return &ServerTLSOptions{
		Enabled:      true,
		CertFile:     certFile,
		KeyFile:      keyFile,
		ClientCAFile: clientCAFile,
		PQCStrict:    pqcStrict,
		MTLSEnabled:  mtlsEnabled,
		Config:       tlsCfg,
	}, nil
}

// RunHealthCheck probes http(s)://127.0.0.1:<port>/health using the active TLS/mTLS environment settings.
func RunHealthCheck(port string, verbose bool) error {
	cleanPort := strings.TrimSpace(port)
	if cleanPort == "" {
		cleanPort = "9280"
	}

	certFile := core.GetEnv("VAPP_TLS_CERT_FILE", "")
	keyFile := core.GetEnv("VAPP_TLS_KEY_FILE", "")
	useTLS := certFile != "" || keyFile != ""

	scheme := "http"
	client := &http.Client{Timeout: 3 * time.Second}

	if useTLS {
		scheme = "https"
		tlsCfg := &tls.Config{
			MinVersion: tls.VersionTLS13,
			ServerName: "localhost",
			CurvePreferences: []tls.CurveID{
				tls.SecP384r1MLKEM1024,
				tls.X25519MLKEM768,
				tls.SecP256r1MLKEM768,
			},
		}

		caFile := core.GetEnv("VAPP_TLS_CA_FILE", "")
		if caFile == "" {
			caFile = core.GetEnv("VAPP_TLS_CLIENT_CA_FILE", "")
		}
		if caFile != "" {
			caPEM, err := os.ReadFile(caFile)
			if err != nil {
				return fmt.Errorf("failed to read CA file %q: %w", caFile, err)
			}
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(caPEM) {
				return fmt.Errorf("no valid CA certificates found in %q", caFile)
			}
			tlsCfg.RootCAs = pool
		}

		healthCert := core.GetEnv("VAPP_TLS_HEALTH_CERT_FILE", "")
		healthKey := core.GetEnv("VAPP_TLS_HEALTH_KEY_FILE", "")
		if healthCert == "" && healthKey == "" {
			healthCert = core.GetEnv("VAPP_TLS_CLIENT_CERT_FILE", "")
			healthKey = core.GetEnv("VAPP_TLS_CLIENT_KEY_FILE", "")
		}
		if (healthCert != "") != (healthKey != "") {
			return errors.New("both healthcheck client cert and key files must be set")
		}
		if healthCert != "" && healthKey != "" {
			cert, err := tls.LoadX509KeyPair(healthCert, healthKey)
			if err != nil {
				return fmt.Errorf("failed to load healthcheck client keypair: %w", err)
			}
			tlsCfg.Certificates = []tls.Certificate{cert}
		}

		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.TLSClientConfig = tlsCfg
		client.Transport = tr
	}

	target := fmt.Sprintf("%s://127.0.0.1:%s/health", scheme, cleanPort)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("healthcheck request to %s failed: %w", target, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck %s returned HTTP %d", target, resp.StatusCode)
	}
	if verbose {
		if resp.TLS != nil {
			fmt.Printf("status=%d tls=%s curve=%s cipher=%s\n", resp.StatusCode, tls.VersionName(resp.TLS.Version), resp.TLS.CurveID.String(), tls.CipherSuiteName(resp.TLS.CipherSuite))
		} else {
			fmt.Printf("status=%d protocol=http\n", resp.StatusCode)
		}
	}
	return nil
}
