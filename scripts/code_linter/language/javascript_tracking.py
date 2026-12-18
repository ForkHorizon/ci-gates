from __future__ import annotations

import re
from collections.abc import Callable
from typing import Protocol

from .javascript_candidates import (
    javascript_arrow_assignment_candidate,
    javascript_assignment_name,
    javascript_candidate_continues,
    javascript_header_candidate,
    javascript_new_method_start,
    javascript_semicolon_fragments,
)
from .javascript_methods import detect_javascript_method
from .javascript_objects import javascript_object_detection_tail
from .javascript_generics import generic_parameter_opening


class JavascriptScanState(Protocol):
    """What this module reads and writes on the scan state; the scanner's state class provides it."""

    active: list
    brace_depth: int
    method_scopes: list[int]
    type_scopes: list[tuple[int, str]]
    pending: tuple[str, int, int, bool] | None
    pending_signature: list[str]
    javascript_candidate: list[str]
    javascript_candidate_start: int
    javascript_type_candidate: list[str]
    javascript_declaration_scopes: list[int]
    detect_function: Callable[..., str | None]
    count_params: Callable[..., int]


def clear_javascript_candidate(state: JavascriptScanState) -> None:
    state.javascript_candidate, state.javascript_candidate_start = [], 0


def javascript_method_body_header(text: str) -> bool:
    return bool(detect_javascript_method(text.rsplit("{", 1)[-1], True))


def javascript_leading_close_fragments(clean: str) -> list[str] | None:
    leading_close = clean.find("}")
    if (
        leading_close >= 0
        and clean[: leading_close + 1].strip() == "}"
        and re.search(r"(?:#?[A-Za-z_$][A-Za-z0-9_$]*|\[[^]]+\])\s*\(", clean[leading_close + 1 :])
    ):
        return [clean[: leading_close + 1], clean[leading_close + 1 :]]
    return None


def javascript_line_fragments(clean: str, allow_continuation: bool = False) -> list[str]:
    fragments = javascript_semicolon_fragments(clean, allow_continuation)
    if len(fragments) > 1:
        return fragments
    leading_fragments = javascript_leading_close_fragments(clean)
    if leading_fragments is not None:
        return leading_fragments
    opening = clean.find("{")
    if opening < 0 or (
        not allow_continuation
        and not re.search(
            r"\bclass\b|\binterface\b|\bnamespace\b|\bexport\s+default\b|\bmodule\.exports\b|"
            r"\b(?:const|let|var)\s+[A-Za-z_$][A-Za-z0-9_$]*\s*=\s*\{|"
            r"\breturn\s*\{|\b[A-Za-z_$][A-Za-z0-9_$]*\s*\(\s*(?:\(\s*)*\{",
            clean,
        )
    ):
        return [clean]
    initial_function = re.search(r"\bfunction\s*\*?\s*[A-Za-z_$][A-Za-z0-9_$]*\s*\([^{}]*\)\s*$", clean[:opening])
    fragments = [clean[: opening + 1]] if initial_function else []
    start, depth, body_depth = (opening + 1 if initial_function else 0), 1, 0
    for index in range(opening + 1, len(clean)):
        char = clean[index]
        if char == "{":
            previous = clean[:index].rstrip()[-1:]
            nested_object = depth > 1 and re.search(
                r"(?:\breturn|[A-Za-z_$][A-Za-z0-9_$]*)\s*\(?\s*$", clean[start:index]
            )
            if nested_object:
                fragments.append(clean[start : index + 1].lstrip(" ,"))
                start, body_depth = index + 1, 0
            if previous in {")", "]"} and (depth == 1 or javascript_method_body_header(clean[start:index])):
                body_depth = depth + 1
            depth += 1
        elif char == "}":
            depth -= 1
            if body_depth and depth == body_depth - 1:
                fragments.append(clean[start : index + 1].lstrip(" ,"))
                start, body_depth = index + 1, 0
        elif char == ";" and depth == 1:
            fragments.append(clean[start : index + 1].lstrip(" ,"))
            start = index + 1
    if not fragments:
        return [clean]
    remainder = clean[start:].lstrip(" ,")
    if remainder.strip():
        fragments.append(remainder)
    return fragments


def javascript_fragments_for_line(clean: str, language: str, method_scopes: list[int]) -> list[str]:
    return (
        [clean]
        if language not in {"javascript", "typescript"}
        else javascript_line_fragments(clean, bool(method_scopes))
    )


def track_split_type_context(state: JavascriptScanState, clean: str) -> None:
    candidate = state.javascript_type_candidate
    if candidate:
        candidate.append(clean)
        if "{" in clean:
            assignment_object = candidate[0].rstrip().endswith("(") and clean.lstrip().startswith("{")
            if assignment_object:
                state.pending, state.pending_signature = None, []
            depth = state.brace_depth + sum(line.count("{") for line in candidate)
            state.method_scopes.append(depth)
            text = " ".join(candidate)
            if re.search(r"\binterface\b|\bdeclare\s+class\b", text):
                state.javascript_declaration_scopes.append(depth)
            state.javascript_type_candidate = []
        elif (
            (candidate[0].rstrip().endswith("(") and not clean.lstrip().startswith("{")) or "}" in clean or ";" in clean
        ):
            state.javascript_type_candidate = []
    elif re.match(
        r"^\s*(?:(?:export|declare|abstract)\s+)*(?:class|interface)\b[^{}]*$|"
        r"^\s*(?:(?:export\s+)?(?:const|let|var)\s+[A-Za-z_$][A-Za-z0-9_$]*\s*=\s*(?:\(\s*)?|"
        r"export\s+default|module\.exports\s*=\s*(?:\(\s*)?|return\s*\(|"
        r"new\s+[A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)?\s*\(|"
        r"[A-Za-z_$][A-Za-z0-9_$]*(?:\.[A-Za-z_$][A-Za-z0-9_$]*)?\s*\()\s*$",
        clean,
    ):
        state.javascript_type_candidate = [clean]


def continue_pending_javascript(state: JavascriptScanState, clean: str, language: str) -> bool:
    if not state.pending:
        return False
    if javascript_new_method_start(clean, "\n".join(state.pending_signature)):
        state.pending = None
        state.pending_signature = []
        return False
    state.pending_signature.append(clean)
    signature = "\n".join(state.pending_signature)
    params = state.count_params(signature, state.pending[0], language)
    state.pending = (*state.pending[:2], params, state.pending[3])
    return True


def javascript_detector(
    state: JavascriptScanState, language: str, enclosing_types: frozenset[str], allow_method_fallback: bool
) -> Callable[[str], str | None]:
    return lambda text: state.detect_function(text, language, enclosing_types, allow_method_fallback)


def javascript_detection_line(clean: str, raw: str | None, detect: Callable[[str], str | None]) -> str:
    source = clean
    if raw and raw != clean:
        raw_detected = detect(raw.strip())
        raw_tail = raw[raw.find("{") + 1 :].lstrip() if "{" in raw else ""
        raw_tail_detected = detect(raw_tail)
        if (raw_detected and (raw_detected[0] in "'\"." or raw_detected[0].isdigit())) or (
            raw_tail_detected and raw_tail_detected[0] in "'\"."
        ):
            source = raw
    detected = detect(source.strip())
    if detected and (detected[0] in "'\"." or detected[0].isdigit()):
        return source
    tail = javascript_object_detection_tail(source, detected, detect)
    if tail is not None:
        return tail
    return source


def javascript_arrow_method(detected: str, clean: str) -> bool:
    arrow = clean.find("=>")
    assignment = clean.find("=")
    return bool(
        (
            detected != "<anonymous>"
            and arrow >= 0
            and assignment >= 0
            and assignment < arrow
            and not re.search(r"\)\s*\{", clean[:assignment])
        )
        or (
            detected != "<anonymous>"
            and "=>" not in clean
            and "function" not in clean
            and re.search(r"\b(?:const|let|var)\s+\w+\s*=", clean)
            and not re.search(r"=\s*\{", clean)
            and not re.search(r"\)\s*\{", clean)
        )
    )


def track_javascript_candidate(
    state: JavascriptScanState,
    clean: str,
    language: str,
    enclosing_types: frozenset[str],
    allow_method_fallback: bool,
) -> bool:
    state.javascript_candidate.append(clean)
    candidate = "\n".join(state.javascript_candidate)
    detected = state.detect_function(candidate, language, enclosing_types, allow_method_fallback)
    if detected == "<anonymous>":
        detected = javascript_assignment_name(candidate) or detected
    generic_incomplete = (
        language == "typescript" and "<" in candidate and generic_parameter_opening(candidate, candidate.find("<")) < 0
    )
    complete = detected is not None and (
        "{" in candidate or (language == "typescript" and ":" in candidate and candidate.rstrip().endswith(";"))
    )
    if complete and not generic_incomplete:
        state.pending_signature = candidate.splitlines()
        params = state.count_params(candidate, detected, language)
        arrow = javascript_arrow_method(detected, candidate)
        state.pending = (detected, state.javascript_candidate_start, params, arrow)
        clear_javascript_candidate(state)
        return True
    if javascript_candidate_continues(state.javascript_candidate, clean):
        return True
    clear_javascript_candidate(state)
    return False


def track_javascript_signature(
    state: JavascriptScanState,
    clean: str,
    line_number: int,
    language: str,
    raw: str | None = None,
) -> None:
    enclosing_types = frozenset(name for _, name in state.type_scopes)
    allow_method_fallback = bool(state.method_scopes or state.active)
    if ";" in clean:
        prefix, tail = (part.strip() for part in clean.split(";", 1))
        if (
            tail != clean
            and prefix.count("{") - prefix.count("}") <= 1
            and state.detect_function(tail, language, enclosing_types, allow_method_fallback)
        ):
            state.pending, state.pending_signature, clean, raw = None, [], tail, tail
    if continue_pending_javascript(state, clean, language):
        return
    had_candidate = bool(state.javascript_candidate)
    malformed_block = had_candidate and re.match(r"^\s*[A-Za-z_$][A-Za-z0-9_$]*\s*:\s*\{", clean)
    if malformed_block:
        clear_javascript_candidate(state)
        return
    if had_candidate and track_javascript_candidate(state, clean, language, enclosing_types, allow_method_fallback):
        return
    detect = javascript_detector(state, language, enclosing_types, allow_method_fallback)
    detection_line = javascript_detection_line(clean, raw, detect)
    detected = detect(detection_line.strip())
    call_without_body = state.active and clean.rstrip().endswith("(") and "{" not in detection_line
    generic_header_incomplete = (
        language == "typescript"
        and "{" in clean
        and clean.find("<") >= 0
        and clean.find("<") < clean.find("(")
        and generic_parameter_opening(clean, clean.find("<")) < 0
    )
    if detected and not call_without_body and not generic_header_incomplete:
        arrow = javascript_arrow_method(detected, clean)
        state.pending_signature = [detection_line]
        params = state.count_params(detection_line, detected, language)
        state.pending = (detected, line_number, params, arrow)
    elif state.pending:
        state.pending_signature.append(clean)
        signature = "\n".join(state.pending_signature)
        params = state.count_params(signature, state.pending[0], language)
        state.pending = (*state.pending[:2], params, state.pending[3])
    elif (allow_method_fallback or javascript_arrow_assignment_candidate(clean)) and javascript_header_candidate(clean):
        state.javascript_candidate = [clean]
        state.javascript_candidate_start = line_number
