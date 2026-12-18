#!/usr/bin/env python3
"""Keep sensitive Terraform plans in the versioned, private state bucket only."""
import copy
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys


def command(*args):
    return subprocess.run(args, check=True, capture_output=True).stdout


def aws(*args):
    return json.loads(command('aws', *args, '--output', 'json'))


def digest(data):
    return hashlib.sha256(data).hexdigest()


def canonical(value):
    return json.dumps(value, sort_keys=True, separators=(',', ':')).encode()


def canonical_plan(value):
    value = copy.deepcopy(value)
    # Terraform can reorder dependency references when rendering the same binary.
    def normalize(module):
        for resource in module.get('resources', []):
            for expression in resource.get('expressions', {}).values():
                if 'references' in expression:
                    expression['references'].sort()
        for call in module.get('module_calls', {}).values():
            normalize(call.get('module', {}))
    normalize(value.get('configuration', {}).get('root_module', {}))
    return canonical(value)


def reference(value):
    ref = json.loads(value)
    if set(ref) != {'run', 'attempt', 'version', 'sha256'}:
        raise ValueError('Invalid plan reference fields')
    if any(not isinstance(ref[k], str) or not re.fullmatch(r'[1-9][0-9]*', ref[k])
           for k in ('run', 'attempt')):
        raise ValueError('Invalid run or attempt')
    if not isinstance(ref['version'], str) or not ref['version'] or ref['version'] == 'null':
        raise ValueError('A versioned manifest is required')
    if not isinstance(ref['sha256'], str) or not re.fullmatch('[0-9a-f]{64}', ref['sha256']):
        raise ValueError('A reviewed manifest SHA256 is required')
    return ref


def private_bucket(bucket):
    config = aws('s3api', 'get-public-access-block', '--bucket', bucket)['PublicAccessBlockConfiguration']
    if not all(config.get(k) is True for k in ('BlockPublicAcls', 'IgnorePublicAcls',
                                               'BlockPublicPolicy', 'RestrictPublicBuckets')):
        raise ValueError('State bucket public access is not blocked')
    if aws('s3api', 'get-bucket-policy-status', '--bucket', bucket)['PolicyStatus']['IsPublic']:
        raise ValueError('State bucket policy is public')
    if aws('s3api', 'get-bucket-versioning', '--bucket', bucket).get('Status') != 'Enabled':
        raise ValueError('State bucket versioning is required')
    rules = aws('s3api', 'get-bucket-encryption', '--bucket', bucket)['ServerSideEncryptionConfiguration']['Rules']
    if not rules or any(r['ApplyServerSideEncryptionByDefault']['SSEAlgorithm'] != 'aws:kms' for r in rules):
        raise ValueError('State bucket KMS encryption is required')


def expiring_plans(bucket):
    rules = aws('s3api', 'get-bucket-lifecycle-configuration', '--bucket', bucket)['Rules']
    for rule in rules:
        if (rule.get('Status') == 'Enabled'
                and rule.get('Filter') == {'Prefix': 'demo/reviewed-plans/'}
                and rule.get('Expiration', {}).get('Days') == 1
                and rule.get('NoncurrentVersionExpiration') == {'NoncurrentDays': 1}):
            return
    raise ValueError('Current and noncurrent private plans require automatic expiry')


def canonical_state(state):
    # Terraform can emit the same check records in a different order on each pull.
    # Keep every record, including duplicates, and all nested order intact.
    if isinstance(state.get('check_results'), list):
        state = {**state, 'check_results': sorted(state['check_results'], key=canonical)}
    return canonical(state)


def custody():
    return {
        'source': os.environ['GITHUB_SHA'],
        'terraform': json.loads(command('terraform', 'version', '-json'))['terraform_version'],
        'providers': digest(Path('.terraform.lock.hcl').read_bytes()),
        'state': digest(canonical_state(json.loads(command('terraform', 'state', 'pull')))),
        'secret_version': aws('secretsmanager', 'get-secret-value', '--secret-id', 'opennhp/demo',
                              '--query', '{version:VersionId}')['version'],
        'ports': [os.environ['OPEN_ALL_PORTS'], os.environ['OPEN_AC_ALL_PORTS']],
    }


def plan_secret_version(document):
    address = 'data.aws_secretsmanager_secret_version.demo'
    if any(r['address'] == address and 'read' in r['change']['actions']
           for r in document.get('resource_changes', [])):
        raise ValueError('Deferred secret read is not a version-pinned plan')
    resources = document['prior_state']['values']['root_module']['resources']
    versions = [r['values']['version_id'] for r in resources
                if r['address'] == address and r['mode'] == 'data']
    if len(versions) != 1 or not isinstance(versions[0], str) or not versions[0]:
        raise ValueError('Full plan must contain its actual demo secret version')
    return versions[0]


def checked_manifest(data, ref, expected):
    if digest(data) != ref['sha256']:
        raise ValueError('Reviewed manifest hash mismatch')
    manifest = json.loads(data)
    if manifest['custody'] != expected or manifest['run'] != ref['run'] or manifest['attempt'] != ref['attempt']:
        raise ValueError('Plan source, toolchain, state, CA or run custody changed')
    if set(manifest['files']) != {'tfplan', 'tfplan.json'}:
        raise ValueError('Both full plan files are required')
    for item in manifest['files'].values():
        if not item['version'] or item['version'] == 'null' or not re.fullmatch('[0-9a-f]{64}', item['sha256']):
            raise ValueError('Invalid plan object version or hash')
    return manifest


def main(action):
    os.umask(0o077)
    bucket = os.environ['TF_STATE_BUCKET']
    private_bucket(bucket)
    expiring_plans(bucket)
    if action == 'save':
        run, attempt = os.environ['GITHUB_RUN_ID'], os.environ['GITHUB_RUN_ATTEMPT']
        prefix = f'demo/reviewed-plans/{run}/{attempt}/'
        Path('tfplan.json').write_bytes(command('terraform', 'show', '-json', 'tfplan'))
        current = custody()
        if plan_secret_version(json.loads(Path('tfplan.json').read_bytes())) != current['secret_version']:
            raise ValueError('Demo secret changed after this plan read it; create a new plan')
        manifest = {'run': run, 'attempt': attempt, 'custody': current, 'files': {}}
        for name in ('tfplan', 'tfplan.json'):
            Path(name).chmod(0o600)
            result = aws('s3api', 'put-object', '--bucket', bucket, '--key', prefix + name,
                         '--body', name, '--server-side-encryption', 'aws:kms')
            version = result.get('VersionId')
            if not version or version == 'null':
                raise ValueError('Plan object was not versioned')
            manifest['files'][name] = {'version': version, 'sha256': digest(Path(name).read_bytes())}
        data = canonical(manifest)
        Path('manifest.json').write_bytes(data)
        result = aws('s3api', 'put-object', '--bucket', bucket, '--key', prefix + 'manifest.json',
                     '--body', 'manifest.json', '--server-side-encryption', 'aws:kms')
        ref = reference(json.dumps({'run': run, 'attempt': attempt, 'version': result.get('VersionId'),
                                    'sha256': digest(data)}))
        Path('tfplan.json').unlink()
        Path('manifest.json').unlink()
        print('Private plan reference (review both full files before apply): ' + json.dumps(ref))
    elif action == 'load':
        ref = reference(os.environ['REVIEWED_PLAN'])
        prefix = f"demo/reviewed-plans/{ref['run']}/{ref['attempt']}/"
        aws('s3api', 'get-object', '--bucket', bucket, '--key', prefix + 'manifest.json',
            '--version-id', ref['version'], 'manifest.json')
        manifest = checked_manifest(Path('manifest.json').read_bytes(), ref, custody())
        for name, item in manifest['files'].items():
            aws('s3api', 'get-object', '--bucket', bucket, '--key', prefix + name,
                '--version-id', item['version'], name)
            if digest(Path(name).read_bytes()) != item['sha256']:
                raise ValueError('Plan file hash mismatch')
        actual = json.loads(command('terraform', 'show', '-json', 'tfplan'))
        if plan_secret_version(actual) != manifest['custody']['secret_version']:
            raise ValueError('Plan secret version differs from reviewed custody')
        if canonical_plan(actual) != canonical_plan(json.loads(Path('tfplan.json').read_bytes())):
            raise ValueError('Saved binary and full JSON differ')
        Path('tfplan.json').unlink()
        Path('manifest.json').unlink()
        print('Verified exact reviewed plan, source, toolchain, state and CA custody')
    else:
        raise ValueError('Expected save or load')


if __name__ == '__main__':
    try:
        main(sys.argv[1])
    except Exception as exc:
        # Terraform/provider stderr and plan JSON can contain credentials.
        detail = str(exc) if type(exc) is ValueError else type(exc).__name__
        print(f'Private plan failed: {detail}', file=sys.stderr)
        sys.exit(1)
