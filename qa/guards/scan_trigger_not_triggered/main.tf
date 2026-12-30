# Must be rejected: triggers only apply to a scan launched by triggers.
terraform {
  required_providers {
    tenableio = {
      source = "registry.terraform.io/lamda-systems/tenableio"
    }
  }
}

resource "tenableio_scan" "bad" {
  template_uuid          = "agent"
  name                   = "scheduled"
  agent_scan_launch_type = "scheduled"
  triggers               = [{ type = "periodic", periodic_hourly_interval = 24 }]
}
