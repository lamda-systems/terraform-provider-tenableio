# Settings on a scan itself, rather than on a template it uses. As in the other
# stacks, the second plan being empty is the assertion that matters. Importing
# each scan and planning again covers the read-back of its configuration.

terraform {
  required_providers {
    tenableio = {
      source = "registry.terraform.io/lamda-systems/tenableio"
    }
  }
}

provider "tenableio" {}

data "tenableio_scan_template_tenable" "advanced" {
  name = "advanced"
}

data "tenableio_scan_template_tenable" "agent" {
  name = "agent_advanced"
}

resource "tenableio_agent_group" "linux" {
  name = "qa-scan-agents"
}

# webcrawl_max_depth is never reported back while scan_webapps is off.
resource "tenableio_scan" "network" {
  template_uuid            = data.tenableio_scan_template_tenable.advanced.uuid
  name                     = "qa-network-settings"
  description              = "Settings on the scan"
  text_targets             = "192.0.2.0/24"
  target_groups            = [2, 8]
  use_tag_rules_as_targets = 0
  include_aggregate        = false
  sms                      = "555-555-5555"
  filter_type              = "and"
  filters                  = [{ filter = "plugin_id", quality = "eq", value = "211637" }]

  acls = [
    { type = "default", permissions = 0 },
    { type = "group", permissions = 16, name = "Analysts", id = 1 },
    { type = "user", permissions = 128, name = "terraform@example.com", id = 2 },
  ]

  discovery {
    ping_the_remote_host = false
    icmp_ping_retries    = 3
    portscan_range       = "1-1024"
  }

  assessment {
    webcrawl_max_depth = 4
  }

  advanced {
    max_compliance_check_timeout = 600
  }
}

resource "tenableio_scan" "agent" {
  template_uuid          = data.tenableio_scan_template_tenable.agent.uuid
  name                   = "qa-agent-settings"
  agent_group_id         = [tenableio_agent_group.linux.uuid]
  agent_scan_launch_type = "triggered"
  launch_now             = false

  triggers = [
    { type = "periodic", periodic_hourly_interval = 24 },
    { type = "file-exists", filename = "scan-me" },
  ]

  agent {
    staggered_start_mins = 30
  }
}

resource "tenableio_scan" "routed" {
  template_uuid       = data.tenableio_scan_template_tenable.advanced.uuid
  name                = "qa-auto-routed"
  text_targets        = "10.0.0.0/24"
  target_network_uuid = "00000000-0000-0000-0000-000000000000"
}

# Neither a scanner nor a folder: Tenable.io picks both, and that must not show
# up as a change.
resource "tenableio_scan" "minimal" {
  template_uuid = data.tenableio_scan_template_tenable.advanced.uuid
  name          = "qa-minimal-scan"
  text_targets  = "10.0.1.0/24"
}

# try() because an import evaluates the outputs before the first apply has put
# back the settings an import cannot read.
output "network_portscan_range" {
  value = try(tenableio_scan.network.discovery.portscan_range, null)
}

output "network_webcrawl_max_depth" {
  value = try(tenableio_scan.network.assessment.webcrawl_max_depth, null)
}

output "agent_staggered_start_mins" {
  value = try(tenableio_scan.agent.agent.staggered_start_mins, null)
}

output "routed_has_no_scanner" {
  value = tenableio_scan.routed.scanner_id == null
}

output "minimal_tracks_no_settings" {
  value = tenableio_scan.minimal.discovery == null
}
