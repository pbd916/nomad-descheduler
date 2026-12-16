package descheduler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Nomad is the Cluster behind a Nomad API client.
type Nomad struct{ c *api.Client }

// NewNomad returns the Cluster behind a Nomad API client.
func NewNomad(c *api.Client) Nomad { return Nomad{c} }

func (n Nomad) Nodes(ctx context.Context) ([]*api.NodeListStub, error) {
	nodes, _, err := n.c.Nodes().List(query(ctx, ""))
	return nodes, err
}

func (n Nomad) Allocations(ctx context.Context, namespace string) ([]*api.AllocationListStub, error) {
	q := query(ctx, namespace)
	// Filtered by the server: a cluster's history of stopped allocations can
	// outweigh the live ones by far. The filter reads the full allocation,
	// not the stub the list returns, so it cannot name JobType.
	q.Filter = `DesiredStatus == "run"`
	allocs, _, err := n.c.Allocations().List(q)
	return allocs, err
}

func (n Nomad) Job(ctx context.Context, namespace, id string) (*api.Job, error) {
	job, _, err := n.c.Jobs().Info(id, query(ctx, namespace))
	var unexpected api.UnexpectedResponseError
	if errors.As(err, &unexpected) && unexpected.StatusCode() == http.StatusNotFound {
		return nil, nil
	}
	return job, err
}

func (n Nomad) LatestDeployment(ctx context.Context, namespace, jobID string) (*api.Deployment, error) {
	dep, _, err := n.c.Jobs().LatestDeployment(jobID, query(ctx, namespace))
	return dep, err
}

func (n Nomad) Stop(ctx context.Context, namespace, allocID string) error {
	_, err := n.c.Allocations().Stop(&api.Allocation{ID: allocID, Namespace: namespace}, query(ctx, namespace))
	return err
}

func (n Nomad) Allocation(ctx context.Context, namespace, id string, waitIndex uint64) (*api.Allocation, uint64, error) {
	q := query(ctx, namespace)
	q.WaitIndex, q.WaitTime = waitIndex, 30*time.Second
	a, meta, err := n.c.Allocations().Info(id, q)
	if err != nil {
		return nil, 0, err
	}
	return a, meta.LastIndex, nil
}

func query(ctx context.Context, namespace string) *api.QueryOptions {
	return (&api.QueryOptions{Namespace: namespace}).WithContext(ctx)
}
