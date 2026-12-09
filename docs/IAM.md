# IAM for james

What the ledger actually asks AWS for, and the least-privilege policy that grants exactly that.
Derived from the code (`internal/awscli/argv.go` builds every call) and from S10 §1, not from memory.

Everything below is **read + lifecycle on EC2 instances**. james has no bucket of its own, no
database, no queue: if an action is not in this document, james does not call it.

## The calls, per verb

| verb | AWS call | IAM action | needed since |
|---|---|---|---|
| `observe`, `sync`, `check`, `show`, `list` | `ec2 describe-instances` | `ec2:DescribeInstances` | v1.0 |
| `observe`, `sync` | `ec2 describe-regions` | `ec2:DescribeRegions` | v1.2 |
| `plan start` + `--yes` | `ec2 start-instances` | `ec2:StartInstances` | v1.0 |
| `plan stop` + `--yes` | `ec2 stop-instances` | `ec2:StopInstances` | v1.0 |
| `plan destroy` + `--yes` | `ec2 terminate-instances` | `ec2:TerminateInstances` | v1.0 |
| disk observation (R41/R44) | `ec2 describe-volumes` | `ec2:DescribeVolumes` | v1.6.0 |
| preflight probe (R41) | `ec2 run-instances --dry-run` | `ec2:RunInstances` | v1.6.0 |
| create verb (#117, JMS-52) | `ec2 run-instances` | `ec2:RunInstances` | not built |

`--dry-run` is a real permission check: AWS authorizes the call and returns `DryRunOperation` when the
principal may run it, `UnauthorizedOperation` when it may not. It creates nothing.

## The policy

One statement per verb family, so a denial names the verb that needs it. Replace `<ACCOUNT_ID>`.

```json
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "JamesReadInstanceState",
      "Effect": "Allow",
      "Action": ["ec2:DescribeInstances", "ec2:DescribeRegions"],
      "Resource": "*"
    },
    {
      "Sid": "JamesReadVolumes",
      "Effect": "Allow",
      "Action": ["ec2:DescribeVolumes"],
      "Resource": "*"
    },
    {
      "Sid": "JamesLifecycle",
      "Effect": "Allow",
      "Action": ["ec2:StartInstances", "ec2:StopInstances", "ec2:TerminateInstances"],
      "Resource": "arn:aws:ec2:*:<ACCOUNT_ID>:instance/*"
    },
    {
      "Sid": "JamesPreflightProbe",
      "Effect": "Allow",
      "Action": ["ec2:RunInstances"],
      "Resource": "*",
      "Condition": { "StringEquals": { "ec2:InstanceType": "<allow-listed types>" } }
    }
  ]
}
```

The lifecycle statement is scoped to `instance/*` rather than `*` because those three actions accept a
resource ARN. `DescribeInstances` / `DescribeVolumes` / `DescribeRegions` do **not** — they need `*`.

## What is deliberately not required

- **`iam:SimulatePrincipalPolicy`.** S10 §3 rejects it as the probe: simulation does not evaluate SCPs,
  permission boundaries or session conditions the way the real call does, so it can answer "allowed"
  where the call is denied. The probe is the least-privilege call itself.
- **`pricing:GetProducts`.** Instance rates come from the embedded offline seed
  (`internal/catalog/specs.json`), not from the Pricing API, so a machine needs no pricing permission
  and no network to price.
- **`s3:*`, `ce:*`, `budgets:*`.** james stores cards on disk under `~/.james/`. Nothing is written to
  S3 and no cost API is called.

## What a denial looks like

From v1.6.0 (R41), a missing permission is reported before anything is billed:

| state | surface |
|---|---|
| a permission the verb needs | `POLICY.MISSING ec2:<Action>` — error at `check`/`plan`, no plan id |
| a permission that only fills an optional field | `POLICY.PARTIAL` — warning, field stays `unknown`, plan still issued |
| a capability james does not implement | `CAPABILITY.NOT_SUPPORTED` — a scope gap, never an IAM hint |

Before v1.6.0 the same denial surfaces as a raw adapter error (`aws_failed`) on the first call, which
is why the preflight exists.

## Verifying a profile by hand

```sh
# read: works iff DescribeInstances is granted
aws ec2 describe-instances --max-items 1

# create: DryRunOperation = granted, UnauthorizedOperation = not
aws ec2 run-instances --dry-run --image-id ami-00000000000000000 \
  --instance-type t4g.micro --count 1

# disk observation (R41/R44)
aws ec2 describe-volumes --max-items 1
```

`UnauthorizedOperation` on the dry run is the expected result for a profile that may not create
machines — that is `POLICY.MISSING` for the create verb, not a broken install.
