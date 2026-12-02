#!/usr/bin/env python3
"""Supply-chain rules for the workflows and build scripts (run by checks.yml).

- Third-party actions (anything outside actions/* and local ./ actions) are
  pinned to a full commit hash, with a "# vX.Y.Z" comment naming the version.
- No ${{ inputs.* }}, ${{ github.event.* }}, ${{ needs.* }} or ${{ steps.* }}
  expression is expanded inside a run: script; pass it through env: instead.
- Every workflow sets top-level permissions.
- IKEMEN_RELEASE_SIGNING_KEY is read only by a job that runs in the
  release-signing environment.
- build/build.sh and releases.yml take upstream sources at pinned revisions:
  no raw.githubusercontent.com/.../master or refs/heads/ URLs, and no plain
  "git clone" of an upstream repository (git_fetch_rev in build/pins.sh
  checks the pinned commit).

Usage: check_workflows.py [repo root]. Exits 1 and lists every problem found.
"""

import glob
import os
import re
import sys

try:
    import yaml
except ImportError:  # pragma: no cover
    sys.exit("check_workflows.py needs PyYAML (python3-yaml)")

SHA_PIN = re.compile(r"^[^@\s]+@[0-9a-f]{40}$")
VERSION_COMMENT = re.compile(r"#\s*v\d")
UNSAFE_EXPR = re.compile(r"\$\{\{[^}]*\b(inputs\.|github\.event\.|needs\.|steps\.[^}]*\.outputs)")
SIGNING_SECRET = "IKEMEN_RELEASE_SIGNING_KEY"
SIGNING_ENV = "release-signing"
# The one use outside that environment: a check, in a job without the
# environment, that the key is not (also) a repository secret.
SIGNING_PRESENCE_CHECK = re.compile(r"\$\{\{\s*secrets\.IKEMEN_RELEASE_SIGNING_KEY\s*!=\s*''\s*\}\}")
# A read of the secret: secrets.NAME or secrets['NAME'] (names ignore case),
# or the whole secrets context (toJSON(secrets) and the like).
SIGNING_READ = re.compile(
    r"\bsecrets\s*(\.\s*" + SIGNING_SECRET + r"\b|\[\s*['\"]" + SIGNING_SECRET + r"['\"]\s*\]|\s*\)|\s*\}\})",
    re.IGNORECASE)


def strings(node):
    """Every key and string value in a parsed YAML node."""
    if isinstance(node, dict):
        for k, v in node.items():
            yield str(k)
            yield from strings(v)
    elif isinstance(node, list):
        for v in node:
            yield from strings(v)
    elif isinstance(node, str):
        yield node


def reads_signing_key(node):
    return any(SIGNING_READ.search(SIGNING_PRESENCE_CHECK.sub("", s)) for s in strings(node))


def check_uses(path, lines, problems):
    for no, line in enumerate(lines, 1):
        m = re.match(r"^\s*(?:-\s+)?uses:\s*['\"]?([^'\"\s#]+)['\"]?\s*(#.*)?$", line)
        if not m:
            continue
        ref, comment = m.group(1), m.group(2) or ""
        if ref.startswith("./") or ref.startswith("actions/") or ref.startswith("docker://"):
            continue
        if not SHA_PIN.match(ref):
            problems.append(f"{path}:{no}: third-party action {ref} is not pinned to a commit hash")
        elif not VERSION_COMMENT.search(comment):
            problems.append(f"{path}:{no}: pinned action {ref} has no '# vX.Y.Z' comment")


def check_workflow(path, problems):
    with open(path, encoding="utf-8") as f:
        text = f.read()
    check_uses(path, text.splitlines(), problems)
    doc = yaml.safe_load(text) or {}
    if "permissions" not in doc:
        problems.append(f"{path}: no top-level permissions")
    if reads_signing_key(doc.get("env") or {}):
        problems.append(f"{path}: workflow-level env reads {SIGNING_SECRET}")
    for job_name, job in (doc.get("jobs") or {}).items():
        env = job.get("environment")
        env_name = env.get("name") if isinstance(env, dict) else env
        if job.get("secrets") == "inherit":
            problems.append(f"{path}: job {job_name} passes every secret on (secrets: inherit)")
        if reads_signing_key(job) and env_name != SIGNING_ENV:
            problems.append(f"{path}: job {job_name} reads {SIGNING_SECRET} outside the {SIGNING_ENV} environment")
        for i, step in enumerate(job.get("steps") or []):
            run = step.get("run")
            if not isinstance(run, str):
                continue
            for m in UNSAFE_EXPR.finditer(run):
                name = step.get("name", f"step {i + 1}")
                expr = run[m.start():run.index("}}", m.start()) + 2]
                problems.append(f"{path}: job {job_name}, {name}: {expr} expanded in run:; pass it through env:")


def check_sources(root, problems):
    files = [os.path.join(root, "build", "build.sh"), os.path.join(root, ".github", "workflows", "releases.yml")]
    unpinned_url = re.compile(r"raw\.githubusercontent\.com/[^\s\"']*/(master|main|refs/heads)/")
    for path in files:
        with open(path, encoding="utf-8") as f:
            for no, line in enumerate(f, 1):
                code = line.split("#", 1)[0] if path.endswith(".sh") else line
                if unpinned_url.search(code):
                    problems.append(f"{path}:{no}: download from a moving branch: {line.strip()}")
                if re.search(r"\bgit clone\b", code) and "ANDROID_APK_REPO" not in code and "IOS_APP_REPO" not in code:
                    problems.append(f"{path}:{no}: git clone without a pinned revision (use git_fetch_rev): {line.strip()}")


def main():
    root = sys.argv[1] if len(sys.argv) > 1 else os.getcwd()
    problems = []
    workflows = sorted(glob.glob(os.path.join(root, ".github", "workflows", "*.yml")))
    if not workflows:
        sys.exit(f"no workflows under {root}")
    for path in workflows:
        check_workflow(path, problems)
    check_sources(root, problems)
    for p in problems:
        print(p)
    if problems:
        print(f"{len(problems)} problem(s)")
        return 1
    print(f"{len(workflows)} workflows and the build scripts follow the supply-chain rules")
    return 0


if __name__ == "__main__":
    sys.exit(main())
