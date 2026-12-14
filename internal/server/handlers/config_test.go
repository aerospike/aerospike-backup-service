package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aerospike/aerospike-backup-service/v3/internal/server/configuration"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/redact"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestService_ReadConfig(t *testing.T) {
	svc := &Service{config: model.NewConfig()}
	_ = svc.config.AddCluster("cluster1", &model.AerospikeCluster{})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/config", nil)
	w := httptest.NewRecorder()

	svc.ReadConfig(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var response dto.Config
	require.NoError(t, json.NewDecoder(w.Body).Decode(&response))
	assert.Contains(t, response.AerospikeClusters, "cluster1")
}

func newConfigTestService(t *testing.T) (*Service, *gomock.Controller) {
	t.Helper()
	ctrl := gomock.NewController(t)

	return &Service{
		config:    model.NewConfig(),
		tlsProber: newMockTLSProber(ctrl),
	}, ctrl
}

func TestService_UpdateConfig(t *testing.T) {
	tests := []struct {
		name           string
		requestBody    string
		writeErr       error
		expectedStatus int
		expectedError  string
	}{
		{
			name:           "invalid request",
			requestBody:    "{noField : 1}",
			expectedStatus: http.StatusBadRequest,
			expectedError:  "invalid request",
		},
		{
			name:           "static field changed",
			requestBody:    `{"service":{"http":{"port":9999}}}`,
			expectedStatus: http.StatusBadRequest,
			expectedError:  "static configuration has changed",
		},
		{
			name:           "write failure",
			requestBody:    `{}`,
			writeErr:       errors.New("write boom"),
			expectedStatus: http.StatusServiceUnavailable,
			expectedError:  "write boom",
		},
		{
			name:           "read-only configuration source",
			requestBody:    `{}`,
			writeErr:       fmt.Errorf("not supported for HTTP: %w", configuration.ErrReadOnly),
			expectedStatus: http.StatusMethodNotAllowed,
			expectedError:  "not supported for HTTP",
		},
		{
			name:           "success",
			requestBody:    `{}`,
			expectedStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, ctrl := newConfigTestService(t)

			mockConfigurationManager := configuration.NewMockManager(ctrl)
			if tt.expectedStatus != http.StatusBadRequest {
				mockConfigurationManager.EXPECT().Write(gomock.Any(), gomock.Any()).Return(tt.writeErr)
			}
			svc.configurationManager = mockConfigurationManager

			mockConfigApplier := service.NewMockConfigApplier(ctrl)
			if tt.expectedStatus == http.StatusOK {
				mockConfigApplier.EXPECT().ApplyNewConfig(gomock.Any())
			}
			svc.configApplier = mockConfigApplier

			req := httptest.NewRequestWithContext(
				t.Context(), http.MethodPut, "/v1/config", strings.NewReader(tt.requestBody),
			)
			w := httptest.NewRecorder()

			svc.UpdateConfig(w, req)

			assert.Equal(t, tt.expectedStatus, w.Code)
			if tt.expectedError != "" {
				assert.Contains(t, w.Body.String(), tt.expectedError)
			}
		})
	}
}

func TestService_ApplyConfig(t *testing.T) {
	tests := []struct {
		name           string
		readConfig     *model.Config
		readErr        error
		expectedStatus int
		expectedError  string
	}{
		{
			name:           "read failure",
			readErr:        errors.New("read boom"),
			expectedStatus: http.StatusInternalServerError,
			expectedError:  "read boom",
		},
		{
			name: "static field changed",
			readConfig: func() *model.Config {
				c := model.NewConfig()
				c.ServiceConfig.ServerHTTP = &model.ServerConfigHTTP{Port: new(model.Port(9999))}
				return c
			}(),
			expectedStatus: http.StatusBadRequest,
			expectedError:  "static configuration has changed",
		},
		{
			name:           "success",
			readConfig:     model.NewConfig(),
			expectedStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, ctrl := newConfigTestService(t)

			mockConfigurationManager := configuration.NewMockManager(ctrl)
			mockConfigurationManager.EXPECT().Read(gomock.Any()).Return(tt.readConfig, tt.readErr)
			svc.configurationManager = mockConfigurationManager

			mockConfigApplier := service.NewMockConfigApplier(ctrl)
			if tt.expectedStatus == http.StatusOK {
				mockConfigApplier.EXPECT().ApplyNewConfig(gomock.Any())
			}
			svc.configApplier = mockConfigApplier

			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/config/apply", nil)
			w := httptest.NewRecorder()

			svc.ApplyConfig(w, req)

			assert.Equal(t, tt.expectedStatus, w.Code)
			if tt.expectedError != "" {
				assert.Contains(t, w.Body.String(), tt.expectedError)
			}
		})
	}
}

const putConfigWithCluster = `{"aerospike-clusters":{"c1":{"seed-nodes":[{"host-name":"localhost","port":3000}]}}}`

func TestService_UpdateConfig_ReplacesConfig(t *testing.T) {
	svc, ctrl := newConfigTestService(t)

	mockConfigurationManager := configuration.NewMockManager(ctrl)
	mockConfigurationManager.EXPECT().Write(gomock.Any(), gomock.Any()).Return(nil)
	svc.configurationManager = mockConfigurationManager

	mockConfigApplier := service.NewMockConfigApplier(ctrl)
	mockConfigApplier.EXPECT().ApplyNewConfig(gomock.Any())
	svc.configApplier = mockConfigApplier

	req := httptest.NewRequestWithContext(
		t.Context(), http.MethodPut, "/v1/config", strings.NewReader(putConfigWithCluster))
	w := httptest.NewRecorder()
	svc.UpdateConfig(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, svc.config.BackupConfigCopy().AerospikeClusters, "c1")
}

// A routine that the new configuration drops is invalidated, which is what unschedules it.
func TestReplacingConfig_InvalidatesDroppedRoutine(t *testing.T) {
	tests := []struct {
		name    string
		handler func(*Service) http.HandlerFunc
		request func(context.Context) *http.Request
		expect  func(*configuration.MockManager)
	}{
		{
			name:    "update",
			handler: func(s *Service) http.HandlerFunc { return s.UpdateConfig },
			request: func(ctx context.Context) *http.Request {
				return httptest.NewRequestWithContext(
					ctx, http.MethodPut, "/v1/config", strings.NewReader(putConfigWithCluster))
			},
			expect: func(m *configuration.MockManager) {
				m.EXPECT().Write(gomock.Any(), gomock.Any()).Return(nil)
			},
		},
		{
			name:    "apply",
			handler: func(s *Service) http.HandlerFunc { return s.ApplyConfig },
			request: func(ctx context.Context) *http.Request {
				return httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/config/apply", nil)
			},
			expect: func(m *configuration.MockManager) {
				m.EXPECT().Read(gomock.Any()).Return(model.NewConfig(), nil)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc, ctrl := newConfigTestService(t)
			entities := addValidBackupConfig(svc)
			svc.config.PopInvalidatedRoutineNames() // drain the AddRoutine invalidation

			manager := configuration.NewMockManager(ctrl)
			tt.expect(manager)
			svc.configurationManager = manager

			applier := service.NewMockConfigApplier(ctrl)
			applier.EXPECT().ApplyNewConfig(gomock.Any())
			svc.configApplier = applier

			w := httptest.NewRecorder()
			tt.handler(svc)(w, tt.request(t.Context()))

			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Empty(t, svc.config.Routines())
			assert.Equal(t, []string{entities.routineName}, svc.config.PopInvalidatedRoutineNames())
		})
	}
}

func TestService_UpdateConfig_PreservesSecretOnRoundTrip(t *testing.T) {
	const realPassword = "real-secret-password"

	svc, ctrl := newConfigTestService(t)
	clusterModel := &model.AerospikeCluster{
		SeedNodes: []model.SeedNode{{HostName: "localhost", Port: 3000}},
		Credentials: &model.Credentials{
			User:     "testUser",
			Password: realPassword,
			AuthMode: model.AuthModeInternal,
		},
	}
	require.NoError(t, svc.config.AddCluster("test-cluster", clusterModel))

	mockConfigurationManager := configuration.NewMockManager(ctrl)
	mockConfigurationManager.EXPECT().Write(gomock.Any(), gomock.Any()).Return(nil)
	svc.configurationManager = mockConfigurationManager

	mockConfigApplier := service.NewMockConfigApplier(ctrl)
	mockConfigApplier.EXPECT().ApplyNewConfig(gomock.Any())
	svc.configApplier = mockConfigApplier

	getReq := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/config", nil)
	getW := httptest.NewRecorder()
	svc.ReadConfig(getW, getReq)
	require.Equal(t, http.StatusOK, getW.Code)

	var configDTO dto.Config
	require.NoError(t, json.NewDecoder(getW.Body).Decode(&configDTO))
	require.NotNil(t, configDTO.AerospikeClusters["test-cluster"].Credentials)
	assert.Equal(t, "[secret]", string(configDTO.AerospikeClusters["test-cluster"].Credentials.Password))

	configDTO.AerospikeClusters["test-cluster"].ClusterLabel = "updated-label"
	putBody, err := json.Marshal(configDTO)
	require.NoError(t, err)

	putReq := httptest.NewRequestWithContext(
		t.Context(), http.MethodPut, "/v1/config", strings.NewReader(string(putBody)),
	)
	putW := httptest.NewRecorder()
	svc.UpdateConfig(putW, putReq)
	require.Equal(t, http.StatusOK, putW.Code)

	updated, ok := svc.config.BackupConfigCopy().AerospikeClusters["test-cluster"]
	require.True(t, ok)
	require.NotNil(t, updated.Credentials)
	assert.Equal(t, redact.Secret(realPassword), updated.Credentials.Password)
	assert.Equal(t, "updated-label", updated.ClusterLabel)
}

func TestService_UpdateConfig_WriteFailureKeepsConfig(t *testing.T) {
	svc, ctrl := newConfigTestService(t)

	mockConfigurationManager := configuration.NewMockManager(ctrl)
	mockConfigurationManager.EXPECT().Write(gomock.Any(), gomock.Any()).Return(errors.New("disk full"))
	svc.configurationManager = mockConfigurationManager

	mockConfigApplier := service.NewMockConfigApplier(ctrl)
	mockConfigApplier.EXPECT().ApplyNewConfig(gomock.Any()).Times(0)
	svc.configApplier = mockConfigApplier

	req := httptest.NewRequestWithContext(
		t.Context(), http.MethodPut, "/v1/config", strings.NewReader(putConfigWithCluster))
	w := httptest.NewRecorder()
	svc.UpdateConfig(w, req)

	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), "disk full")
	assert.NotContains(t, svc.config.BackupConfigCopy().AerospikeClusters, "c1")
}

// commitWriteContext matches the context the persist step runs on: alive although the request
// that started the change was canceled, and carrying a bound of its own.
func commitWriteContext() gomock.Matcher {
	return gomock.Cond(func(ctx context.Context) bool {
		_, hasDeadline := ctx.Deadline()
		return ctx.Err() == nil && hasDeadline
	})
}

func TestService_UpdateConfig_CommitOutlivesRequest(t *testing.T) {
	svc, ctrl := newConfigTestService(t)

	mockConfigurationManager := configuration.NewMockManager(ctrl)
	mockConfigurationManager.EXPECT().Write(commitWriteContext(), gomock.Any()).Return(nil)
	svc.configurationManager = mockConfigurationManager

	mockConfigApplier := service.NewMockConfigApplier(ctrl)
	mockConfigApplier.EXPECT().ApplyNewConfig(gomock.Any())
	svc.configApplier = mockConfigApplier

	// The client disconnected before the handler reached the commit.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPut, "/v1/config", strings.NewReader(`{}`))
	w := httptest.NewRecorder()

	svc.UpdateConfig(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestService_changeBackupConfig_CommitOutlivesRequest(t *testing.T) {
	svc, ctrl := newConfigTestService(t)

	mockConfigurationManager := configuration.NewMockManager(ctrl)
	mockConfigurationManager.EXPECT().Write(commitWriteContext(), gomock.Any()).Return(nil)
	svc.configurationManager = mockConfigurationManager

	mockConfigApplier := service.NewMockConfigApplier(ctrl)
	mockConfigApplier.EXPECT().ApplyNewConfig(gomock.Any())
	svc.configApplier = mockConfigApplier

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := svc.changeBackupConfig(ctx, func(*dto.Config) ([]string, error) { return nil, nil })
	require.NoError(t, err)
}
