# Read-only billing MCP

The server is available at `POST /mcp/billing`. It is disabled by default and returns 404 until enabled and configured with a separate database account.

## Required configuration

Configure `MCP_DB_*` to connect to the same database as the app, using a dedicated account with only `SELECT` privileges. Never use the application's write-capable `DB_USERNAME` for MCP.

```dotenv
MCP_ENABLED=true
MCP_DB_CONNECTION=mysql
MCP_DB_HOST=db
MCP_DB_PORT=3306
MCP_DB_DATABASE=laravel
MCP_DB_USERNAME=billing_mcp_ro
MCP_DB_PASSWORD=<secret>
MCP_RATE_LIMIT_PER_MINUTE=60
MCP_ALLOWED_IPS=100.64.0.0/10
```

For MySQL, create the account with a random password and grant only the required reads:

```sql
CREATE USER 'billing_mcp_ro'@'%' IDENTIFIED BY '<secret>';
GRANT SELECT ON `laravel`.`customers` TO 'billing_mcp_ro'@'%';
GRANT SELECT ON `laravel`.`payments` TO 'billing_mcp_ro'@'%';
GRANT SELECT ON `laravel`.`packages` TO 'billing_mcp_ro'@'%';
GRANT SELECT ON `laravel`.`mcp_clients` TO 'billing_mcp_ro'@'%';
```

Use a narrower host/network restriction where possible. If `MCP_ALLOWED_IPS` is empty, bearer-token authentication still applies, but the network layer should restrict access to trusted private networks. Do not expose this endpoint directly to the public internet.

After setting secrets, run the migration and rebuild cached config. Keep `MCP_ENABLED=false` until the separate read-only account and trusted network are in place.

## Allowlist client credentials

Create a unique token (shown once):

```bash
php artisan mcp:client add reporting-agent
```

Rotate a client's token (the old token is invalidated immediately):

```bash
php artisan mcp:client rotate reporting-agent
```

Revoke access:

```bash
php artisan mcp:client revoke reporting-agent
```

Send the issued token as `Authorization: Bearer <token>` on every MCP request. Only SHA-256 token hashes are stored. Do not put tokens in URLs, source control, or logs.

## Read-only tools

- `list_customers`: paginated customer code, name, package; optional name/code search. Phone and address are intentionally omitted.
- `get_customer_details`: safe customer fields and up to 24 recent bills.
- `list_payments`: paginated bills with validated customer, period, year, status filters.
- `get_payment_details`: one bill and safe related fields.
- `get_dashboard_summary`: counts and billing amounts for a selected period.

The current codebase has no separate transaction model, so there is no transaction tool. No tool accepts SQL or performs writes. Each client may have an IP/CIDR allowlist and an expiry up to 90 days; empty client allowlist means no per-client IP restriction (the optional global allowlist still applies). Owners manage clients in **Akses MCP**: create, edit IPs, rotate with a 1–90 day expiry, or permanently delete. Tokens are displayed once only. MCP requests are rate-limited per client and logged with client ID, MCP method/tool, status, and rejected source IP; bearer tokens and tool arguments are not logged.

## Security checks

- MCP route returns 404 when disabled or when separate DB credentials are missing.
- Every request requires an active allowlisted client token.
- Optional IP/CIDR allowlist is enforced in addition to token authentication.
- Database reads use the dedicated `mcp_readonly` connection.
- Use HTTPS/TLS and firewall the route to a trusted VPN/private network.
