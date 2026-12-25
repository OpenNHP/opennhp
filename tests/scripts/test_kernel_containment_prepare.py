"""Check the download boundary without host, package or firewall changes."""
import hashlib
from pathlib import Path
import shlex
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]


class PreparationTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.policy = Path(tmp.name) / '90-layerv-mptcp.conf'
        source = (ROOT / 'scripts/prepare-kernel-containment.sh').read_text()
        path = '/etc/sysctl.d/90-layerv-mptcp.conf'
        self.assertEqual(source.count(path), 1)
        self.script = source.replace(path, shlex.quote(str(self.policy)))

    @staticmethod
    def sysctl_stub(write=0, value='0', read=0):
        return f"""
sysctl() {{
  case "$*" in
    '-w net.mptcp.enabled=0') echo write; return {write} ;;
    '-n net.mptcp.enabled') echo read >&2; echo '{value}'; return {read} ;;
    *) return 89 ;;
  esac
}}
"""

    def test_policy_failure_stops_before_tool_check(self):
        checks = [(1, '0', 0), (0, '1', 0), (0, '0', 1), (0, '', 0)]
        for write, value, read in checks:
            with self.subTest(write=write, value=value, read=read):
                self.assert_stopped(self.sysctl_stub(write, value, read))
                self.assertFalse(self.policy.exists())
        self.policy.mkdir()  # A directory cannot accept the configuration write.
        self.assert_stopped(self.sysctl_stub())
        self.assertEqual(list(self.policy.parent.iterdir()), [self.policy])

    def test_interrupted_policy_install_preserves_old_file(self):
        self.policy.write_text('previous setting')
        self.assert_stopped(self.sysctl_stub() + 'mv() { return 1; }\n')
        self.assertEqual(self.policy.read_text(), 'previous setting')
        self.assertEqual(list(self.policy.parent.iterdir()), [self.policy])

    def test_bad_persisted_value_stops_before_tool_check(self):
        corrupt = 'mv() { builtin command mv "$@" && echo bad > "${!#}"; }\n'
        self.assert_stopped(self.sysctl_stub() + corrupt)
        self.assertEqual(self.policy.read_text(), 'bad\n')

    def assert_stopped(self, stub):
        script = stub + 'command() { echo tool-check; exit 0; }\n' + self.script
        result = subprocess.run(['bash', '-c', script], capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertNotIn(b'tool-check', result.stdout)

    def test_download_requires_actual_qualified_kernel_and_owner(self):
        cases = [
            (False, '6.1.189-236.400.amzn2023.x86_64', 'kernel-6.1.189-236.400.amzn2023.x86_64', 0, 0, True),
            (False, '6.12.113-138.209.amzn2023.x86_64', 'kernel6.12-6.12.113-138.209.amzn2023.x86_64', 0, 0, True),
            (False, '6.12.115-140.210.amzn2023.x86_64', 'kernel6.12-6.12.115-140.210.amzn2023.x86_64', 0, 0, True),
            (False, '6.12.115-140.210.amzn2023.x86_64', 'kernel6.12-6.12.113-138.209.amzn2023.x86_64', 0, 0, False),
            (False, '6.12.115-140.210.amzn2023.x86_64', 'kernel6.12-6.12.115-140.210.amzn2023.x86_64\nother', 0, 0, False),
            (False, '6.12.115-140.210.amzn2023.x86_64', 'kernel6.12-6.12.115-140.210.amzn2023.x86_64', 1, 0, False),
            (False, '6.12.116-141.211.amzn2023.x86_64', 'kernel6.12-6.12.116-141.211.amzn2023.x86_64', 0, 0, False),
            (False, '6.1.188-233.393.amzn2023.x86_64', 'kernel-old', 0, 0, False),
            (False, '6.1.189-236.400.amzn2023.x86_64', 'kernel-wrong', 0, 0, False),
            (False, '6.1.189-236.400.amzn2023.x86_64', 'kernel-6.1.189-236.400.amzn2023.x86_64\nother', 0, 0, False),
            (False, '6.1.189-236.400.amzn2023.x86_64', 'kernel-6.1.189-236.400.amzn2023.x86_64', 1, 0, False),
            (False, '6.1.189-236.400.amzn2023.x86_64', 'kernel-6.1.189-236.400.amzn2023.x86_64', 0, 1, False),
            (True, 'old-kernel', 'old-owner', 0, 0, True),
        ]
        for tools, kernel, owner, rpm_status, dnf_status, allowed in cases:
            with self.subTest(kernel=kernel, owner=owner, tools=tools), tempfile.TemporaryDirectory() as tmp:
                trace = Path(tmp) / 'trace'
                stubs = self.sysctl_stub() + f"""
command() {{ if [[ "$*" == '-v iptables' ]]; then return {0 if tools else 1}; fi; builtin command "$@"; }}
uname() {{ [[ "$*" == '-r' ]] || return 89; printf '%s\\n' {shlex.quote(kernel)}; }}
rpm() {{
  [[ "$*" == {shlex.quote('-qf /boot/vmlinuz-' + kernel + ' --qf %{NAME}-%{VERSION}-%{RELEASE}.%{ARCH}')} ]] || return 89
  printf '%s\\n' {shlex.quote(owner)}; return {rpm_status}
}}
dnf() {{ [[ "$*" == 'install -y iptables-nft' ]] || return 89; touch {shlex.quote(str(trace))}; return {dnf_status}; }}
"""
                result = subprocess.run(['bash', '-c', stubs + self.script], capture_output=True)
                self.assertIn(b'write', result.stdout)
                self.assertIn(b'read', result.stderr)
                self.assertEqual(self.policy.read_text(), 'net.mptcp.enabled = 0\n')
                self.assertEqual(self.policy.stat().st_mode & 0o777, 0o644)
                self.policy.unlink()
                self.assertEqual(result.returncode == 0, allowed, result.stderr)
                self.assertEqual(trace.exists(), not tools and (allowed or dnf_status == 1))

    def test_all_six_callers_prepare_before_original_installer(self):
        installer = ROOT / 'scripts/mitigate-cve-2026-98432.sh'
        self.assertEqual(hashlib.sha256(installer.read_bytes()).hexdigest(),
                         '60e172fd9ed5f66e035124d31732557e12692b1333ce49e1fdb478057245583c')
        ec2 = (ROOT / 'terraform/demo/ec2.tf').read_text()
        self.assertEqual(ec2.count('kernel_preparation_base64 = filebase64('), 3)
        for role in ('server', 'ac', 'relay'):
            script = (ROOT / f'terraform/demo/userdata/{role}.sh').read_text()
            self.assertLess(script.index('bash /run/layerv-kernel-containment-prepare.sh'),
                            script.index('bash /run/layerv-kernel-mitigation-bootstrap.sh'))
            self.assertNotIn('dnf install', script.split('bash /run/layerv-kernel-mitigation-bootstrap.sh')[0])
        workflow = (ROOT / '.github/workflows/deploy-demo-v2.yml').read_text()
        steps = workflow.split('- name: Apply and verify CVE-2026-98432 containment')[1:]
        self.assertEqual(len(steps), 3)
        for step in steps:
            step = step.split('\n      - name:', 1)[0]
            self.assertNotIn('dnf install', step)
            self.assertLess(step.index("'sudo bash -s' < repo/scripts/prepare-kernel-containment.sh"),
                            step.index("'set -eu"))


if __name__ == '__main__':
    unittest.main()
