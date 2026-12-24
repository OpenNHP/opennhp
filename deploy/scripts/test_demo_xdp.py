import json
from pathlib import Path
import subprocess
import sys
import unittest


class DemoXDP(unittest.TestCase):
    def setUp(self):
        self.link = {"operstate": "UP", "flags": ["UP"],
                     "addr_info": [{"family": "inet", "local": "10.0.0.5"}],
                     "xdp": {"mode": 2, "prog": {"id": 17, "name": "xdp_server_prog"}}}

    def run_check(self, role="server", address="10.0.0.5", data=None):
        return subprocess.run(
            [sys.executable, str(Path(__file__).with_name("check_demo_xdp.py")), role, address],
            input=data if data is not None else json.dumps([self.link]),
            capture_output=True, text=True,
        ).returncode

    def test_apply_checks_both_roles_before_widening(self):
        repo = Path(__file__).resolve().parents[2]
        workflow = (repo / ".github/workflows/infra-demo.yml").read_text()
        gate = workflow.split("      - name: Require an attached XDP filter", 1)[1].split(
            "      - name: Terraform Apply", 1)[0]
        self.assertIn("set -euo pipefail", gate)
        self.assertIn("systemctl is-active --quiet nhp-${label}d && sudo -n ip -j -details addr show", gate)
        self.assertIn('check_demo_xdp.py" "$label" "$host_ip"', gate)
        self.assertIn('require_xdp "$SERVER_PRIV" "server"', gate)
        self.assertIn('require_xdp "$AC_PRIV" "ac"', gate)

    def test_role_and_name(self):
        self.assertEqual(self.run_check(), 0)
        self.assertNotEqual(self.run_check("ac"), 0)
        self.link["xdp"]["prog"]["name"] = "xdp_white_prog"
        self.assertEqual(self.run_check("ac"), 0)
        self.assertNotEqual(self.run_check(), 0)
        self.assertNotEqual(self.run_check("relay"), 0)

    def test_wrong_interface(self):
        unfiltered = {**self.link, "addr_info": [{"family": "inet", "local": "10.0.0.6"}]}
        del unfiltered["xdp"]
        self.assertNotEqual(self.run_check(address="10.0.0.6", data=json.dumps([self.link, unfiltered])), 0)
        self.assertNotEqual(self.run_check(address="10.0.0.7"), 0)
        self.assertNotEqual(self.run_check(data=json.dumps([self.link, self.link])), 0)

    def test_down(self):
        self.link["operstate"] = "DOWN"
        self.assertNotEqual(self.run_check(), 0)

    def test_wrong_mode(self):
        for mode in [1, 2.0, "2", None]:
            with self.subTest(mode=mode):
                self.link["xdp"]["mode"] = mode
                self.assertNotEqual(self.run_check(), 0)

    def test_invalid_id(self):
        for value in [None, False, True, "1", 0, -1]:
            with self.subTest(value=value):
                self.link["xdp"]["prog"]["id"] = value
                self.assertNotEqual(self.run_check(), 0)

    def test_incomplete(self):
        for data in ["", "[]", "[null]", "{}", "truncated"]:
            self.assertNotEqual(self.run_check(data=data), 0)
        del self.link["xdp"]["prog"]["name"]
        self.assertNotEqual(self.run_check(), 0)


if __name__ == "__main__":
    unittest.main()
