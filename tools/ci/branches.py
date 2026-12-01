#!/usr/bin/env python3
"""按已提交的产品版本同步开发分支名称，并校验推送目标。"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
from pathlib import Path

from commits import git
from versions import STABLE, stable_base


def development_branch(name: str) -> bool:
    return name.startswith("develop/") and STABLE.fullmatch(name.removeprefix("develop/")) is not None


def target_branch(repo: Path, *, staged: bool) -> tuple[str, str] | None:
    branch = git(repo, "branch", "--show-current").strip()
    if not development_branch(branch):
        return None
    version = stable_base(git(repo, "show", ":VERSION" if staged else "HEAD:VERSION").strip())
    target = f"develop/{version}"
    branches = git(repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/").splitlines()
    if branch != target and target in branches:
        raise ValueError(f"本地分支 {target} 已存在；请先处理冲突，不得通过递增分支号替代产品版本")
    return branch, target


def sync_branch(repo: Path) -> None:
    result = target_branch(repo, staged=False)
    if result is None:
        return
    branch, target = result
    if branch == target:
        return
    git(repo, "branch", "-m", target)
    upstream = git(repo, "for-each-ref", "--format=%(upstream)", f"refs/heads/{target}").strip()
    if upstream:
        git(repo, "branch", "--unset-upstream", target)
    print(f"开发分支已同步：{branch} -> {target}；推送时使用 git push -u origin {target}")


def check_push(repo: Path, lines: list[str]) -> None:
    for line in lines:
        local_ref, revision, remote_ref, _ = line.split()
        if not revision.strip("0"):
            continue
        if not any(ref.startswith("refs/heads/develop/") for ref in (local_ref, remote_ref)):
            continue
        version = stable_base(git(repo, "show", f"{revision}:VERSION").strip())
        expected = f"refs/heads/develop/{version}"
        if local_ref != expected or remote_ref != expected:
            raise ValueError(f"开发分支推送必须使用 {expected}，实际为 {local_ref} -> {remote_ref}")


def check_ci(repo: Path) -> None:
    event_name = os.environ["GITHUB_EVENT_NAME"]
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text(encoding="utf-8"))
    if event_name == "push" and not event.get("deleted"):
        ref, revision = event["ref"], event["after"]
    elif event_name == "pull_request":
        ref, revision = "refs/heads/" + event["pull_request"]["head"]["ref"], event["pull_request"]["head"]["sha"]
    else:
        return
    check_push(repo, [f"{ref} {revision} {ref} {'0' * 40}"])


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("check", "sync", "pre-push", "ci"))
    parser.add_argument("--repo", type=Path, default=Path.cwd())
    args = parser.parse_args()
    try:
        repo = args.repo.resolve()
        if args.action == "check":
            target_branch(repo, staged=True)
        elif args.action == "sync":
            sync_branch(repo)
        elif args.action == "ci":
            check_ci(repo)
        else:
            check_push(repo, sys.stdin.read().splitlines())
        return 0
    except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as exc:
        print(f"开发分支处理失败：{exc}", file=sys.stderr)
        if isinstance(exc, subprocess.CalledProcessError) and exc.stderr:
            print(exc.stderr, file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
