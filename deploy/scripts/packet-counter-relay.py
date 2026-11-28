#!/usr/bin/env python3
"""Use the existing restricted collector key to upload compact XDP snapshots."""
import json
import os
import runpy
import subprocess
import time
from pathlib import Path

publish = runpy.run_path('/usr/local/bin/nhp-packet-counter')['publish']
root = Path('/home/ec2-user/xdpstats')
while True:
    start = time.monotonic()
    failed = False
    for line in (root / 'sources.conf').read_text().splitlines():
        if not line.strip() or line.lstrip().startswith('#'):
            continue
        name, user, host, _ = line.split()
        try:
            raw = subprocess.check_output(['ssh', '-F', '/dev/null', '-i',
                '/home/ec2-user/.ssh/stats_collector_key', '-o', 'IdentitiesOnly=yes',
                '-o', 'StrictHostKeyChecking=yes', '-o', 'BatchMode=yes',
                '-o', 'ConnectTimeout=3', '-o',
                'UserKnownHostsFile=/home/ec2-user/.ssh/known_hosts', f'{user}@{host}',
                'snapshot'], timeout=5)
            publish(json.loads(raw), os.environ['PACKET_STATS_BUCKET'], 'opennhp', 'us-east-1')
        except Exception:
            # Finish the other source before failing visibly and letting systemd restart.
            print(f'Packet snapshot failed for {name}', flush=True)
            failed = True
    if failed:
        raise SystemExit(1)
    time.sleep(max(0, 10 - (time.monotonic() - start)))
