data "tenableio_scan_template_tenable" "basic" {
  title = "Basic Network Scan"
}

data "tenableio_scan_template_tenable" "advanced" {
  title = "Advanced Network Scan"
}

# On-demand scan targeting specific IPs
resource "tenableio_scan" "assessment" {
  template_uuid = data.tenableio_scan_template_tenable.basic.uuid
  name          = "central-region-assets"
  text_targets  = "192.0.2.1-192.0.2.255"
  emails        = "[email protected]"
}

# Recurring weekly scan using a custom policy
resource "tenableio_scan" "weekly" {
  template_uuid    = data.tenableio_scan_template_tenable.advanced.uuid
  name             = "western-region-weekly"
  text_targets     = "10.0.0.0/24"
  policy_id        = tenableio_scan_template_custom.internal.id
  enabled          = true
  launch           = "WEEKLY"
  starttime        = "20240101T130000"
  rrules           = "FREQ=WEEKLY;INTERVAL=1;BYDAY=MO"
  timezone         = "US/Mountain"
  scan_time_window = 180
}

# Settings on the scan itself, for a scan that does not share them with others
resource "tenableio_scan" "tuned" {
  template_uuid = data.tenableio_scan_template_tenable.advanced.uuid
  name          = "dmz-tuned"
  target_groups = [12]

  discovery {
    ping_the_remote_host = true
    portscan_range       = "1-65535"
  }

  assessment {
    thorough_tests = true
  }

  advanced {
    safe_checks        = true
    max_hosts_per_scan = 30
  }
}

# Agent scan of an agent group
data "tenableio_scan_template_tenable" "agent" {
  title = "Basic Agent Scan"
}

resource "tenableio_agent_group" "linux" {
  name = "linux-servers"
}

resource "tenableio_scan" "agents" {
  template_uuid          = data.tenableio_scan_template_tenable.agent.uuid
  name                   = "linux-agents"
  agent_group_id         = [tenableio_agent_group.linux.uuid]
  agent_scan_launch_type = "triggered"
  triggers               = [{ type = "periodic", periodic_hourly_interval = 24 }]
}
