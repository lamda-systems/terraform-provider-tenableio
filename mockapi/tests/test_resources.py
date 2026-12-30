"""The non-tag endpoints.

These are covered at the level that matters for a provider: the response
*shape* each verb returns, since several of them differ from one another in
ways that are easy to get wrong.
"""

from __future__ import annotations

import pytest
from fastapi.testclient import TestClient

from conftest import AUTH, make_client
from tenableio_mock.config import OnOmit, ScanEditor

TEMPLATE = "ab4bacd2-05f6-425c-9d79-3ba7478a1d9a"


# -- folders ---------------------------------------------------------------


def test_create_folder_returns_only_the_id(client: TestClient) -> None:
    response = client.post("/folders", json={"name": "Terraform"}, headers=AUTH)
    assert response.status_code == 200
    assert set(response.json()) == {"id"}


def test_folders_are_seeded_with_the_system_pair(client: TestClient) -> None:
    folders = client.get("/folders", headers=AUTH).json()["folders"]
    assert {f["name"] for f in folders} == {"My Scans", "Trash"}
    assert all(f["custom"] == 0 for f in folders)


def test_system_folders_cannot_be_renamed_or_deleted(client: TestClient) -> None:
    folders = client.get("/folders", headers=AUTH).json()["folders"]
    main = next(f for f in folders if f["name"] == "My Scans")
    assert client.put(f"/folders/{main['id']}", json={"name": "x"}, headers=AUTH).status_code == 400
    assert client.delete(f"/folders/{main['id']}", headers=AUTH).status_code == 400


def test_folder_edit_and_delete_return_empty_bodies(client: TestClient) -> None:
    folder_id = client.post("/folders", json={"name": "Terraform"}, headers=AUTH).json()["id"]
    edited = client.put(f"/folders/{folder_id}", json={"name": "Renamed"}, headers=AUTH)
    assert edited.status_code == 200
    assert edited.content == b""

    folders = client.get("/folders", headers=AUTH).json()["folders"]
    assert any(f["name"] == "Renamed" for f in folders)
    assert client.delete(f"/folders/{folder_id}", headers=AUTH).status_code == 200


# -- networks --------------------------------------------------------------


def test_default_network_is_seeded_and_undeletable(client: TestClient) -> None:
    networks = client.get("/networks", headers=AUTH).json()["networks"]
    default = next(n for n in networks if n["is_default"])
    assert client.delete(f"/networks/{default['uuid']}", headers=AUTH).status_code == 400


def test_network_crud(client: TestClient) -> None:
    created = client.post(
        "/networks", json={"name": "Lab", "assets_ttl_days": 30}, headers=AUTH
    )
    assert created.status_code == 200
    network = created.json()
    assert network["assets_ttl_days"] == 30
    assert network["is_default"] is False

    assert client.get(f"/networks/{network['uuid']}", headers=AUTH).status_code == 200

    updated = client.put(
        f"/networks/{network['uuid']}",
        json={"name": "Lab", "description": "updated"},
        headers=AUTH,
    )
    assert updated.json()["description"] == "updated"
    assert client.delete(f"/networks/{network['uuid']}", headers=AUTH).status_code == 200


def test_network_ttl_is_range_checked(client: TestClient) -> None:
    for ttl in (13, 366):
        response = client.post(
            "/networks", json={"name": f"n{ttl}", "assets_ttl_days": ttl}, headers=AUTH
        )
        assert response.status_code == 400


def test_network_defaults_its_ttl_when_omitted(client: TestClient) -> None:
    response = client.post("/networks", json={"name": "Lab"}, headers=AUTH)
    assert response.json()["assets_ttl_days"] == 180


# -- exclusions ------------------------------------------------------------


def test_exclusion_crud(client: TestClient) -> None:
    created = client.post(
        "/exclusions",
        json={
            "name": "Maintenance",
            "members": "10.0.0.0/24",
            "schedule": {"enabled": True, "timezone": "Etc/UTC"},
        },
        headers=AUTH,
    )
    assert created.status_code == 200
    exclusion = created.json()
    assert exclusion["schedule"]["enabled"] is True
    assert exclusion["schedule"]["timezone"] == "Etc/UTC"

    assert client.get(f"/exclusions/{exclusion['id']}", headers=AUTH).status_code == 200
    updated = client.put(
        f"/exclusions/{exclusion['id']}",
        json={"name": "Maintenance", "members": "10.0.1.0/24"},
        headers=AUTH,
    )
    assert updated.json()["members"] == "10.0.1.0/24"
    assert client.delete(f"/exclusions/{exclusion['id']}", headers=AUTH).status_code == 200


def test_exclusion_without_a_schedule_still_reports_one(client: TestClient) -> None:
    response = client.post(
        "/exclusions", json={"name": "One-off", "members": "10.0.0.1"}, headers=AUTH
    )
    assert response.json()["schedule"] == {"enabled": False}


def test_exclusion_rejects_an_unknown_network(client: TestClient) -> None:
    response = client.post(
        "/exclusions",
        json={"name": "x", "members": "10.0.0.1", "network_id": "nope"},
        headers=AUTH,
    )
    assert response.status_code == 400


# -- agent groups ----------------------------------------------------------


def test_agent_group_crud(client: TestClient) -> None:
    created = client.post("/scanners/null/agent-groups", json={"name": "Linux"}, headers=AUTH)
    assert created.status_code == 200
    group = created.json()

    assert client.get(f"/scanners/null/agent-groups/{group['id']}", headers=AUTH).status_code == 200
    assert client.get("/scanners/null/agent-groups", headers=AUTH).json()["groups"]

    duplicate = client.post("/scanners/null/agent-groups", json={"name": "Linux"}, headers=AUTH)
    assert duplicate.status_code == 400

    assert client.delete(f"/scanners/null/agent-groups/{group['id']}", headers=AUTH).status_code == 200


def test_agent_group_path_does_not_shadow_scanner_lookup(client: TestClient) -> None:
    """/scanners/null/agent-groups and /scanners/{id} must not collide."""
    assert client.get("/scanners/null/agent-groups", headers=AUTH).status_code == 200
    assert client.get("/scanners/100001", headers=AUTH).status_code == 200


# -- scanners --------------------------------------------------------------


def test_scanners_are_seeded_and_read_only(client: TestClient) -> None:
    scanners = client.get("/scanners", headers=AUTH).json()["scanners"]
    assert len(scanners) == 2
    assert client.get("/scanners/100001", headers=AUTH).json()["name"] == "US Cloud Scanner"
    assert client.get("/scanners/999", headers=AUTH).status_code == 404


# -- policies --------------------------------------------------------------
# Template-specific behaviour (settings, plugins, the details shape) lives in
# test_policies.py; these pin the response shape of each verb.


def _policy_template(client: TestClient, name: str = "advanced") -> str:
    templates = client.get("/editor/policy/templates", headers=AUTH).json()["templates"]
    return next(t["uuid"] for t in templates if t["name"] == name)


def test_policy_create_returns_the_narrow_shape(client: TestClient) -> None:
    response = client.post(
        "/policies",
        json={"uuid": _policy_template(client), "settings": {"name": "Baseline"}},
        headers=AUTH,
    )
    assert response.status_code == 200
    assert set(response.json()) == {"policy_id", "policy_name"}


def test_policy_update_returns_an_empty_body(client: TestClient) -> None:
    policy_id = client.post(
        "/policies", json={"uuid": _policy_template(client), "settings": {"name": "Baseline"}}, headers=AUTH
    ).json()["policy_id"]

    updated = client.put(
        f"/policies/{policy_id}", json={"settings": {"name": "Renamed"}}, headers=AUTH
    )
    assert updated.status_code == 200
    assert updated.content == b""
    assert client.get(f"/policies/{policy_id}", headers=AUTH).json()["settings"]["name"] == "Renamed"


def test_policy_list_carries_the_documented_fields(client: TestClient) -> None:
    template = _policy_template(client)
    for name, visibility in (("Private", "private"), ("Shared", "shared")):
        client.post(
            "/policies",
            json={"uuid": template, "settings": {"name": name, "visibility": visibility}},
            headers=AUTH,
        )

    policies = client.get("/policies", headers=AUTH).json()["policies"]
    assert {p["name"]: p["shared"] for p in policies} == {"Private": 0, "Shared": 1}
    assert all(p["template_uuid"] == template for p in policies)
    assert set(policies[0]) == {
        "id", "template_uuid", "name", "description", "owner", "owner_id", "visibility", "shared",
        "user_permissions", "creation_date", "last_modification_date", "no_target",
    }


def test_policy_visibility_is_validated(client: TestClient) -> None:
    response = client.post(
        "/policies",
        json={"uuid": _policy_template(client), "settings": {"name": "x", "visibility": "everyone"}},
        headers=AUTH,
    )
    assert response.status_code == 400


# -- scans -----------------------------------------------------------------


def make_scan(client: TestClient, **settings) -> dict:
    payload = {"name": "Nightly", "text_targets": "10.0.0.0/24", "enabled": True}
    payload.update(settings)
    response = client.post("/scans", json={"uuid": TEMPLATE, "settings": payload}, headers=AUTH)
    assert response.status_code == 200, response.text
    return response.json()["scan"]


def test_scan_create_wraps_the_detail_shape(client: TestClient) -> None:
    scan = make_scan(client)
    assert scan["text_targets"] == "10.0.0.0/24"
    assert scan["emails"] == ""
    assert scan["id"]


def test_scan_get_returns_the_renamed_info_shape(client: TestClient) -> None:
    """GET renames half the keys relative to POST. Both must be reproduced."""
    scan = make_scan(client, emails="ops@example.com")
    info = client.get(f"/scans/{scan['id']}", headers=AUTH).json()["info"]

    assert info["object_id"] == scan["id"]
    assert info["targets"] == "10.0.0.0/24"
    assert info["notification_email_address"] == "ops@example.com"
    assert info["scan_type"] == scan["type"]
    # The scanner's name, not the template, and its uuid, not its id. This scan
    # asked for no scanner, so it got the default one.
    assert info["scanner_name"] == "US Cloud Scanner"
    assert info["scanner_id"] == client.get("/scanners/100001", headers=AUTH).json()["uuid"]
    assert TEMPLATE not in info.values()
    # The POST spellings must be absent, or a provider could read the wrong key.
    assert "id" not in info
    assert "text_targets" not in info
    assert "emails" not in info


def test_scan_get_does_not_report_the_submitted_settings(client: TestClient) -> None:
    """What the create response echoes is missing from the details one.

    Live Tenable.io omits all of these, so anything that reads them back from
    this endpoint sees nothing -- not an empty value, *nothing*. The mock
    including them is what let two provider bugs reach production: a described
    scan read back as wiped, and a configured scan_time_window re-proposed on
    every plan.
    """
    scan = make_scan(client, description="daily scan on test devices", scan_time_window=180)
    assert scan["description"] == "daily scan on test devices"
    assert scan["scan_time_window"] == 180
    assert scan["creation_date"]

    info = client.get(f"/scans/{scan['id']}", headers=AUTH).json()["info"]
    for absent in ("description", "scan_time_window", "creation_date", "last_modification_date"):
        assert absent not in info, absent
    # What it does report stays reported: the bug was never "return less".
    assert info["status"] == scan["status"]
    assert info["launch"] == scan["launch"]
    assert info["enabled"] == scan["enabled"]


def test_scan_details_settings_quirk_reports_them(client_describing_scans: TestClient) -> None:
    scan = make_scan(
        client_describing_scans, description="daily scan on test devices", scan_time_window=180
    )
    info = client_describing_scans.get(f"/scans/{scan['id']}", headers=AUTH).json()["info"]
    assert info["description"] == "daily scan on test devices"
    assert info["scan_time_window"] == 180
    assert info["creation_date"] == scan["creation_date"]
    assert info["last_modification_date"] == scan["last_modification_date"]


def test_scan_list_carries_the_template_and_schedule_uuid(client: TestClient) -> None:
    scan = make_scan(client, scanner_id=100001)
    listed = client.get("/scans", headers=AUTH).json()["scans"][0]
    assert listed["wizard_uuid"] == TEMPLATE

    # The id and the schedule_uuid address a scan; its uuid does not.
    for ref in (scan["id"], listed["schedule_uuid"]):
        info = client.get(f"/scans/{ref}", headers=AUTH).json()["info"]
        assert info["object_id"] == scan["id"]
        assert info["scanner_name"] == "US Cloud Scanner"
    assert client.get(f"/scans/{listed['uuid']}", headers=AUTH).status_code == 404


@pytest.mark.parametrize(
    ("path", "body"),
    [
        ("/exclusions", {"name": "Window", "members": "10.0.0.1"}),
        ("/scanners/null/agent-groups", {"name": "Linux"}),
    ],
)
def test_id_and_uuid_address_the_same_object(client: TestClient, path: str, body: dict) -> None:
    created = client.post(path, json=body, headers=AUTH).json()
    by_uuid = client.get(f"{path}/{created['uuid']}", headers=AUTH)
    assert by_uuid.json() == client.get(f"{path}/{created['id']}", headers=AUTH).json()
    assert client.get(f"{path}/{created['uuid'][:-1]}f", headers=AUTH).status_code == 404
    assert client.delete(f"{path}/{created['uuid']}", headers=AUTH).status_code == 200
    assert client.get(f"{path}/{created['id']}", headers=AUTH).status_code == 404


def test_scan_list_filters_by_folder(client: TestClient) -> None:
    folder_id = client.post("/folders", json={"name": "Terraform"}, headers=AUTH).json()["id"]
    make_scan(client, name="In folder", folder_id=folder_id)
    make_scan(client, name="Elsewhere")

    everything = client.get("/scans", headers=AUTH).json()["scans"]
    assert len(everything) == 2

    filtered = client.get(f"/scans?folder_id={folder_id}", headers=AUTH).json()["scans"]
    assert [s["name"] for s in filtered] == ["In folder"]


def test_scan_update_returns_an_empty_body(client: TestClient) -> None:
    scan = make_scan(client)
    updated = client.put(
        f"/scans/{scan['id']}",
        json={"settings": {"name": "Renamed", "enabled": False}},
        headers=AUTH,
    )
    assert updated.status_code == 200
    assert updated.content == b""
    assert client.get(f"/scans/{scan['id']}", headers=AUTH).json()["info"]["name"] == "Renamed"


def test_scan_update_echo_quirk_returns_the_bare_object(
    client_echoing_scan_updates: TestClient,
) -> None:
    """The documented update response, and the only one that reports description.

    Bare, not wrapped in ``"scan"``: the create response wraps, this one does
    not, and a provider that assumes one shape for both reads nothing back.
    """
    scan = make_scan(client_echoing_scan_updates, description="first")
    updated = client_echoing_scan_updates.put(
        f"/scans/{scan['id']}",
        json={"settings": {"name": "Renamed", "description": "second", "enabled": False}},
        headers=AUTH,
    )
    assert updated.status_code == 200

    body = updated.json()
    assert "scan" not in body
    assert body["id"] == scan["id"]
    assert body["name"] == "Renamed"
    assert body["description"] == "second"


def test_scan_rejects_dangling_references(client: TestClient) -> None:
    for field, value in (("folder_id", 999), ("scanner_id", 999), ("policy_id", 999)):
        response = client.post(
            "/scans",
            json={"uuid": TEMPLATE, "settings": {"name": "x", field: value}},
            headers=AUTH,
        )
        assert response.status_code == 400, field
        assert response.json()["code"] == "not_found"


def test_scan_launch_is_validated(client: TestClient) -> None:
    response = client.post(
        "/scans",
        json={"uuid": TEMPLATE, "settings": {"name": "x", "launch": "HOURLY"}},
        headers=AUTH,
    )
    assert response.status_code == 400


def test_scan_delete(client: TestClient) -> None:
    scan = make_scan(client)
    assert client.delete(f"/scans/{scan['id']}", headers=AUTH).status_code == 200
    assert client.get(f"/scans/{scan['id']}", headers=AUTH).status_code == 404


def _config(client: TestClient, scan_id: int) -> dict:
    """The editor form of a scan, flattened to ``{id: default}``."""
    response = client.get(f"/editor/scan/{scan_id}", headers=AUTH)
    assert response.status_code == 200, response.text
    found: dict = {}

    def walk(node) -> None:
        if isinstance(node, list):
            for item in node:
                walk(item)
        elif isinstance(node, dict):
            if "id" in node and "default" in node:
                found[node["id"]] = node["default"]
            for child in node.values():
                walk(child)

    walk(response.json()["settings"])
    return found


def test_scan_settings_are_reported_only_by_the_editor(client: TestClient) -> None:
    scan = make_scan(client, portscan_range="1-1024", not_a_setting="x", target_groups=[2, 8])
    info = client.get(f"/scans/{scan['id']}", headers=AUTH).json()["info"]
    assert "portscan_range" not in scan and "portscan_range" not in info

    config = _config(client, scan["id"])
    assert config["portscan_range"] == "1-1024"
    assert config["target_groups"] == [2, 8]
    assert "not_a_setting" not in config


def test_editor_nests_dependent_settings_under_their_toggle(client: TestClient) -> None:
    scan = make_scan(client)
    form = client.get(f"/editor/scan/{scan['id']}", headers=AUTH).json()["settings"]
    inputs = form["advanced"]["groups"][0]["sections"][0]["inputs"]
    toggle = next(i for i in inputs if i["id"] == "scan_webapps")
    nested = next(o for o in toggle["options"] if o["name"] == "yes")["sections"][0]["inputs"]
    assert "webcrawl_max_depth" in {i["id"] for i in nested}
    assert "webcrawl_max_depth" not in {i["id"] for i in inputs}


@pytest.mark.parametrize(("policy", "expected"), [(OnOmit.CLEARS, "default"), (OnOmit.PRESERVES, "1-1024")])
def test_scan_update_omitting_a_setting(policy: OnOmit, expected: str) -> None:
    client = make_client(on_omitted_scan_settings=policy)
    scan = make_scan(client, portscan_range="1-1024")
    client.put(f"/scans/{scan['id']}", json={"settings": {"name": "x"}}, headers=AUTH)
    assert _config(client, scan["id"])["portscan_range"] == expected


def test_scan_update_omitting_the_scanner_moves_it_to_the_default(client: TestClient) -> None:
    folder_id = client.post("/folders", json={"name": "Terraform"}, headers=AUTH).json()["id"]
    scan = make_scan(client, scanner_id=100002, folder_id=folder_id)
    client.put(f"/scans/{scan['id']}", json={"settings": {"name": "x"}}, headers=AUTH)
    info = client.get(f"/scans/{scan['id']}", headers=AUTH).json()["info"]
    assert info["scanner_name"] == "US Cloud Scanner"
    assert info["folder_id"] != folder_id


def test_auto_routed_scan_needs_a_network(client: TestClient) -> None:
    settings = {"name": "x", "scanner_id": "AUTO-ROUTED"}
    body = {"uuid": TEMPLATE, "settings": settings}
    assert client.post("/scans", json=body, headers=AUTH).status_code == 400
    settings["target_network_uuid"] = "00000000-0000-0000-0000-000000000000"
    scan = client.post("/scans", json=body, headers=AUTH).json()["scan"]
    info = client.get(f"/scans/{scan['id']}", headers=AUTH).json()["info"]
    assert info["scanner_id"] == "AUTO-ROUTED"


def test_scan_editor_can_be_forbidden() -> None:
    client = make_client(scan_editor=ScanEditor.FORBIDDEN)
    scan = make_scan(client)
    assert client.get(f"/editor/scan/{scan['id']}", headers=AUTH).status_code == 403
    assert client.get(f"/scans/{scan['id']}", headers=AUTH).status_code == 200


# -- workbenches -----------------------------------------------------------


def test_assets_are_seeded(client: TestClient) -> None:
    assets = client.get("/workbenches/assets", headers=AUTH).json()["assets"]
    assert len(assets) == 2


def test_asset_info_is_wrapped(client: TestClient) -> None:
    asset_id = client.get("/workbenches/assets", headers=AUTH).json()["assets"][0]["id"]
    info = client.get(f"/workbenches/assets/{asset_id}/info", headers=AUTH).json()["info"]
    assert info["id"] == asset_id
    assert "counts" in info


def test_asset_filters_are_applied(client: TestClient) -> None:
    response = client.get(
        "/workbenches/assets?filter.0.filter=ipv4&filter.0.quality=eq&filter.0.value=10.0.1.10",
        headers=AUTH,
    )
    assets = response.json()["assets"]
    assert [a["ipv4"] for a in assets] == [["10.0.1.10"]]


def test_unknown_asset_is_404(client: TestClient) -> None:
    assert client.get("/workbenches/assets/nope/info", headers=AUTH).status_code == 404


# -- asset tag filter catalogue --------------------------------------------


def test_asset_tag_filters_expose_operators_and_controls(client: TestClient) -> None:
    filters = client.get("/tags/assets/filters", headers=AUTH).json()["filters"]
    by_name = {f["name"]: f for f in filters}

    assert "eq" in by_name["ipv4"]["operators"]
    assert by_name["ipv4"]["control"]["type"] == "entry"
    assert by_name["ipv4"]["control"]["regex"]

    dropdown = by_name["asset_class"]["control"]
    assert dropdown["type"] == "dropdown"
    # Options are {name, value} objects, not bare strings.
    assert all(set(entry) == {"name", "value"} for entry in dropdown["list"])
