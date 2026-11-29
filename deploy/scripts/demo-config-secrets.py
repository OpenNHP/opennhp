#!/usr/bin/env python3
"""Keep daemon private keys behind the public Actions artifact boundary."""
import json
import os
from pathlib import Path
import subprocess
import sys
import tomllib

FIELDS = {role: f'nhp_{role}_private_key' for role in ('server', 'ac', 'relay')}
MANIFEST = 'private-key-version.json'


def private_field(role):
    return 'privateKeyBase64' if role == 'relay' else 'PrivateKeyBase64'


def marker(role):
    return f'__NHP_{role.upper()}_PRIVATE_KEY__'


def redact(root, secret, version):
    if not isinstance(version, str) or not version:
        raise ValueError('A pinned secret version is required')
    pending = {}
    for role, field in FIELDS.items():
        path = root / role / 'config.toml'
        text = path.read_text()
        key = secret.get(field)
        if not isinstance(key, str) or not key or tomllib.loads(text).get(private_field(role)) != key:
            raise ValueError('Rendered daemon private key differs from secret custody')
        pending[path] = text.replace(key, marker(role))
    # Refuse any other secret that a future template accidentally renders.
    sensitive = [value for name, value in secret.items()
                 if isinstance(value, str) and value and 'public' not in name.lower()
                 and any(word in name.lower() for word in ('private', 'secret', 'password', 'token', 'session_key', 'envelope_key', 'signing_key', 'cookie'))]
    for path in root.rglob('*'):
        if path.is_file():
            text = pending.get(path, path.read_text())
            if any(value in text for value in sensitive):
                raise ValueError('Sensitive value remains in shared configs')
    for path, text in pending.items():
        path.write_text(text)
        path.chmod(0o600)
    (root / MANIFEST).write_text(json.dumps({'version': version}) + '\n')


def restore(root, role, secret):
    path = root / role / 'config.toml'
    text = path.read_text()
    key = secret.get(FIELDS[role])
    if not isinstance(key, str) or not key or tomllib.loads(text).get(private_field(role)) != marker(role):
        raise ValueError('Expected private-key marker and pinned secret value')
    restored = text.replace(marker(role), key)
    if tomllib.loads(restored).get(private_field(role)) != key:
        raise ValueError('Invalid pinned private key rendering')
    path.write_text(restored)
    path.chmod(0o600)


def main():
    os.umask(0o077)
    action, directory, *roles = sys.argv[1:]
    root = Path(directory)
    args = ['aws', 'secretsmanager', 'get-secret-value', '--secret-id', 'opennhp/demo', '--output', 'json']
    if action == 'restore':
        if len(roles) != 1 or roles[0] not in FIELDS:
            raise ValueError('Expected one daemon role')
        version = json.loads((root / MANIFEST).read_text())['version']
        if not isinstance(version, str) or not version:
            raise ValueError('A pinned secret version is required')
        args += ['--version-id', version]
    elif action != 'redact' or roles:
        raise ValueError('Expected redact or restore')
    response = json.loads(subprocess.run(args, check=True, capture_output=True).stdout)
    secret = json.loads(response['SecretString'])
    if action == 'redact':
        redact(root, secret, response['VersionId'])
    else:
        if response['VersionId'] != version:
            raise ValueError('Secret version differs from artifact custody')
        restore(root, roles[0], secret)


if __name__ == '__main__':
    try:
        main()
    except Exception:
        print('Demo config secret boundary failed; secret details withheld', file=sys.stderr)
        sys.exit(1)
