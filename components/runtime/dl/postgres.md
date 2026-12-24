# Database roles for the runtime

The runtime install (`components/runtime/up.sh`, run by `install.sh` in the step "kagent + Agent Substrate"; versions in `versions.sh`) sets up two PostgreSQL databases. Each gets its roles and schema from a `psql` script in this directory.

| Database | Script | Applied by | Logins |
|---|---|---|---|
| Agent Substrate's bundled PostgreSQL (`postgres-0` in `ate-system`, database `atepg`) | [`substrate-setup.sql`](substrate-setup.sql) | `up.sh`, step 6 "substrate postgres" | `substrate_owner_user` and `substrate_readwrite_user`, no password: they authenticate with client certificates |
| kagent's own PostgreSQL (`kagent-pg-0` in `kagent`, database `kagent`) | [`kagent-setup.sql`](kagent-setup.sql) | `kagent_db_secrets` in [`../kagent-db.sh`](../kagent-db.sh), called from `up.sh` step 8 "kagent postgres" | `kagent_owner_user` and `kagent_readwrite_user`, with random passwords |

## What each script creates

Both scripts do the same thing for their own names. Run them with `psql` as a database administrator, in one transaction, with every variable set (the header of each script shows the full command).

- A `NOLOGIN` owner role and a `NOLOGIN` read/write role.
- Two login users: the owner login is granted the owner role, the runtime login is granted the read/write role. An empty password variable removes the password, for logins that use certificates.
- The schema, owned by the owner role.
- `USAGE` on the schema for the read/write role, and default privileges so that objects the owner role creates later grant the read/write role `SELECT`, `INSERT`, `UPDATE` and `DELETE` on tables, `USAGE`, `SELECT` and `UPDATE` on sequences, `EXECUTE` on routines and `USAGE` on types.

## Connection Secrets

After running each script, the install writes the connection strings into Secrets:

- `ate-system/substrate-postgres-owner` and `ate-system/substrate-postgres-readwrite` (`up.sh` step 6), with `sslmode=verify-full` and the client certificate paths.
- `kagent/kagent-postgres-owner` and `kagent/kagent-postgres-readwrite` (`kagent_db_secrets`), with the generated passwords. The passwords are passed to `psql` on standard input and to the Secrets with `--from-file`, never as a process argument.

## Other users of `kagent-setup.sql`

- [`../pgvector.sh`](../pgvector.sh) needs the roles that `kagent-setup.sql` creates.
- [`charts/openagentix/tests/memory-expiry-integration.sh`](../../../charts/openagentix/tests/memory-expiry-integration.sh) applies it to a throwaway PostgreSQL container.
