"""Check the saved plan before any demo import, retention or apply."""

import json
import os
import sys


def allowed(plan, operation):
    if plan["variables"]["rehearsal"]["value"] != operation:
        return False
    rows = [r for r in plan["resource_changes"] if r["mode"] == "managed"]
    candidates = [r for r in rows if r["name"] == "rehearsal"]
    if operation == "none":
        # The default empty for_each must never remove an active candidate.
        return not candidates

    role = operation.removeprefix("remove-")
    if role not in ("server", "ac") or operation not in (role, "remove-" + role):
        return False
    if not plan["complete"] or plan["errored"] or plan.get("deferred_changes"):
        return False
    if any(o["actions"] != ["no-op"] for o in plan["output_changes"].values()):
        return False
    if any(r["change"].get("importing") or r.get("previous_address") for r in rows):
        return False
    changes = [r for r in rows if r["change"]["actions"] != ["no-op"]]
    if changes != candidates:
        return False

    create = operation == role
    action = ["create"] if create else ["delete"]
    instance = f'aws_instance.rehearsal["{role}"]'
    group = f'aws_security_group.rehearsal["{role}"]'
    addresses = {r["address"] for r in changes}
    # A failed launch can leave only the dedicated group.
    if addresses != {instance, group} and (create or addresses != {group}):
        return False
    if len(changes) != len(addresses) or any(r["change"]["actions"] != action for r in changes):
        return False
    side = "after" if create else "before"
    values = {r["address"]: r["change"][side] for r in changes}
    sg = values[group]
    if sg["ingress"] or sg["name_prefix"] != f"opennhp-rehearsal-{role}-":
        return False
    if not create:
        if instance not in values:
            return True
        host = values[instance]
        return (host["tags"]["Name"] == f"opennhp-rehearsal-{role}"
                and host["vpc_security_group_ids"] == [sg["id"]])

    host = values[instance]
    rule, = sg["egress"]
    disk, = host["root_block_device"]
    metadata, = host["metadata_options"]
    cfg, = (r for r in plan["configuration"]["root_module"]["resources"]
            if r["address"] == "aws_instance.rehearsal")
    refs = cfg["expressions"]["vpc_security_group_ids"]["references"]
    return (host["tags"]["Name"] == f"opennhp-rehearsal-{role}"
            and not host.get("iam_instance_profile")
            and disk["encrypted"] and disk["delete_on_termination"]
            and metadata["http_tokens"] == "required"
            and set(refs) == {"aws_security_group.rehearsal", "each.key"}
            and rule["protocol"] == "tcp" and rule["from_port"] == rule["to_port"] == 443
            and rule["cidr_blocks"] == ["0.0.0.0/0"]
            and not any(rule.get(k) for k in ("ipv6_cidr_blocks", "prefix_list_ids", "security_groups", "self")))


if __name__ == "__main__":
    try:
        ok = allowed(json.load(sys.stdin), os.environ["TF_VAR_rehearsal"])
    except (KeyError, TypeError, ValueError):
        ok = False
    if not ok:
        sys.exit("Unexpected demo rehearsal plan. Check the operation, candidate isolation and live resources.")
