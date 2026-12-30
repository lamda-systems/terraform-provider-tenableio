"""Tenable-provided scan templates and scan configurations (read-only).

``GET /editor/{type}/templates`` lists them; ``GET
/editor/{type}/templates/{uuid}`` describes one. A uuid is only found in the
list it came from -- see ``templates`` for why the lists do not share uuids.

``GET /editor/scan/{id}`` describes a scan, and is the only response that
reports the settings it is configured with.
"""

from __future__ import annotations

from typing import Any

from fastapi import APIRouter, Request

from ..config import ScanEditor
from ..editor_form import defined_settings, settings_form
from ..errors import bad_request, forbidden, not_found
from ..templates import TEMPLATE_TYPES, find_template, list_templates, template_details
from ._common import get_settings, get_store

router = APIRouter(tags=["editor"])


def _check_type(template_type: str) -> None:
    if template_type not in TEMPLATE_TYPES:
        raise bad_request(
            f"Invalid template type {template_type!r}; "
            f"expected one of: {', '.join(TEMPLATE_TYPES)}."
        )


@router.get("/editor/{template_type}/templates")
async def list_editor_templates(template_type: str) -> dict[str, Any]:
    _check_type(template_type)
    return {"templates": list_templates(template_type)}


@router.get("/editor/{template_type}/templates/{template_uuid}")
async def get_editor_template(template_type: str, template_uuid: str) -> dict[str, Any]:
    _check_type(template_type)
    entry = find_template(template_type, template_uuid)
    if entry is None:
        raise not_found(f"Template {template_uuid} was not found.")
    return template_details(entry)


@router.get("/editor/scan/{scan_id}")
async def get_scan_configuration(scan_id: int, request: Request) -> dict[str, Any]:
    store, settings = get_store(request), get_settings(request)
    if settings.quirks.scan_editor is ScanEditor.FORBIDDEN:
        raise forbidden("You need the Standard user role to view a scan configuration.")
    with store.lock:
        scan = store.scans.get(scan_id)
        if scan is None:
            raise not_found(f"Scan {scan_id} was not found.")
        template = find_template("scan", scan["template_uuid"])
        # A scan that uses a policy shows the policy's settings.
        policy = store.policies.get(scan["policy_id"])
        values = {
            **defined_settings(template),
            **(policy["settings"] if policy else scan["template_settings"]),
        }
        basic = {
            "name": scan["name"],
            "description": scan["description"] or None,
            "folder_id": scan["folder_id"],
            "scanner_id": "AUTO-ROUTED" if scan["auto_routed"] else store.scanners[scan["scanner_id"]]["uuid"]
            if scan["scanner_id"] in store.scanners else None,
            "scan_time_window": scan["scan_time_window"],
            **scan["options"],
        }
        return {
            "is_was": None,
            "user_permissions": 128,
            "owner": settings.user,
            "title": "Custom Scan",
            "is_agent": template["is_agent"] if template else None,
            "uuid": scan["template_uuid"],
            "name": "custom",
            "settings": settings_form(basic, values),
            "filter_attributes": [],
            "credentials": {},
            "compliance": {},
        }
