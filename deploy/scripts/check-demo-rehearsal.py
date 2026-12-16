"""Check the saved plan before any demo import, retention or apply."""

import json
import os
import sys


# AWS provider 5.x represents user_data as the SHA-1 of the rendered bytes.
# Review these pins with the image and templates before changing the drill.
STARTUP = {"ac": "833c4888a3f47edfd00ea759f1aa2758ac3f8548",
           "server": "ca2a0d5d44ce9fb80c4690c04f1c05b06736b7f4"}


def launch_matches(role, host, config, live):
    # The provider marks omitted optional/computed fields unknown on creation.
    # Reject even unknown expressions for extra privileges, devices or scripts.
    forbidden = {"iam_instance_profile", "network_interface", "ebs_block_device",
                 "ephemeral_block_device", "user_data_base64", "launch_template", "security_groups"}
    if forbidden.intersection(config) or any(host.get(k) for k in forbidden):
        return False
    return (host["ami"] == "ami-09424005afd2baed7"
            and host["user_data"] == STARTUP[role]
            and host["associate_public_ip_address"] is True
            and host["source_dest_check"] is True
            and all(host[k] and host[k] == live[k] for k in ("subnet_id", "key_name", "instance_type")))


def allowed(plan, operation):
    if plan["variables"]["rehearsal"]["value"] != operation:
        return False
    rows = [r for r in plan["resource_changes"] if r["mode"] == "managed"]
    candidates = [r for r in rows if r["name"] == "rehearsal"
                  and r["type"] in ("aws_instance", "aws_security_group")]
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
    live, = (r["change"]["before"] for r in rows if r["address"] == "aws_instance." + role)
    refs = cfg["expressions"]["vpc_security_group_ids"]["references"]
    return (host["tags"]["Name"] == f"opennhp-rehearsal-{role}"
            and launch_matches(role, host, cfg["expressions"], live)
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
        if os.environ.get("TF_VAR_rehearsal") == "none":
            sys.exit("Check for an active rehearsal. Use its reviewed remove-server or remove-ac plan first.")
        sys.exit("Unexpected demo rehearsal plan. Check the operation, candidate isolation and live resources.")
