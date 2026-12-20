package descheduler

import (
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
)

var now = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

// node is a ready, eligible node in the default pool and dc1, with the Docker
// driver, last changed at Raft index 10.
func node(id string) *api.NodeListStub {
	return &api.NodeListStub{
		ID: id, Name: id, Datacenter: "dc1", NodePool: api.NodePoolDefault,
		Status: api.NodeStatusReady, SchedulingEligibility: api.NodeSchedulingEligible,
		Drivers:     map[string]*api.DriverInfo{"docker": {Detected: true, Healthy: true}},
		ModifyIndex: 10,
	}
}

// alloc is a running allocation of web/web, created an hour ago at index.
func alloc(id, nodeID string, index uint64) *api.AllocationListStub {
	return &api.AllocationListStub{
		ID: id, Namespace: "default", JobID: "web", JobType: api.JobTypeService, TaskGroup: "web",
		NodeID: nodeID, NodeName: nodeID,
		DesiredStatus: api.AllocDesiredStatusRun, ClientStatus: api.AllocClientStatusRunning,
		CreateIndex: index, CreateTime: now.Add(-time.Hour).UnixNano(),
	}
}

func job(count int) *api.Job {
	return &api.Job{
		ID: new("web"), Type: new(api.JobTypeService), Datacenters: []string{"dc*"},
		TaskGroups: []*api.TaskGroup{{
			Name: new("web"), Count: new(count),
			Tasks: []*api.Task{{Name: "web", Driver: "docker"}},
		}},
	}
}

func nodeMap(nodes ...*api.NodeListStub) map[string]*api.NodeListStub {
	m := map[string]*api.NodeListStub{}
	for _, n := range nodes {
		m[n.ID] = n
	}
	return m
}

func TestStackedGroups(t *testing.T) {
	batch := alloc("b1", "a", 20)
	batch.JobID, batch.JobType = "report", api.JobTypeBatch
	batch2 := alloc("b2", "a", 21)
	batch2.JobID, batch2.JobType = "report", api.JobTypeBatch
	stopped := alloc("s1", "b", 22)
	stopped.JobID, stopped.DesiredStatus = "api", api.AllocDesiredStatusStop
	spread := alloc("s2", "b", 23)
	spread.JobID = "api"

	groups := stackedGroups([]*api.AllocationListStub{
		alloc("w1", "a", 11), alloc("w2", "a", 12), alloc("w3", "b", 13),
		batch, batch2, stopped, spread,
	})
	if len(groups) != 1 || groups[0].String() != "default/web/web" || len(groups[0].allocs) != 3 {
		t.Fatalf("want only default/web/web with its 3 allocations, got %v", groups)
	}
}

func TestDecide(t *testing.T) {
	// The case of hashicorp/nomad#1635: node c went down, Nomad moved its
	// allocation to a, and c came back after (index 30 > 20).
	back := node("c")
	back.ModifyIndex = 30
	stacked := []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "b", 12), alloc("w3", "a", 20)}

	tests := []struct {
		name   string
		allocs []*api.AllocationListStub
		job    func(*api.Job)
		dep    *api.Deployment
		nodes  map[string]*api.NodeListStub
		minAge time.Duration
		move   string // the allocation to stop, if any
		reason string // part of why nothing moves
	}{
		{name: "node came back", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back), move: "w3"},
		{name: "node came back leaving an empty node",
			allocs: []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "a", 12), alloc("w3", "b", 13), alloc("w4", "b", 20)},
			nodes:  nodeMap(node("a"), node("b"), back), move: "w2"},
		{name: "even with fewer nodes than allocations",
			allocs: []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "a", 12), alloc("w3", "b", 13), alloc("w4", "c", 14)},
			nodes:  nodeMap(node("a"), node("b"), node("c")), reason: "spread evenly: at most 2 per node on 3 nodes"},
		{name: "ineligible node running an allocation does not invite a move",
			allocs: []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "a", 12), alloc("w3", "a", 13), alloc("w4", "b", 20)},
			nodes: nodeMap(node("a"), func() *api.NodeListStub {
				n := node("b")
				n.SchedulingEligibility = api.NodeSchedulingIneligible
				return n
			}()), reason: "spread evenly: at most 3 per node on 1 node"},
		{name: "no eligible node fits the group",
			allocs: []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "a", 12)},
			job:    func(j *api.Job) { j.NodePool = new("gpu") },
			nodes:  nodeMap(node("a")), reason: "no eligible node can run the group"},
		{name: "every allocation on the only node",
			allocs: []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "a", 12)},
			nodes:  nodeMap(node("a")), reason: "at most 2 per node on 1 node"},
		{name: "Nomad stacked the newest and nothing changed",
			allocs: stacked, nodes: nodeMap(node("a"), node("b"), node("c")), reason: "no node has changed since"},
		{name: "Nomad stacked in the same evaluation",
			allocs: []*api.AllocationListStub{alloc("w3", "b", 20), alloc("w1", "a", 20), alloc("w2", "a", 20)},
			nodes:  nodeMap(node("a"), node("b"), node("c")), reason: "no node has changed since"},
		{name: "full nodes changed, not an empty one",
			allocs: stacked, nodes: nodeMap(
				func() *api.NodeListStub { n := node("a"); n.ModifyIndex = 30; return n }(),
				func() *api.NodeListStub { n := node("b"); n.ModifyIndex = 30; return n }(),
				node("c"),
			), reason: "no node has changed since"},
		{name: "the node that changed cannot run it",
			allocs: stacked, nodes: nodeMap(node("a"), node("b"), node("c"), func() *api.NodeListStub {
				n := node("d")
				n.ModifyIndex, n.Drivers = 30, nil
				return n
			}()), reason: "no node has changed since"},
		{name: "older allocations stacked: no need for a change",
			allocs: []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "a", 12), alloc("w3", "b", 20)},
			nodes:  nodeMap(node("a"), node("b"), node("c")), move: "w2"},
		{name: "other datacenter", allocs: stacked,
			nodes:  nodeMap(node("a"), node("b"), func() *api.NodeListStub { n := node("c"); n.ModifyIndex, n.Datacenter = 30, "eu1"; return n }()),
			reason: "spread evenly"},
		{name: "other node pool", allocs: stacked,
			nodes:  nodeMap(node("a"), node("b"), func() *api.NodeListStub { n := node("c"); n.ModifyIndex, n.NodePool = 30, "gpu"; return n }()),
			reason: "spread evenly"},
		{name: "job without datacenters", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			job: func(j *api.Job) { j.Datacenters = nil }, move: "w3"},
		{name: "stacked node gone from the list",
			allocs: []*api.AllocationListStub{alloc("w1", "5f0c1a2b-node", 11), alloc("w2", "b", 12), alloc("w3", "5f0c1a2b-node", 20)},
			nodes:  nodeMap(node("b"), back), reason: "node 5f0c1a2b is ineligible or draining"},
		{name: "job in the all pool", allocs: stacked,
			job:   func(j *api.Job) { j.NodePool = new(api.NodePoolAll) },
			nodes: nodeMap(node("a"), node("b"), func() *api.NodeListStub { n := node("c"); n.ModifyIndex, n.NodePool = 30, "gpu"; return n }()),
			move:  "w3"},
		{name: "ineligible node does not count", allocs: stacked,
			nodes: nodeMap(node("a"), node("b"), func() *api.NodeListStub {
				n := node("c")
				n.ModifyIndex, n.SchedulingEligibility = 30, api.NodeSchedulingIneligible
				return n
			}()), reason: "spread evenly"},
		{name: "stacked node draining", allocs: stacked,
			nodes:  nodeMap(func() *api.NodeListStub { n := node("a"); n.Drain = true; return n }(), node("b"), back),
			reason: "ineligible or draining"},
		{name: "stopped job", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			job: func(j *api.Job) { j.Stop = new(true) }, reason: "the job is stopped"},
		{name: "group gone", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			job: func(j *api.Job) { j.TaskGroups[0].Name = new("api") }, reason: "no longer exists"},
		{name: "opted out on the job", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			job: func(j *api.Job) { j.Meta = map[string]string{MetaSkip: "true"} }, reason: "meta"},
		{name: "opted out on the group", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			job: func(j *api.Job) { j.TaskGroups[0].Meta = map[string]string{MetaSkip: "true"} }, reason: "meta"},
		{name: "volumes", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			job:    func(j *api.Job) { j.TaskGroups[0].Volumes = map[string]*api.VolumeRequest{"data": {Type: "host"}} },
			reason: "volumes"},
		{name: "sticky disk", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			job:    func(j *api.Job) { j.TaskGroups[0].EphemeralDisk = &api.EphemeralDisk{Sticky: new(true)} },
			reason: "sticky"},
		{name: "deployment under way", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			dep: &api.Deployment{ID: "d1", Status: api.DeploymentStatusRunning}, reason: "deployment d1 is running"},
		{name: "deployment over", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			dep: &api.Deployment{ID: "d1", Status: api.DeploymentStatusSuccessful}, move: "w3"},
		{name: "scaled since", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			job: func(j *api.Job) { j.TaskGroups[0].Count = new(4) }, reason: "3 of 4 allocations are live"},
		{name: "pending allocation", nodes: nodeMap(node("a"), node("b"), back),
			allocs: []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "b", 12), func() *api.AllocationListStub {
				a := alloc("w3", "a", 20)
				a.ClientStatus = api.AllocClientStatusPending
				return a
			}()}, reason: "allocation w3 is pending"},
		{name: "unhealthy allocation", nodes: nodeMap(node("a"), node("b"), back),
			allocs: []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "b", 12), func() *api.AllocationListStub {
				a := alloc("w3", "a", 20)
				a.DeploymentStatus = &api.AllocDeploymentStatus{Healthy: new(false)}
				return a
			}()}, reason: "allocation w3 is unhealthy"},
		{name: "young allocation", allocs: stacked, nodes: nodeMap(node("a"), node("b"), back),
			minAge: 2 * time.Hour, reason: "younger than 2h0m0s"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j := job(len(tt.allocs))
			if tt.job != nil {
				tt.job(j)
			}
			g := &group{namespace: "default", job: "web", name: "web", allocs: tt.allocs}
			m, why := decide(g, j, tt.dep, tt.nodes, tt.minAge, now)
			switch {
			case tt.move != "" && m == nil:
				t.Fatalf("want %s stopped, got nothing: %s", tt.move, why)
			case tt.move != "" && m.alloc.ID != tt.move:
				t.Fatalf("want %s stopped, got %s", tt.move, m.alloc.ID)
			case tt.move == "" && m != nil:
				t.Fatalf("want nothing stopped, got %s: %s", m.alloc.ID, m.reason)
			case tt.move == "" && !strings.Contains(why, tt.reason):
				t.Fatalf("want a reason with %q, got %q", tt.reason, why)
			}
		})
	}
}

func TestDecideOnMissingJob(t *testing.T) {
	g := &group{namespace: "default", job: "web", name: "web", allocs: []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "a", 12)}}
	if m, why := decide(g, nil, nil, nodeMap(node("a"), node("b")), 0, now); m != nil || !strings.Contains(why, "no longer exists") {
		t.Fatalf("want nothing stopped for a missing job, got %v, %q", m, why)
	}
}

func TestMostStackedBreaksTiesByID(t *testing.T) {
	for range 20 {
		if id, n := mostStacked(map[string]int{"c": 2, "a": 2, "b": 1}); id != "a" || n != 2 {
			t.Fatalf("want a with 2, got %s with %d", id, n)
		}
	}
}

func TestNewestOfBreaksTiesByID(t *testing.T) {
	a, b := alloc("w1", "a", 20), alloc("w2", "a", 20)
	for _, order := range [][]*api.AllocationListStub{{a, b}, {b, a}} {
		if got := newestOf(order); got.ID != "w2" {
			t.Fatalf("want w2, got %s", got.ID)
		}
	}
}
