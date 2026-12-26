"""Read GitHub workflows the way the runner sees them: local composite actions inlined, aliases expanded."""

from pathlib import Path

import yaml

# GitHub refused ci-speed-proof.yml at 44,723 expanded nodes ("Maximum YAML nodes exceeded") and loaded it at 44,073.
NODE_BUDGET = 25_000


def job_steps(job, root):
    """Return a job's steps with each local composite action replaced by the steps it runs."""
    steps = []
    for step in job.get("steps", []):
        uses = step.get("uses", "")
        if not uses.startswith("./"):
            steps.append(step)
            continue
        path = Path(root) / uses / "action.yml"
        if not path.is_file():
            raise ValueError(f"{uses} has no action.yml")
        runs = yaml.safe_load(path.read_text())["runs"]
        if runs.get("using") != "composite":
            raise ValueError(f"{uses} is not a composite action")
        steps.extend(runs["steps"])
    return steps


def expanded_nodes(document):
    """Count YAML nodes with aliases expanded, since GitHub expands them before applying its node limit."""
    if isinstance(document, dict):
        return 1 + sum(1 + expanded_nodes(value) for value in document.values())
    if isinstance(document, list):
        return 1 + sum(expanded_nodes(value) for value in document)
    return 1


def check_node_budget(workflow, name):
    nodes = expanded_nodes(workflow)
    if nodes > NODE_BUDGET:
        raise ValueError(f"{name} expands to {nodes} YAML nodes, above the budget of {NODE_BUDGET}; GitHub stops "
                         "loading it near 44,700. Move repeated steps into a composite action under .github/actions/.")
    return nodes
