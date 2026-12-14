package handlers

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aerospike/aerospike-backup-service/v3/internal/server/configuration"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

const snapshotConfig = `
aerospike-clusters:
  c1:
    seed-nodes: [{host-name: localhost, port: 3000}]
    use-services-alternate: false
    prefer-racks: [1, 2]
storage:
  s1:
    local-storage: {path: /tmp/snapshot}
backup-policies:
  p1:
    parallel: 1
    socket-timeout: 0
    file-limit: 0
backup-routines:
  r1:
    backup-policy: p1
    source-cluster: c1
    storage: s1
    interval-cron: "@daily"
    namespaces: [test]
    set-list: [s1, s2]
`

// A running backup holds the routine it started with: every configuration change builds a new
// model, so the change never shows through the routine the backup holds.
func TestChangeBackupConfig_LeavesHeldRoutineUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aerospike-backup-service.yml")
	require.NoError(t, os.WriteFile(path, []byte(snapshotConfig), 0o600))

	changes := []struct {
		handler func(*Service, http.ResponseWriter, *http.Request)
		name    string
		body    string
	}{
		{(*Service).UpdatePolicy, "p1", `{"parallel": 8, "socket-timeout": 1000}`},
		{(*Service).UpdateAerospikeCluster, "c1",
			`{"seed-nodes": [{"host-name": "other", "port": 3001}], "prefer-racks": [3]}`},
		{(*Service).UpdateStorage, "s1", `{"local-storage": {"path": "/tmp/other"}}`},
		{(*Service).UpdateRoutine, "r1", `{"backup-policy": "p1", "source-cluster": "c1", "storage": "s1",
			"interval-cron": "@hourly", "namespaces": ["other"], "set-list": ["s3"]}`},
		{(*Service).DisableRoutine, "r1", ""},
	}

	ctrl := gomock.NewController(t)
	prober := newMockTLSProber(ctrl)
	prober.EXPECT().Probe(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	applier := service.NewMockConfigApplier(ctrl)
	applier.EXPECT().ApplyNewConfig(gomock.Any()).Times(len(changes))
	registry := service.NewMockBackupStateRegistry(ctrl)
	registry.EXPECT().Cancel("r1")

	config, manager, err := configuration.Load(t.Context(), path, false, nil, prober)
	require.NoError(t, err)
	svc := NewService(config, applier, nil, nil, nil, nil, registry, manager, prober)

	for _, change := range changes {
		held, err := config.Routine("r1")
		require.NoError(t, err)
		want := loadRoutine(t, path, "r1")

		req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/", strings.NewReader(change.body))
		req.SetPathValue("name", change.name)
		w := httptest.NewRecorder()
		change.handler(svc, w, req)
		require.Less(t, w.Code, http.StatusBadRequest, w.Body.String())

		assert.Equal(t, want, held)
		now, err := config.Routine("r1")
		require.NoError(t, err)
		assert.NotEqual(t, held, now, "the change did not reach the live routine")
	}
}

// loadRoutine reads the named routine from the configuration file, which holds the live
// configuration, into a model of its own.
func loadRoutine(t *testing.T, path, name string) *model.BackupRoutine {
	t.Helper()

	config, _, err := configuration.Load(t.Context(), path, false, nil, newMockTLSProber(gomock.NewController(t)))
	require.NoError(t, err)
	routine, err := config.Routine(name)
	require.NoError(t, err)

	return routine
}
