"""Field validators and the error type shared by the manifest loader and its check resolver.

Keep this module free of imports from the other manifest files: it is what both of them stand on.
"""

from __future__ import annotations

import re
from pathlib import Path
from typing import Any

try:
    from ci_policy.ci_scope_check_catalog import CheckDefinition
except ModuleNotFoundError:  # Imported as scripts.ci_scope_manifest_fields by tests and tools.
    from .ci_scope_check_catalog import CheckDefinition


EVENTS = frozenset({"pull_request", "push", "merge_group", "workflow_dispatch", "schedule", "local"})
CHECK_ID = re.compile(r"[a-z][a-z0-9-]{0,63}\Z")


class ManifestError(ValueError):
    """Raised when a project manifest cannot be trusted or resolved."""


def _error(path: str, message: str) -> ManifestError:
    return ManifestError(f"{path}: {message}")


def _text(value: object, path: str, *, allow_empty: bool = False) -> str:
    if not isinstance(value, str):
        raise _error(path, "must be a string")
    if not allow_empty and not value:
        raise _error(path, "must not be empty")
    if value != value.strip():
        raise _error(path, "must not have leading or trailing whitespace")
    if "\x00" in value:
        raise _error(path, "must not contain NUL")
    return value


def _relative_path(value: object, path: str) -> str:
    value = _text(value, path)
    candidate = Path(value)
    if candidate.is_absolute() or value in {".", ".."} or ".." in candidate.parts:
        raise _error(path, "must be a relative path inside the project")
    return candidate.as_posix()


def _list_of_strings(value: object, path: str, *, nonempty: bool = False) -> tuple[str, ...]:
    if not isinstance(value, list):
        raise _error(path, "must be an array")
    if nonempty and not value:
        raise _error(path, "must not be empty")
    result = tuple(_text(item, f"{path}[{index}]") for index, item in enumerate(value))
    if len(set(result)) != len(result):
        raise _error(path, "must not contain duplicates")
    return result


def _check_path(root: Path, relative: str, path: str, *, directory: bool) -> None:
    root = root.resolve()
    target = (root / relative).resolve(strict=False)
    try:
        target.relative_to(root)
    except ValueError as error:
        raise _error(path, "resolves outside the project root") from error
    if target.exists() and target.is_dir() != directory:
        kind = "directory" if directory else "file"
        raise _error(path, f"must point to a {kind}")


def _validate_params(value: object, definition: CheckDefinition, path: str) -> dict[str, Any]:
    if value is None:
        return {}
    if not isinstance(value, dict):
        raise _error(path, "must be an object")
    if any(not isinstance(key, str) for key in value):
        raise _error(path, "parameter names must be strings")
    unknown = sorted(set(value) - definition.allowed_params)
    if unknown:
        raise _error(path, f"unknown parameter(s): {', '.join(unknown)}")
    return dict(value)
