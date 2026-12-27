package descheduler

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"
)

// fake is a cluster whose scheduler places a stopped allocation's
// replacement on the node `to` returns, one read after the stop, and whose
// replacement reaches `ends`, one read after it is placed.
type fake struct {
	nodes   []*api.NodeListStub
	allocs  []*api.AllocationListStub
	jobs    map[string]*api.Job
	to      func(stopped string) string
	ends    string
	stopped []string
	reads   map[string]int
	fail    map[call]error   // what a method returns instead
	failJob map[string]error // what Job returns instead, by namespace/job
	onStop  func(id string)
}

// call names a method of fake, which fail makes return an error.
type call string

const (
	callNodes            call = "Nodes"
	callAllocations      call = "Allocations"
	callJob              call = "Job"
	callLatestDeployment call = "LatestDeployment"
	callStop             call = "Stop"
	callAllocation       call = "Allocation"
)

func (f *fake) Nodes(context.Context) ([]*api.NodeListStub, error) { return f.nodes, f.fail[callNodes] }

func (f *fake) Allocations(context.Context, string) ([]*api.AllocationListStub, error) {
	return f.allocs, f.fail[callAllocations]
}

func (f *fake) Job(_ context.Context, ns, id string) (*api.Job, error) {
	return f.jobs[ns+"/"+id], cmp.Or(f.failJob[ns+"/"+id], f.fail[callJob])
}

func (f *fake) LatestDeployment(context.Context, string, string) (*api.Deployment, error) {
	return &api.Deployment{ID: "d1", Status: api.DeploymentStatusSuccessful}, f.fail[callLatestDeployment]
}

func (f *fake) Stop(_ context.Context, _, id string) error {
	if err := f.fail[callStop]; err != nil {
		return err
	}
	f.stopped = append(f.stopped, id)
	if f.onStop != nil {
		f.onStop(id)
	}
	return nil
}

func (f *fake) Allocation(ctx context.Context, _, id string, index uint64) (*api.Allocation, uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if err := f.fail[callAllocation]; err != nil {
		return nil, 0, err
	}
	f.reads[id]++
	if stopped, ok := strings.CutSuffix(id, "-next"); ok {
		status := api.AllocClientStatusPending
		if f.reads[id] > 1 {
			status = f.ends
		}
		return &api.Allocation{ID: id, NodeID: f.to(stopped), NodeName: f.to(stopped), ClientStatus: status}, index + 1, nil
	}
	a := &api.Allocation{ID: id}
	if f.reads[id] > 1 {
		a.NextAllocation = id + "-next"
	}
	return a, index + 1, nil
}

// stackedCluster has two groups stacked on node a, web with three allocations and
// api with two, and empty nodes b and c that came after them.
func stackedCluster() *fake {
	api1, api2 := alloc("api1", "a", 15), alloc("api2", "a", 16)
	for _, a := range []*api.AllocationListStub{api1, api2} {
		a.JobID, a.TaskGroup = "api", "api"
	}
	apiJob := job(2)
	apiJob.ID, apiJob.TaskGroups[0].Name = new("api"), new("api")
	b, c := node("b"), node("c")
	b.ModifyIndex, c.ModifyIndex = 30, 30
	return &fake{
		nodes:  []*api.NodeListStub{node("a"), b, c},
		allocs: []*api.AllocationListStub{alloc("w1", "a", 11), alloc("w2", "a", 12), alloc("w3", "a", 13), api1, api2},
		jobs:   map[string]*api.Job{"default/web": job(3), "default/api": apiJob},
		to:     func(string) string { return "b" },
		ends:   api.AllocClientStatusRunning,
		reads:  map[string]int{},
	}
}

func run(t *testing.T, f *fake, cfg Config) (Report, string, error) {
	t.Helper()
	if cfg.Timeout == 0 {
		cfg.Timeout = time.Second
	}
	var logs bytes.Buffer
	r, err := Run(t.Context(), f, cfg, slog.New(slog.NewTextHandler(&logs, nil)))
	return r, logs.String(), err
}

func TestRunMovesTheMostStackedGroupFirst(t *testing.T) {
	f := stackedCluster()
	r, logs, err := run(t, f, Config{MaxMoves: 1})
	if err != nil {
		t.Fatal(err)
	}
	if want := (Report{Stacked: 2, Planned: 2, Moved: 1}); r != want {
		t.Fatalf("want %+v, got %+v", want, r)
	}
	// web has two allocations too many on a, api one.
	if len(f.stopped) != 1 || f.stopped[0] != "w3" {
		t.Fatalf("want only w3, the newest of web on a, stopped; got %v", f.stopped)
	}
	for _, want := range []string{"moved allocation", "from=a to=b", "leaving move to a later run", "group=default/api/api"} {
		if !strings.Contains(logs, want) {
			t.Errorf("want %q in the logs:\n%s", want, logs)
		}
	}
}

// twoNamespaces is stackedCluster with a group web in the namespace prod too,
// with two allocations on node a.
func twoNamespaces() *fake {
	f := stackedCluster()
	p1, p2 := alloc("p1", "a", 17), alloc("p2", "a", 18)
	p1.Namespace, p2.Namespace = "prod", "prod"
	f.allocs = append(f.allocs, p1, p2)
	f.jobs["prod/web"] = job(2)
	return f
}

func TestRunLetsNamespacesTakeTurns(t *testing.T) {
	f := twoNamespaces()
	// default has web, with two allocations too many, and api, with one; prod
	// has web, with one. prod's turn comes before api's.
	if _, _, err := run(t, f, Config{MaxMoves: 2}); err != nil {
		t.Fatal(err)
	}
	if len(f.stopped) != 2 || f.stopped[0] != "w3" || f.stopped[1] != "p2" {
		t.Fatalf("want w3 of default, then p2 of prod, stopped; got %v", f.stopped)
	}
}

func TestDryRunStopsNothing(t *testing.T) {
	f := stackedCluster()
	r, logs, err := run(t, f, Config{DryRun: true, MaxMoves: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.stopped) != 0 || r.Moved != 0 || r.Planned != 2 {
		t.Fatalf("want 2 moves planned and none made, got %+v and %v stopped", r, f.stopped)
	}
	if strings.Count(logs, "would stop allocation") != 2 {
		t.Fatalf("want both moves logged:\n%s", logs)
	}
}

func TestRunWarnsWhenNomadPlacesItBack(t *testing.T) {
	f := stackedCluster()
	f.to = func(string) string { return "a" }
	r, logs, err := run(t, f, Config{MaxMoves: 1})
	if err != nil || r.Moved != 1 {
		t.Fatalf("want one move, got %+v, %v", r, err)
	}
	if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "same node") {
		t.Fatalf("want a warning about the same node:\n%s", logs)
	}
}

func TestRunStopsAtAFailedReplacement(t *testing.T) {
	f := stackedCluster()
	f.ends = api.AllocClientStatusFailed
	r, _, err := run(t, f, Config{MaxMoves: 5})
	if err == nil || !strings.Contains(err.Error(), "is failed") {
		t.Fatalf("want the failure reported, got %v", err)
	}
	if len(f.stopped) != 1 || r.Moved != 0 {
		t.Fatalf("want the run over after its first stop, got %+v and %v stopped", r, f.stopped)
	}
}

func TestRunGoesOnWithTheOtherNamespacesAfterAFailedReplacement(t *testing.T) {
	f := twoNamespaces()
	f.ends = api.AllocClientStatusFailed
	r, logs, err := run(t, f, Config{MaxMoves: 5})
	if err == nil || !strings.Contains(err.Error(), "default/web/web") || !strings.Contains(err.Error(), "prod/web/web") {
		t.Fatalf("want both failures reported, got %v", err)
	}
	// w3 of default fails, so api of default waits; prod still has its turn.
	if len(f.stopped) != 2 || f.stopped[0] != "w3" || f.stopped[1] != "p2" || r.Moved != 0 {
		t.Fatalf("want w3, then p2, stopped; got %+v and %v", r, f.stopped)
	}
	if !strings.Contains(logs, `msg="leaving move to a later run" group=default/api/api`) {
		t.Fatalf("want the rest of default left to a later run:\n%s", logs)
	}
}

func TestRunGoesOnWithoutAGroupItCannotRead(t *testing.T) {
	f := stackedCluster()
	f.failJob = map[string]error{"default/api": errors.New("boom")}
	r, _, err := run(t, f, Config{MaxMoves: 5})
	if err == nil || err.Error() != "read job of default/api/api: boom" {
		t.Fatalf("want the read error reported, got %v", err)
	}
	if want := (Report{Stacked: 2, Planned: 1, Moved: 1}); r != want {
		t.Fatalf("want %+v, got %+v", want, r)
	}
}

func TestRunAppliesTheRulesAgainBeforeEachStop(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*fake) // what happens to api while web moves
		reason string
	}{
		"opted out": {func(f *fake) { f.jobs["default/api"].Meta = map[string]string{MetaSkip: "true"} }, "meta " + MetaSkip + " is true"},
		"spread":    {func(f *fake) { f.allocs = f.allocs[:4] }, "it was spread since the run started"},
	} {
		t.Run(name, func(t *testing.T) {
			f := stackedCluster()
			f.onStop = func(string) { tt.change(f) }
			r, logs, err := run(t, f, Config{MaxMoves: 5})
			if err != nil {
				t.Fatal(err)
			}
			if want := (Report{Stacked: 2, Planned: 2, Moved: 1}); r != want || len(f.stopped) != 1 {
				t.Fatalf("want %+v and api left alone, got %+v and %v stopped", want, r, f.stopped)
			}
			if !strings.Contains(logs, tt.reason) {
				t.Fatalf("want %q in the logs:\n%s", tt.reason, logs)
			}
		})
	}
}

func TestRunEndsWhenNomadFailsBeforeAStop(t *testing.T) {
	for _, c := range []call{callNodes, callJob} {
		t.Run(string(c), func(t *testing.T) {
			f := stackedCluster()
			f.onStop = func(string) { f.fail = map[call]error{c: errors.New("boom")} }
			r, _, err := run(t, f, Config{MaxMoves: 5})
			if err == nil || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("want the error reported, got %v", err)
			}
			if len(f.stopped) != 1 || r.Moved != 1 {
				t.Fatalf("want one move, got %+v and %v stopped", r, f.stopped)
			}
		})
	}
}

func TestRunEndsWhenItIsInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f := stackedCluster()
	f.fail = map[call]error{callJob: ctx.Err()}
	r, err := Run(ctx, f, Config{MaxMoves: 5}, slog.New(slog.DiscardHandler))
	if !errors.Is(err, context.Canceled) || r.Stacked != 1 {
		t.Fatalf("want the run over at the first group, got %+v, %v", r, err)
	}
}

func TestRunLogsWhyItLeavesAGroup(t *testing.T) {
	f := stackedCluster()
	f.jobs["default/api"].Meta = map[string]string{MetaSkip: "true"}
	r, logs, err := run(t, f, Config{DryRun: true, MaxMoves: 5})
	if err != nil || r != (Report{Stacked: 2, Planned: 1}) {
		t.Fatalf("want web planned and api left, got %+v, %v", r, err)
	}
	if !strings.Contains(logs, `msg="leaving group as it is" group=default/api/api reason=`) {
		t.Fatalf("want api left with its reason in the logs:\n%s", logs)
	}
}

func TestRunStopsAtAnErrorOfNomad(t *testing.T) {
	for c, want := range map[call]string{
		callNodes:            "list nodes: boom",
		callAllocations:      "list allocations: boom",
		callJob:              "read job of default/api/api: boom\nread job of default/web/web: boom",
		callLatestDeployment: "read deployment of default/api/api: boom\nread deployment of default/web/web: boom",
		callStop:             "move allocation w3 of default/web/web: stop: boom",
		callAllocation:       "move allocation w3 of default/web/web: wait for Nomad to place a replacement: boom",
	} {
		t.Run(string(c), func(t *testing.T) {
			f := stackedCluster()
			f.fail = map[call]error{c: errors.New("boom")}
			if _, _, err := run(t, f, Config{MaxMoves: 1}); err == nil || err.Error() != want {
				t.Fatalf("want %q, got %v", want, err)
			}
		})
	}
}

func TestRunGivesUpOnAReplacementThatNeverRuns(t *testing.T) {
	f := stackedCluster()
	f.ends = api.AllocClientStatusPending
	_, _, err := run(t, f, Config{MaxMoves: 5, Timeout: 50 * time.Millisecond})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want the timeout reported, got %v", err)
	}
	if len(f.stopped) != 1 {
		t.Fatalf("want the run over after its first stop, got %v stopped", f.stopped)
	}
}

type zeroIndexCluster struct {
	Cluster
	seen []uint64
}

func (z *zeroIndexCluster) Allocation(_ context.Context, _, id string, waitIndex uint64) (*api.Allocation, uint64, error) {
	z.seen = append(z.seen, waitIndex)
	return &api.Allocation{ID: id}, 0, nil
}

func TestAwaitClampsZeroIndex(t *testing.T) {
	z := &zeroIndexCluster{}
	_, err := await(t.Context(), z, "default", "a1", func(*api.Allocation) (bool, error) {
		return len(z.seen) >= 2, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(z.seen) != 2 || z.seen[0] != 0 || z.seen[1] != 1 {
		t.Fatalf("want wait indices [0 1], got %v", z.seen)
	}
}
