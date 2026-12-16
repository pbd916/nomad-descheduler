//go:build e2e

// Package e2e runs the descheduler against a real Nomad cluster: a server and
// three clients on this machine, with ACLs on, started from the binary in
// NOMAD_BIN or on the PATH. The workload is this test binary, which waits to
// be stopped.
package e2e

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/nomad/api"

	"github.com/pbd916/nomad-descheduler/internal/descheduler"
)

func TestMain(m *testing.M) {
	if os.Getenv("E2E_WORKLOAD") == "1" {
		// Nomad runs this binary as the workload. It outlives no test run.
		time.Sleep(10 * time.Minute)
		return
	}
	os.Exit(m.Run())
}

// TestSpreadsWhenNodesJoin is hashicorp/nomad#1635: every allocation of a
// group runs on one node, two nodes join, and runs of the descheduler spread
// the group, one allocation per run, with the ACL policy in deploy/.
func TestSpreadsWhenNodesJoin(t *testing.T) {
	workload, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := newCluster(t)
	c.addClient(t, "a")
	c.waitReady(t, 1)

	job := &api.Job{
		ID: new("web"), Name: new("web"), Type: new(api.JobTypeService), Datacenters: []string{"*"},
		TaskGroups: []*api.TaskGroup{{
			Name: new("web"), Count: new(3),
			Update: &api.UpdateStrategy{
				HealthCheck: new("task_states"), MinHealthyTime: new(time.Second),
				HealthyDeadline: new(time.Minute), ProgressDeadline: new(2 * time.Minute),
			},
			Tasks: []*api.Task{{
				Name: "web", Driver: "raw_exec",
				Config:    map[string]any{"command": workload},
				Env:       map[string]string{"E2E_WORKLOAD": "1"},
				Resources: &api.Resources{CPU: new(20), MemoryMB: new(32)},
			}},
		}},
	}
	if _, _, err := c.admin.Jobs().Register(job, nil); err != nil {
		t.Fatal(err)
	}
	c.waitFor(t, "the deployment of web to succeed", func() bool {
		d, _, err := c.admin.Jobs().LatestDeployment("web", nil)
		return err == nil && d != nil && d.Status == api.DeploymentStatusSuccessful
	})
	c.wantSpread(t, 3)

	// One node: three allocations on it is as even as it gets.
	c.wantRun(t, false, descheduler.Report{Stacked: 1})

	c.addClient(t, "b")
	c.addClient(t, "c")
	c.waitReady(t, 3)

	c.wantRun(t, true, descheduler.Report{Stacked: 1, Planned: 1})
	c.wantSpread(t, 3)
	c.wantRun(t, false, descheduler.Report{Stacked: 1, Planned: 1, Moved: 1})
	c.wantSpread(t, 2, 1)
	c.wantRun(t, false, descheduler.Report{Stacked: 1, Planned: 1, Moved: 1})
	c.wantSpread(t, 1, 1, 1)
	c.wantRun(t, false, descheduler.Report{})
}

// TestDeployJobIsValid has Nomad parse and validate the job of deploy/, in
// the namespace that the README creates for it.
func TestDeployJobIsValid(t *testing.T) {
	c := newCluster(t)
	if _, err := c.admin.Namespaces().Register(&api.Namespace{Name: "nomad-descheduler"}, nil); err != nil {
		t.Fatal(err)
	}
	spec, err := os.ReadFile(filepath.Join("..", "deploy", "nomad-descheduler.nomad.hcl"))
	if err != nil {
		t.Fatal(err)
	}
	job, err := c.admin.Jobs().ParseHCL(string(spec), true)
	if err != nil {
		t.Fatal(err)
	}
	res, _, err := c.admin.Jobs().Validate(job, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Error != "" {
		t.Fatalf("Nomad rejects the job of deploy/: %s", res.Error)
	}
}

type cluster struct {
	bin, dir string
	rpc      int
	admin    *api.Client // the management token
	limited  *api.Client // a token with deploy/policy.hcl only
	agents   []agent
}

type agent struct {
	name   string
	cmd    *exec.Cmd
	log    *os.File
	exited chan struct{}
}

func newCluster(t *testing.T) *cluster {
	bin := os.Getenv("NOMAD_BIN")
	if bin == "" {
		var err error
		if bin, err = exec.LookPath("nomad"); err != nil {
			t.Skip("no Nomad: set NOMAD_BIN or put nomad on the PATH")
		}
	}
	c := &cluster{bin: bin, dir: t.TempDir(), rpc: freePort(t)}
	t.Cleanup(func() { c.close(t) })
	http := freePort(t)
	c.start(t, "server", fmt.Sprintf(`
server {
  enabled          = true
  bootstrap_expect = 1
}
ports {
  http = %d
  rpc  = %d
  serf = %d
}`, http, c.rpc, freePort(t)))

	var err error
	addr := fmt.Sprintf("http://127.0.0.1:%d", http)
	if c.admin, err = api.NewClient(&api.Config{Address: addr}); err != nil {
		t.Fatal(err)
	}
	var token *api.ACLToken
	c.waitFor(t, "the server to bootstrap its ACLs", func() bool {
		token, _, err = c.admin.ACLTokens().Bootstrap(nil)
		return err == nil
	})
	c.admin.SetSecretID(token.SecretID)

	rules, err := os.ReadFile(filepath.Join("..", "deploy", "policy.hcl"))
	if err != nil {
		t.Fatal(err)
	}
	policy := &api.ACLPolicy{Name: "nomad-descheduler", Rules: string(rules)}
	if _, err := c.admin.ACLPolicies().Upsert(policy, nil); err != nil {
		t.Fatal(err)
	}
	limited, _, err := c.admin.ACLTokens().Create(&api.ACLToken{Type: "client", Policies: []string{policy.Name}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.limited, err = api.NewClient(&api.Config{Address: addr, SecretID: limited.SecretID}); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *cluster) addClient(t *testing.T, name string) {
	c.start(t, name, fmt.Sprintf(`
client {
  enabled           = true
  servers           = ["127.0.0.1:%d"]
  network_interface = %q
}
plugin "raw_exec" {
  config {
    enabled = true
  }
}
ports {
  http = %d
  rpc  = %d
  serf = %d
}`, c.rpc, loopback(t), freePort(t), freePort(t), freePort(t)))
}

// loopback is the name of the loopback interface. Without a named interface,
// a client looks for the one of the default route, and on Windows, Nomad
// 2.1.1 finds it by parsing the output of ipconfig, which Windows translates:
// in French, it finds none and the client does not start.
func loopback(t *testing.T) string {
	ifaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range ifaces {
		if i.Flags&net.FlagLoopback != 0 {
			return i.Name
		}
	}
	t.Fatal("no loopback interface")
	return ""
}

// start runs a Nomad agent with config, until close.
func (c *cluster) start(t *testing.T, name, config string) {
	// Nomad will not advertise a loopback address unless told to.
	config = fmt.Sprintf(`name      = %q
data_dir  = %q
bind_addr = "127.0.0.1"
advertise {
  http = "127.0.0.1"
  rpc  = "127.0.0.1"
  serf = "127.0.0.1"
}
acl {
  enabled = true
}
`, name, filepath.ToSlash(filepath.Join(c.dir, name))) + config
	file := filepath.Join(c.dir, name+".hcl")
	if err := os.WriteFile(file, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(filepath.Join(c.dir, name+".log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(c.bin, "agent", "-config", file)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	a := agent{name, cmd, out, make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(a.exited)
	}()
	c.agents = append(c.agents, a)
}

// close stops every job, then every agent, clients before the server.
func (c *cluster) close(t *testing.T) {
	if c.admin != nil {
		c.stopJobs(t)
	}
	for _, a := range slices.Backward(c.agents) {
		_ = a.cmd.Process.Kill()
		<-a.exited
		_ = a.log.Close()
		if t.Failed() {
			if log, err := os.ReadFile(a.log.Name()); err == nil {
				t.Logf("log of %s:\n%s", a.name, tail(string(log), 40))
			}
		}
	}
}

// stopJobs stops every job, waits for its tasks to end, and has the clients
// collect its allocations, which ends the processes that hold their files. A
// client that goes leaves all of them running.
func (c *cluster) stopJobs(t *testing.T) {
	jobs, _, err := c.admin.Jobs().List(nil)
	if err != nil {
		t.Errorf("list jobs: %v", err)
		return
	}
	for _, j := range jobs {
		// Not purged: Nomad deletes a purged job's allocations at once, while
		// their tasks still run.
		if _, _, err := c.admin.Jobs().Deregister(j.ID, false, nil); err != nil {
			t.Errorf("stop %s: %v", j.ID, err)
		}
	}
	var allocs []*api.AllocationListStub
	// Not t.Context(): it ends before the cleanups run.
	if !poll(context.Background(), func() bool {
		allocs, _, err = c.admin.Allocations().List(nil)
		return err == nil && !slices.ContainsFunc(allocs, func(a *api.AllocationListStub) bool {
			return a.ClientStatus == api.AllocClientStatusPending || a.ClientStatus == api.AllocClientStatusRunning
		})
	}) {
		t.Errorf("tasks still running")
		return
	}
	for _, a := range allocs {
		// One collection at a time: a client's collection of all its
		// allocations returns before they are gone. The API client reads the
		// empty answer of a collection as io.EOF, and a client may have
		// collected an allocation itself, past its disk threshold.
		err := c.admin.Allocations().GC(&api.Allocation{ID: a.ID}, nil)
		if err != nil && !errors.Is(err, io.EOF) && !strings.Contains(err.Error(), "No such allocation on client") {
			t.Errorf("collect allocation %s: %v", a.ID, err)
		}
	}
}

func (c *cluster) waitReady(t *testing.T, n int) {
	c.waitFor(t, fmt.Sprintf("%d ready nodes", n), func() bool {
		nodes, _, err := c.admin.Nodes().List(nil)
		ready := 0
		for _, node := range nodes {
			if node.Status == api.NodeStatusReady && node.Drivers["raw_exec"] != nil && node.Drivers["raw_exec"].Healthy {
				ready++
			}
		}
		return err == nil && ready == n
	})
}

// wantRun runs the descheduler with the limited token and checks its report.
func (c *cluster) wantRun(t *testing.T, dryRun bool, want descheduler.Report) {
	t.Helper()
	cfg := descheduler.Config{DryRun: dryRun, MaxMoves: 5, Timeout: 2 * time.Minute, Namespace: "*"}
	log := slog.New(slog.NewTextHandler(t.Output(), nil))
	got, err := descheduler.Run(t.Context(), descheduler.NewCluster(c.limited), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("want %+v, got %+v", want, got)
	}
}

// wantSpread checks how many live allocations of web each node runs, from
// the most loaded node down.
func (c *cluster) wantSpread(t *testing.T, want ...int) {
	t.Helper()
	allocs, _, err := c.admin.Jobs().Allocations("web", false, nil)
	if err != nil {
		t.Fatal(err)
	}
	perNode := map[string]int{}
	for _, a := range allocs {
		if a.DesiredStatus == api.AllocDesiredStatusRun && a.ClientStatus == api.AllocClientStatusRunning {
			perNode[a.NodeName]++
		}
	}
	var got []int
	for _, n := range perNode {
		got = append(got, n)
	}
	slices.SortFunc(got, func(a, b int) int { return cmp.Compare(b, a) })
	if !slices.Equal(got, want) {
		t.Fatalf("want allocations per node %v, got %v (%v)", want, got, perNode)
	}
}

// waitFor waits for ok, and gives up as soon as an agent exits: the cluster
// would not get there anymore.
func (c *cluster) waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	var exited string
	done := poll(t.Context(), func() bool {
		for _, a := range c.agents {
			select {
			case <-a.exited:
				exited = a.name
				return true
			default:
			}
		}
		return ok()
	})
	switch {
	case exited != "":
		t.Fatalf("agent %s exited while waiting for %s", exited, what)
	case !done:
		t.Fatalf("gave up waiting for %s", what)
	}
}

// poll reports whether ok turned true within two minutes.
func poll(ctx context.Context, ok func() bool) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for !ok() {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(250 * time.Millisecond):
		}
	}
	return true
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
