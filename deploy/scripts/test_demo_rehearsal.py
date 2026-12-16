import runpy
import subprocess
import textwrap
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
guard = runpy.run_path(str(HERE / "check-demo-rehearsal.py"))
allowed = guard["allowed"]
WORKFLOW = (HERE.parents[1] / ".github/workflows/infra-demo.yml").read_text()


def plan(role="ac", remove=False):
    host = {"tags": {"Name": "opennhp-rehearsal-" + role},
            "root_block_device": [{"encrypted": True, "delete_on_termination": True}],
            "metadata_options": [{"http_tokens": "required"}],
            "vpc_security_group_ids": ["sg-test"]}
    live = {"subnet_id": "subnet-test", "key_name": "test", "instance_type": "t3.small"}
    host.update(live, ami="ami-09424005afd2baed7", user_data=guard["STARTUP"][role],
                associate_public_ip_address=True, source_dest_check=True)
    group = {"name_prefix": f"opennhp-rehearsal-{role}-", "id": "sg-test", "ingress": [],
             "egress": [{"protocol": "tcp", "from_port": 443, "to_port": 443,
                         "cidr_blocks": ["0.0.0.0/0"]}]}
    rows = []
    for kind, values in (("aws_instance", host), ("aws_security_group", group)):
        change = {"actions": ["delete" if remove else "create"],
                  "before" if remove else "after": values}
        rows.append({"type": kind, "mode": "managed", "name": "rehearsal", "change": change,
                     "address": f'{kind}.rehearsal["{role}"]'})
    rows.append({"mode": "managed", "name": role, "address": "aws_instance." + role,
                 "change": {"actions": ["no-op"], "before": live, "after": live}})
    cfg = {"address": "aws_instance.rehearsal", "expressions": {
        "vpc_security_group_ids": {"references": ["aws_security_group.rehearsal", "each.key"]}}}
    return {"variables": {"rehearsal": {"value": ("remove-" if remove else "") + role}},
            "resource_changes": rows, "complete": True, "errored": False, "output_changes": {},
            "configuration": {"root_module": {"resources": [cfg]}}}


class Rehearsal(unittest.TestCase):
    def test_both_roles_and_partial_cleanup(self):
        for role in ("ac", "server"):
            self.assertTrue(allowed(plan(role), role))
            p = plan(role, True)
            self.assertTrue(allowed(p, "remove-" + role))
            p["resource_changes"].pop(0)
            self.assertTrue(allowed(p, "remove-" + role))

    def test_ordinary_run_cannot_destroy_candidate(self):
        p = plan(remove=True)
        p["variables"]["rehearsal"]["value"] = "none"
        self.assertFalse(allowed(p, "none"))
        p["resource_changes"].clear()
        self.assertTrue(allowed(p, "none"))

    def test_no_mixed_operation(self):
        p = plan()
        self.assertFalse(allowed(p, "server"))
        p["resource_changes"].append({"mode": "managed", "name": "ac",
                                      "address": "aws_instance.ac", "change": {"actions": ["update"]}})
        self.assertFalse(allowed(p, "ac"))
        p["resource_changes"].pop()
        p["output_changes"]["ip"] = {"actions": ["update"]}
        self.assertFalse(allowed(p, "ac"))

    def test_isolation(self):
        for create in (True, False):
            p = plan(remove=not create)
            p["resource_changes"][1]["change"]["after" if create else "before"]["ingress"] = [{}]
            self.assertFalse(allowed(p, "ac" if create else "remove-ac"))
        p = plan()
        p["configuration"]["root_module"]["resources"][0]["expressions"]["vpc_security_group_ids"]["references"].append("aws_security_group.ac")
        self.assertFalse(allowed(p, "ac"))
        p = plan()
        p["resource_changes"][0]["change"]["after"]["root_block_device"][0]["encrypted"] = False
        self.assertFalse(allowed(p, "ac"))

    def test_launch_identity(self):
        for key in ("ami", "user_data", "key_name", "instance_type", "subnet_id",
                    "source_dest_check", "associate_public_ip_address"):
            p = plan()
            p["resource_changes"][0]["change"]["after"][key] = None
            self.assertFalse(allowed(p, "ac"), key)
        for key in ("iam_instance_profile", "network_interface", "ebs_block_device"):
            p = plan()
            p["resource_changes"][0]["change"]["after_unknown"] = {key: True}
            p["configuration"]["root_module"]["resources"][0]["expressions"][key] = {}
            self.assertFalse(allowed(p, "ac"), key)

    def test_dispatch(self):
        step = WORKFLOW.split(" - name: Validate reviewed plan request", 1)[1].split(" - name:", 1)[0]
        script = textwrap.dedent(step.split("run: |", 1)[1])
        def accepts(**env):
            return subprocess.run(["bash", "-e", "-c", script], stdout=subprocess.DEVNULL,
                                  env=dict(TF_VAR_rehearsal="server", **env)).returncode == 0
        self.assertTrue(accepts(TF_ACTION="plan", RETAIN_PLAN="true"))
        self.assertTrue(accepts(TF_ACTION="apply", REVIEWED_PLAN="ref"))
        self.assertFalse(accepts(TF_ACTION="plan"))
        self.assertFalse(accepts(TF_ACTION="apply"))
        self.assertFalse(accepts(TF_ACTION="destroy"))
        for key in ("SYNC_CA", "REPLACE_RELAY", "RELAY_MAINTENANCE"):
            self.assertFalse(accepts(TF_ACTION="plan", RETAIN_PLAN="true", **{key: "true"}))
        self.assertLess(WORKFLOW.index("Verify isolated rehearsal scope"), WORKFLOW.index("Adopt DNS records"))
        self.assertIn("!inputs.relay_maintenance && env.TF_VAR_rehearsal == 'none'", WORKFLOW)
