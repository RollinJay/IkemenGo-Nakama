#!/usr/bin/env python3
"""Tests for check_workflows.py (run by checks.yml): each rule fires on a
workflow that breaks it, and a clean workflow passes."""

import importlib.util
import os
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
spec = importlib.util.spec_from_file_location("check_workflows", os.path.join(HERE, "check_workflows.py"))
cw = importlib.util.module_from_spec(spec)
spec.loader.exec_module(cw)

CLEAN = """\
on: workflow_dispatch
permissions:
  contents: read
jobs:
  tag:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: owner/action@0123456789abcdef0123456789abcdef01234567 # v1.2.3
      - env:
          HAS_KEY: ${{ secrets.IKEMEN_RELEASE_SIGNING_KEY != '' }}
          TAG: ${{ inputs.tag }}
        run: echo "$TAG; move IKEMEN_RELEASE_SIGNING_KEY to the environment"
  sign:
    runs-on: ubuntu-latest
    environment: release-signing
    steps:
      - env:
          KEY: ${{ secrets.IKEMEN_RELEASE_SIGNING_KEY }}
        run: echo signing
"""


def problems_for(text):
    with tempfile.TemporaryDirectory() as d:
        path = os.path.join(d, "w.yml")
        with open(path, "w", encoding="utf-8") as f:
            f.write(text)
        problems = []
        cw.check_workflow(path, problems)
        return problems


class CheckWorkflowsTest(unittest.TestCase):
    def test_clean(self):
        self.assertEqual(problems_for(CLEAN), [])

    def assertFlags(self, text, needle):
        problems = problems_for(text)
        self.assertTrue(any(needle in p for p in problems), f"{needle!r} not in {problems}")

    def test_unpinned_action(self):
        self.assertFlags(CLEAN.replace("owner/action@0123456789abcdef0123456789abcdef01234567 # v1.2.3", "owner/action@v1"), "not pinned")

    def test_pin_without_version_comment(self):
        self.assertFlags(CLEAN.replace(" # v1.2.3", ""), "no '# vX.Y.Z' comment")

    def test_expression_in_run(self):
        for expr in ("${{ inputs.tag }}", "${{ github.event.inputs.x }}", "${{ needs.a.outputs.b }}", "${{ steps.s.outputs.o }}"):
            self.assertFlags(CLEAN.replace('echo "$TAG;', f'echo "{expr};'), "expanded in run:")

    def test_no_permissions(self):
        self.assertFlags(CLEAN.replace("permissions:\n  contents: read\n", ""), "no top-level permissions")

    def test_signing_key_outside_environment(self):
        for read in ("${{ secrets.IKEMEN_RELEASE_SIGNING_KEY }}", "${{ secrets.ikemen_release_signing_key }}",
                     "${{ secrets['IKEMEN_RELEASE_SIGNING_KEY'] }}", "${{ toJSON(secrets) }}"):
            self.assertFlags(CLEAN.replace("${{ secrets.IKEMEN_RELEASE_SIGNING_KEY != '' }}", read), "job tag reads")

    def test_signing_key_in_workflow_env(self):
        self.assertFlags(CLEAN.replace("jobs:\n", "env:\n  K: ${{ secrets.IKEMEN_RELEASE_SIGNING_KEY }}\njobs:\n"), "workflow-level env")

    def test_secrets_inherit(self):
        self.assertFlags(CLEAN + "  call:\n    uses: ./.github/workflows/x.yml\n    secrets: inherit\n", "secrets: inherit")


if __name__ == "__main__":
    sys.exit(unittest.main())
