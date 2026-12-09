package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAerospikeCluster_Hash(t *testing.T) {
	t.Parallel()

	base := &AerospikeCluster{
		ClusterLabel: "cluster-a",
		SeedNodes: []SeedNode{
			{HostName: "host-b", Port: 3000},
			{HostName: "host-a", Port: 3000},
		},
		ConnTimeout:          new(5 * time.Second),
		UseServicesAlternate: new(true),
		Credentials: &Credentials{
			User:     "user",
			Password: "password",
		},
		TLS: &TLS{
			CAPath:          "/etc/certs",
			KeyfilePassword: "tls-password",
		},
		MaxParallelScans: new(10),
		PreferRacks:      []int{1, 2},
	}

	t.Run("stable for identical config", func(t *testing.T) {
		t.Parallel()

		other := *base
		other.SeedNodes = []SeedNode{
			{HostName: "host-a", Port: 3000},
			{HostName: "host-b", Port: 3000},
		}

		require.Equal(t, base.Hash(), other.Hash())
	})

	t.Run("different password produces different hash", func(t *testing.T) {
		t.Parallel()

		other := *base
		other.Credentials = &Credentials{
			User:     base.Credentials.User,
			Password: "other-password",
		}

		require.NotEqual(t, base.Hash(), other.Hash())
	})

	t.Run("equal values behind distinct pointers produce equal hash", func(t *testing.T) {
		t.Parallel()

		other := *base
		other.ConnTimeout = new(*base.ConnTimeout)
		other.UseServicesAlternate = new(*base.UseServicesAlternate)
		other.MaxParallelScans = new(*base.MaxParallelScans)

		require.Equal(t, base.Hash(), other.Hash())
	})

	t.Run("different pointed-to value produces different hash", func(t *testing.T) {
		t.Parallel()

		other := *base
		other.MaxParallelScans = new(20)

		require.NotEqual(t, base.Hash(), other.Hash())
	})

	t.Run("unset differs from zero", func(t *testing.T) {
		t.Parallel()

		unset := *base
		unset.UseServicesAlternate = nil
		zero := *base
		zero.UseServicesAlternate = new(false)

		require.NotEqual(t, unset.Hash(), zero.Hash())
	})

	t.Run("equal Secret Agent values behind distinct pointers produce equal hash", func(t *testing.T) {
		t.Parallel()

		agent := func() *SecretAgent {
			return &SecretAgent{Address: "agent", Port: NewPort(3005), Timeout: new(1000), IsBase64: new(true)}
		}
		first, second := *base, *base
		first.Credentials = &Credentials{User: "user", SecretAgent: agent()}
		second.Credentials = &Credentials{User: "user", SecretAgent: agent()}

		require.Equal(t, first.Hash(), second.Hash())
	})

	t.Run("nil cluster", func(t *testing.T) {
		t.Parallel()

		var cluster *AerospikeCluster
		require.Zero(t, cluster.Hash())
	})
}

func TestCredentials_Hash(t *testing.T) {
	t.Parallel()

	t.Run("nil credentials", func(t *testing.T) {
		t.Parallel()

		var creds *Credentials
		require.Zero(t, creds.Hash())
	})

	t.Run("nil auth mode differs from explicit", func(t *testing.T) {
		t.Parallel()

		withDefault := (&Credentials{User: "user"}).Hash()
		withInternal := (&Credentials{User: "user", AuthMode: AuthModeInternal}).Hash()

		require.NotEqual(t, withDefault, withInternal)
	})
}

func TestAerospikeCluster_Label(t *testing.T) {
	tests := map[string]struct {
		cluster AerospikeCluster
		want    string
	}{
		"configured label": {
			cluster: AerospikeCluster{
				ClusterLabel: "testCluster",
				SeedNodes:    []SeedNode{{HostName: "host", Port: 3000}},
			},
			want: "testCluster",
		},
		"unlabeled cluster falls back to its first seed node": {
			cluster: AerospikeCluster{
				SeedNodes: []SeedNode{
					{HostName: "host1", Port: 3000},
					{HostName: "host2", Port: 3000},
				},
			},
			want: "host1::3000",
		},
		"neither label nor seed nodes": {
			cluster: AerospikeCluster{},
			want:    "unknown",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.cluster.Label())
		})
	}
}
