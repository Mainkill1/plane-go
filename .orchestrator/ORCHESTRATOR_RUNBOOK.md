# Plane-DeepDive-Go Orchestrator Runbook

Active object:

```text
.orchestrator/plane-go-conversion.orch.json
```

Use this file when the user says to run or monitor the Plane Go conversion orchestrator.

## Required Tools

- Preferred backend: `multi_agent_v1`
- Spawn tool: `multi_agent_v1.spawn_agent`
- Wait tool: `multi_agent_v1.wait_agent`
- Message tool: `multi_agent_v1.send_input`
- Resume tool: `multi_agent_v1.resume_agent`
- Close tool: `multi_agent_v1.close_agent`
- Forgejo helper: `python3 /home/main/.codex/skills/forgejo-project/scripts/forgejo_project.py`

The repository has a read-only mounted `.git`, so use this Git prefix:

```bash
GIT_DIR=.repo/meta2 GIT_WORK_TREE=/home/main/src/Plane-DeepDive git
```

## Run

1. Read `.orchestrator/plane-go-conversion.orch.json`.
2. Read `.orchestrator/plane-go-conversion.state.json`.
3. Confirm Forgejo issues `#3` through `#8` and PRs `#10`, `#11`, `#12`, `#13`, `#14`, and `#15` still exist.
4. Spawn only the lanes that still need real integration work with `worker` agents using `model: gpt-5.5` and `reasoning_effort: medium`.
5. Use one compact prompt per manifest agent.
6. Write each returned agent id into the state file.
7. Wait in 15-second increments until all workers finish or require reassignment.

Useful helper commands:

```bash
.orchestrator/orchestrator_helper.py validate
.orchestrator/orchestrator_helper.py status
.orchestrator/orchestrator_helper.py prompt go_api
```

## Worker Prompt Template

```text
You are one worker in a multi-agent Plane-DeepDive-Go conversion. You are not alone in this repo; do not revert other agents' work. Work only on your assigned branch and owned paths.

Repo: /home/main/src/Plane-DeepDive
Forgejo: http://127.0.0.1:3001/main/Plane-DeepDive-Go
Git prefix: GIT_DIR=.repo/meta2 GIT_WORK_TREE=/home/main/src/Plane-DeepDive git
Base target: integration/go-conversion
Branch: <branch>
Issue: #<issue>
PR: #<pr>
Owned paths: <owned_paths>
Task: <task>
Build gate: <build_gate>

Limits:
- Keep context use tight.
- Read only what you need.
- Do not edit outside owned paths without stopping and reporting the conflict.
- Commit with format: ENG-2026-018 <Type>: <short description>.
- Update the assigned PR with build/diagnostic evidence if possible.
- Use Go from /tmp/plane-tools/go/bin before claiming Go is missing.
- Use Node from /tmp/plane-tools/node-v22.18.0-linux-x64/bin and Corepack for pnpm before claiming frontend tooling is missing.
- Start by diffing your branch against integration/go-conversion in owned scope.
- Do not report complete unless the branch is merge-ready in owned scope.
- If a known correctness gap remains, report partial.

Final response format:
STATUS: complete | partial | blocked
BRANCH:
ISSUE:
PR:
CHANGED PATHS:
BUILD/DIAGNOSTICS RUN:
SKIPPED TESTS:
KNOWN RISKS:
MERGE READINESS:
NEXT ACTION:
```

## Monitor

Use:

```text
wait_agent(targets=<active agent ids>, timeout_ms=15000)
```

After every wait:

- Update `last_heartbeat` for running agents.
- Append a one-line event to `.orchestrator/plane-go-conversion.log.md`.
- If an agent finishes, classify it as `complete`, `partial`, or `blocked`.
- Close completed agents only after the final result is recorded.

## Recovery

If this controller thread fails:

1. Read `.orchestrator/plane-go-conversion.state.json`.
2. Resume any agent ids with `resume_agent`.
3. If an agent cannot be resumed, inspect its Forgejo PR and branch.
4. Spawn a replacement only for the exact remaining task.
5. Record `replacement_for` in the lane state.

Replacement prompt must include:

- Previous agent id.
- Branch.
- Issue.
- PR.
- Completed work summary.
- Known blocker.
- Exact remaining acceptance criteria.

## Stop

Close idle completed agents with `close_agent` after their result is recorded. Do not close agents that are still needed for follow-up unless they are blocked and replaced.

## Done Criteria

- All restarted lanes are `complete`, `partial`, or explicitly `blocked`.
- No lane is treated as complete while a known owned-scope correctness gap remains.
- All relevant PRs have direct build or diagnostic evidence, not only a generic blocker note.
- The integration branch is actually ready to merge lane content and then run milestone validation.
- The log and state file contain enough information to resume or audit the run.
