import importlib.util
import json
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('boundary', Path(__file__).with_name('demo-config-secrets.py'))
boundary = importlib.util.module_from_spec(spec)
spec.loader.exec_module(boundary)


class ConfigSecretsTest(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        self.secret = {field: f'test-only-{role}-private-value' for role, field in boundary.FIELDS.items()}
        self.original = {}
        for role, field in boundary.FIELDS.items():
            path = self.root / role / 'config.toml'
            path.parent.mkdir()
            text = f'{boundary.private_field(role)} = "{self.secret[field]}"\nPublicKey = "public-test-value"\n'
            path.write_text(text)
            self.original[role] = text

    def test_artifact_has_no_private_keys_and_role_restore_is_exact(self):
        boundary.redact(self.root, self.secret, 'pinned-version')
        for key in self.secret.values():
            self.assertFalse(any(key in path.read_text() for path in self.root.rglob('*') if path.is_file()))
        for role in boundary.FIELDS:
            boundary.restore(self.root, role, self.secret)
            path = self.root / role / 'config.toml'
            self.assertEqual(path.read_text(), self.original[role])
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)

    def test_unexpected_secret_refuses_upload_without_partial_rewrites(self):
        self.secret['future_private_key'] = 'future-test-secret'
        (self.root / 'extra.toml').write_text('key = "future-test-secret"')
        with self.assertRaises(ValueError):
            boundary.redact(self.root, self.secret, 'version')
        for role in boundary.FIELDS:
            self.assertEqual((self.root / role / 'config.toml').read_text(), self.original[role])

    def test_wrong_missing_secret_and_unredacted_restore_fail(self):
        for secret in ({}, {**self.secret, 'nhp_ac_private_key': 'wrong'}):
            with self.assertRaises(ValueError):
                boundary.redact(self.root, secret, 'version')
        with self.assertRaises(ValueError):
            boundary.restore(self.root, 'server', self.secret)

    def test_all_daemon_consumers_restore_after_artifact_download(self):
        workflow = (Path(__file__).resolve().parents[2] / '.github/workflows/deploy-demo-v2.yml').read_text()
        self.assertLess(workflow.index('demo-config-secrets.py redact'), workflow.index('- name: Upload configs'))
        for role in boundary.FIELDS:
            start = workflow.index(f'  deploy-{role}:')
            end = workflow.find('\n  deploy-', start + 5)
            job = workflow[start:end if end != -1 else len(workflow)]
            self.assertLess(job.index('name: nhp-demo-configs'), job.index(f'demo-config-secrets.py restore ./configs {role}'))
            self.assertLess(job.index(f'demo-config-secrets.py restore ./configs {role}'), job.index('Apply and verify CVE-2026-98432 containment') if role != 'server' else job.index("Check this job's own SSH source"))

    def test_private_field_matches_actual_daemon_templates(self):
        root = Path(__file__).resolve().parents[2]
        for role in boundary.FIELDS:
            template = (root / f'deploy/config-templates/{role}/config.toml').read_text()
            self.assertIn(f'{boundary.private_field(role)} = "${{NHP_{role.upper()}_PRIVATE_KEY}}"', template)

    def test_cli_pins_version_and_rejects_mismatched_response_before_write(self):
        boundary.redact(self.root, self.secret, 'pinned-version')
        before = {role: (self.root / role / 'config.toml').read_text() for role in boundary.FIELDS}
        response = {'SecretString': json.dumps(self.secret), 'VersionId': 'wrong-version'}
        with patch.object(boundary.sys, 'argv', ['script', 'restore', str(self.root), 'server']), patch.object(boundary.subprocess, 'run') as run:
            run.return_value = SimpleNamespace(stdout=json.dumps(response).encode())
            with self.assertRaises(ValueError):
                boundary.main()
            self.assertEqual(run.call_args.args[0][-2:], ['--version-id', 'pinned-version'])
            for role in boundary.FIELDS:
                self.assertEqual((self.root / role / 'config.toml').read_text(), before[role])
            response['VersionId'] = 'pinned-version'
            run.return_value = SimpleNamespace(stdout=json.dumps(response).encode())
            boundary.main()
            self.assertEqual((self.root / 'server/config.toml').read_text(), self.original['server'])
            for role in ('ac', 'relay'):
                self.assertEqual((self.root / role / 'config.toml').read_text(), before[role])


if __name__ == '__main__':
    unittest.main()
