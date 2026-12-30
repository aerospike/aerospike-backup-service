package aerospike

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	as "github.com/aerospike/aerospike-client-go/v8"
	"github.com/aerospike/aerospike-management-lib/asconfig"
	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestClusterConfigSource_NodeConfigs(t *testing.T) {
	clusterCfg := &model.AerospikeCluster{}
	clientErr := errors.New("connection failed")
	configs := []asconfig.DotConf{"namespace ns1 {}", "namespace ns2 {}"}
	logger := slog.New(slog.DiscardHandler)

	tests := []struct {
		name    string
		setup   func(ctrl *gomock.Controller) ClusterConfigSource
		want    []asconfig.DotConf
		wantErr error
	}{
		{
			name: "returns node configs",
			setup: func(ctrl *gomock.Controller) ClusterConfigSource {
				asClient, _, manager := expectClientLifecycle(ctrl, clusterCfg, logger)
				return &clusterConfigSource{
					clientManager: manager,
					readConfiguration: func(got Cluster, _ *slog.Logger) []asconfig.DotConf {
						require.Equal(t, asClient, got)
						return configs
					},
				}
			},
			want: configs,
		},
		{
			name: "get client error",
			setup: func(ctrl *gomock.Controller) ClusterConfigSource {
				manager := NewMockClientManager(ctrl)
				manager.EXPECT().
					GetClient(gomock.Any(), clusterCfg, logger).
					Return(nil, clientErr)

				return NewClusterConfigSource(manager)
			},
			wantErr: clientErr,
		},
		{
			name: "no configuration",
			setup: func(ctrl *gomock.Controller) ClusterConfigSource {
				asClient, _, manager := expectClientLifecycle(ctrl, clusterCfg, logger)
				asClient.EXPECT().Cluster().Return(&as.Cluster{})

				return NewClusterConfigSource(manager)
			},
			wantErr: errors.New("failed to read Aerospike configuration"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			got, err := tc.setup(ctrl).NodeConfigs(t.Context(), clusterCfg, logger)

			if tc.wantErr != nil {
				require.Error(t, err)
				require.ErrorContains(t, err, tc.wantErr.Error())
				require.Nil(t, got)

				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestGetActiveHosts(t *testing.T) {
	host1 := as.NewHost("127.0.0.1", 3000)
	host2 := as.NewHost("127.0.0.1", 3001)

	tests := []struct {
		name  string
		nodes []clusterNode
		want  []*as.Host
	}{
		{
			name:  "active nodes",
			nodes: []clusterNode{fakeNode{active: true, host: host1}, fakeNode{active: true, host: host2}},
			want:  []*as.Host{host1, host2},
		},
		{
			name:  "skips inactive nodes",
			nodes: []clusterNode{fakeNode{active: false, host: host1}, fakeNode{active: true, host: host2}},
			want:  []*as.Host{host2},
		},
		{
			name:  "all inactive",
			nodes: []clusterNode{fakeNode{active: false, host: host1}},
		},
		{
			name: "empty",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, getActiveHosts(tc.nodes))
		})
	}
}

// TestDropUnsetMRTDuration runs on what GenerateConf returns, so that it also covers the types the
// library gives the namespaces and their values.
func TestDropUnsetMRTDuration(t *testing.T) {
	tests := []struct {
		name      string
		namespace asconfig.Conf
		want      any
	}{
		{
			name:      "without strong consistency, reported as 0",
			namespace: asconfig.Conf{"replication-factor": int64(1), "mrt-duration": int64(0)},
		},
		{
			name:      "strong consistency",
			namespace: asconfig.Conf{"replication-factor": int64(1), "strong-consistency": true, "mrt-duration": int64(20)},
			want:      int64(20),
		},
		{
			name:      "strong consistency, default",
			namespace: asconfig.Conf{"replication-factor": int64(1), "strong-consistency": true, "mrt-duration": int64(10)},
		},
		{
			name:      "server without the setting",
			namespace: asconfig.Conf{"replication-factor": int64(1)},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			generated, err := asconfig.GenerateConf(logr.Discard(), fakeConfGetter{namespace: tc.namespace}, true)
			require.NoError(t, err)

			dropUnsetMRTDuration(generated.Conf)

			namespaces, ok := generated.Conf["namespaces"].([]asconfig.Conf)
			require.True(t, ok)
			require.Len(t, namespaces, 1)
			require.Equal(t, tc.want, namespaces[0]["mrt-duration"])
			require.Equal(t, int64(1), namespaces[0]["replication-factor"])

			conf, err := asconfig.NewMapAsConfig(logr.Discard(), generated.Conf)
			require.NoError(t, err)
			require.NotRegexp(t, `mrt-duration\s+0`, conf.ToConfFile())
		})
	}

	t.Run("no namespaces", func(t *testing.T) {
		conf := asconfig.Conf{"service": asconfig.Conf{"cluster-name": "test"}}
		dropUnsetMRTDuration(conf)
		require.Equal(t, asconfig.Conf{"service": asconfig.Conf{"cluster-name": "test"}}, conf)
	})
}

func expectClientLifecycle(
	ctrl *gomock.Controller,
	clusterCfg *model.AerospikeCluster,
	logger *slog.Logger,
) (*MockAerospikeClient, *MockClient, *MockClientManager) {
	asClient := NewMockAerospikeClient(ctrl)
	client := NewMockClient(ctrl)
	client.EXPECT().AerospikeClient().Return(asClient)

	manager := NewMockClientManager(ctrl)
	manager.EXPECT().
		GetClient(gomock.Any(), clusterCfg, logger).
		Return(client, nil)
	manager.EXPECT().Close(client)

	return asClient, client, manager
}

type fakeNode struct {
	active bool
	host   *as.Host
}

func (n fakeNode) IsActive() bool    { return n.active }
func (n fakeNode) GetHost() *as.Host { return n.host }

// fakeConfGetter reports the configuration of an 8.2.1 node with one namespace. Numbers must be
// int64, as the library parses them from the node's reply.
type fakeConfGetter struct {
	namespace asconfig.Conf
}

func (g fakeConfGetter) AllConfigs() (asconfig.Conf, error) {
	return asconfig.Conf{"namespaces": asconfig.Conf{"test": g.namespace}}, nil
}

func (g fakeConfGetter) GetAsInfo(...string) (asconfig.Conf, error) {
	return asconfig.Conf{"metadata": asconfig.Conf{"asd_build": "8.2.1.0"}}, nil
}
