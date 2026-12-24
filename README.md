# Sesame server

This repository holds the server side of Sesame. The servers here never receive a vault password, an encryption key, a TOTP seed, a recovery kit or an unencrypted vault. When someone turns on Sync, the server stores their vault encrypted, together with the signed version history and device list that their devices use to check it.

It contains two separate servers that share no data:

- The hosted service at usesesame.app, with website accounts, beta invitations, download and release information, support requests and desktop linking. It is a Go API with an account portal in `web/account` and an administration portal in `web/admin`, and it runs on PostgreSQL. [DEPLOYMENT.md](DEPLOYMENT.md) covers production.
- The self-hosted server, `sesame-server`, which you run yourself to pair your desktops and optionally sync encrypted vaults. It is one program with SQLite and a browser console in `web/console`. To run one, follow [SELF-HOSTING.md](SELF-HOSTING.md).

## Run the hosted service locally

You need Node and Docker with the Compose plugin, and Go for the tests. From a fresh clone:

```bash
npm ci
npm run setup
npm run compose:up
```

`npm run setup` writes local secrets to `deploy/compose/.env`, which git ignores, and keeps existing values when you run it again. `npm run compose:up` starts PostgreSQL, applies the migrations and runs the API, both portals and a local mail inbox:

| Service | Address |
| --- | --- |
| Account portal | `http://localhost:4175` |
| Administration portal | `http://localhost:4174` |
| API | `http://localhost:8787` |
| Mail inbox | `http://localhost:8025` |

Create the first administrator, which prints a one-time setup link:

```bash
npm run admin:bootstrap -- bootstrap you@example.com
```

Registration is invite-only by default. To invite someone to choose a username, run `npm run account:invite -- --unbound`. Share the link privately. Anyone who has it can use it once within 24 hours. An invitation issued with `npm run account:invite -- you@example.com` works only for email registration with that address.

If you set up the stack before username registration, run `npm run setup` again before starting it. It adds `SESAME_NAME_PEPPER` if missing. If this database already used a value, restore that value first. Keep it with your backups. Set `SESAME_SITE_ORIGIN` to your public website for the download and help links.

This stack is for development and runs over plain HTTP, and [DEPLOYMENT.md](DEPLOYMENT.md) covers running the hosted service publicly. If you put the local stack behind TLS, set `SESAME_API_ORIGIN` and each portal origin to its HTTPS address in `deploy/compose/.env`, set `SESAME_SESSION_SECURE` and `SESAME_ADMIN_SESSION_SECURE` to `true`, and run `npm run compose:up` again so the portals pick up the new API address. Every API setting is listed in [.env.example](.env.example).

## Database migrations

The API does not migrate the database itself, and it exits when the schema is out of date, so several replicas never race to migrate. Compose runs the `migrate` service before it starts the API, and in production the release deploy tool uses the same service, as [DEPLOYMENT.md](DEPLOYMENT.md) describes.

## Tests

```bash
npm ci
npm run ci
```

That runs the root checks, and [.github/workflows/ci.yml](.github/workflows/ci.yml) has the full set a pull request must pass, including the portal tests and the self-hosting jobs. `npm run verify` runs every one of those checks that needs no Docker, one after another, while CI runs the server ones in parallel. It needs `SESAME_TEST_DATABASE_URL`, network access and the age v1.3.2 tools on your path. The PostgreSQL tests run only when `SESAME_TEST_DATABASE_URL` points at a test database, which CI provides, and they fail instead of skipping when the `CI` variable is set without it. After changing a route, run `npm run openapi:generate` to rebuild [openapi/openapi.json](openapi/openapi.json), and see [API.md](API.md) for the rules each route follows.

## More

- [SECURITY.md](SECURITY.md) explains how to report a security problem.
- [SUPPORT.md](SUPPORT.md) describes the support service.
- [PERSONAL-DATA.md](PERSONAL-DATA.md) lists the personal data the server keeps and for how long.
