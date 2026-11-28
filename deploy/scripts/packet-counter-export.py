#!/usr/bin/python3
"""Export the attached XDP map, never audit samples or iptables counters."""
import argparse
import json
import subprocess
import sys
import tempfile
import time
import urllib.request
from datetime import datetime, timezone
from pathlib import Path


def command(*args):
    return json.loads(subprocess.check_output(args, timeout=5))


def cpu_count(value):
    if type(value) is int and value >= 0:
        return value
    # bpftool without BTF prints a native-endian byte array.
    if isinstance(value, list) and len(value) == 8:
        return int.from_bytes(bytes(int(b, 16) for b in value), sys.byteorder)
    raise ValueError('Unexpected blocked-packet map value')


def snapshot(interface):
    devices = command('bpftool', '-j', 'net', 'show', 'dev', interface)
    attached = [p for dev in devices for p in dev.get('xdp', [])]
    if len(attached) != 1:
        raise ValueError('Expected one attached ingress XDP program')
    program = command('bpftool', '-j', 'prog', 'show', 'id', str(attached[0]['id']))
    if isinstance(program, list):
        program = program[0]
    maps = [command('bpftool', '-j', 'map', 'show', 'id', str(i)) for i in program['map_ids']]
    counters = [m for m in maps if m['name'] == 'blocked_pkts' and m['type'] == 'percpu_array']
    if len(counters) != 1:
        raise ValueError('Attached filter has no exact blocked-packet counter')
    counter = counters[0]
    rows = command('bpftool', '-j', 'map', 'dump', 'id', str(counter['id']))
    if len(rows) != 1 or not rows[0].get('values'):
        raise ValueError('Unexpected blocked-packet map shape')
    count = sum(cpu_count(v['value']) for v in rows[0]['values'])
    # Verify that a filter reload did not move us to a retired map during the read.
    after = command('bpftool', '-j', 'net', 'show', 'dev', interface)
    if after != devices:
        raise ValueError('XDP attachment changed during sample')
    metadata = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    token_request = urllib.request.Request('http://169.254.169.254/latest/api/token', method='PUT',
        headers={'X-aws-ec2-metadata-token-ttl-seconds': '60'})
    with metadata.open(token_request, timeout=2) as response:
        token = response.read().decode()
    request = urllib.request.Request('http://169.254.169.254/latest/meta-data/instance-id',
        headers={'X-aws-ec2-metadata-token': token})
    with metadata.open(request, timeout=2) as response:
        instance = response.read().decode()
    started = datetime.fromtimestamp(program['loaded_at'], timezone.utc).isoformat()
    generation = Path('/proc/sys/kernel/random/boot_id').read_text().strip() + '-' + str(counter['id'])
    return {'instance': instance, 'generation': generation, 'schemaVersion': 1,
        'observedAt': datetime.now(timezone.utc).isoformat(), 'startedAt': started, 'count': count}


def publish(data, bucket, source, region):
    key = f"packet-input/{source}/{data['instance']}/{data['generation']}.json"
    payload = {k: data[k] for k in ('schemaVersion', 'observedAt', 'startedAt', 'count')}
    with tempfile.NamedTemporaryFile(mode='w') as output:
        json.dump(payload, output, separators=(',', ':'))
        output.flush()
        subprocess.run(['aws', 's3api', 'put-object', '--region', region, '--bucket', bucket,
            '--key', key, '--body', output.name, '--content-type', 'application/json',
            '--server-side-encryption', 'AES256'], check=True, stdout=subprocess.DEVNULL, timeout=8)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--interface', default='ens5')
    parser.add_argument('--bucket')
    parser.add_argument('--source', choices=('qurl', 'opennhp'), default='qurl')
    parser.add_argument('--region', default='us-east-1')
    parser.add_argument('--sample', action='store_true')
    args = parser.parse_args()
    if args.sample:
        print(json.dumps(snapshot(args.interface), separators=(',', ':')))
        return
    if not args.bucket:
        parser.error('--bucket is required to publish')
    while True:
        start = time.monotonic()
        # A failed read or write fails the service; systemd restarts it and journals the error.
        publish(snapshot(args.interface), args.bucket, args.source, args.region)
        time.sleep(max(0, 10 - (time.monotonic() - start)))


if __name__ == '__main__':
    main()
