"""A rejected sudoers file must never replace the live policy."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


class InstallerTest(unittest.TestCase):
    def test_sudoers_is_installed_only_after_validation(self):
        script = Path(__file__).with_name('install-packet-sampler.sh')
        for reject in (False, True):
            with self.subTest(reject=reject), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                log = root / 'calls'
                commands = {
                    'dnf': '#!/bin/sh\nexit 0\n',
                    'bpftool': '#!/bin/sh\nexit 0\n',
                    'install': '#!/bin/sh\nprintf "install %s\\n" "$*" >> "$PACKET_TEST_LOG"\n',
                    'visudo': '#!/bin/sh\necho validate >> "$PACKET_TEST_LOG"\nexit "$PACKET_TEST_REJECT"\n',
                }
                for name, content in commands.items():
                    path = root / name
                    path.write_text(content)
                    path.chmod(0o755)
                env = {**os.environ, 'PATH': str(root) + os.pathsep + os.environ['PATH'],
                    'TMPDIR': directory, 'PACKET_TEST_LOG': str(log),
                    'PACKET_TEST_REJECT': '1' if reject else '0'}
                result = subprocess.run(['bash', str(script)], env=env, capture_output=True, timeout=5)
                calls = log.read_text().splitlines()
                policy = [i for i, call in enumerate(calls) if '-m 0440' in call]
                if reject:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertEqual(policy, [])
                else:
                    self.assertEqual(result.returncode, 0)
                    self.assertEqual(len(policy), 1)
                    self.assertLess(calls.index('validate'), policy[0])


if __name__ == '__main__':
    unittest.main()
