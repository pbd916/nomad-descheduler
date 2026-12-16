# Runs nomad-descheduler every ten minutes. It reaches Nomad through the
# Task API socket, with its workload identity, so it needs no token. Attach
# the policy to the job once:
#
#   nomad acl policy apply -namespace default -job nomad-descheduler \
#     nomad-descheduler deploy/policy.hcl
#
# The binary is expected on the clients, at /usr/local/bin/nomad-descheduler:
# build it, or take it from a release.
job "nomad-descheduler" {
  type = "batch"

  periodic {
    crons            = ["*/10 * * * *"]
    prohibit_overlap = true
  }

  group "descheduler" {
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
