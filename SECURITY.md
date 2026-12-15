# Security policy

## Supported versions

Only v2 of the Kosli CLI gets fixes, in the latest release.

If you find a problem in an older release, check the latest one first.

## Reporting a vulnerability

Report it privately, in one of two ways:

- through GitHub: [open a security advisory](https://github.com/kosli-dev/cli/security/advisories/new)
- by email to [security@kosli.com](mailto:security@kosli.com), if you don't have a GitHub account. We open the private advisory for you.

Please don't use a public issue, pull request or discussion. This repository is public, and anything posted there is seen by everyone at once. A GitHub security advisory is private between you and the maintainers until we publish it.

Say what the problem is, how to reproduce it, and what you think it lets someone do. Include the CLI version, the command you ran and its output. Screenshots, logs or a proof of concept help too.

You are welcome to propose a CVSS v3.1 vector. We set the one we publish, and if ours differs from yours we tell you why.

## What happens next

We reply, tell you what we decided and why, and fix what needs fixing. For a confirmed vulnerability we publish the advisory once a fixed release is available, request a CVE where the issue warrants one, and credit you on the advisory if you want us to.

Please give us reasonable time to ship a fix before you say anything in public.

## Vulnerabilities in the Kosli platform

This repository is a tool you download and run yourself. If you find a vulnerability in the Kosli platform (app.kosli.com, app.us.kosli.com and their APIs), including one you found while using this tool, email [security@kosli.com](mailto:security@kosli.com) rather than opening an issue or advisory in this repository.

## Bug bounty

There is no bug bounty for this repository, and reports about it don't qualify for a payment.

Kosli runs a paid bug bounty for the platform, but only for Kosli's paying customers testing their own Kosli orgs. Eligibility, scope, rates and conditions are at <https://www.kosli.com/vulnerability-disclosure>. A platform finding posted in public, here or anywhere else, does not qualify. If you aren't eligible, we still want to hear about vulnerabilities in the platform or www.kosli.com at [security@kosli.com](mailto:security@kosli.com), but they don't qualify for a payment.

Reports about this repository are still welcome, and we would rather hear about a problem than not.
