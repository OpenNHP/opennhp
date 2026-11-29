# Packet writer native permissions

The native executor currently has PowerUserAccess and cannot create the three
packet-writer IAM resources. Do not grant general IAM write or unbounded
PutRolePolicy/PassRole: those could turn a telemetry change into account access.

These reviewed files are an operator bootstrap, separate from the normal
native Terraform apply. No workload is changed by creating the boundary and
adding the executor policy. The operator creates the fixed-trust writer; Terraform imports it, creates
the profile/inline upload policy and attaches the profile to the relay through
the reviewed saved plan.

Before a permission change, review all three JSON files and the source commit. Use an
authorized operator in the OpenNHP account. Capture the executor's existing
inline/attached policies, boundary and trust policy for rollback; verify it has
no pre-existing policy that grants other IAM writes. Render **only** ACCOUNT_ID
in packet-writer-executor.json with the verified current AWS account ID. Do not
edit the S3 prefix. Validate the rendered policy with IAM Access Analyzer and
simulate its positive and negative cases before installation.

1. First require the writer role/profile to be absent, or fully match the
   reviewed EC2-only trust, fixed boundary and profile membership. A pre-existing
   role without that exact boundary must stop for operator repair; native
   creation, deletion and boundary/trust changes are denied. Capture readback.
   Create `opennhp-packet-stats-boundary` with packet-writer-boundary.json. If it
   already exists, do not overwrite it: read its default version and compare the
   entire policy to the reviewed file. Require no other policy versions and no
   other entities using it. Record ARN, default version, policy SHA256 and the
   operator's change receipt. The cap permits only PutObject under
   `layerv-stats-production/packet-input/opennhp/*`.
2. Create the writer role `opennhp-packet-stats-writer` with the exact
   packet-writer-trust.json and the recorded boundary ARN. Terraform uses that
   same trust file and imports this role by name; it cannot create a different
   trust. Read back the complete trust, boundary and role policies **before**
   proceeding. Stop on any mismatch. No inline upload policy/profile is added
   by this operator step. The fixed boundary alone grants no access.
   Add the rendered packet-writer-executor.json as the native executor's inline
   policy `opennhp-packet-stats-bootstrap`. If that name exists, compare it and
   stop on any difference. Read it back and compare its complete JSON. Do not
   replace its existing PowerUserAccess policy or trust settings.
3. Verify the native role cannot create or delete the writer, can manage only
   the existing bounded role/profile, and can pass only that role to EC2.
   Require denials for any role creation, other roles/profiles,
   PassRole to another service, boundary policy creation/version changes,
   boundary removal/replacement, writer trust changes and role/profile deletion.
   The explicit Deny
   statements protect the boundary and prevent deletion/recreation from bypassing
   trust protection, even if a later identity policy is broader.
4. Run a fresh native retained plan and review both full private plan files.
   Relative to the previous packet plan, the role is imported with its fixed
   boundary/trust, two IAM resources are
   created and the relay profile/metadata update stays in place. Terraform >=1.10
   matches the existing native workflow and S3 lockfile backend requirement.
   Require no other
   IAM, instance replacement, SG, DNS, certificate or identity changes. Apply
   only that saved binary after all release gates pass.
5. Read back the writer trust, boundary ARN/default version/full policy, inline
   upload policy, profile membership, actual relay association and metadata.
   Compare the bootstrap executor policy again. Keep a receipt with hashes and
   exact policy versions; verify CA and deploy-key content stayed unchanged.

Rollback the running feature by stopping the collector and reverting the UI via
reviewed normal release paths; retain counter watermarks and the bounded IAM
resources. Full IAM decommission is a separate operator task: native role/profile
deletion is explicitly denied and both Terraform resources use prevent_destroy.
Clearing the bucket variable or planning replacement fails before any apply.
Disabling a live collector must not clear the bucket variable. Decommission
requires a separately reviewed source change to the destroy guards and an
authorized operator release path; it is not an automatic native rollback.
First detach the relay through a reviewed source change that
retains the IAM resources. Then an operator must review and apply the Terraform
IAM deletion plan through an approved operator release path, with matching state
custody. Remove only the bootstrap inline policy added above. Once no roles use
the boundary and its versions still match the recorded receipt, the operator
can delete that boundary. Never remove the boundary while its role exists: the
inline policy may have changed. A policy/version mismatch stops decommission for
review. Retain existing executor policies, CA, SSH keys and state.

AWS references: [permission-boundary condition](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_iam-condition-keys.html),
[PassRole for EC2](https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/permission-to-pass-iam-roles.html).
