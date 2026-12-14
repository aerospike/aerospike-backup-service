package configuration

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
)

// httpConfigurationManager reads the service configuration over HTTP(S). Writing is not supported.
type httpConfigurationManager struct {
	configURL string
	// client is remoteConfigHTTPClient, whose timeout bounds a fetch the caller's context does
	// not. A test installs one with a shorter timeout.
	client *http.Client
}

var _ Manager = (*httpConfigurationManager)(nil)

// newHTTPConfigurationManager returns a new httpConfigurationManager.
func newHTTPConfigurationManager(uri string) Manager {
	return &httpConfigurationManager{
		configURL: uri,
		client:    remoteConfigHTTPClient,
	}
}

// ReadConfiguration returns a reader for the configuration using a URL.
func (h *httpConfigurationManager) Read(ctx context.Context) (*model.Config, error) {
	if h.configURL == "" {
		return nil, errors.New("configuration URL is missing")
	}

	body, err := fetchHTTP(ctx, h.client, h.configURL)
	if err != nil {
		return nil, err
	}
	defer body.Close()

	return readConfig(body)
}

// fetchHTTP GETs url and returns the response body, which the caller closes.
func fetchHTTP(ctx context.Context, client *http.Client, url string) (io.ReadCloser, error) {
	// #nosec G107
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create HTTP request: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute HTTP request: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("unexpected HTTP status code: %d", resp.StatusCode)
	}

	return resp.Body, nil
}

// WriteConfiguration is unsupported for httpConfigurationManager.
func (h *httpConfigurationManager) Write(_ context.Context, _ *model.Config) error {
	return fmt.Errorf("writing configuration is not supported for HTTP: %w", ErrReadOnly)
}
