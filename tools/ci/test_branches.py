from __future__ import annotations

import json
import os
import subprocess
import sys

from commits import git
from test_commits import RepositoryFixture, ROOT, structured_message
import test_versions


class BranchTests(RepositoryFixture):
    def setUp(self) -> None:
        super().setUp()
        test_versions.VersionRepositoryTests.enable_hook(self)

    def branch_cli(self, action: str, *, input_text: str = "", event_name: str = "", event: dict | None = None):
        environment = dict(os.environ)
        if event is not None:
            path = self.write("branch-event.json", json.dumps(event))
            environment.update(GITHUB_EVENT_NAME=event_name, GITHUB_EVENT_PATH=str(path))
        return subprocess.run(
            [sys.executable, str(ROOT / "tools/ci/branches.py"), action, "--repo", str(self.repo)],
            input=input_text, text=True, capture_output=True, env=environment,
        )

    def test_commit_renames_branch_and_clears_old_upstream_without_changing_other_files(self):
        git(self.repo, "checkout", "-b", "develop/1.0.0")
        git(self.repo, "config", "branch.develop/1.0.0.remote", "origin")
        git(self.repo, "config", "branch.develop/1.0.0.merge", "refs/heads/develop/1.0.0")
        self.write("unrelated.txt", "用户的修改\n")
        revision = self.commit(structured_message("feat: 新增功能"))
        self.assertEqual(git(self.repo, "branch", "--show-current").strip(), "develop/1.1.0")
        self.assertEqual(git(self.repo, "rev-parse", "HEAD").strip(), revision)
        self.assertEqual(git(self.repo, "for-each-ref", "--format=%(upstream)", "refs/heads/develop/1.1.0").strip(), "")
        self.assertEqual((self.repo / "unrelated.txt").read_text(), "用户的修改\n")
        self.assertEqual(git(self.repo, "diff", "--cached", "--name-only"), "")

    def test_name_collision_rejects_commit_without_overwriting_branch(self):
        git(self.repo, "checkout", "-b", "develop/1.0.0")
        git(self.repo, "branch", "develop/1.1.0")
        message = self.write("message.txt", structured_message("feat: 新增功能"))
        result = subprocess.run(["make", "commit", f"MESSAGE_FILE={message}"], cwd=self.repo, text=True, capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("已存在", result.stderr)
        self.assertEqual(git(self.repo, "rev-parse", "HEAD").strip(), self.legacy)
        self.assertEqual(git(self.repo, "rev-parse", "develop/1.1.0").strip(), self.legacy)
        self.assertEqual(git(self.repo, "branch", "--show-current").strip(), "develop/1.0.0")

    def test_non_version_commit_keeps_branch_and_upstream(self):
        git(self.repo, "checkout", "-b", "develop/1.0.0")
        git(self.repo, "config", "branch.develop/1.0.0.remote", "origin")
        self.commit(structured_message("ci: 调整流程"))
        self.assertEqual(git(self.repo, "branch", "--show-current").strip(), "develop/1.0.0")
        self.assertEqual(git(self.repo, "config", "branch.develop/1.0.0.remote").strip(), "origin")

    def test_main_feature_and_detached_head_are_not_renamed(self):
        for branch in ("main", "feature", None):
            if branch == "feature":
                git(self.repo, "checkout", "-b", branch)
            elif branch is None:
                git(self.repo, "checkout", "--detach")
            with self.subTest(branch=branch):
                revision = self.commit(structured_message("ci: 调整流程"))
                self.assertEqual(git(self.repo, "branch", "--show-current").strip(), branch or "")
                self.assertEqual(git(self.repo, "rev-parse", "HEAD").strip(), revision)

    def test_push_requires_both_branch_names_to_match_the_pushed_version(self):
        for source, destination, accepted in (
            ("develop/1.0.0", "develop/1.0.0", True),
            ("develop/0.9.0", "develop/0.9.0", False),
            ("develop/1.0.0", "develop/0.9.0", False),
            ("develop/1.0.0", "main", False),
            ("main", "main", True),
        ):
            with self.subTest(source=source, destination=destination):
                line = f"refs/heads/{source} {self.legacy} refs/heads/{destination} {'0' * 40}\n"
                result = self.branch_cli("pre-push", input_text=line)
                self.assertEqual(result.returncode == 0, accepted, result.stderr)
        deleted = f"(delete) {'0' * 40} refs/heads/develop/0.9.0 {self.legacy}\n"
        self.assertEqual(self.branch_cli("pre-push", input_text=deleted).returncode, 0)

    def test_ci_uses_the_source_commit_version_for_push_and_pr(self):
        for event_name in ("push", "pull_request"):
            for version, accepted in (("1.0.0", True), ("1.0.1", False)):
                branch = f"develop/{version}"
                event = {"ref": f"refs/heads/{branch}", "after": self.legacy} if event_name == "push" else {
                    "pull_request": {"head": {"ref": branch, "sha": self.legacy}},
                }
                with self.subTest(event_name=event_name, version=version):
                    result = self.branch_cli("ci", event_name=event_name, event=event)
                    self.assertEqual(result.returncode == 0, accepted, result.stderr)
