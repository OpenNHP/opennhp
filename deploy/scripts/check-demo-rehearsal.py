"""Check the saved plan before any demo import, retention or apply."""

import json
import os
import sys


# AWS provider 5.x represents user_data as the SHA-1 of the rendered bytes.
# The Server pin includes nhp_listen_port = 443.
# Review these pins with the image and templates before changing the drill.
IMAGE = "ami-09424005afd2baed7"
STARTUP = {"ac": "8208f7eacc02ecbcb19d56061b23b69dd39b18af",
           "server": "b4a397c29865c3df14451fca755058c3de981b4f"}


def launch_matches(role, host, config, live):
    # The provider marks omitted optional/computed fields unknown on creation.
    # Reject even unknown expressions for extra privileges, devices or scripts.
    forbidden = {"iam_instance_profile", "network_interface", "ebs_block_device",
                 "ephemeral_block_device", "user_data_base64", "launch_template", "security_groups"}
    if forbidden.intersection(config) or any(host.get(k) for k in forbidden):
        return False
    return (host["ami"] == IMAGE
            and host["user_data"] == STARTUP[role]
            and host["associate_public_ip_address"] is True
            and host["source_dest_check"] is True
            and all(host[k] and host[k] == live[k] for k in ("subnet_id", "key_name", "instance_type")))


def has_unknown(value):
    """Read Terraform's nested mask. Only false leaves are known."""
    if isinstance(value, dict):
        return any(has_unknown(v) for v in value.values())
    if isinstance(value, list):
        return any(has_unknown(v) for v in value)
    return value is not False


def narrows_live_ports(row, variables):
    """Allow only removal of the four broad ingress rules from a live group."""
    counts = {"aws_security_group.server": 2, "aws_security_group.ac": 3}
    target = row["address"]
    change = row["change"]
    if target not in counts or change["actions"] != ["update"]:
        return False
    if variables[target.split(".")[-1] + "_open_all_ports"]["value"] is not False:
        return False
    before, after = change["before"].copy(), change["after"].copy()
    old, new = before.pop("ingress"), after.pop("ingress")
    if before != after or has_unknown(change["after_unknown"]) or len(new) != counts[target]:
        return False
    removed = [rule for rule in old if rule not in new]
    return (len(old) == len(new) + 4 and all(rule in old for rule in new)
            and len(removed) == 4 and all(r["cidr_blocks"] == ["0.0.0.0/0"] for r in removed)
            and {(r["protocol"], r["from_port"], r["to_port"]) for r in removed}
            == {("tcp", 0, 21), ("tcp", 23, 65535), ("udp", 0, 65535), ("icmp", -1, -1)})


def allowed(plan, operation):
    if plan["variables"]["rehearsal"]["value"] != operation:
        return False
    rows = [r for r in plan["resource_changes"] if r["mode"] == "managed"]
    candidates = [r for r in rows if r["name"] == "rehearsal"
                  and r["type"] in ("aws_instance", "aws_security_group")]
    if operation == "none":
        # The default empty for_each must never remove an active candidate.
        return not candidates

    role = operation.split("-")[-1]
    if role not in ("server", "ac") or operation not in (role, "remove-" + role, "keep-" + role, "keep-group-" + role):
        return False
    if not plan["complete"] or plan["errored"] or plan.get("deferred_changes"):
        return False
    if any(o["actions"] != ["no-op"] for o in plan["output_changes"].values()):
        return False
    if any(r["change"].get("importing") or r.get("previous_address") for r in rows):
        return False
    changes = [r for r in rows if r["change"]["actions"] != ["no-op"]]

    create = operation == role
    action = ["create"] if create else ["delete"]
    instance = f'aws_instance.rehearsal["{role}"]'
    group = f'aws_security_group.rehearsal["{role}"]'
    if operation.startswith("keep-"):
        expected = {group} if operation.startswith("keep-group-") else {instance, group}
        return ({r["address"] for r in candidates} == expected
                and bool(changes) and all(narrows_live_ports(r, plan["variables"]) for r in changes))
    if changes != candidates:
        return False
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
    live, = (r["change"]["before"] for r in rows if r["address"] == "aws_instance." + role)
    if not create:
        if instance not in values:
            return True
        host = values[instance]
        return (host["tags"]["Name"] == f"opennhp-rehearsal-{role}"
                and host["subnet_id"] == live["subnet_id"]
                and host["vpc_security_group_ids"] == [sg["id"]])

    host = values[instance]
    rule, = sg["egress"]
    disk, = host["root_block_device"]
    metadata, = host["metadata_options"]
    cfg, = (r for r in plan["configuration"]["root_module"]["resources"]
            if r["address"] == "aws_instance.rehearsal")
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
            sys.exit("Check for an active rehearsal. Use keep-<role> for port rollback or remove-<role> for cleanup.")
        sys.exit("Unexpected demo rehearsal plan. Check the operation, candidate isolation and live resources.")
