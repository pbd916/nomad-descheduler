# What nomad-descheduler needs: to read nodes, jobs, deployments and
# allocations, and to stop the allocations it moves. Without
# alloc-lifecycle, it can only run with -dry-run.
namespace "*" {
  capabilities = ["read-job", "alloc-lifecycle"]
}

node {
  policy = "read"
}
