package model

import (
	"context"
	"fmt"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/util/collections"
)

// NamespaceScope is what a routine backs up: every namespace of its source cluster, or a
// configured list. Code that depends on the difference asks the scope instead of checking
// which one it is.
type NamespaceScope interface {
	// Resolve returns the namespaces a backup reads. list asks the cluster for its namespaces;
	// only the whole-cluster scope calls it.
	Resolve(ctx context.Context, list func(context.Context) ([]string, error)) ([]string, error)
	// Missing returns the configured namespaces the cluster lacks. list is called only when
	// there is a list to check.
	Missing(ctx context.Context, list func(context.Context) ([]string, error)) ([]string, error)
	// Overlap describes what the scope shares with the namespaces, and reports whether it
	// shares anything.
	Overlap(namespaces []string) (string, bool)
	// Names returns the configured list, empty for the whole cluster.
	Names() []string
}

// NewNamespaceScope returns the scope of a configured namespace list: an empty list backs up
// the whole cluster.
func NewNamespaceScope(names []string) NamespaceScope {
	if len(names) == 0 {
		return WholeCluster{}
	}

	return Namespaces(names)
}

// WholeCluster backs up every namespace of the source cluster, discovered when a backup runs.
type WholeCluster struct{}

var _ NamespaceScope = WholeCluster{}

func (WholeCluster) Resolve(ctx context.Context, list func(context.Context) ([]string, error)) ([]string, error) {
	return list(ctx)
}

func (WholeCluster) Missing(context.Context, func(context.Context) ([]string, error)) ([]string, error) {
	return nil, nil // the namespaces come from the cluster, so none can be missing
}

func (WholeCluster) Overlap([]string) (string, bool) {
	return "all namespaces", true
}

func (WholeCluster) Names() []string {
	return []string{}
}

// Namespaces backs up the listed namespaces.
type Namespaces []string

var _ NamespaceScope = Namespaces{}

func (n Namespaces) Resolve(context.Context, func(context.Context) ([]string, error)) ([]string, error) {
	return n, nil
}

func (n Namespaces) Missing(ctx context.Context, list func(context.Context) ([]string, error)) ([]string, error) {
	clusterNamespaces, err := list(ctx)
	if err != nil {
		return nil, err
	}

	return collections.MissingElements(n, clusterNamespaces), nil
}

func (n Namespaces) Overlap(namespaces []string) (string, bool) {
	ns, ok := collections.FirstMatch(namespaces, n)

	return fmt.Sprintf("namespace %q", ns), ok
}

func (n Namespaces) Names() []string {
	return n
}
