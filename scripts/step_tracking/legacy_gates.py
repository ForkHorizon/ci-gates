"""Find GitHub Actions workflow files: CI Scope is the only check, so a project must not have any."""

from __future__ import annotations

from pathlib import Path


def legacy_gate_workflows(root: Path) -> list[str]:
    """Every *.yml or *.yaml directly in .github/workflows, whatever it contains (the content is never read)."""
    workflows = root / ".github/workflows"
    # Any case and any file type: on a case-insensitive disk a tracked ci.yml can lie there as CI.YML, or be hidden by
    # a folder of the same name, so a folder named like a workflow counts too.
    patterns = ("*.[yY][mM][lL]", "*.[yY][aA][mM][lL]")
    files = [file for pattern in patterns for file in workflows.glob(pattern)] if workflows.is_dir() else []
    return sorted(f".github/workflows/{file.name}" for file in files)
