"""Infrastructure plan/apply cannot rotate a CA without an explicit choice."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import textwrap
import unittest


class StealthCASyncTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.temp = tempfile.TemporaryDirectory()
        cls.addClassCleanup(cls.temp.cleanup)
        cls.root = Path(cls.temp.name)
        cls.pairs = []
        for index in range(2):
            cert, key = cls.root / f'ca{index}.crt', cls.root / f'ca{index}.key'
            subprocess.run(['openssl', 'req', '-x509', '-newkey', 'rsa:2048', '-nodes',
                '-keyout', str(key), '-out', str(cert), '-subj', '/CN=ephemeral-ca-test',
                '-days', '1', '-addext', 'basicConstraints=critical,CA:TRUE'],
                check=True, capture_output=True, timeout=20)
            cls.pairs.append((cert.read_text(), key.read_text()))
        workflow = Path(__file__).resolve().parents[2] / '.github/workflows/infra-demo.yml'
        step = workflow.read_text().split('      - name: Check or sync stealth CA\n', 1)[1]
        assert '        shell: bash\n' in step.split('        run: |\n', 1)[0]
        body = step.split('        run: |\n', 1)[1].split('      - name: Fetch secrets', 1)[0]
        cls.script = textwrap.dedent(body).replace('${{ env.AWS_REGION }}', '$AWS_REGION')
        fake_aws = cls.root / 'aws'
        fake_aws.write_text('''#!/bin/sh
case "$1 $2" in
  'secretsmanager get-secret-value') cat "$CA_TEST_RESPONSE" ;;
  'secretsmanager put-secret-value') echo put >> "$CA_TEST_WRITES"; echo '{}' ;;
  *) exit 3 ;;
esac
''')
        fake_aws.chmod(0o755)

    def run_guard(self, action, allowed, matching, configured=True):
        cert, key = self.pairs[0]
        existing_cert, existing_key = self.pairs[0 if matching else 1]
        response = self.root / 'response.json'
        response.write_text(json.dumps({'VersionId': 'test-version', 'SecretString': json.dumps({
            'stealth_ca_cert': existing_cert, 'stealth_ca_key': existing_key})}))
        writes = self.root / 'writes'
        writes.unlink(missing_ok=True)
        env = {**os.environ, 'PATH': str(self.root) + os.pathsep + os.environ['PATH'],
            'CA_TEST_RESPONSE': str(response), 'CA_TEST_WRITES': str(writes),
            'AWS_REGION': 'us-east-2', 'TF_ACTION': action,
            'SYNC_STEALTH_CA': 'true' if allowed else 'false',
            'STEALTH_CA_CERT': cert if configured else '',
            'STEALTH_CA_KEY': key if configured else ''}
        result = subprocess.run(['bash', '-e', '-o', 'pipefail', '-c', self.script],
            env=env, capture_output=True, text=True, timeout=10)
        self.assertNotIn(key, result.stdout + result.stderr)
        self.assertNotIn(existing_key, result.stdout + result.stderr)
        return result, writes.exists()

    def test_only_explicit_apply_can_write_a_different_ca(self):
        for action in ('plan', 'apply'):
            for allowed in (False, True):
                for matching in (False, True):
                    with self.subTest(action=action, allowed=allowed, matching=matching):
                        result, wrote = self.run_guard(action, allowed, matching)
                        self.assertEqual(wrote, action == 'apply' and allowed and not matching)
                        self.assertEqual(result.returncode == 0, matching or allowed)
                        if action == 'plan' and allowed and not matching:
                            self.assertIn('::warning::', result.stdout)
                        if not matching and not allowed:
                            self.assertIn('cannot rotate CA keys', result.stderr)

    def test_unconfigured_inputs_preserve_the_existing_ca(self):
        result, wrote = self.run_guard('apply', False, False, configured=False)
        self.assertEqual(result.returncode, 0)
        self.assertFalse(wrote)


if __name__ == '__main__':
    unittest.main()
