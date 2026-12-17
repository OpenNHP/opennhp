#!/usr/bin/python3
"""Upload bounded counter snapshots through the existing restricted collector key."""
import json
import os
import re
import subprocess
import tempfile
import time
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path('/home/ec2-user/xdpstats')
INSTANCE = re.compile(r'i-(?:[0-9a-f]{8}|[0-9a-f]{17})')
GENERATION = re.compile(r'[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}-[1-9][0-9]{0,9}')


def validated(data):
    if not isinstance(data, dict) or type(data.get('schemaVersion')) is not int or data['schemaVersion'] != 1:
        raise ValueError('Invalid snapshot schema')
    if not isinstance(data.get('instance'), str) or not INSTANCE.fullmatch(data['instance']):
        raise ValueError('Invalid instance identity')
    if not isinstance(data.get('generation'), str) or not GENERATION.fullmatch(data['generation']):
        raise ValueError('Invalid generation identity')
    if int(data['generation'].rsplit('-', 1)[1]) > 2**32 - 1:
        raise ValueError('Invalid map ID')
    if type(data.get('count')) is not int or not 0 <= data['count'] <= 2**53 - 1:
        raise ValueError('Invalid packet count')
    times = {}
    for key in ('observedAt', 'startedAt'):
        if not isinstance(data.get(key), str):
            raise ValueError('Missing snapshot time')
        try:
            parsed = datetime.fromisoformat(data[key])
        except ValueError:
            raise ValueError("Invalid snapshot timestamp") from None
        if parsed.tzinfo is None:
            raise ValueError('Snapshot time needs a timezone')
        times[key] = parsed.astimezone(timezone.utc)
    if times['startedAt'] > times['observedAt'] or (times['observedAt'] - datetime.now(timezone.utc)).total_seconds() > 30:
        raise ValueError('Invalid snapshot time order')
    payload = {'schemaVersion': 1, 'count': data['count'],
               **{key: value.isoformat() for key, value in times.items()}}
    return data['instance'], data['generation'], payload


def persist(source, instance, generation, data):
    """Atomically write one validated snapshot under ROOT/counter.

    The temp file lives in the target directory (never /tmp: the unit has
    PrivateTmp) so os.replace stays on one filesystem.
    """
    if not re.fullmatch(r'[A-Za-z0-9_-]{1,32}', source):
        raise ValueError('Invalid source name')
    directory = ROOT / 'counter' / source / instance
    directory.mkdir(parents=True, exist_ok=True, mode=0o750)
    body = json.dumps({'source': source, **data}, separators=(',', ':'))
    with tempfile.NamedTemporaryFile('w', dir=directory, delete=False) as out:
        temp = out.name
        try:
            out.write(body)
            out.flush()
            os.fsync(out.fileno())
            os.chmod(temp, 0o640)
            os.replace(temp, directory / f'{generation}.json')
        except BaseException:
            try:
                os.unlink(temp)
            except FileNotFoundError:
                pass
            raise


def publish(data):
    instance, generation, payload = validated(data)
    region = os.environ.get('PACKET_STATS_REGION')
    bucket = os.environ.get('PACKET_STATS_BUCKET')
    if not region or not bucket:
        return  # S3 upload is optional; the local snapshot feeds the stats site
    body = json.dumps(payload, separators=(',', ':'))
    if len(body.encode()) > 2048:
        raise ValueError('Snapshot is too large')
    with tempfile.NamedTemporaryFile(mode='w') as output:
        output.write(body)
        output.flush()
        subprocess.run(['aws', 's3api', 'put-object', '--region', region,
            '--bucket', bucket, '--key',
            f'packet-input/opennhp/{instance}/{generation}.json', '--body', output.name,
            '--content-type', 'application/json', '--server-side-encryption', 'AES256'],
            check=True, stdout=subprocess.DEVNULL, timeout=8)


def collect_once():
    for line in (ROOT / 'sources.conf').read_text().splitlines():
        if not line.strip() or line.lstrip().startswith('#'):
            continue
        name = '<configuration>'
        try:
            name, user, host, _ = line.split()
            result = subprocess.run(['ssh', '-F', '/dev/null', '-i',
                '/home/ec2-user/.ssh/stats_collector_key', '-o', 'IdentitiesOnly=yes',
                '-o', 'StrictHostKeyChecking=yes', '-o', 'BatchMode=yes',
                '-o', 'ConnectTimeout=3', '-o',
                'UserKnownHostsFile=/home/ec2-user/.ssh/known_hosts', f'{user}@{host}',
                'snapshot'], check=True, capture_output=True, timeout=12)
            if len(result.stdout) > 2048:
                raise ValueError('Remote snapshot is too large')
            data = json.loads(result.stdout)
            instance, generation, _ = validated(data)
            persist(name, instance, generation, data)
            publish(data)
        except Exception as error:
            detail = getattr(error, 'stderr', None)
            if isinstance(detail, bytes):
                detail = detail.decode(errors='replace')[:512]
            print(f'Packet snapshot failed for {name}: {error!r}; stderr={detail!r}', flush=True)


def main():
    while True:
        start = time.monotonic()
        collect_once()
        time.sleep(max(0, 10 - (time.monotonic() - start)))


if __name__ == '__main__':
    main()
