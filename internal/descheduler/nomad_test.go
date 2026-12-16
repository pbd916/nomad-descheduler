package descheduler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/nomad/api"
)

// nomadAPI is a Cluster in front of an HTTP server that answers as a Nomad
// agent would, and fails the test on a query parameter it does not expect.
func nomadAPI(t *testing.T) Cluster {
	t.Helper()
	reply := func(body string, want map[string]string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			for k, v := range want {
				if got := r.URL.Query().Get(k); got != v {
					t.Errorf("%s %s: want %s=%q, got %q", r.Method, r.URL.Path, k, v, got)
				}
			}
			w.Header().Set("X-Nomad-Index", "9")
			io.WriteString(w, body)
		}
	}
	prod := map[string]string{"namespace": "prod"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/nodes", reply(`[{"ID":"n1"}]`, nil))
	mux.HandleFunc("GET /v1/allocations", reply(`[{"ID":"a1"}]`, map[string]string{"namespace": "*", "filter": `DesiredStatus == "run"`}))
	mux.HandleFunc("GET /v1/job/web", reply(`{"ID":"web"}`, prod))
	mux.HandleFunc("GET /v1/job/web/deployment", reply(`{"ID":"d1"}`, prod))
	mux.HandleFunc("GET /v1/job/gone", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "job not found", http.StatusNotFound)
	})
	mux.HandleFunc("GET /v1/job/broken", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	mux.HandleFunc("PUT /v1/allocation/a1/stop", reply(`{"EvalID":"e1"}`, prod))
	mux.HandleFunc("GET /v1/allocation/a1", reply(`{"ID":"a1"}`, map[string]string{"namespace": "prod", "index": "5", "wait": "30000ms"}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := api.NewClient(&api.Config{Address: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return NewCluster(c)
}

func TestClusterAsksNomad(t *testing.T) {
	c, ctx := nomadAPI(t), t.Context()
	if nodes, err := c.Nodes(ctx); err != nil || len(nodes) != 1 || nodes[0].ID != "n1" {
		t.Errorf("nodes: got %v, %v", nodes, err)
	}
	if allocs, err := c.Allocations(ctx, "*"); err != nil || len(allocs) != 1 || allocs[0].ID != "a1" {
		t.Errorf("allocations: got %v, %v", allocs, err)
	}
	if job, err := c.Job(ctx, "prod", "web"); err != nil || job == nil || *job.ID != "web" {
		t.Errorf("job: got %v, %v", job, err)
	}
	if dep, err := c.LatestDeployment(ctx, "prod", "web"); err != nil || dep == nil || dep.ID != "d1" {
		t.Errorf("deployment: got %v, %v", dep, err)
	}
	if err := c.Stop(ctx, "prod", "a1"); err != nil {
		t.Errorf("stop: %v", err)
	}
	// A blocking query: it waits for a change past index 5, and returns the
	// index to wait past next.
	if a, index, err := c.Allocation(ctx, "prod", "a1", 5); err != nil || a == nil || a.ID != "a1" || index != 9 {
		t.Errorf("allocation: got %v at %d, %v", a, index, err)
	}
	if _, _, err := c.Allocation(ctx, "prod", "unknown", 0); err == nil {
		t.Error("allocation: want the error of a read that fails")
	}
}

func TestClusterOnAJobThatIsGone(t *testing.T) {
	c := nomadAPI(t)
	// A job purged between the list and the read is no error: its group is
	// left alone, as gone.
	if job, err := c.Job(t.Context(), "prod", "gone"); job != nil || err != nil {
		t.Errorf("want no job and no error, got %v, %v", job, err)
	}
	if _, err := c.Job(t.Context(), "prod", "broken"); err == nil {
		t.Error("want the error of a read that fails")
	}
}
