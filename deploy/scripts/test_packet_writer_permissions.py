"""Keep native IAM authority limited to the bounded telemetry writer."""
import json
import re
from pathlib import Path
import unittest

ROOT = Path(__file__).resolve().parents[2]
BOOTSTRAP = ROOT / 'terraform/demo/bootstrap'


class PacketWriterPermissionsTest(unittest.TestCase):
    def test_boundary_is_only_the_reviewed_production_upload_prefix(self):
        boundary = json.loads((BOOTSTRAP / 'packet-writer-boundary.json').read_text())
        self.assertEqual(boundary['Statement'], [{'Effect': 'Allow', 'Action': 's3:PutObject',
            'Resource': 'arn:aws:s3:::layerv-stats-production/packet-input/opennhp/*'}])

    def test_executor_cannot_broaden_writer_or_manage_other_roles(self):
        policy = json.loads((BOOTSTRAP / 'packet-writer-executor.json').read_text())
        statements = {s['Sid']: s for s in policy['Statement']}
        role = 'arn:aws:iam::ACCOUNT_ID:role/opennhp-packet-stats-writer'
        profile = 'arn:aws:iam::ACCOUNT_ID:instance-profile/opennhp-packet-stats-writer'
        boundary = 'arn:aws:iam::ACCOUNT_ID:policy/opennhp-packet-stats-boundary'
        for s in policy['Statement']:
            self.assertIn(s['Resource'], (role, profile, boundary))
            self.assertNotIn('NotAction', s)
            self.assertNotIn('NotResource', s)
        self.assertEqual(statements['OperatorOwnsWriterCreation']['Effect'], 'Deny')
        self.assertEqual(statements['OperatorOwnsWriterCreation']['Action'], 'iam:CreateRole')
        self.assertEqual(statements['PassBoundedWriterToEC2Only']['Condition'],
                         {'StringEquals': {'iam:PassedToService': 'ec2.amazonaws.com'}})
        self.assertEqual(statements['ProtectBoundaryPolicy']['Effect'], 'Deny')
        self.assertEqual(set(statements['ProtectBoundaryPolicy']['Action']), {
            'iam:CreatePolicy', 'iam:CreatePolicyVersion', 'iam:SetDefaultPolicyVersion',
            'iam:DeletePolicyVersion', 'iam:DeletePolicy'})
        self.assertEqual(statements['ProtectWriterBoundaryAndTrust']['Effect'], 'Deny')
        self.assertEqual(set(statements['ProtectWriterBoundaryAndTrust']['Action']), {
            'iam:PutRolePermissionsBoundary', 'iam:DeleteRolePermissionsBoundary', 'iam:UpdateAssumeRolePolicy'})
        self.assertEqual(statements['PreventWriterRecreation']['Effect'], 'Deny')
        self.assertEqual(statements['PreventWriterRecreation']['Action'], 'iam:DeleteRole')
        self.assertEqual(statements['PreventProfileRecreation']['Effect'], 'Deny')
        self.assertEqual(statements['PreventProfileRecreation']['Action'], 'iam:DeleteInstanceProfile')
        for s in policy['Statement']:
            if s['Effect'] == 'Allow':
                actions = s['Action'] if isinstance(s['Action'], list) else [s['Action']]
                self.assertTrue(all('*' not in a for a in actions))
                self.assertNotIn('iam:PutRolePolicy', actions)
                self.assertNotIn('iam:DeleteRolePolicy', actions)
                self.assertNotIn('iam:CreateRole', actions)
                self.assertNotIn('iam:DeleteRole', actions)
                self.assertNotIn('iam:DeleteInstanceProfile', actions)
        tf = (ROOT / 'terraform/demo/packet-stats.tf').read_text()
        self.assertIn('var.packet_stats_bucket == "" || var.packet_stats_bucket == "layerv-stats-production"', tf)
        self.assertRegex(tf, r'permissions_boundary\s*=\s*"arn:aws:iam::\$\{data.aws_caller_identity.packet_stats\[0\].account_id\}:policy/opennhp-packet-stats-boundary"')
        self.assertEqual(len(re.findall(r'prevent_destroy\s*=\s*true', tf)), 3)
        self.assertRegex(tf, r'to\s*=\s*aws_iam_role.packet_stats\[0\]')
        self.assertIn('file("${path.module}/bootstrap/packet-writer-trust.json")', tf)
        trust = json.loads((BOOTSTRAP / 'packet-writer-trust.json').read_text())
        self.assertEqual(trust['Statement'], [{'Effect': 'Allow', 'Principal': {'Service': 'ec2.amazonaws.com'},
                                               'Action': 'sts:AssumeRole'}])

    def test_operator_upload_policy_is_imported_and_uses_the_exact_cap(self):
        policy = json.loads((BOOTSTRAP / 'packet-writer-executor.json').read_text())
        protected = next(s for s in policy['Statement'] if s['Sid'] == 'OperatorOwnsUploadPolicy')
        self.assertEqual(protected['Effect'], 'Deny')
        self.assertEqual(set(protected['Action']), {'iam:PutRolePolicy', 'iam:DeleteRolePolicy'})
        tf = (ROOT / 'terraform/demo/packet-stats.tf').read_text()
        self.assertRegex(tf, r'to\s*=\s*aws_iam_role_policy.packet_stats\[0\]')
        self.assertRegex(tf, r'id\s*=\s*"opennhp-packet-stats-writer:opennhp-packet-stats-upload"')
        block = tf.split('resource "aws_iam_role_policy" "packet_stats" {', 1)[1].split('\n}', 1)[0]
        self.assertRegex(block, r'name\s*=\s*"opennhp-packet-stats-upload"')
        self.assertIn('file("${path.module}/bootstrap/packet-writer-boundary.json")', block)
        self.assertRegex(block, r'prevent_destroy\s*=\s*true')


if __name__ == '__main__':
    unittest.main()
