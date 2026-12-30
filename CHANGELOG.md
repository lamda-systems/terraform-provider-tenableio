# Changelog

All notable changes to the Tenable.io Terraform provider. Releases before
0.7.0 are described only by their git tags and release notes.

## 0.7.0 (Unreleased)

FEATURES:

* **New Data Source:** `tenableio_scan_template_tenable` looks up a
  Tenable-provided scan template by `name` (`advanced`) or `title`
  (`Advanced Network Scan`), so configuration no longer needs to carry template
  uuids. `is_agent` chooses between a network and an agent template that share a
  title.
* **New Data Source:** `tenableio_policy_template_tenable` does the same for the
  policy template list, which is where the base of a user-defined scan template
  comes from.
* **New Data Source:** `tenableio_scan_templates_tenable` and
  `tenableio_policy_templates_tenable` list every template in each list.
* **New Data Source:** `tenableio_scan_template_custom` looks up a user-defined
  scan template (Scan Templates > User Defined in the UI) by `name` or `id`, for
  use as `tenableio_scan.policy_id`. A name shared by two templates fails the
  lookup and lists both with their ids.
* **New Data Source:** `tenableio_scan_templates_custom` lists every
  user-defined scan template.
* **New Resource:** `tenableio_scan_template_custom` manages a user-defined scan
  template, with 171 typed settings in `discovery`, `assessment`, `report`,
  `advanced` and `agent` blocks, and `plugin_family` blocks. Only configured
  settings are sent and tracked. Removing one replaces the template, since
  Tenable.io keeps settings an update leaves out. The plan rejects a uuid from
  the scan template list, a compliance template, and settings documented only
  for the other kind of template (network or agent). A `moved` block migrates a
  `tenableio_policy` without recreating it.

ENHANCEMENTS:

* `tenableio_scan` takes the settings of its template directly, in the same typed
  `discovery`, `assessment`, `report`, `advanced` and `agent` blocks as
  `tenableio_scan_template_custom`. They conflict with `policy_id`. Removing a
  setting never replaces the scan, which would delete its results; the plan warns
  instead.
* `tenableio_scan`: new arguments `agent_group_id`, `agent_scan_launch_type`,
  `triggers`, `target_groups`, `asset_lists`, `target_network_uuid`
  (auto-routing), `tag_targets_ip_selection`, `use_tag_rules_as_targets`,
  `include_aggregate`, `sms`, `filters`, `filter_type`, `acls` and `launch_now`.
* `tenableio_scan` reads the scan's configuration as well as its results. Changes
  made outside Terraform to its settings, `description` and `scan_time_window` are
  detected, and an import includes the description, time window, scanner and every
  setting that differs from the template's default. This needs the Standard role;
  without it, scans work as before.
* `tenableio_agent_group` and `tenableio_agent_groups` export `uuid`, which
  `tenableio_scan.agent_group_id` takes.

DEPRECATIONS:

* `tenableio_policy` is deprecated in favour of `tenableio_scan_template_custom`,
  and will be removed in a future release. Migrate with a `moved` block.
* `tenableio_policies` is deprecated in favour of
  `tenableio_scan_templates_custom`, and will be removed in a future release.
* Terraform shows a deprecation warning wherever either is used, and the provider
  logs one on every operation.

BUG FIXES:

* `tenableio_scan`: an update no longer moves a scan whose configuration leaves out
  `scanner_id` or `folder_id` to the default cloud scanner or the main folder. Both
  now keep the value Tenable.io reports, so removing one from the configuration
  leaves the scan where it is.
* `tenableio_scan`: a scanner reported by uuid, or as `AUTO-ROUTED`, no longer fails
  the refresh.
* `tenableio_policy` read its name, description and metadata from the wrong
  shape. `GET /policies/{id}` nests the settings and carries no metadata, so
  every create failed with "Tenable.io stored name as """. It now reads the
  details for the settings and the policy list for the metadata.
* `tenableio_policy`: changing `template_uuid` now replaces the policy. The API
  ignores it on update, so the change never settled.

NOTES:

* A scan takes its `template_uuid` from the scan list and a policy from the
  policy list. The same template is not guaranteed to have the same uuid in
  both, so use the matching data source rather than reusing one uuid for both.
* Examples no longer hard-code template uuids.
