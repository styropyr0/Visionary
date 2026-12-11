# Security policy

## Supported versions

Security fixes go into the latest release. Older versions don't get fixes, so update to get them.

| Version | Supported |
| ------- | --------- |
| 1.6.x   | Yes       |
| < 1.6   | No        |

The SDKs, the host agent and the Terraform provider follow the same rule: their latest release gets fixes.

## Reporting a vulnerability

Please don't open a public issue, discussion or pull request for a security problem.

Report it privately on GitHub: open the repository's **Security** tab and choose **Report a vulnerability**, or go to
<https://github.com/styropyr0/Visionary/security/advisories/new>. Only the maintainers can see the report.

Include what you can of:

- the part affected (server, web app, host agent, an SDK, the Terraform provider) and its version
- how to reproduce it, ideally with the smallest request or setup that shows it
- what an attacker could do with it, and what they need first (an account, a role, network access)
- any fix or mitigation you have in mind

## What happens next

- We acknowledge the report, usually within a few days.
- We confirm whether it's a vulnerability and how serious it is, and keep you updated while we work on it.
- The fix ships in a release, and the advisory is published with it. We credit you unless you'd rather we didn't.

Please give us a reasonable time to release a fix before you disclose the problem publicly.

## Scope

In scope: the Visionary server and web app, the host agent, the SDKs in `sdks/`, the Terraform provider and the Docker images built from this repository.

These are known and by design, so they aren't vulnerabilities on their own:

- **Browser and mobile app keys are public.** Anyone who views your site can read them and send browser events. They are accepted only on the browser endpoints, limited per IP and per key, and can't write server, agent or log data that claims to come from a server. Set **Allowed web origins** to narrow where they're accepted from.
- **Explore, dashboards and the analyst run SQL that people write.** It's limited to one read-only `SELECT` over Visionary's own tables. Reports of a way past that limit are in scope.
- **Running with `VISIONARY_ENABLE_AUTH=false`** makes everyone who can reach the server an admin, as the warning in the app says.

## Running Visionary safely

- Keep sign-in on, and serve Visionary over HTTPS.
- Behind a reverse proxy, turn on **Behind a trusted proxy**. If a CDN with public addresses sits in front, such as Cloudflare, list its ranges under **Public proxy ranges**, or client addresses and sign-in rate limits will be wrong.
- Leave **Webhooks and feeds may reach private addresses** off unless alerts need to reach a service on your own network.
- On Cloudflare D1, set `D1_READ_TOKEN` to a token with D1 Read access only, so queries people write can't change data.
- Use **Allow Visionary only from** to limit the dashboard to your office or VPN addresses.
