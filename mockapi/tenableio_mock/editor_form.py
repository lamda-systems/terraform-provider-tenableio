"""The form ``GET /editor/...`` describes settings with.

The editor endpoints do not return settings as an object. They return the form
the UI draws: inputs inside groups and sections, each with an ``id`` (the
setting's API key) and a ``default`` (the stored value, or for a template the
value it starts from). Inputs that depend on a toggle hang off the toggle's
``yes`` option, and are listed whether or not that option is selected.

That nesting is what this reproduces, as in the documented example. Which tab
an input sits on is not: every template setting is put on the Advanced tab.
"""

from __future__ import annotations

from typing import Any

from .template_settings import AGENT_SETTINGS, DEPENDENT_SETTINGS, NETWORK_SETTINGS


def defined_settings(template: dict[str, Any] | None) -> dict[str, str | int]:
    """The settings a template defines. An unknown one counts as a network template."""
    return AGENT_SETTINGS if template and template["is_agent"] else NETWORK_SETTINGS


def settings_form(basic: dict[str, Any], values: dict[str, Any]) -> dict[str, Any]:
    """Lay out ``values`` as a form, under a Basic tab holding ``basic``."""

    def entry(key: str, value: Any) -> dict[str, Any]:
        return {"type": "checkbox" if value in ("yes", "no") else "entry", "id": key, "default": value}

    inputs = []
    for key, value in values.items():
        if key in DEPENDENT_SETTINGS:
            continue
        item = entry(key, value)
        dependents = [k for k, toggle in DEPENDENT_SETTINGS.items() if toggle == key and k in values]
        if dependents:
            item["type"] = "ui_checkbox"
            item["options"] = [
                {"name": "no", "sections": []},
                {"name": "yes", "sections": [{"inputs": [entry(k, values[k]) for k in dependents]}]},
            ]
        inputs.append(item)

    return {
        "basic": {
            "title": "Basic",
            "inputs": [{"type": "entry", "id": k, "name": k, "default": v} for k, v in basic.items()],
            "groups": [{"title": "Permissions", "name": "permissions", "acls": []}],
            "sections": [],
        },
        "advanced": {
            "title": "Advanced",
            "groups": [{"name": "all", "sections": [{"inputs": inputs}]}],
        },
    }
