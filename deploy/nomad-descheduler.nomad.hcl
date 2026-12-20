# Runs nomad-descheduler every ten minutes. It reaches Nomad through the
# Task API socket, with its workload identity, so it needs no token. Create
# its namespace and attach the policy to the job once:
#
#   nomad namespace apply nomad-descheduler
#   nomad acl policy apply -namespace nomad-descheduler -job nomad-descheduler \
#     nomad-descheduler deploy/policy.hcl
#
# The binary is expected on the clients, at /usr/local/bin/nomad-descheduler:
# build it, or take it from a release.
job "nomad-descheduler" {
  # Nomad gives the policy to any job of this name in this namespace, so only
  # the operators may submit jobs here.
  namespace = "nomad-descheduler"
  type      = "batch"

  periodic {
    crons            = ["*/10 * * * *"]
    prohibit_overlap = true
  }

  group "descheduler" {
    # A failed run stops on purpose so it does not churn a troubled cluster;
    # wait for the next periodic tick instead of retrying immediately.
    restart {
      attempts = 0
      mode     = "fail"
    }

    reschedule {
      attempts  = 0
      unlimited = false
    }

    task "descheduler" {
      driver = "exec"

      config {
        command = "/usr/local/bin/nomad-descheduler"
        # Set to false once its logs show moves you agree with.
        args = ["-dry-run=true"]
      }

      identity {
        env = true
      }

      env {
        NOMAD_ADDR = "unix://${NOMAD_SECRETS_DIR}/api.sock"
      }

      resources {
        cpu    = 50
        memory = 64
      }
    }
  }
}
