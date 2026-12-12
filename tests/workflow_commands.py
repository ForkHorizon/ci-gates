"""Reads the run commands of a GitHub Actions job (used by the parser-mutations workflow tests)."""

from __future__ import annotations


def read_block_command(lines, index, minimum_indent):
    block = []
    while index < len(lines):
        block_line = lines[index]
        block_indent = len(block_line) - len(block_line.lstrip())
        if block_line.strip() and block_indent <= minimum_indent:
            break
        if block_line.strip():
            block.append(block_line.strip())
        index += 1
    return "\n".join(block), index


def read_run_command(lines, index, value, minimum_indent):
    if value.startswith(("|", ">")):
        return read_block_command(lines, index + 1, minimum_indent)
    return value.split(" #", 1)[0].rstrip(), index + 1


def is_mapping_key(line, indent, key):
    if len(line) - len(line.lstrip()) != indent:
        return False
    return line[indent:].split(" #", 1)[0].strip() == f"{key}:"


def run_commands(workflow):
    lines = workflow.splitlines()
    steps_index = next(index for index, line in enumerate(lines) if line.strip().split(" #", 1)[0].strip() == "steps:")
    step_indent = next(
        len(line) - len(line.lstrip()) for line in lines[steps_index + 1 :] if line.strip().startswith("- ")
    )
    commands = []
    index = steps_index + 1
    while index < len(lines):
        line = lines[index]
        stripped = line.strip()
        indent = len(line) - len(line.lstrip())
        if stripped.startswith("- ") and indent != step_indent:
            raise ValueError("workflow step list items have inconsistent indentation")
        if indent == step_indent and stripped.startswith("- "):
            value = stripped[2:].strip()
            if value.startswith("run:"):
                command, index = read_run_command(lines, index, value[len("run:") :].strip(), step_indent)
                commands.append(command)
                continue
        if indent == step_indent + 2 and stripped.startswith("run:"):
            command, index = read_run_command(lines, index, stripped[len("run:") :].strip(), step_indent + 2)
            commands.append(command)
            continue
        index += 1
    return commands


def workflow_job_commands(workflow, job_name):
    lines = workflow.splitlines()
    jobs_index = next(index for index, line in enumerate(lines) if line.strip() == "jobs:")
    job_marker = f"  {job_name}:"
    job_indices = [
        index for index, line in enumerate(lines[jobs_index + 1 :], jobs_index + 1) if is_mapping_key(line, 2, job_name)
    ]
    if len(job_indices) != 1:
        raise ValueError(f"expected exactly one {job_marker!r} job mapping")
    job_index = job_indices[0]
    next_job = next(
        (
            index
            for index, line in enumerate(lines[job_index + 1 :], job_index + 1)
            if line.startswith("  ") and not line.startswith("    ") and line.strip().endswith(":")
        ),
        len(lines),
    )
    job_lines = lines[job_index:next_job]
    step_indices = [index for index, line in enumerate(job_lines) if is_mapping_key(line, 4, "steps")]
    if len(step_indices) != 1:
        raise ValueError("expected exactly one steps mapping in the job")
    return run_commands("\n".join(job_lines))
