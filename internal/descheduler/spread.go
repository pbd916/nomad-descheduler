package descheduler

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"time"

	"github.com/hashicorp/nomad/api"
)

// MetaSkip is the job or group meta key that keeps a group out of every run
// when its value is "true".
const MetaSkip = "nomad-descheduler.skip"

// move is an allocation that a run stops so that Nomad places it again,
// away from the node it shares with others of its group.
type move struct {
	group  string
	alloc  *api.AllocationListStub
	reason string
	excess int // allocations on its node beyond an even spread
}

// attrs describes the move in a log line.
func (m *move) attrs() []any {
	return []any{"group", m.group, "alloc", short(m.alloc.ID), "node", m.alloc.NodeName, "reason", m.reason}
}

// group is the live allocations of one task group of one job.
type group struct {
	namespace, job, name string
	allocs               []*api.AllocationListStub
}

func (g *group) String() string { return g.namespace + "/" + g.job + "/" + g.name }

// stackedGroups returns the groups of service jobs that run more than one
// allocation on some node, sorted by name.
func stackedGroups(allocs []*api.AllocationListStub) []*group {
	byKey := map[[3]string]*group{}
	for _, a := range allocs {
		if a.JobType != api.JobTypeService || a.DesiredStatus != api.AllocDesiredStatusRun {
			continue
		}
		k := [3]string{a.Namespace, a.JobID, a.TaskGroup}
		g := byKey[k]
		if g == nil {
			g = &group{namespace: a.Namespace, job: a.JobID, name: a.TaskGroup}
			byKey[k] = g
		}
		g.allocs = append(g.allocs, a)
	}
	var out []*group
	for _, g := range byKey {
		if _, n := mostStacked(perNode(g.allocs)); n > 1 {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, func(a, b *group) int { return cmp.Compare(a.String(), b.String()) })
	return out
}

// decide returns the allocation to stop to spread g, or why g stays as it is.
// It moves one allocation per group and per run: the next run sees where
// Nomad put it.
func decide(g *group, job *api.Job, dep *api.Deployment, nodes map[string]*api.NodeListStub, minAge time.Duration, now time.Time) (m *move, why string) {
	var tg *api.TaskGroup
	if job != nil {
		for _, t := range job.TaskGroups {
			if t.Name != nil && *t.Name == g.name {
				tg = t
			}
		}
	}
	switch {
	case tg == nil:
		return nil, "the job or the group no longer exists"
	case job.Stop != nil && *job.Stop:
		return nil, "the job is stopped"
	case job.Meta[MetaSkip] == "true" || tg.Meta[MetaSkip] == "true":
		return nil, "meta " + MetaSkip + " is true"
	case len(tg.Volumes) > 0:
		return nil, "the group mounts volumes, which tie its allocations to their nodes"
	// Nomad places the replacement of a sticky disk's allocation on the node
	// it left, so a move would only restart it.
	case tg.EphemeralDisk != nil && tg.EphemeralDisk.Sticky != nil && *tg.EphemeralDisk.Sticky:
		return nil, "the group's ephemeral disk is sticky, which ties its allocations to their nodes"
	case dep != nil && !settled(dep.Status):
		return nil, "deployment " + short(dep.ID) + " is " + dep.Status
	case tg.Count != nil && len(g.allocs) != *tg.Count:
		return nil, fmt.Sprintf("%d of %d allocations are live", len(g.allocs), *tg.Count)
	}
	for _, a := range g.allocs {
		switch {
		case a.ClientStatus != api.AllocClientStatusRunning:
			return nil, "allocation " + short(a.ID) + " is " + a.ClientStatus
		case a.DeploymentStatus != nil && a.DeploymentStatus.Healthy != nil && !*a.DeploymentStatus.Healthy:
			return nil, "allocation " + short(a.ID) + " is unhealthy"
		case now.Sub(time.Unix(0, a.CreateTime)) < minAge:
			return nil, "allocation " + short(a.ID) + " is younger than " + minAge.String()
		}
	}

	counts := perNode(g.allocs)
	from, most := mostStacked(counts)
	src := nodes[from]
	if src == nil || !open(src) {
		return nil, "node " + nodeName(src, from) + " is ineligible or draining, which is its operator's business"
	}
	// Only eligible nodes that fit the group can take a replacement, and a move
	// improves the spread only when one of them runs at least two fewer
	// allocations than the most stacked node.
	least, usable := most, 0
	for id, n := range nodes {
		if fits(n, job, tg) {
			usable++
			least = min(least, counts[id])
		}
	}
	if usable == 0 {
		return nil, "no eligible node can run the group"
	}
	if most-least <= 1 {
		return nil, fmt.Sprintf("spread evenly: at most %d per node on %s", most, count(usable, "node"))
	}
	// Nomad already spreads a group's allocations when it places them. If it
	// stacked one of the newest allocations (multiple allocations placed in
	// one evaluation share a CreateIndex), it had no better node then;
	// stopping one again helps only if a node that could take it has changed
	// since.
	newest := newestOf(g.allocs)
	if stackedAt(g.allocs, counts, newest.CreateIndex) && !changedSince(nodes, counts, most, job, tg, newest.CreateIndex) {
		return nil, "Nomad stacked the newest allocation itself, and no node has changed since"
	}
	var onSrc []*api.AllocationListStub
	for _, a := range g.allocs {
		if a.NodeID == from {
			onSrc = append(onSrc, a)
		}
	}
	return &move{
		group:  g.String(),
		alloc:  newestOf(onSrc),
		reason: fmt.Sprintf("%d of %d allocations on one node, where %s can run them", most, len(g.allocs), count(usable, "node")),
		excess: most - least - 1,
	}, ""
}

// fits reports whether Nomad could place tg on n, as far as the node list
// tells. Constraints, affinities and free resources are the scheduler's call.
func fits(n *api.NodeListStub, job *api.Job, tg *api.TaskGroup) bool {
	if !open(n) {
		return false
	}
	pool := api.NodePoolDefault
	if job.NodePool != nil && *job.NodePool != "" {
		pool = *job.NodePool
	}
	if pool != api.NodePoolAll && n.NodePool != pool {
		return false
	}
	if !inDatacenters(job.Datacenters, n.Datacenter) {
		return false
	}
	for _, t := range tg.Tasks {
		if d := n.Drivers[t.Driver]; d == nil || !d.Detected || !d.Healthy {
			return false
		}
	}
	return true
}

// inDatacenters matches dc against a job's datacenters, which may be globs.
func inDatacenters(patterns []string, dc string) bool {
	if len(patterns) == 0 {
		return true
	}
	for _, p := range patterns {
		if ok, _ := path.Match(p, dc); ok {
			return true
		}
	}
	return false
}

// open reports whether n takes new allocations.
func open(n *api.NodeListStub) bool {
	return n.Status == api.NodeStatusReady && n.SchedulingEligibility == api.NodeSchedulingEligible && !n.Drain
}

// changedSince reports whether a node that could take an allocation from the
// most stacked node has changed after the Raft index: registered, come back,
// or turned eligible.
func changedSince(nodes map[string]*api.NodeListStub, counts map[string]int, most int, job *api.Job, tg *api.TaskGroup, index uint64) bool {
	for _, n := range nodes {
		if counts[n.ID] < most-1 && n.ModifyIndex > index && fits(n, job, tg) {
			return true
		}
	}
	return false
}

// stackedAt reports whether Nomad placed an allocation at index onto a node
// that runs more than one allocation of the group.
func stackedAt(allocs []*api.AllocationListStub, counts map[string]int, index uint64) bool {
	for _, a := range allocs {
		if a.CreateIndex == index && counts[a.NodeID] > 1 {
			return true
		}
	}
	return false
}

// settled reports whether a deployment in this status is over.
func settled(status string) bool {
	switch status {
	case api.DeploymentStatusSuccessful, api.DeploymentStatusFailed, api.DeploymentStatusCancelled:
		return true
	}
	return false
}

func perNode(allocs []*api.AllocationListStub) map[string]int {
	counts := map[string]int{}
	for _, a := range allocs {
		counts[a.NodeID]++
	}
	return counts
}

// mostStacked returns the node with the most allocations, the lowest ID on a
// tie, so that two runs on the same state choose the same node.
func mostStacked(counts map[string]int) (string, int) {
	var id string
	most := 0
	for n, c := range counts {
		if c > most || c == most && n < id {
			id, most = n, c
		}
	}
	return id, most
}

// newestOf returns the newest allocation, breaking ties on CreateIndex by ID
// so that two runs on the same state choose the same allocation.
func newestOf(allocs []*api.AllocationListStub) *api.AllocationListStub {
	return slices.MaxFunc(allocs, func(a, b *api.AllocationListStub) int {
		return cmp.Or(cmp.Compare(a.CreateIndex, b.CreateIndex), cmp.Compare(a.ID, b.ID))
	})
}

func nodeName(n *api.NodeListStub, id string) string {
	if n == nil {
		return short(id)
	}
	return n.Name
}

// short is the prefix of an ID that Nomad's CLI prints.
func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// count writes n things in English: 1 node, 2 nodes.
func count(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}
