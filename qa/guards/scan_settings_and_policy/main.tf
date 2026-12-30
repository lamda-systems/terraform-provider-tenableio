# Must be rejected: the docs do not say whether the scan's own settings or the
# template's would win.
terraform {
  required_providers {
    tenableio = {
      source = "registry.terraform.io/lamda-systems/tenableio"
    }
  }
}

resource "tenableio_scan" "bad" {
  template_uuid = "advanced"
  name          = "conflict"
  policy_id     = 4

  discovery {
    udp_ping = true
  }
}
