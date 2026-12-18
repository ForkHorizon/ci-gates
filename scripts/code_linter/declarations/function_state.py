"""Mutable state of one brace-function scan, shared by the scanner and the trackers it calls."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass, field

from ..config.model import FunctionBlock


@dataclass
class FunctionScanState:
    detect_function: Callable[..., str | None]
    count_params: Callable[..., int]
    results: list[tuple[str, int, int, int]] = field(default_factory=list)
    active: list[FunctionBlock] = field(default_factory=list)
    pending: tuple[str, int, int, bool] | None = None
    pending_signature: list[str] = field(default_factory=list)
    brace_depth: int = 0
    type_scopes: list[tuple[int, str]] = field(default_factory=list)
    method_scopes: list[int] = field(default_factory=list)
    csharp_candidate: list[str] = field(default_factory=list)
    csharp_candidate_start: int = 0
    swift_candidate: list[str] = field(default_factory=list)
    swift_candidate_start: int = 0
    swift_candidate_parent_depth: int = 0
    swift_candidate_open: bool = False
    swift_type_scopes: list[tuple[int, str]] = field(default_factory=list)
    objective_c_candidate: list[str] = field(default_factory=list)
    objective_c_candidate_start: int = 0
    javascript_candidate: list[str] = field(default_factory=list)
    javascript_candidate_start: int = 0
    javascript_type_candidate: list[str] = field(default_factory=list)
    javascript_declaration_scopes: list[int] = field(default_factory=list)
    result_positions: list[tuple[int, int]] = field(default_factory=list)
    active_columns: dict[int, int] = field(default_factory=dict)
    current_source_column: int = 0
