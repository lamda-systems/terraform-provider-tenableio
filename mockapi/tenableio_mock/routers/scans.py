"""Scans.

The read and write shapes diverge more here than anywhere else outside tags,
and the divergence is faithful:

* ``POST /scans`` returns the new scan wrapped as ``{"scan": {...}}``.
* ``GET /scans/{id}`` returns ``{"info": {...}}`` -- a *different* object whose
  keys are renamed: the identifier is ``object_id`` rather than ``id``, the
  target list is ``targets`` rather than ``text_targets``, the recipient list is
  ``notification_email_address`` rather than ``emails``. The template is not
  reported: ``scanner_name`` is the name of the scanner.
* ``GET /scans/{id}`` does **not** report ``description``,
  ``scan_time_window``, ``creation_date`` or ``last_modification_date``. It
  describes a scan result rather than the settings that were submitted, and the
  documented ``info`` schema carries neither those settings nor the audit
  timestamps. The mock used to include them all; that courtesy hid two
  production bugs, because a provider can read state back from this endpoint,
  find ``""`` or ``0``, and conclude the value was wiped -- which then either
  fails the apply or re-proposes the configured value on every plan.
  ``MOCK_SCAN_DETAILS_SETTINGS=report`` gets the forgiving shape back.
* ``GET /scans`` returns a slimmer list item again, and is the only response
  that carries the template, as ``template_uuid`` and ``wizard_uuid``.
* ``{id}`` is the numeric id or the ``schedule_uuid``. The scan's ``uuid`` is a
  different value and is not accepted.
* ``PUT /scans/{id}`` returns an empty body by default. With
  ``MOCK_SCAN_UPDATE_ECHO=object`` it returns the scan object *bare* -- the
  documented shape, and notably not wrapped in ``"scan"`` the way the create
  response is. That echo is the only place an update's description comes back
  from, so a provider has to verify what it wrote when the body is there and
  accept not being able to when it is not.

Anything that flattens these into one shape is not reproducing the API.
"""

from __future__ import annotations

from typing import Any

from fastapi import APIRouter, Request, Response
from fastapi.responses import JSONResponse

from ..config import DetailsSettings, ScanUpdateEcho
from ..errors import bad_request, not_found
from ..models import ScanCreate, ScanSettings, ScanUpdate
from ..store import Store, unix_seconds
from ._common import find_by_ref, get_settings, get_store, reject_unknown, resolve_on_omit

router = APIRouter(tags=["scans"])

MAX_DESCRIPTION = 3000
LAUNCH_VALUES = {"ON_DEMAND", "DAILY", "WEEKLY", "MONTHLY", "YEARLY"}


def _validate(settings_body: ScanSettings, store: Store) -> None:
    if not settings_body.name or not settings_body.name.strip():
        raise bad_request("The scan name is required.")
    if settings_body.description is not None and len(settings_body.description) > MAX_DESCRIPTION:
        raise bad_request(
            f"The scan description exceeds the maximum length of "
            f"{MAX_DESCRIPTION} characters."
        )
    if settings_body.launch is not None and settings_body.launch not in LAUNCH_VALUES:
        raise bad_request(
            f"launch must be one of: {', '.join(sorted(LAUNCH_VALUES))}."
        )
    if settings_body.folder_id and settings_body.folder_id not in store.folders:
        raise bad_request(
            f"The specified folder {settings_body.folder_id} does not exist.",
            code="not_found",
        )
    if settings_body.scanner_id and settings_body.scanner_id not in store.scanners:
        raise bad_request(
            f"The specified scanner {settings_body.scanner_id} does not exist.",
            code="not_found",
        )
    if settings_body.policy_id and settings_body.policy_id not in store.policies:
        raise bad_request(
            f"The specified policy {settings_body.policy_id} does not exist.",
            code="not_found",
        )


def _find(store: Store, scan_id: str) -> dict[str, Any]:
    scan = find_by_ref(store.scans, scan_id, "schedule_uuid")
    if scan is None:
        raise not_found(f"Scan {scan_id} was not found.")
    return scan


def _detail_payload(scan: dict[str, Any]) -> dict[str, Any]:
    """The shape ``POST /scans`` wraps in ``{"scan": ...}``."""
    return {
        "id": scan["id"],
        "uuid": scan["uuid"],
        "name": scan["name"],
        "description": scan["description"],
        "policy_id": scan["policy_id"],
        "folder_id": scan["folder_id"],
        "scanner_id": scan["scanner_id"],
        "text_targets": scan["text_targets"],
        "starttime": scan["starttime"],
        "rrules": scan["rrules"],
        "timezone": scan["timezone"],
        "emails": scan["emails"],
        "enabled": scan["enabled"],
        "launch": scan["launch"],
        "scan_time_window": scan["scan_time_window"],
        "status": scan["status"],
        "creation_date": scan["creation_date"],
        "last_modification_date": scan["last_modification_date"],
        "type": scan["type"],
    }


def _info_payload(scan: dict[str, Any], store: Store, *, settings: bool = False) -> dict[str, Any]:
    """The renamed shape ``GET /scans/{id}`` wraps in ``{"info": ...}``.

    ``settings`` adds the submitted settings and audit timestamps that live
    Tenable.io leaves out of this response entirely.
    """
    scanner = store.scanners.get(scan["scanner_id"])
    info: dict[str, Any] = {
        "object_id": scan["id"],
        "uuid": scan["uuid"],
        "schedule_uuid": scan["schedule_uuid"],
        "name": scan["name"],
        "policy_id": scan["policy_id"],
        "folder_id": scan["folder_id"],
        "scanner_id": scan["scanner_id"],
        "targets": scan["text_targets"],
        "tag_targets": scan["tag_targets"] or None,
        "starttime": scan["starttime"],
        "rrules": scan["rrules"],
        "timezone": scan["timezone"],
        "notification_email_address": scan["emails"],
        "enabled": scan["enabled"],
        "launch": scan["launch"],
        "status": scan["status"],
        "scan_type": scan["type"],
        "scanner_name": scanner["name"] if scanner else None,
    }
    if settings:
        info["description"] = scan["description"]
        info["scan_time_window"] = scan["scan_time_window"]
        info["creation_date"] = scan["creation_date"]
        info["last_modification_date"] = scan["last_modification_date"]
    return info


def _list_payload(scan: dict[str, Any]) -> dict[str, Any]:
    return {
        "id": scan["id"],
        "uuid": scan["uuid"],
        "schedule_uuid": scan["schedule_uuid"],
        "template_uuid": scan["template_uuid"],
        "wizard_uuid": scan["template_uuid"],
        "name": scan["name"],
        "description": scan["description"],
        "folder_id": scan["folder_id"],
        "type": scan["type"],
        "status": scan["status"],
        "enabled": scan["enabled"],
        "creation_date": scan["creation_date"],
        "last_modification_date": scan["last_modification_date"],
    }


@router.post("/scans")
async def create_scan(body: ScanCreate, request: Request) -> dict[str, Any]:
    store, settings = get_store(request), get_settings(request)
    reject_unknown(body, settings)
    if not body.uuid or not body.uuid.strip():
        raise bad_request("The template uuid is required.")

    with store.lock:
        _validate(body.settings, store)
        stamp = unix_seconds(store.now())
        s = body.settings
        scan = {
            "id": store.next_id(),
            "uuid": store.next_uuid(),
            "schedule_uuid": store.next_uuid(),
            "name": s.name,
            "description": s.description or "",
            "policy_id": s.policy_id or 0,
            "folder_id": s.folder_id or 0,
            "scanner_id": s.scanner_id or 0,
            "text_targets": s.text_targets or "",
            "tag_targets": s.tag_targets or [],
            "starttime": s.starttime or "",
            "rrules": s.rrules or "",
            "timezone": s.timezone or "",
            "emails": s.emails or "",
            "enabled": s.enabled,
            "launch": s.launch or "ON_DEMAND",
            "scan_time_window": s.scan_time_window or 0,
            "status": "empty",
            "creation_date": stamp,
            "last_modification_date": stamp,
            "type": "public",
            "template_uuid": body.uuid,
        }
        store.scans[scan["id"]] = scan
        return {"scan": _detail_payload(scan)}


@router.get("/scans")
async def list_scans(request: Request, folder_id: int | None = None) -> dict[str, Any]:
    store = get_store(request)
    with store.lock:
        scans = list(store.scans.values())
        if folder_id is not None:
            scans = [s for s in scans if s["folder_id"] == folder_id]
        return {"scans": [_list_payload(s) for s in scans]}


@router.get("/scans/{scan_id}")
async def get_scan(scan_id: str, request: Request) -> dict[str, Any]:
    store, settings = get_store(request), get_settings(request)
    with store.lock:
        return {
            "info": _info_payload(
                _find(store, scan_id),
                store,
                settings=settings.quirks.scan_details_settings is DetailsSettings.REPORT,
            )
        }


@router.put("/scans/{scan_id}")
async def update_scan(scan_id: str, body: ScanUpdate, request: Request) -> Response:
    store, settings = get_store(request), get_settings(request)
    reject_unknown(body, settings)

    with store.lock:
        scan = _find(store, scan_id)
        _validate(body.settings, store)
        s = body.settings

        scan["name"] = s.name
        scan["description"] = resolve_on_omit(
            s, "description", scan["description"], settings.quirks.on_omitted_description
        )
        scan["enabled"] = s.enabled
        for field, key in (
            ("policy_id", "policy_id"),
            ("folder_id", "folder_id"),
            ("scanner_id", "scanner_id"),
            ("text_targets", "text_targets"),
            ("tag_targets", "tag_targets"),
            ("starttime", "starttime"),
            ("rrules", "rrules"),
            ("timezone", "timezone"),
            ("emails", "emails"),
            ("launch", "launch"),
            ("scan_time_window", "scan_time_window"),
        ):
            value = getattr(s, field)
            if value is not None:
                scan[key] = value
        if body.uuid:
            scan["template_uuid"] = body.uuid
        scan["last_modification_date"] = unix_seconds(store.now())

        if settings.quirks.scan_update_echo is ScanUpdateEcho.OBJECT:
            # Bare, not wrapped in "scan": the update response and the create
            # response disagree about that in the docs, and reproducing only the
            # create shape would let a provider hard-code the wrong one.
            return JSONResponse(_detail_payload(scan))
    return Response(status_code=200)


@router.delete("/scans/{scan_id}")
async def delete_scan(scan_id: str, request: Request) -> Response:
    store = get_store(request)
    with store.lock:
        del store.scans[_find(store, scan_id)["id"]]
    return Response(status_code=200)
