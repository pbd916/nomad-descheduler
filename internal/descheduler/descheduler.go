// Package descheduler spreads the allocations of a Nomad service group that
// share a node when other nodes could run them. It stops one allocation at a
// time and lets Nomad's scheduler place it again, and keeps no state between
// runs: what it needs to know, the cluster tells it.
package descheduler

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
)

// Config is what one run may do.
type Config struct {
	// DryRun logs the moves without stopping anything.
	DryRun bool
	// MaxMoves caps the allocations stopped in one run.
	MaxMoves int
	// MinAge leaves a group alone until all its allocations are this old.
	MinAge time.Duration
	// Timeout bounds the wait for one replacement to run.
	Timeout time.Duration
	// Namespace is the namespace to look in, or "*" for all of them.
	Namespace string
}

// Cluster is the part of the Nomad API that a run uses.
type Cluster interface {
	Nodes(ctx context.Context) ([]*api.NodeListStub, error)
	// Allocations returns the allocations Nomad wants running, of every job
	// type.
	Allocations(ctx context.Context, namespace string) ([]*api.AllocationListStub, error)
	// Job returns nil when the job no longer exists.
	Job(ctx context.Context, namespace, id string) (*api.Job, error)
	// LatestDeployment returns nil when the job has never had one.
	LatestDeployment(ctx context.Context, namespace, jobID string) (*api.Deployment, error)
	Stop(ctx context.Context, namespace, allocID string) error
	// Allocation waits until Nomad's state moves past waitIndex, then returns
	// the allocation and the index to wait on next.
	Allocation(ctx context.Context, namespace, id string, waitIndex uint64) (*api.Allocation, uint64, error)
}

// Report counts what a run found and did.
type Report struct {
	Stacked int // groups with more than one allocation on a node
	Planned int // groups the run chose to spread
	Moved   int // allocations stopped and running again
}

// Run reads the cluster once, then stops up to cfg.MaxMoves allocations, and
// waits for each replacement to run before it stops the next. It returns at
// the first move that goes wrong, since the next would meet the same cause.
func Run(ctx context.Context, c Cluster, cfg Config, log *slog.Logger) (Report, error) {
	var r Report
	nodes, err := c.Nodes(ctx)
	if err != nil {
		return r, fmt.Errorf("list nodes: %w", err)
	}
	allocs, err := c.Allocations(ctx, cfg.Namespace)
	if err != nil {
		return r, fmt.Errorf("list allocations: %w", err)
	}
	byID := make(map[string]*api.NodeListStub, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}

	now := time.Now()
	var moves []*move
	for _, g := range stackedGroups(allocs) {
		r.Stacked++
		job, err := c.Job(ctx, g.namespace, g.job)
		if err != nil {
			return r, fmt.Errorf("read job of %s: %w", g, err)
		}
		var dep *api.Deployment
		if job != nil {
			if dep, err = c.LatestDeployment(ctx, g.namespace, g.job); err != nil {
				return r, fmt.Errorf("read deployment of %s: %w", g, err)
			}
		}
		m, why := decide(g, job, dep, byID, cfg.MinAge, now)
		if m == nil {
			log.Info("leaving group as it is", "group", g.String(), "reason", why)
			continue
		}
		moves = append(moves, m)
	}
	r.Planned = len(moves)
	// The most stacked groups first, while the budget lasts, with the
	// namespaces taking turns: the jobs of one cannot take every move of a run.
	slices.SortStableFunc(moves, func(a, b *move) int { return cmp.Compare(b.excess, a.excess) })
	turn, taken := make(map[*move]int, len(moves)), map[string]int{}
	for _, m := range moves {
		turn[m] = taken[m.alloc.Namespace]
		taken[m.alloc.Namespace]++
	}
	slices.SortStableFunc(moves, func(a, b *move) int { return cmp.Compare(turn[a], turn[b]) })

	for i, m := range moves {
		attrs := []any{"group", m.group, "alloc", short(m.alloc.ID), "node", m.alloc.NodeName, "reason", m.reason}
		switch {
		case i >= cfg.MaxMoves:
			log.Info("leaving move to a later run", attrs...)
			continue
		case cfg.DryRun:
			log.Info("would stop allocation", attrs...)
			continue
		}
		log.Info("stopping allocation", attrs...)
		next, err := replace(ctx, c, m.alloc, cfg.Timeout)
		if err != nil {
			return r, fmt.Errorf("move allocation %s of %s: %w", short(m.alloc.ID), m.group, err)
		}
		r.Moved++
		if next.NodeID == m.alloc.NodeID {
			log.Warn("Nomad placed the replacement on the same node", "group", m.group, "alloc", short(next.ID), "node", next.NodeName)
			continue
		}
		log.Info("moved allocation", "group", m.group, "alloc", short(next.ID), "from", m.alloc.NodeName, "to", next.NodeName)
	}
	return r, nil
}

// replace stops an allocation and waits until Nomad runs its replacement, which
// it returns.
func replace(ctx context.Context, c Cluster, a *api.AllocationListStub, timeout time.Duration) (*api.Allocation, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := c.Stop(ctx, a.Namespace, a.ID); err != nil {
		return nil, fmt.Errorf("stop: %w", err)
	}
	// The stopped allocation names its replacement once the scheduler has
	// placed it, and the replacement then starts on its node.
	stopped, err := await(ctx, c, a.Namespace, a.ID, func(x *api.Allocation) (bool, error) {
		return x.NextAllocation != "", nil
	})
	if err != nil {
		return nil, fmt.Errorf("wait for Nomad to place a replacement: %w", err)
	}
	next, err := await(ctx, c, a.Namespace, stopped.NextAllocation, func(x *api.Allocation) (bool, error) {
		switch x.ClientStatus {
		case api.AllocClientStatusRunning:
			return true, nil
		case api.AllocClientStatusPending:
			return false, nil
		}
		return false, fmt.Errorf("replacement %s is %s", short(x.ID), x.ClientStatus)
	})
	if err != nil {
		return nil, fmt.Errorf("wait for the replacement to run: %w", err)
	}
	return next, nil
}

// await reads an allocation with blocking queries until done is true or
// fails.
func await(ctx context.Context, c Cluster, namespace, id string, done func(*api.Allocation) (bool, error)) (*api.Allocation, error) {
	var index uint64
	for {
		a, next, err := c.Allocation(ctx, namespace, id, index)
		if err != nil {
			return nil, err
		}
		if ok, err := done(a); ok || err != nil {
			return a, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// WaitIndex 0 disables blocking queries: clamp to 1 so a 0 index from
		// Nomad does not turn into a tight loop.
		index = max(next, 1)
	}
}
