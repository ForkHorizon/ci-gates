# GitHub Actions is not used: CI Scope is the only check, so a workflow file must be removed.
YAML_RULES = [
    (
        "no-hosted-runner",
        r"^[^#]*\b(?:ubuntu|macos|windows)-(?:latest|\d[\w.]*)\b",
        "GitHub Actions is not used: CI Scope is the only check; remove this workflow",
    ),
    (
        "no-pull-request-target",
        r"^[^#]*\bpull_request_target\b",
        "pull_request_target runs pull-request code with secrets",
    ),
]
