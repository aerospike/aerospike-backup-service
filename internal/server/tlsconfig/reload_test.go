package tlsconfig

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/stretchr/testify/require"
)

func TestGetCertificateReloadsOnFileChange(t *testing.T) {
	files := createTestCertificateFiles(t)
	tlsCfg := startReloadingConfig(t, files)
	original := leafSerial(t, servedCertificate(t, tlsCfg))

	replacement := createTestCertificateFiles(t)
	overwriteKeyPair(t, files, replacement)

	require.Eventually(t, func() bool {
		return leafSerial(t, servedCertificate(t, tlsCfg)).Cmp(original) != 0
	}, time.Second, 10*time.Millisecond)
}

func TestGetCertificateReloadsOnKeyFileChange(t *testing.T) {
	files := createTestCertificateFiles(t)
	tlsCfg := startReloadingConfig(t, files)
	original := leafSerial(t, servedCertificate(t, tlsCfg))
	certInfo, err := os.Stat(files.certFile)
	require.NoError(t, err)

	replacement := createTestCertificateFiles(t)
	overwriteKeyPair(t, files, replacement)
	require.NoError(t, os.Chtimes(files.certFile, certInfo.ModTime(), certInfo.ModTime()))
	bumpFileMtime(t, files.keyFile)

	require.Eventually(t, func() bool {
		return leafSerial(t, servedCertificate(t, tlsCfg)).Cmp(original) != 0
	}, time.Second, 10*time.Millisecond)
}

func TestGetCertificateKeepsLastGoodOnInvalidKeyFile(t *testing.T) {
	files := createTestCertificateFiles(t)
	tlsCfg := startReloadingConfig(t, files)
	original := leafSerial(t, servedCertificate(t, tlsCfg))

	require.NoError(t, os.WriteFile(files.keyFile, []byte("not a private key"), 0o600))
	bumpFileMtime(t, files.keyFile)

	require.Never(t, func() bool {
		return leafSerial(t, servedCertificate(t, tlsCfg)).Cmp(original) != 0
	}, 150*time.Millisecond, 10*time.Millisecond)
}

func TestGetCertificateKeepsLastGoodOnInvalidPair(t *testing.T) {
	files := createTestCertificateFiles(t)
	tlsCfg := startReloadingConfig(t, files)
	original := leafSerial(t, servedCertificate(t, tlsCfg))

	require.NoError(t, os.WriteFile(files.certFile, []byte("not a certificate"), 0o600))
	bumpFileMtime(t, files.certFile)

	require.Never(t, func() bool {
		return leafSerial(t, servedCertificate(t, tlsCfg)).Cmp(original) != 0
	}, 150*time.Millisecond, 10*time.Millisecond)

	require.NotPanics(t, func() {
		_ = servedCertificate(t, tlsCfg)
	})
}

func TestHTTPSHandshakeServesRotatedCertificate(t *testing.T) {
	files := createTestCertificateFiles(t)
	tlsCfg := startReloadingConfig(t, files)

	addr := startHTTPSServer(t, tlsCfg)
	var original *big.Int
	require.Eventually(t, func() bool {
		serial, err := handshakeSerial(addr)
		if err != nil {
			return false
		}
		original = serial
		return true
	}, time.Second, 10*time.Millisecond)

	replacement := createTestCertificateFiles(t)
	overwriteKeyPair(t, files, replacement)

	var rotated *big.Int
	require.Eventually(t, func() bool {
		serial, err := handshakeSerial(addr)
		if err != nil || serial.Cmp(original) == 0 {
			return false
		}
		rotated = serial
		return true
	}, time.Second, 20*time.Millisecond)

	require.NoError(t, os.WriteFile(files.certFile, []byte("broken"), 0o600))
	bumpFileMtime(t, files.certFile)

	// Fail closed: the broken rewrite must not become the served pair, and
	// handshakes must still succeed with the last good cert (not drop the listener).
	require.Never(t, func() bool {
		serial, err := handshakeSerial(addr)
		return err == nil && serial.Cmp(rotated) != 0
	}, 150*time.Millisecond, 10*time.Millisecond)

	afterBroken, err := handshakeSerial(addr)
	require.NoError(t, err)
	require.Equal(t, 0, afterBroken.Cmp(rotated), "should keep serving the last good cert after a broken rewrite")
}

type inFlightResult struct {
	body       string
	statusCode int
	err        error
}

func startDualInFlightServers(
	t *testing.T,
	tlsCfg *tls.Config,
	inFlightStartedHTTP, inFlightStartedHTTPS, releaseInFlight chan struct{},
) (string, string) {
	t.Helper()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/in-flight" {
			if r.TLS != nil {
				close(inFlightStartedHTTPS)
			} else {
				close(inFlightStartedHTTP)
			}
			<-releaseInFlight
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	httpLn, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: time.Second,
	}
	httpErrCh := make(chan error, 1)
	go func() { httpErrCh <- httpSrv.Serve(httpLn) }()
	t.Cleanup(func() {
		_ = httpSrv.Close()
		<-httpErrCh
	})

	httpsLn, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	httpsSrv := &http.Server{
		Handler:           handler,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: time.Second,
	}
	httpsErrCh := make(chan error, 1)
	go func() { httpsErrCh <- httpsSrv.ServeTLS(httpsLn, "", "") }()
	t.Cleanup(func() {
		_ = httpsSrv.Close()
		<-httpsErrCh
	})

	return httpLn.Addr().String(), httpsLn.Addr().String()
}

func fetchInFlightAsync(ctx context.Context, client *http.Client, url string) <-chan inFlightResult {
	resCh := make(chan inFlightResult, 1)
	go func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			resCh <- inFlightResult{err: err}
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			resCh <- inFlightResult{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		resCh <- inFlightResult{body: string(body), statusCode: resp.StatusCode, err: err}
	}()
	return resCh
}

func TestCertificateReloadDoesNotDropInFlightRequests(t *testing.T) {
	files := createTestCertificateFiles(t)
	tlsCfg := startReloadingConfig(t, files)

	inFlightStartedHTTP := make(chan struct{})
	inFlightStartedHTTPS := make(chan struct{})
	releaseInFlight := make(chan struct{})

	httpAddr, httpsAddr := startDualInFlightServers(
		t, tlsCfg, inFlightStartedHTTP, inFlightStartedHTTPS, releaseInFlight,
	)

	httpsClient := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true, //nolint:gosec // test checks in-flight request completion
				MinVersion:         tls.VersionTLS12,
			},
		},
	}
	httpClient := &http.Client{Timeout: 5 * time.Second}

	var originalSerial *big.Int
	require.Eventually(t, func() bool {
		serial, err := handshakeSerial(httpsAddr)
		if err != nil {
			return false
		}
		originalSerial = serial
		return true
	}, time.Second, 10*time.Millisecond)

	httpResCh := fetchInFlightAsync(t.Context(), httpClient, "http://"+httpAddr+"/in-flight")
	httpsResCh := fetchInFlightAsync(t.Context(), httpsClient, "https://"+httpsAddr+"/in-flight")

	select {
	case <-inFlightStartedHTTP:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight HTTP request to start")
	}

	select {
	case <-inFlightStartedHTTPS:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight HTTPS request to start")
	}

	replacement := createTestCertificateFiles(t)
	overwriteKeyPair(t, files, replacement)

	close(releaseInFlight)

	select {
	case res := <-httpResCh:
		require.NoError(t, res.err)
		require.Equal(t, http.StatusOK, res.statusCode)
		require.Equal(t, "ok", res.body)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight HTTP request to finish")
	}

	select {
	case res := <-httpsResCh:
		require.NoError(t, res.err)
		require.Equal(t, http.StatusOK, res.statusCode)
		require.Equal(t, "ok", res.body)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight HTTPS request to finish")
	}

	var rotatedSerial *big.Int
	require.Eventually(t, func() bool {
		serial, err := handshakeSerial(httpsAddr)
		if err != nil || serial.Cmp(originalSerial) == 0 {
			return false
		}
		rotatedSerial = serial
		return true
	}, time.Second, 20*time.Millisecond)
	require.NotNil(t, rotatedSerial)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+httpAddr+"/health", nil)
	require.NoError(t, err)
	resp, err := httpClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestClientAuthFailsBeforeLoad(t *testing.T) {
	provider := newCertificateProvider(&model.ServerConfigHTTPS{}, newTestResolver(t), WatchInterval)

	_, _, err := provider.ClientAuth()
	require.ErrorContains(t, err, "HTTPS client CA pool is not loaded")
}

func TestNoReloadIsANoOp(t *testing.T) {
	reloader := NoReload()
	require.NoError(t, reloader.Load(t.Context()))
	require.NotPanics(t, func() { reloader.Start(t.Context()) })
}

func TestClientCAReloadAcceptsNewClientAndRejectsOld(t *testing.T) {
	files := createTestCertificateFiles(t)
	tlsCfg := startReloadingMTLSConfig(t, files)

	addr := startHTTPSServer(t, tlsCfg)
	require.NoError(t, mtlsGet(addr, files.clientCertFile, files.clientKeyFile, files.caFile))

	replacement := createTestCertificateFiles(t)
	overlapBundle := append(readFile(t, files.caFile), readFile(t, replacement.caFile)...)
	require.NoError(t, os.WriteFile(files.caFile, overlapBundle, 0o600))
	bumpFileMtime(t, files.caFile)

	require.Eventually(t, func() bool {
		return mtlsGet(addr, replacement.clientCertFile, replacement.clientKeyFile, replacement.caFile) == nil
	}, time.Second, 20*time.Millisecond)
	require.NoError(t, mtlsGet(addr, files.clientCertFile, files.clientKeyFile, files.caFile))

	require.NoError(t, os.WriteFile(files.caFile, readFile(t, replacement.caFile), 0o600))
	bumpFileMtime(t, files.caFile)
	require.Eventually(t, func() bool {
		return mtlsGet(addr, files.clientCertFile, files.clientKeyFile, files.caFile) != nil
	}, time.Second, 20*time.Millisecond)
	require.NoError(t, mtlsGet(addr, replacement.clientCertFile, replacement.clientKeyFile, replacement.caFile))
}

func TestClientCAReloadKeepsCRL(t *testing.T) {
	logs := &lockedLogBuffer{}
	originalLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(originalLogger) })

	pki := createTestPKI(t, 2)
	crlFile := filepath.Join(t.TempDir(), "client.crl")
	pki.writeCRL(
		t, crlFile, []*big.Int{pki.clients[0].cert.SerialNumber},
		time.Now().Add(-time.Minute), time.Now().Add(time.Hour), 1, true,
	)
	tlsCfg := startReloadingConfigWithModel(t, &model.ServerConfigHTTPS{
		CertFile:     pki.certFile,
		KeyFile:      pki.keyFile,
		ClientCAFile: pki.caFile,
		CRLFile:      crlFile,
		ClientAuth:   model.TLSClientAuthRequireAndVerify,
	})
	addr := startHTTPSServer(t, tlsCfg)
	require.Error(t, mtlsGet(addr, pki.clients[0].certFile, pki.clients[0].keyFile, pki.caFile))

	bundle := append(readFile(t, pki.caFile), readFile(t, createTestCertificateFiles(t).caFile)...)
	require.NoError(t, os.WriteFile(pki.caFile, bundle, 0o600))
	bumpFileMtime(t, pki.caFile)
	require.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "rotated HTTPS client CA pool")
	}, time.Second, 10*time.Millisecond)

	require.Error(t, mtlsGet(addr, pki.clients[0].certFile, pki.clients[0].keyFile, pki.caFile))
	require.NoError(t, mtlsGet(addr, pki.clients[1].certFile, pki.clients[1].keyFile, pki.caFile))
}

func TestClientCAKeepsLastGoodOnInvalidFileAndRecovers(t *testing.T) {
	logs := &lockedLogBuffer{}
	originalLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(originalLogger) })

	files := createTestCertificateFiles(t)
	tlsCfg := startReloadingMTLSConfig(t, files)

	addr := startHTTPSServer(t, tlsCfg)
	require.NoError(t, mtlsGet(addr, files.clientCertFile, files.clientKeyFile, files.caFile))

	replacement := createTestCertificateFiles(t)
	partiallyInvalidBundle := append(
		readFile(t, replacement.caFile),
		[]byte("\n-----BEGIN CERTIFICATE-----\ntruncated\n")...,
	)
	require.NoError(t, os.WriteFile(files.caFile, partiallyInvalidBundle, 0o600))
	bumpFileMtime(t, files.caFile)

	require.Eventually(t, func() bool {
		return strings.Contains(logs.String(), "level=ERROR") &&
			strings.Contains(logs.String(), "file change callback failed")
	}, time.Second, 10*time.Millisecond)

	require.NoError(t, mtlsGet(addr, files.clientCertFile, files.clientKeyFile, files.caFile))
	require.Error(t, mtlsGet(addr, replacement.clientCertFile, replacement.clientKeyFile, replacement.caFile))

	require.NoError(t, os.WriteFile(files.caFile, readFile(t, replacement.caFile), 0o600))
	bumpFileMtime(t, files.caFile)

	require.Eventually(t, func() bool {
		return mtlsGet(addr, replacement.clientCertFile, replacement.clientKeyFile, replacement.caFile) == nil
	}, time.Second, 20*time.Millisecond)
	require.Error(t, mtlsGet(addr, files.clientCertFile, files.clientKeyFile, files.caFile))
}

func TestCRLRejectsRevokedClientAndAcceptsOther(t *testing.T) {
	pki := createTestPKI(t, 2)
	crlFile := filepath.Join(t.TempDir(), "client.crl")
	pki.writeCRL(
		t, crlFile, []*big.Int{pki.clients[0].cert.SerialNumber},
		time.Now().Add(-time.Minute), time.Now().Add(time.Hour), 1, true,
	)
	tlsCfg := startReloadingConfigWithModel(t, &model.ServerConfigHTTPS{
		CertFile:     pki.certFile,
		KeyFile:      pki.keyFile,
		ClientCAFile: pki.caFile,
		CRLFile:      crlFile,
		ClientAuth:   model.TLSClientAuthRequireAndVerify,
	})
	addr := startHTTPSServer(t, tlsCfg)

	require.Error(t, mtlsGet(addr, pki.clients[0].certFile, pki.clients[0].keyFile, pki.caFile))
	require.NoError(t, mtlsGet(addr, pki.clients[1].certFile, pki.clients[1].keyFile, pki.caFile))
}

func TestExpiredCRLRejectsAllClients(t *testing.T) {
	logs := &lockedLogBuffer{}
	originalLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, nil)))
	t.Cleanup(func() { slog.SetDefault(originalLogger) })

	pki := createTestPKI(t, 1)
	crlFile := filepath.Join(t.TempDir(), "expired.crl")
	pki.writeCRL(t, crlFile, nil, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Minute), 1, true)
	tlsCfg := startReloadingConfigWithModel(t, &model.ServerConfigHTTPS{
		CertFile:     pki.certFile,
		KeyFile:      pki.keyFile,
		ClientCAFile: pki.caFile,
		CRLFile:      crlFile,
		ClientAuth:   model.TLSClientAuthRequireAndVerify,
	})
	addr := startHTTPSServer(t, tlsCfg)

	require.Error(t, mtlsGet(addr, pki.clients[0].certFile, pki.clients[0].keyFile, pki.caFile))
	require.Contains(t, logs.String(), "HTTPS client CRL is expired")
}

func TestCRLReloadRevokesPreviouslyAcceptedClient(t *testing.T) {
	pki := createTestPKI(t, 1)
	crlFile := filepath.Join(t.TempDir(), "client.crl")
	pki.writeCRL(t, crlFile, nil, time.Now().Add(-time.Minute), time.Now().Add(time.Hour), 1, true)
	tlsCfg := startReloadingConfigWithModel(t, &model.ServerConfigHTTPS{
		CertFile:     pki.certFile,
		KeyFile:      pki.keyFile,
		ClientCAFile: pki.caFile,
		CRLFile:      crlFile,
		ClientAuth:   model.TLSClientAuthRequireAndVerify,
	})
	addr := startHTTPSServer(t, tlsCfg)
	require.NoError(t, mtlsGet(addr, pki.clients[0].certFile, pki.clients[0].keyFile, pki.caFile))

	pki.writeCRL(
		t, crlFile, []*big.Int{pki.clients[0].cert.SerialNumber},
		time.Now().Add(-time.Minute), time.Now().Add(time.Hour), 2, true,
	)
	bumpFileMtime(t, crlFile)

	require.Eventually(t, func() bool {
		return mtlsGet(addr, pki.clients[0].certFile, pki.clients[0].keyFile, pki.caFile) != nil
	}, time.Second, 20*time.Millisecond)
}

func TestCRLKeepsLastGoodOnInvalidFile(t *testing.T) {
	pki := createTestPKI(t, 1)
	crlFile := filepath.Join(t.TempDir(), "client.crl")
	pki.writeCRL(t, crlFile, nil, time.Now().Add(-time.Minute), time.Now().Add(time.Hour), 1, true)
	tlsCfg := startReloadingConfigWithModel(t, &model.ServerConfigHTTPS{
		CertFile:     pki.certFile,
		KeyFile:      pki.keyFile,
		ClientCAFile: pki.caFile,
		CRLFile:      crlFile,
		ClientAuth:   model.TLSClientAuthRequireAndVerify,
	})
	addr := startHTTPSServer(t, tlsCfg)
	require.NoError(t, mtlsGet(addr, pki.clients[0].certFile, pki.clients[0].keyFile, pki.caFile))

	require.NoError(t, os.WriteFile(crlFile, []byte("not a crl"), 0o600))
	bumpFileMtime(t, crlFile)

	require.Never(t, func() bool {
		return mtlsGet(addr, pki.clients[0].certFile, pki.clients[0].keyFile, pki.caFile) != nil
	}, 150*time.Millisecond, 10*time.Millisecond)

	pki.writeCRL(
		t, crlFile, []*big.Int{pki.clients[0].cert.SerialNumber},
		time.Now().Add(-time.Minute), time.Now().Add(time.Hour), 2, true,
	)
	bumpFileMtime(t, crlFile)
	require.Eventually(t, func() bool {
		return mtlsGet(addr, pki.clients[0].certFile, pki.clients[0].keyFile, pki.caFile) != nil
	}, time.Second, 20*time.Millisecond)
}

func TestCRLDisablesSessionTickets(t *testing.T) {
	pki := createTestPKI(t, 1)
	crlFile := filepath.Join(t.TempDir(), "client.crl")
	pki.writeCRL(t, crlFile, nil, time.Now().Add(-time.Minute), time.Now().Add(time.Hour), 1, true)
	tlsCfg := startReloadingConfigWithModel(t, &model.ServerConfigHTTPS{
		CertFile:     pki.certFile,
		KeyFile:      pki.keyFile,
		ClientCAFile: pki.caFile,
		CRLFile:      crlFile,
		ClientAuth:   model.TLSClientAuthRequireAndVerify,
	})

	require.True(t, tlsCfg.SessionTicketsDisabled)
	clientCfg, err := tlsCfg.GetConfigForClient(&tls.ClientHelloInfo{})
	require.NoError(t, err)
	require.True(t, clientCfg.SessionTicketsDisabled)
	require.NotNil(t, clientCfg.VerifyConnection)
}

func startReloadingConfig(t *testing.T, files testCertificateFiles) *tls.Config {
	t.Helper()

	config := &model.ServerConfigHTTPS{CertFile: files.certFile, KeyFile: files.keyFile}
	return startReloadingConfigWithModel(t, config)
}

func startReloadingMTLSConfig(t *testing.T, files testCertificateFiles) *tls.Config {
	t.Helper()

	config := &model.ServerConfigHTTPS{
		CertFile:     files.certFile,
		KeyFile:      files.keyFile,
		ClientCAFile: files.caFile,
		ClientAuth:   model.TLSClientAuthRequireAndVerify,
	}
	return startReloadingConfigWithModel(t, config)
}

func startReloadingConfigWithModel(t *testing.T, config *model.ServerConfigHTTPS) *tls.Config {
	t.Helper()

	reloader := newCertificateProvider(config, newTestResolver(t), 20*time.Millisecond)
	require.NoError(t, reloader.Load(t.Context()))

	tlsCfg, err := NewTLSConfig(config, reloader)
	require.NoError(t, err)
	reloader.Start(t.Context())

	return tlsCfg
}

func startHTTPSServer(t *testing.T, tlsCfg *tls.Config) string {
	t.Helper()

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }),
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ServeTLS(ln, "", "")
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-errCh
	})

	return ln.Addr().String()
}

func mtlsGet(addr, clientCertFile, clientKeyFile, _ string) error {
	clientCert, err := tls.LoadX509KeyPair(clientCertFile, clientKeyFile)
	if err != nil {
		return err
	}
	client := &http.Client{
		Timeout: time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				InsecureSkipVerify: true, //nolint:gosec // test verifies client certificate acceptance only
				Certificates:       []tls.Certificate{clientCert},
				MinVersion:         tls.VersionTLS12,
			},
		},
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://"+addr, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return nil
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

func overwriteKeyPair(t *testing.T, dest, src testCertificateFiles) {
	t.Helper()

	certPEM, err := os.ReadFile(src.certFile)
	require.NoError(t, err)
	keyPEM, err := os.ReadFile(src.keyFile)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dest.certFile, certPEM, 0o600)) //nolint:gosec // test tempdir
	require.NoError(t, os.WriteFile(dest.keyFile, keyPEM, 0o600))   //nolint:gosec // test tempdir
	bumpFileMtime(t, dest.certFile)
	bumpFileMtime(t, dest.keyFile)
}

func bumpFileMtime(t *testing.T, path string) {
	t.Helper()

	info, err := os.Stat(path)
	require.NoError(t, err)
	require.NoError(t, os.Chtimes(path, info.ModTime().Add(time.Second), info.ModTime().Add(time.Second)))
}

func leafSerial(t *testing.T, cert *tls.Certificate) *big.Int {
	t.Helper()

	parsed, err := x509.ParseCertificate(cert.Certificate[0])
	require.NoError(t, err)

	return parsed.SerialNumber
}

func handshakeSerial(addr string) (*big.Int, error) {
	dialer := &tls.Dialer{
		Config: &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // test handshake inspects the presented serial
			MinVersion:         tls.VersionTLS12,
		},
	}
	conn, err := dialer.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		return nil, errors.New("not a TLS connection")
	}

	certs := tlsConn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return nil, errors.New("no peer certificates")
	}

	return certs[0].SerialNumber, nil
}

type lockedLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *lockedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}
