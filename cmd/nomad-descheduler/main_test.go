package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRunRejectsBadUsage(t *testing.T) {
	for _, args := range [][]string{{"-max-moves=-1"}, {"-min-age=-1s"}, {"-timeout=0s"}, {"-namespace="}, {"extra"}, {"-unknown"}} {
		var stderr bytes.Buffer
		if code := run(args, io.Discard, &stderr); code != 2 || !strings.Contains(stderr.String(), "-max-moves") {
			t.Errorf("%v: want exit 2 and the usage, got %d:\n%s", args, code, stderr.String())
		}
	}
}

func TestRunShowsHelp(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"-h"}, io.Discard, &stderr); code != 0 || !strings.Contains(stderr.String(), "-dry-run") {
		t.Errorf("want exit 0 and the usage, got %d:\n%s", code, stderr.String())
	}
}

func TestRunPrintsTheVersion(t *testing.T) {
	var stdout bytes.Buffer
	if code := run([]string{"-version"}, &stdout, io.Discard); code != 0 || strings.Count(stdout.String(), "\n") != 1 {
		t.Errorf("want one line and exit 0, got %d, %q", code, stdout.String())
	}
}

// nomad points the command at an HTTP server that answers every request with
// an empty list, or fails it.
func nomad(t *testing.T, fail bool) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fail {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		io.WriteString(w, "[]")
	}))
	t.Cleanup(srv.Close)
	// The settings of the cluster the developer works with must not reach it.
	for _, v := range []string{"NOMAD_TOKEN", "NOMAD_REGION", "NOMAD_NAMESPACE", "NOMAD_HTTP_AUTH", "NOMAD_CACERT", "NOMAD_CAPATH", "NOMAD_CLIENT_CERT", "NOMAD_CLIENT_KEY", "NOMAD_TLS_SERVER_NAME", "NOMAD_SKIP_VERIFY"} {
		t.Setenv(v, "")
	}
	t.Setenv("NOMAD_ADDR", srv.URL)
}

func TestRunOnAnEmptyCluster(t *testing.T) {
	nomad(t, false)
	var stderr bytes.Buffer
	if code := run(nil, io.Discard, &stderr); code != 0 || !strings.Contains(stderr.String(), "run over") {
		t.Errorf("want exit 0 and the run's report, got %d:\n%s", code, stderr.String())
	}
}

func TestRunRejectsABadAddress(t *testing.T) {
	t.Setenv("NOMAD_ADDR", "://nowhere")
	var stderr bytes.Buffer
	if code := run(nil, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), "cannot configure the Nomad client") {
		t.Errorf("want exit 1 and the error, got %d:\n%s", code, stderr.String())
	}
}

func TestRunFailsWhenNomadDoes(t *testing.T) {
	nomad(t, true)
	var stderr bytes.Buffer
	if code := run(nil, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), "run failed") {
		t.Errorf("want exit 1 and the error, got %d:\n%s", code, stderr.String())
	}
}

func TestRunIgnoresNomadNamespaceEnv(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ns := r.URL.Query().Get("namespace"); ns == "task-ns" {
			t.Errorf("%s %s leaked NOMAD_NAMESPACE=%q", r.Method, r.URL.Path, ns)
		}
		io.WriteString(w, "[]")
	}))
	t.Cleanup(srv.Close)
	for _, v := range []string{"NOMAD_TOKEN", "NOMAD_REGION", "NOMAD_HTTP_AUTH", "NOMAD_CACERT", "NOMAD_CAPATH", "NOMAD_CLIENT_CERT", "NOMAD_CLIENT_KEY", "NOMAD_TLS_SERVER_NAME", "NOMAD_SKIP_VERIFY"} {
		t.Setenv(v, "")
	}
	t.Setenv("NOMAD_ADDR", srv.URL)
	t.Setenv("NOMAD_NAMESPACE", "task-ns")
	if code := run(nil, io.Discard, io.Discard); code != 0 {
		t.Fatalf("want exit 0, got %d", code)
	}
}
