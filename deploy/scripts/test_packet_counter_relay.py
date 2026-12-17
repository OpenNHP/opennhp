import importlib.util
import io
import json
import os
from datetime import datetime, timezone, timedelta
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('relay', Path(__file__).with_name('packet-counter-relay.py'))
relay = importlib.util.module_from_spec(spec)
spec.loader.exec_module(relay)


def sample():
    now = datetime.now(timezone.utc)
    return {'schemaVersion': 1, 'count': 5, 'instance': 'i-1234567890abcdef0',
        'generation': '12345678-1234-1234-1234-123456789abc-1',
        'observedAt': now.isoformat(), 'startedAt': (now - timedelta(seconds=1)).isoformat()}


class RelayTest(unittest.TestCase):
    def test_invalid_paths_counts_and_timestamps_are_rejected(self):
        for key, value in [('instance', '../outside'), ('generation', '../outside'),
                           ('count', -1), ('count', True), ('count', 2**53),
                           ('observedAt', '2026-11-28'), ('schemaVersion', True)]:
            with self.subTest(key=key, value=value), self.assertRaises(ValueError):
                relay.validated({**sample(), key: value})

    def test_uploads_only_bounded_fields_to_the_configured_destination(self):
        calls = []
        def run(args, **kwargs):
            calls.append((args, json.loads(Path(args[args.index('--body') + 1]).read_text())))
        data = sample()
        with patch.dict(os.environ, {'PACKET_STATS_REGION': 'us-east-2', 'PACKET_STATS_BUCKET': 'test-bucket'}), \
             patch.object(relay.subprocess, 'run', side_effect=run):
            relay.publish({**data, 'unused': 'withheld'})
        args, payload = calls[0]
        self.assertIn('packet-input/opennhp/' + data['instance'] + '/' + data['generation'] + '.json', args)
        self.assertEqual(set(payload), {'schemaVersion', 'count', 'observedAt', 'startedAt'})
        self.assertLess(len(json.dumps(payload)), 2048)

    def test_persist_writes_atomically_and_publish_is_optional_without_bucket(self):
        import tempfile
        data = sample()
        with tempfile.TemporaryDirectory() as tmp, patch.object(relay, 'ROOT', Path(tmp)):
            relay.persist('server', data['instance'], data['generation'], data)
            directory = Path(tmp) / 'counter' / 'server' / data['instance']
            files = list(directory.iterdir())
            self.assertEqual([f.name for f in files], [data['generation'] + '.json'])
            saved = json.loads(files[0].read_text())
            self.assertEqual(saved['source'], 'server')
            self.assertEqual(saved['count'], 5)
            with self.assertRaises(ValueError):
                relay.persist('../x', data['instance'], data['generation'], data)
        with patch.dict(os.environ, {}, clear=True), patch.object(relay.subprocess, 'run') as run:
            relay.publish(data)
        run.assert_not_called()

    def test_a_failed_source_and_bad_config_do_not_stop_the_healthy_source(self):
        config = 'server ec2-user server /logs\ninvalid\nac ec2-user ac /logs\n'
        results = [subprocess.CalledProcessError(1, ['ssh'], stderr=b'missing counter'),
                   subprocess.CompletedProcess(['ssh'], 0, stdout=json.dumps(sample()).encode())]
        with patch.object(Path, 'read_text', return_value=config), \
             patch.object(relay.subprocess, 'run', side_effect=results), \
             patch.object(relay, 'persist'), patch.object(relay, 'publish') as publish, patch('sys.stdout', new_callable=io.StringIO) as log:
            relay.collect_once()
        self.assertEqual(publish.call_count, 1)
        self.assertIn('missing counter', log.getvalue())
        self.assertIn('<configuration>', log.getvalue())


if __name__ == '__main__':
    unittest.main()
