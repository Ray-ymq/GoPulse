import json
import subprocess
import textwrap
import unittest

from test_auto_pr import WORKFLOW, SHA


RUNNER = r"""
const fs = require('node:fs');
const {script, scenario} = JSON.parse(fs.readFileSync(0, 'utf8'));
const calls = [];
const logs = [];
const branch = scenario.branch || 'develop/1.1.1';
const pr = {
  number: 1, node_id: 'PR_1', state: 'open', draft: false,
  head: {sha: SHA, ref: branch, repo: {full_name: 'ray/GoPulse'}},
  base: {ref: 'main'}, mergeable_state: 'clean', ...scenario.pr,
};
const context = {
  repo: {owner: 'ray', repo: 'GoPulse'}, sha: SHA,
  ref: `refs/heads/${branch}`, eventName: scenario.eventName || 'push',
  payload: {repository: {default_branch: 'main'}, pull_request: {
    head: {ref: branch, sha: SHA, repo: {full_name: scenario.fork ? 'other/GoPulse' : 'ray/GoPulse'}},
    base: {ref: scenario.base || 'main'},
  }},
};
const github = {
  rest: {pulls: {
    list: async args => { calls.push(['list', args]); return {data: scenario.noPR ? [] : [pr]}; },
    get: async args => { calls.push(['get', args]); return {data: pr}; },
    merge: async args => {
      calls.push(['merge', args]);
      if (scenario.mergeError) throw new Error('合并被分支保护拒绝');
      return {data: {merged: !scenario.notMerged, sha: 'merged', message: 'blocked'}};
    },
  }},
  graphql: async (query, variables) => {
    calls.push(['graphql', {query, variables}]);
    if (scenario.graphqlError) throw new Error('自动合并未启用');
  },
};
const core = {info: message => logs.push(message)};
(async () => {
  let error = null;
  try {
    await new (Object.getPrototypeOf(async () => {}).constructor)('github', 'context', 'core', script)(github, context, core);
  } catch (caught) { error = caught.message; }
  process.stdout.write(JSON.stringify({calls, logs, error}));
})();
""".replace("SHA", json.dumps(SHA))


class AutoMergeTests(unittest.TestCase):
    def run_script(self, **scenario):
        script = textwrap.dedent(WORKFLOW.read_text().split("  auto_merge:\n", 1)[1].split("          script: |\n", 1)[1])
        result = subprocess.run(
            ["node", "-e", RUNNER], input=json.dumps({"script": script, "scenario": scenario}),
            text=True, capture_output=True, check=True,
        )
        return json.loads(result.stdout)

    def test_merges_only_the_tested_commit_and_preserves_source_commits(self):
        for event_name in ("push", "pull_request"):
            with self.subTest(event_name=event_name):
                result = self.run_script(eventName=event_name)
                self.assertIsNone(result["error"])
                merged = next(args for method, args in result["calls"] if method == "merge")
                self.assertEqual(merged["sha"], SHA)
                self.assertEqual(merged["merge_method"], "merge")
                self.assertNotIn("graphql", [method for method, _ in result["calls"]])

    def test_waits_for_required_checks_or_reviews_with_native_auto_merge(self):
        result = self.run_script(pr={"mergeable_state": "blocked"})
        self.assertIsNone(result["error"])
        call = next(args for method, args in result["calls"] if method == "graphql")
        self.assertIn("enablePullRequestAutoMerge", call["query"])
        self.assertIn("mergeMethod: MERGE", call["query"])
        self.assertEqual(call["variables"], {"id": "PR_1"})
        self.assertNotIn("merge", [method for method, _ in result["calls"]])

    def test_unstable_optional_checks_use_the_protected_merge_endpoint(self):
        result = self.run_script(pr={"mergeable_state": "unstable"})
        self.assertIsNone(result["error"])
        merged = next(args for method, args in result["calls"] if method == "merge")
        self.assertEqual(merged["sha"], SHA)
        self.assertNotIn("graphql", [method for method, _ in result["calls"]])

    def test_other_branches_forks_and_non_default_targets_do_nothing(self):
        for scenario in (
            {"branch": "feature"}, {"branch": "develop/01.1.1"}, {"branch": "develop/1.1.1-rc.1"},
            {"eventName": "pull_request", "fork": True}, {"eventName": "pull_request", "base": "release"},
        ):
            with self.subTest(scenario=scenario):
                result = self.run_script(**scenario)
                self.assertIsNone(result["error"])
                self.assertEqual(result["calls"], [])

    def test_changed_heads_drafts_conflicts_and_closed_prs_are_not_merged(self):
        for pr in (
            {"head": {"sha": "b" * 40}}, {"draft": True}, {"state": "closed"},
            {"mergeable_state": "dirty"}, {"base": {"ref": "release"}},
        ):
            with self.subTest(pr=pr):
                result = self.run_script(pr=pr)
                self.assertIsNone(result["error"])
                self.assertNotIn("merge", [method for method, _ in result["calls"]])
                self.assertNotIn("graphql", [method for method, _ in result["calls"]])

    def test_missing_pr_and_existing_auto_merge_do_not_create_or_merge_anything(self):
        for scenario in ({"noPR": True}, {"pr": {"mergeable_state": "blocked", "auto_merge": {"enabled_by": "bot"}}}):
            result = self.run_script(**scenario)
            self.assertIsNone(result["error"])
            self.assertNotIn("merge", [method for method, _ in result["calls"]])
            self.assertNotIn("graphql", [method for method, _ in result["calls"]])

    def test_protection_and_api_errors_fail_the_job(self):
        for scenario in (
            {"mergeError": True}, {"notMerged": True},
            {"pr": {"mergeable_state": "unstable"}, "mergeError": True},
            {"pr": {"mergeable_state": "blocked"}, "graphqlError": True},
        ):
            with self.subTest(scenario=scenario):
                self.assertIsNotNone(self.run_script(**scenario)["error"])
