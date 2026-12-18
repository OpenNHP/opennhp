"""A changed plan, source, state, CA, toolchain or object reference cannot apply."""
import copy
import importlib.util
import json
import os
import tempfile
from pathlib import Path
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location('reviewed_plan', Path(__file__).with_name('reviewed-demo-plan.py'))
plan = importlib.util.module_from_spec(spec)
spec.loader.exec_module(plan)


class ReviewedPlanTest(unittest.TestCase):
    def setUp(self):
        self.custody = {'source': 'source', 'terraform': '1.10.5', 'providers': 'lock',
                        'state': 'state', 'secret_version': 'CA-version', 'ports': ['true', 'true']}
        self.manifest = {'run': '123', 'attempt': '1', 'custody': self.custody,
                         'files': {n: {'version': n + '-version', 'sha256': 'a' * 64}
                                   for n in ('tfplan', 'tfplan.json')}}
        self.full_json = plan.canonical({'prior_state': {'values': {'root_module': {'resources': [
            {'address': 'data.aws_secretsmanager_secret_version.demo', 'mode': 'data', 'values': {'version_id': 'CA-version'}}]}}},
            'configuration': {'root_module': {'resources': [{'expressions': {
                'ingress': {'references': ['var.first', 'var.second']}}}]}},
            'private': 'full-json'})
        self.data = plan.canonical(self.manifest)
        self.ref = {'run': '123', 'attempt': '1', 'version': 'manifest-version',
                    'sha256': plan.digest(self.data)}

    def test_state_only_normalizes_top_level_check_order(self):
        a = {'config_addr': 'var.a', 'status': 'pass', 'objects': ['x', 'y']}
        b = {'config_addr': 'var.b', 'status': 'pass'}
        state = {'serial': 65, 'lineage': 'example', 'check_results': [b, a],
                 'resources': [{'values': [1, 2]}]}
        baseline = plan.canonical_state(state)
        self.assertEqual(baseline, plan.canonical_state({**state, 'check_results': [a, b]}))
        self.assertEqual(state['check_results'], [b, a])
        for delta in ({'check_results': [a]}, {'check_results': [a, b, a]},
                      {'check_results': [a, {**b, 'status': 'fail'}]},
                      {'check_results': [b, {**a, 'objects': ['y', 'x']}]},
                      {'serial': 66}, {'lineage': 'other'}, {'resources': [{'values': [2, 1]}]}):
            with self.subTest(delta=delta):
                self.assertNotEqual(baseline, plan.canonical_state({**state, **delta}))
        for unchanged in ({}, {'check_results': None}, {'check_results': []}):
            self.assertEqual(plan.canonical_state(unchanged), plan.canonical(unchanged))

    def test_exact_reviewed_manifest(self):
        self.assertEqual(plan.checked_manifest(self.data, self.ref, self.custody), self.manifest)
        self.assertEqual(plan.reference(json.dumps(self.ref)), self.ref)

    def test_plan_reference_order_is_not_a_binary_change(self):
        resource = {'expressions': {'ingress': {'references': ['var.second', 'var.first']}}}
        original = {'configuration': {'root_module': {
            'resources': [copy.deepcopy(resource)],
            'module_calls': {'child': {'module': {'resources': [copy.deepcopy(resource)]}}}}}}
        rendered = copy.deepcopy(original)
        module = rendered['configuration']['root_module']
        module['resources'][0]['expressions']['ingress']['references'].reverse()
        module['module_calls']['child']['module']['resources'][0]['expressions']['ingress']['references'].reverse()
        self.assertNotEqual(plan.canonical(original), plan.canonical(rendered))
        self.assertEqual(plan.canonical_plan(original), plan.canonical_plan(rendered))
        self.assertEqual(original['configuration']['root_module']['resources'][0], resource)

    def test_plan_values_and_order_still_have_to_match(self):
        original = {'resource_changes': [{'change': {'after': {'references': ['first', 'second'], 'count': 1}}}],
                    'output_changes': {'values': ['first', 'second']},
                    'prior_state': {'values': ['first', 'second']},
                    'configuration': {'root_module': {'resources': [{'expressions': {
                        'policy': {'constant_value': {'references': ['first', 'second']}},
                        'ingress': {'references': ['var.first', 'var.second']}}}]}}}
        for target in ('resource_value', 'resource_order', 'output_order', 'state_order', 'constant_order', 'dependency'):
            changed = copy.deepcopy(original)
            values = changed['resource_changes'][0]['change']['after']
            if target == 'resource_value':
                values['count'] = 2
            elif target == 'resource_order':
                values['references'].reverse()
            elif target == 'output_order':
                changed['output_changes']['values'].reverse()
            elif target == 'state_order':
                changed['prior_state']['values'].reverse()
            elif target == 'constant_order':
                changed['configuration']['root_module']['resources'][0]['expressions']['policy']['constant_value']['references'].reverse()
            else:
                changed['configuration']['root_module']['resources'][0]['expressions']['ingress']['references'][0] = 'var.other'
            with self.subTest(target=target):
                self.assertNotEqual(plan.canonical_plan(original), plan.canonical_plan(changed))

    def test_each_custody_change_is_rejected(self):
        for field in self.custody:
            with self.subTest(field=field):
                changed = {**self.custody, field: 'different'}
                with self.assertRaises(ValueError):
                    plan.checked_manifest(self.data, self.ref, changed)

    def test_modified_manifest_and_wrong_run_are_rejected(self):
        for changed in ({**self.ref, 'sha256': '0' * 64}, {**self.ref, 'run': '456'},
                        {**self.ref, 'attempt': '2'}):
            with self.assertRaises(ValueError):
                plan.checked_manifest(self.data, changed, self.custody)

    def test_both_full_versioned_files_are_required(self):
        for field in ('missing_json', 'null_version', 'invalid_hash'):
            changed = copy.deepcopy(self.manifest)
            if field == 'missing_json':
                del changed['files']['tfplan.json']
            elif field == 'null_version':
                changed['files']['tfplan']['version'] = 'null'
            else:
                changed['files']['tfplan']['sha256'] = 'bad'
            data = plan.canonical(changed)
            with self.assertRaises(ValueError):
                plan.checked_manifest(data, {**self.ref, 'sha256': plan.digest(data)}, self.custody)

    def test_invalid_references_are_rejected(self):
        for field, value in [('run', '../other'), ('attempt', 1), ('sha256', 'bad'),
                             ('version', 'null'), ('version', None)]:
            with self.subTest(field=field, value=value), self.assertRaises(ValueError):
                plan.reference(json.dumps({**self.ref, field: value}))

    def test_bucket_guards_fail_closed(self):
        good = [
            {'PublicAccessBlockConfiguration': {k: True for k in ('BlockPublicAcls', 'IgnorePublicAcls',
                'BlockPublicPolicy', 'RestrictPublicBuckets')}},
            {'PolicyStatus': {'IsPublic': False}}, {'Status': 'Enabled'},
            {'ServerSideEncryptionConfiguration': {'Rules': [
                {'ApplyServerSideEncryptionByDefault': {'SSEAlgorithm': 'aws:kms'}}]}}]
        with patch.object(plan, 'aws', side_effect=good):
            plan.private_bucket('test')
        for index in range(4):
            bad = copy.deepcopy(good)
            if index == 0:
                bad[0]['PublicAccessBlockConfiguration']['BlockPublicPolicy'] = False
            elif index == 1:
                bad[1]['PolicyStatus']['IsPublic'] = True
            elif index == 2:
                bad[2]['Status'] = 'Suspended'
            else:
                bad[3]['ServerSideEncryptionConfiguration']['Rules'][0]['ApplyServerSideEncryptionByDefault']['SSEAlgorithm'] = 'AES256'
            with patch.object(plan, 'aws', side_effect=bad), self.assertRaises(ValueError):
                plan.private_bucket('test')

    def test_secret_custody_comes_from_the_plan(self):
        self.assertEqual(plan.plan_secret_version(json.loads(self.full_json)), 'CA-version')
        deferred = json.loads(self.full_json)
        deferred['resource_changes'] = [{'address': 'data.aws_secretsmanager_secret_version.demo',
                                         'change': {'actions': ['read']}}]
        with self.assertRaises(ValueError):
            plan.plan_secret_version(deferred)
        for resources in ([], [{'address': 'data.aws_secretsmanager_secret_version.demo',
                                'mode': 'data', 'values': {'version_id': ''}}]):
            with self.assertRaises(ValueError):
                plan.plan_secret_version({'prior_state': {'values': {'root_module': {'resources': resources}}}})

    def test_real_terraform_refreshed_data_source_shape(self):
        fixture = json.loads((Path(__file__).with_name('fixtures') / 'terraform-data-plan.json').read_text())
        self.assertNotIn('resources', fixture['planned_values'].get('root_module', {}))
        resource = fixture['prior_state']['values']['root_module']['resources'][0]
        self.assertEqual(resource['mode'], 'data')
        # AWS's resource has version_id directly; remote_state uses outputs.
        resource['address'] = 'data.aws_secretsmanager_secret_version.demo'
        resource['values']['version_id'] = resource['values']['outputs']['version_id']
        self.assertEqual(plan.plan_secret_version(fixture), 'fixture-version')

    def test_automatic_expiry_covers_current_and_noncurrent_versions(self):
        rule = {'Status': 'Enabled', 'Filter': {'Prefix': 'demo/reviewed-plans/'},
                'Expiration': {'Days': 1}, 'NoncurrentVersionExpiration': {'NoncurrentDays': 1}}
        with patch.object(plan, 'aws', return_value={'Rules': [rule]}):
            plan.expiring_plans('test')
        for field, value in [('Status', 'Disabled'), ('Filter', {'Prefix': 'demo/'}),
                             ('Expiration', {}), ('NoncurrentVersionExpiration', {}),
                             ('NoncurrentVersionExpiration', {'NoncurrentDays': 1, 'NewerNoncurrentVersions': 5})]:
            with patch.object(plan, 'aws', return_value={'Rules': [{**rule, field: value}]}), \
                 self.assertRaises(ValueError):
                plan.expiring_plans('test')

    def test_save_load_and_modified_binary(self):
        objects = {}
        def fake_aws(*args):
            args = list(args)
            if args[1] == 'put-object':
                key = args[args.index('--key') + 1]
                body = Path(args[args.index('--body') + 1]).read_bytes()
                version = 'version-' + str(len(objects))
                objects[(key, version)] = body
                return {'VersionId': version}
            if args[1] == 'get-object':
                key = args[args.index('--key') + 1]
                version = args[args.index('--version-id') + 1]
                Path(args[-1]).write_bytes(objects[(key, version)])
                return {}
            self.fail('Unexpected AWS call')
        with tempfile.TemporaryDirectory() as directory:
            previous = Path.cwd()
            previous_mask = os.umask(0o077)
            try:
                os.chdir(directory)
                Path('tfplan').write_bytes(b'private-binary')
                with patch.dict(os.environ, {'TF_STATE_BUCKET': 'test', 'GITHUB_RUN_ID': '123',
                                              'GITHUB_RUN_ATTEMPT': '1'}), \
                     patch.object(plan, 'private_bucket'), patch.object(plan, 'expiring_plans'), patch.object(plan, 'custody', return_value=self.custody), \
                     patch.object(plan, 'aws', side_effect=fake_aws), \
                     patch.object(plan, 'command', return_value=self.full_json), \
                     patch('builtins.print') as output:
                    with patch.object(plan, 'custody', return_value={**self.custody, 'secret_version': 'new-version'}):
                        with self.assertRaises(ValueError):
                            plan.main('save')
                        self.assertEqual(objects, {})
                    plan.main('save')
                    ref = json.loads(output.call_args.args[0].split(': ', 1)[1])
                    Path('tfplan').unlink()
                    with patch.dict(os.environ, {'REVIEWED_PLAN': json.dumps(ref)}):
                        rendered = json.loads(self.full_json)
                        rendered['configuration']['root_module']['resources'][0]['expressions']['ingress']['references'].reverse()
                        with patch.object(plan, 'command', return_value=plan.canonical(rendered)):
                            plan.main('load')
                        self.assertEqual(Path('tfplan').read_bytes(), b'private-binary')
                        rendered['private'] = 'changed-value'
                        with patch.object(plan, 'command', return_value=plan.canonical(rendered)):
                            with self.assertRaises(ValueError):
                                plan.main('load')
                        binary_key = next(k for k in objects if k[0].endswith('/tfplan'))
                        objects[binary_key] = b'changed-binary'
                        with self.assertRaises(ValueError):
                            plan.main('load')
                    self.assertNotIn('private-binary', str(output.call_args_list))
                    self.assertNotIn('full-json', str(output.call_args_list))
            finally:
                os.chdir(previous)
                os.umask(previous_mask)

    def test_workflow_never_replans_or_imports_on_reviewed_apply(self):
        workflow = (Path(__file__).resolve().parents[2] / '.github/workflows/infra-demo.yml').read_text()
        for name in ('Terraform Plan', 'Adopt DNS records that exist in Cloudflare but not in state'):
            step = workflow.split('      - name: ' + name + '\n', 1)[1].split('      - name:', 1)[0]
            self.assertIn("inputs.reviewed_plan == ''", step)
        self.assertLess(workflow.index('Validate reviewed plan request'), workflow.index('Check or sync stealth CA'))
        self.assertIn('run: terraform apply -auto-approve tfplan', workflow)


if __name__ == '__main__':
    unittest.main()
