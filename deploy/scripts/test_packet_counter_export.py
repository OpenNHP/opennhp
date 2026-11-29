"""The exporter must follow the attached map, including after a filter reload."""
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch, MagicMock

spec = importlib.util.spec_from_file_location('exporter', Path(__file__).with_name('packet-counter-export.py'))
exporter = importlib.util.module_from_spec(spec)
spec.loader.exec_module(exporter)


class PacketExporterTest(unittest.TestCase):
    def test_per_cpu_values_and_raw_u64(self):
        self.assertEqual(exporter.cpu_count(7), 7)
        self.assertEqual(exporter.cpu_count(['01'] + ['00'] * 7), 1)
        self.assertEqual(exporter.cpu_count(['0x01'] + ['0x00'] * 7), 1)
        for bad in [True, -1, {}, ['00']]:
            with self.assertRaises(ValueError):
                exporter.cpu_count(bad)

    def test_reads_actual_bpftool_raw_per_cpu_shape_with_imdsv2(self):
        net = [{'xdp': [{'devname': 'ens5', 'mode': 'generic', 'id': 20}], 'tc': []}]
        prog = {'map_ids': [1], 'loaded_at': 1795900000}
        counter = {'id': 1, 'name': 'blocked_pkts', 'type': 'percpu_array'}
        rows = [{'key': ['0x00'] * 4, 'values': [
            {'cpu': 0, 'value': ['0x02'] + ['0x00'] * 7},
            {'cpu': 1, 'value': ['0x03'] + ['0x00'] * 7}]}]
        response = MagicMock()
        response.__enter__.return_value.read.side_effect = [b'token', b'i-1234567890abcdef0']
        opener = MagicMock()
        opener.open.return_value = response
        boot = '12345678-1234-1234-1234-123456789abc'
        with patch.object(exporter, 'command', side_effect=[net, prog, counter, rows, net]), \
             patch('urllib.request.build_opener', return_value=opener), \
             patch.object(Path, 'read_text', return_value=boot):
            data = exporter.snapshot('ens5')
        self.assertEqual(data['count'], 5)
        self.assertEqual(data['instance'], 'i-1234567890abcdef0')
        self.assertEqual(data['generation'], boot + '-1')
        self.assertEqual(opener.open.call_count, 2)

    def test_missing_map_and_attachment_change_are_not_published(self):
        net = [{'xdp': [{'id': 20}]}]
        prog = {'map_ids': [1], 'loaded_at': 1795900000}
        counter = {'id': 1, 'name': 'blocked_pkts', 'type': 'percpu_array'}
        rows = [{'key': 0, 'values': [{'cpu': 0, 'value': 2}, {'cpu': 1, 'value': 3}]}]
        with patch.object(exporter, 'command', side_effect=[net, prog, counter, rows, []]):
            with self.assertRaisesRegex(ValueError, 'attachment changed'):
                exporter.snapshot('ens5')
        with patch.object(exporter, 'command', side_effect=[net, prog, {**counter, 'name': 'events'}]):
            with self.assertRaisesRegex(ValueError, 'no exact'):
                exporter.snapshot('ens5')


if __name__ == '__main__':
    unittest.main()
