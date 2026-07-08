#!/usr/bin/env python3
import argparse
import json
from pathlib import Path


ROOT = Path(__file__).resolve().parent
DEFAULT_CONFIG = ROOT / "plane-go-conversion.orch.json"


def load_json(path: Path):
    with path.open("r", encoding="utf-8") as handle:
        return json.load(handle)


def worker_prompt(config: dict, agent: dict) -> str:
    limits = "\n".join(f"- {item}" for item in config["global_limits"])
    owned_paths = ", ".join(agent["owned_paths"])
    final_format = "\n".join(config["worker_final_response_format"])
    return f"""You are one worker in a multi-agent Plane-DeepDive-Go conversion. You are not alone in this repo; do not revert other agents' work. Work only on your assigned branch and owned paths.

Repo: {config["cwd"]}
Forgejo: {config["forgejo_url"]}
Git prefix: {config["git_command_prefix"]}
Base target: {agent["target"]}
Branch: {agent["branch"]}
Issue: #{agent["issue"]}
PR: #{agent["pr"]}
Owned paths: {owned_paths}
Task: {agent["task"]}
Build gate: {agent["build_gate"]}

Limits:
{limits}

Strict completion rules:
- Start by diffing your branch against integration/go-conversion and review only the files that are still different in your owned scope.
- Do not report complete just because the branch already has commits. Report complete only if the branch is merge-ready in owned scope.
- If any correctness, auth, routing, or data gap remains in owned scope, report partial.
- Use the temporary toolchains before claiming a missing-tool blocker.
- Update the assigned Forgejo PR with exact build or diagnostic evidence when practical.

Final response format:
{final_format}
"""


def cmd_validate(args):
    config = load_json(args.config)
    required = {"project", "repo", "cwd", "model", "reasoning_effort", "agents"}
    missing = sorted(required - set(config))
    if missing:
        raise SystemExit(f"Missing required keys: {', '.join(missing)}")
    keys = [agent["key"] for agent in config["agents"]]
    duplicates = sorted({key for key in keys if keys.count(key) > 1})
    if duplicates:
        raise SystemExit(f"Duplicate agent keys: {', '.join(duplicates)}")
    if config["poll_interval_seconds"] != 15:
        raise SystemExit("poll_interval_seconds must be 15")
    if config["model"] != "gpt-5.5":
        raise SystemExit("model must be gpt-5.5")
    if config["reasoning_effort"] != "medium":
        raise SystemExit("reasoning_effort must be medium")
    print(f"valid: {args.config}")
    print(f"agents: {', '.join(keys)}")


def cmd_prompt(args):
    config = load_json(args.config)
    by_key = {agent["key"]: agent for agent in config["agents"]}
    if args.agent not in by_key:
        raise SystemExit(f"Unknown agent key: {args.agent}")
    print(worker_prompt(config, by_key[args.agent]))


def cmd_status(args):
    config = load_json(args.config)
    state_path = Path(config["cwd"]) / config["state_file"]
    state = load_json(state_path)
    print(f"orchestrator: {state['orchestrator_id']} ({state['status']})")
    for key, lane in state["lanes"].items():
        agent = lane["agent_id"] or "-"
        print(f"{key}: {lane['status']} issue=#{lane['issue']} pr=#{lane['pr']} agent={agent}")


def main():
    parser = argparse.ArgumentParser(description="Plane Go conversion orchestration helper")
    parser.add_argument("--config", type=Path, default=DEFAULT_CONFIG)
    sub = parser.add_subparsers(dest="command", required=True)
    sub.add_parser("validate").set_defaults(func=cmd_validate)
    prompt = sub.add_parser("prompt")
    prompt.add_argument("agent")
    prompt.set_defaults(func=cmd_prompt)
    sub.add_parser("status").set_defaults(func=cmd_status)
    args = parser.parse_args()
    args.func(args)


if __name__ == "__main__":
    main()
