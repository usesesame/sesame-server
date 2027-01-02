# Deploying Sesame

This guide runs Sesame as the operator of a public service, on one Debian
host, for the four origins the product expects. A self-hoster follows the
same steps with their own domain.

## What runs where

| Origin | What serves it | Source |
| --- | --- | --- |
| `usesesame.app` | Caddy, static files | `sesame-website`, built separately |
| `api.usesesame.app` | Go API container on `127.0.0.1:8787` | this repository |
| `account.usesesame.app` | nginx container on `127.0.0.1:4175` | `web/account` |
| `admin.usesesame.app` | nginx container on `127.0.0.1:4174` | `web/admin` |
| `downloads.usesesame.app` | artifact gateway container on `127.0.0.1:8791` | this repository |

The first four rows are the origins the product expects. The downloads row
only serves release files the API has signed a short-lived URL for.

Keep the four origins separate. They are a security boundary. The API accepts
credentialed browser traffic only from the exact account origin, and it
accepts `/v1/admin/*` only from the exact admin origin. The marketing site
holds no session at all, which is what lets its policy stay
`connect-src 'self'` plus the API. Serving everything from one host removes
the separation the API is written to enforce.

Only the reverse proxy listens on a public interface. Every container binds
to loopback.

## Before you start

- A Debian host with Docker Engine, the Compose plugin, and Caddy.
- DNS A and AAAA records for `usesesame.app`, `www`, `api`, `account`, and
  `admin`, all pointing at the host. Caddy cannot issue certificates until
  these resolve. The Caddyfile example also has blocks for `downloads` and
  `mail`. Point those names at the host too, or delete the blocks you do not
  use.
- An SMTP relay that supports STARTTLS, at a provider or on this host.
  Without working mail there is no email verification, no password recovery,
  and no email change.
- Node.js 24.20 for the website build, the setup script, and the deploy tool.
- The GitHub CLI, authenticated to github.com with `gh auth login`, so the deploy
  tool can verify image provenance.
- The `age` command for encrypted database backups, installed with
  `apt install age`.

## 1. Configure

```bash
git clone https://github.com/usesesame/sesame-server.git
cd sesame-server
npm run setup
```

`npm run setup` generates this deployment's own secrets and resolves the
build contexts. It writes `deploy/compose/.env`, the development file. The
setup script and the deploy tool import only Node builtins, so the host needs
no `npm install` step and no install scripts run on it.

```bash
cp deploy/compose/.env.production.example deploy/compose/.env.production
chmod 600 deploy/compose/.env.production
```

Fill in `.env.production`. Copy the generated secrets from
`deploy/compose/.env`. Copy the API, account, and admin digest references
from `server-release.json` into the three image fields. Get
`server-release.json` from the protected server release workflow for the
version being deployed. Production Compose has no build contexts and does
not rebuild source on the host.

`npm run setup` writes four database secrets: the bootstrap superuser
password and one password for each of the three roles Compose creates. On
the first start of an empty `database` volume, the `db` service runs
`deploy/compose/initdb/10-roles.sh` as the bootstrap superuser and creates
`sesame_owner`, `sesame_app`, and `sesame_backup`. The `migrate` service
connects as `sesame_owner` and owns schema changes, the API connects as
`sesame_app` and can only write data, and `pg_dump` connects as
`sesame_backup`. The bootstrap superuser only starts PostgreSQL and creates
the roles; no service uses it at run time.

These values matter most. The comments in the example explain them as well.

- `SESAME_ADMIN_ENCRYPTION_KEY` encrypts every administrator's MFA secret,
  every customer's authenticator secret, the text of support tickets and staff
  notes, and the action link and confirmation code in queued account email. If
  it changes, those secrets and texts become unreadable. Administrators then
  get the same message a wrong password gets, customers with two-step sign-in
  need a passkey or their recovery code, older tickets cannot be opened, and
  queued email with a link or code can never be delivered. With
  `SESAME_ENCRYPT_ADDRESSES` on, the API doesn't start with another key, and
  without the old key nobody who signs in with an email address can be found.
  The API refuses to start when SMTP is configured without this key. Back it up
  somewhere that survives this disk.
- `SESAME_ADMIN_IP_PEPPER` keys the hashes of client addresses and email
  addresses in rate-limit rows, of admin addresses in audit entries, and of
  admin search terms. The API refuses to
  start when it is shorter than 32 characters, so make it with
  `openssl rand -hex 32`. Changing it only resets rate limits, makes older
  audit hashes stop matching new ones and makes every browser sign in once
  more before it counts as known again.
- `SESAME_RP_ID` must be the account portal's registrable domain. Changing
  it later invalidates every passkey already registered.
- `SESAME_TRUSTED_PROXIES` must name the proxy's network and nothing wider.
  The production stack pins its Compose network to `SESAME_COMPOSE_SUBNET`,
  which the example sets to `172.30.0.0/24`, and the two values must always
  name the same range. Never widen it to `0.0.0.0/0`: any client could then
  forge its own address and defeat rate limiting, and the API refuses to
  start with a range that covers every address. Verify the range with
  `docker network inspect sesame-prod_default`.
- `SESAME_SMTP_ADDR` points at your own STARTTLS relay. It is empty in the
  example, which runs the stack without verification, recovery, or
  email-change mail. Set the username and password unless that relay accepts
  mail only from the pinned Compose network. A relay on this host is reached
  by its certificate name when `SESAME_SMTP_HOST_GATEWAY` names it. Never
  point the address at a relay operated for another deployment.

These settings are optional or have a default:

- `SESAME_DEPLOYMENT_PROFILE` is `operator` unless you set it. Set it to
  `project` only for Sesame's own deployment, which adds the release, plan,
  download, and billing routes described in `API.md`. Any other value stops
  the API.
- `SESAME_RELEASE_CANDIDATE_PUBLIC_KEY`, `SESAME_RELEASE_CANDIDATE_KEY_ID`,
  and `SESAME_RELEASE_CANDIDATE_TOKEN` open `POST /v1/release-candidates` for
  the desktop repository's CI. The route exists only under the `project`
  profile. Leave them empty to keep it closed.
- `SESAME_BACKGROUND_JOBS` set to `off` stops billing maintenance, the email
  worker, Sync and security record maintenance, the jobs that lift ended
  restrictions and send owed restriction notices, and the project activity
  refresh, while the API still serves requests. Leave it unset in production.
  The deploy tool sets it for the candidate check and the rehearsal. An empty
  value means `on`, spaces around the value are ignored, and any other value
  stops the API.
- `SESAME_CAPABILITY_SIGNING_KEY_FILE` names a file that holds the capability
  signing key, used instead of `SESAME_CAPABILITY_SIGNING_KEY`. The API
  refuses to start when it is given both. The production stack still passes
  `SESAME_CAPABILITY_SIGNING_KEY` in the environment, because the migration
  rehearsal and a rollback start the previous release with the current
  settings, and a release that cannot read the file would fail to start. The
  stack moves to a mounted file once the release before it can read one.
- `SESAME_SYNC_OWNER_PEPPER` is mixed into the hash that links an account to
  its Sync vault, so a copy of the database alone does not show which account
  owns which vault. Sync stays closed until it holds at least 32 characters.
  Generate it with `openssl rand -hex 32`, and set it before the first vault
  exists, because a different value later no longer finds the existing vaults.
  A deployment that already holds Sync vaults cannot adopt it, because no
  rekey path exists. The first start with a usable value stores a check
  derived from it in `sesame_sync3_owner_key_check`. If a later start has a
  different value, Sync stays closed and the log names the fix. While Sync
  vaults exist and the value is missing, too short or different, account
  deletion, staff deletion and Delete synced vault in the account portal refuse
  with a 503. To recover, set the earlier value again and restart every API
  process. If no vault exists yet, stop every API process, confirm with
  `SELECT EXISTS (SELECT 1 FROM sesame_sync3_vaults)` that no vault exists,
  delete that row, and then start every API process with the new value. An API
  process that still runs with the old value while the row is gone can create
  a vault the new value cannot match, and the next start would then bind the
  new value and let deletions leave that vault behind. If the earlier value is
  lost while vaults exist, those vaults cannot be matched to accounts again, and deletion
  stays refused until the vault rows are removed by hand. A database that
  already held vaults before this check existed binds the value it next starts
  with, so an earlier change of the value stays undetected.
- `SESAME_CHROME_EXTENSION_ID` is the Chrome Web Store id of the published
  extension, 32 letters from a to p. `GET /v1/extensions` builds the store
  address from it, so the website cannot link a listing the server was not
  given. It is empty by default, and the address then stays out of the answer.
  A store record also needs the `published` state in the admin Extension
  stores list and the `browser_extension_visible` flag turned on before the
  public status says `published`. Until then it says `approved`. Project
  profile only.
- Billing for Sesame Sync is off by default, and it stays off while
  `SESAME_STRIPE_SECRET_KEY` is empty. The API then registers no billing route
  and never calls Stripe. To turn it on, set `SESAME_STRIPE_SECRET_KEY`,
  `SESAME_STRIPE_WEBHOOK_SECRET`, `SESAME_STRIPE_PRICE_MONTHLY`, and
  `SESAME_STRIPE_PRICE_YEARLY` together, under the `project` profile only.
  While the published Sync plan is free, checkout refuses every new purchase
  even with these keys set. Once a price is published again,
  checkout sells only the yearly price, to billing addresses in the EU, and
  the monthly price stays configured so that existing monthly subscriptions
  keep working. A purchase from outside the EU is refunded after the charge.
  If the account's Radar plan includes custom rules, a rule on
  `:card_country:` can refuse cards issued outside the EU before the charge.
  A restricted `rk_` key needs write access to Checkout Sessions, the customer
  portal, Subscriptions and Refunds, and read access to Customers, Invoices,
  Invoice Payments, Payment Intents, Charges and Disputes. That is an inference
  from the calls the API makes. Stripe's own names for the permissions are the
  ones to check.
  Set the Stripe customer portal so it offers no switch to another price,
  because a switch to the monthly price would bring monthly back.
  The
  key must start with `sk_test_`, `rk_test_`, `sk_live_`, or `rk_live_`, the
  webhook secret with `whsec_`, and each price with `price_`. Use a test key,
  which is the default mode: it charges no card. A live key makes the API
  refuse to start unless `SESAME_BILLING_LIVE` is exactly
  `charge-real-cards`, and the API also refuses that setting with a test key.
  The API accepts only Stripe events whose mode matches the key. Point the
  Stripe webhook endpoint at `https://<api origin>/v1/billing/stripe/webhook`
  and send it the `checkout.session.*`, `customer.subscription.*`,
  `invoice.*`, `charge.*`, `charge.dispute.*` and `refund.*` events.
  Checkout and the Stripe customer portal return to
  `SESAME_WEB_ORIGIN/account/billing`, so that origin must be HTTPS. Plain
  HTTP is accepted only for `localhost` or a loopback address and never with a
  live key. The API never logs the key or the
  webhook secret.
  Give Sesame a Stripe account of its own. The API binds, refunds or cancels a
  subscription only when this database recorded the checkout session that
  created it, or bound the subscription before. It leaves every other
  subscription alone, including ones made by another server or by a copy of
  this database, and logs only a count.
  Billing rows carry the mode of the key that wrote them. After switching from
  a test key to a live key, or after Stripe deletes all test data, test mode
  subscriptions stop counting: their licences end on the next maintenance
  pass, they no longer block a live checkout, and a first live subscription is
  not refunded as a second one. Switching back counts the old rows again.
  An API with no Stripe key never ends licences of the other mode. It logs an
  error and keeps them, and still ends licences whose period or grace period
  is over, so removing the key by mistake does not end paid live licences.
  A price that should stop granting Sync goes in
  `SESAME_STRIPE_RETIRED_PRICES`, a comma-separated list of Stripe price ids
  that are not the two configured prices.
  Once billing has been on, keep it configured until every subscription has
  ended. Deleting an account while billing is off still works, but the
  cancel at Stripe waits in a queue and the subscription can keep charging.
  The API then logs a warning with the number of waiting cancels at startup
  and on every maintenance pass.
  While billing is on, at most four account deletions at a time can work on
  billing. People deleting their own accounts and administrators deleting
  accounts share those four slots, and a deletion past them answers `503` with
  `Retry-After`, so the person or administrator tries again shortly.
- Under the `project` profile, hosted Sync is free for every ready account.
  Leave the Stripe variables empty, because a payment would buy nothing that
  the account does not already have. Under the `operator` profile, beta access
  or a licence still opens Sync.
- `SESAME_SMTP_FROM`, `SESAME_SMTP_USERNAME`, and `SESAME_SMTP_PASSWORD`
  belong to the relay named by `SESAME_SMTP_ADDR`.
  `SESAME_SUPPORT_NOTIFY_EMAIL` receives a short notice for each new support
  request.
- In `public` registration mode anyone can make an account, and only accounts
  made with an invitation can open a Mail mailbox.
- `SESAME_REGISTRATION_MODE` is `closed`, `invite`, or `public`, and
  `SESAME_RP_NAME` is the name a passkey prompt shows.
- `SESAME_SIGNUP_WORK_BITS` and `SESAME_ABUSE_REPORT_WORK_BITS` set how hard
  the browser check is before sign-up and before an abuse report. Empty keeps
  18 and 16, `0` turns a check off, and each extra bit doubles the work. The
  API refuses to start on a value outside 0 to 28.
- The production file sets `SESAME_SESSION_SECURE` and
  `SESAME_ADMIN_SESSION_SECURE` to `true`, and no variable turns them off.
  `deploy/compose/compose.yaml` reads both from `deploy/compose/.env`.
- `SESAME_MINIMUM_DESKTOP_VERSION` is the oldest desktop allowed to link and
  use Sync, and `SESAME_LATEST_DESKTOP_VERSION` is the newest one released.
  The signed capability document carries both, and a desktop older than the
  minimum refuses to sync. Empty means `0.1.0`, the newest defaults to the
  minimum, and the API refuses to start on a value that is not a release
  version such as `0.6.0` or on a newest version below the minimum. When a
  desktop release raises its Sync minimum, set the same minimum here on the
  day the release is published.
- The production file does not pass `SESAME_SESSION_DOMAIN`,
  `SESAME_ADMIN_SESSION_DOMAIN`, or `SESAME_CAPABILITY_KEY_ID`. The API
  therefore uses host-only cookies and the key id `capability-v1`. Add a
  variable to the `api` service in `compose.prod.yaml` if you need another
  value.

### Encrypt email addresses

`SESAME_ENCRYPT_ADDRESSES` is empty at first, and email addresses in the
database stay readable. Set it to `on` and recreate the API to encrypt them. The
API changes every row in one transaction before it answers requests, so it
starts a little later that one time. Do this only when:

1. A release with migration 0093 runs well and you don't expect to go back.
2. `SESAME_ADMIN_ENCRYPTION_KEY` is backed up away from this host.
3. You have a fresh database backup.
4. No administrator is listed as unreadable when the API starts. The API refuses
   to encrypt addresses until every administrator's MFA secret confirms the key.

To go back, set it to `off` and recreate the API. That makes every address
readable again. Do this before you start a release from before migration 0093,
because that release can't find anyone by an encrypted address. Don't empty the
setting while addresses are encrypted, because the API then refuses to start.

The same address always gives the same encrypted text, so someone who reads the
database still sees which rows belong to one address. Usernames and
administrators' addresses stay readable. Backups made before the change still
hold readable addresses.

### Sign in with Sesame and Sesame Mail

Sesame Mail stays off while its settings are empty, and the production file
passes all of them with empty defaults. Mail needs Sign in with Sesame, so
turn both on together.

- `SESAME_OIDC_ISSUER`, `SESAME_OIDC_SIGNING_KEY`,
  `SESAME_OIDC_SIGNING_KEY_ID`, `SESAME_OIDC_SUBJECT_PEPPER`,
  `SESAME_OIDC_CRYPTO_KEY` and `SESAME_OIDC_CLIENTS_JSON` are set together or
  not at all, and the API refuses to start with only some of them. The issuer
  is the API's public origin, such as `https://api.usesesame.app`, because
  the sign-in finishes on the API with the account session. The signing key
  is a base64url 32-byte Ed25519 seed, the crypto key is a base64url 32-byte
  key, and both come from the `openssl` line at the top of the env file. The
  pepper is at least 32 characters, and changing it later changes the user id
  every app sees. The key id is any short name for the signing key. The
  clients list is a JSON array with one entry per app, and the Mail entry
  needs the client's exact `/callback` address in `redirectUris`. An entry
  that sets `allowedScopes` needs `profile` for Mail, because Mail reads the
  username from it.
- `SESAME_MAIL_PRIMARY_DOMAIN` is the domain of every Sesame address, and
  `SESAME_MAIL_ALLOWED_DOMAINS` lists further address domains separated by
  commas.
- `SESAME_NAME_PEPPER` is at least 32 characters, and the API refuses to
  start when Mail is on without it. Before the first upgrade that offers
  username registration, confirm that the production API has the original
  value or create one if the database has never used one. Username sign-up and choosing a username
  need it whether Mail is on or off, and answer `503 names_unavailable`
  without it. The API keeps a keyed hash of every username and every name a
  mailbox or alias has used, so a deleted person's name is never given to
  someone else. Never change it: with a different value the API stops
  creating new names until the first value is back.
- `SESAME_MAIL_INTERNAL_SECRET` is at least 32 characters. The mail engine
  sends the same value on every directory lookup and delivery hook call.
- `SESAME_MAIL_HEALTH_SECRET` lets the collector on the Mail host send health
  numbers, and nothing else. Use at least 32 letters, digits or other printable
  ASCII characters, because the collector refuses anything else. Use a different
  value from `SESAME_MAIL_INTERNAL_SECRET`, which can look up addresses.
  Leave it empty when no collector runs. The API doesn't start with a short
  or shared value. The numbers need `SESAME_DEPLOYMENT_PROFILE=project`,
  because a self-hosted server has no address for them.
- Leave `SESAME_MAIL_TEST_HEALTH_FILE` empty outside the Mail test lab.
  The API only reads it with the Mail directory enabled and the exact origin
  `https://mail.example.test` or `https://mail-test.usesesame.app`. Use an
  absolute path to a regular file in a trusted, read-only directory. The
  separate collector must replace the file atomically with its mail-test
  JSON report at least every minute. Reports over 16 KiB are rejected.
  The API needs no host credentials. No directory is mounted by default.
  The report may include a top-level `accountStorage` object. Set `usedBytes`
  to the sum of account usage at the sample time. Include `quotaBytes` only
  when every account in that sum has a known finite limit. Use the sum of
  those limits. Omit the object when counters are missing. These totals
  describe account usage and limits. Host disk use is measured separately.
  The optional `domainCheck` reports the test domain, relay setting and
  DNS comparisons from that sample. The API compares the complete Mail
  directory allowlist with the test origin. Only the test domain belongs
  on the list. A disabled relay is expected even when DNS records match.
  The API makes no DNS requests and receives no raw answers.
  System shows the offsite backup and the last successful restore separately.
  The collector supplies `backup.state` and `backup.ageSeconds` at sample time.
  Only a completed recovery check supplies `restore.capturedAt`, `startedAt`
  and `completedAt` in Unix milliseconds. The API reports age and duration.
  A backup older than 26 hours needs attention. Restore results expire 90
  days after capture. A missing result gives no evidence of recovery.
- Leave `SESAME_MAIL_RETRY` empty. Only the isolated Linux Mail test profile
  supports `mail-test` on both the engine and API. It requires a fresh health
  report, one queued message and the private Admin origin. The engine accepts
  only the API user on a dedicated Unix socket. Give the engine a fresh
  directory at `/run/sesame-mail-retry` owned by UID 2000 and GID 65532 with
  mode 2750. Mount it read-only at the same path for the API, which runs as
  UID 65532. Share it with no other service. No socket is mounted by default.
  In System, a super admin with recent MFA can review one temporary failure
  and confirm it within 45 seconds. The engine rechecks the exact attempt.
  A scheduled retry does not prove delivery. If no result arrives, check the
  queue and the audit log before reviewing another attempt. A request without
  a final audit entry has an unknown outcome.
- `SESAME_MAIL_ORIGIN` is the Mail web client's exact origin, and the API
  answers its browser requests only from there.
- `SESAME_MAIL_OIDC_CLIENT_ID` names the Mail client in
  `SESAME_OIDC_CLIENTS_JSON` and is `sesame-mail` when empty.
- `SESAME_MAIL_INBOUND_MISSING_KEY_ACTION` decides what happens to mail for a
  mailbox that has no public key yet. `tempfail`, the default, asks the sender
  to retry later, and `reject` refuses it.

The mail engine reaches `/v1/internal/mail/*` through the proxy, and the
Caddyfile example answers those paths with 404 for every address except the
ones in `SESAME_MAIL_ENGINE_ADDRESSES`. Set it in the Caddy service
environment to the mail host's public addresses, separated by spaces, next to
`SESAME_ACME_EMAIL`.

The engine collects mailbox deletions from `/v1/internal/mail/deletions` and
removes the mail of deleted accounts. A proxy that lists the internal paths one
by one has to pass that path and everything under it, as
`deploy/selfhost/Caddyfile.mail` does. When the engine gets a 404 there, it logs
a line and removes nothing. An engine without that support leaves the mail and
the deletion records in place, so update the engine too. It picks up the waiting
records when it starts.

The API refuses mail sent from a signed-in mailbox when the engine's DATA hook
carries no From header, so update the mail engine before an API release that
checks sender headers. The engine must also accept mail from other servers on
port 25, because its configuration treats port 25 as the only port that takes
mail without a sign-in.

Set `SESAME_BACKUP_AGE_RECIPIENTS` to one or more age public recipients,
separated by commas. Generate the identity with `age-keygen` on a device that
is not this host and keep the private identity there or on a hardware token.
The host holds only public recipients, so it can encrypt every backup and read
none of them. The deploy tool refuses to take a backup while this value is
empty. The Backups section has the restore procedure and the quarterly drill.

Set `SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS` to the public recipient of a second
identity, made the same way and kept in another place. The nightly copy of
`.env.production` is then encrypted to that key, so a stolen database backup
and its key don't also open the settings that decrypt parts of it. The backup
refuses to run when both values name the same key. Write the line
as `NAME=value` without quotes. The backup tool skips `export NAME=value` and
`NAME: value`, and then uses the database key. Before you rely on it, run one
backup and decrypt its `.env.age` file with the new identity. Copies made
earlier still open with the database identity until they are pruned here and
removed from the bucket. Losing the settings identity and the host together
leaves encrypted columns unreadable, so keep a second copy of it.

### Mail sending limits

People can send outside Sesame as soon as they verify their account email.
Free and Mail Plus use the following defaults. The API accepts each override
as two positive whole numbers separated by a comma, such as `15,50`.
The daily limit must be at least the hourly limit. An empty value keeps the default.
The API checks these values at startup even when Mail is off. The candidate
check rejects invalid limits before the release takes traffic. Setting limits
alone does not turn on Mail.

| Account | Last 60 minutes | Last 24 hours | API setting |
| --- | ---: | ---: | --- |
| New Free | 15 | 50 | `SESAME_MAIL_NEW_FREE_LIMITS` |
| Established Free | 30 | 150 | `SESAME_MAIL_ESTABLISHED_FREE_LIMITS` |
| New Plus | 30 | 150 | `SESAME_MAIL_NEW_PLUS_LIMITS` |
| Established Plus | 60 | 500 | `SESAME_MAIL_ESTABLISHED_PLUS_LIMITS` |

Both windows roll continuously. Each outside recipient in To, CC and BCC
counts for new messages and replies. Aliases share the mailbox allowance.
Sending to other Sesame addresses does not use it. Changing plans or resuming
a mailbox keeps its recent usage.

Accounts in good standing qualify after seven days. A mailbox that staff
resume uses the new limits for seven days after the pause ends. Hitting a
rolling limit blocks the submission until enough recipients leave the window.
A single message above the entire hourly allowance triggers an abuse pause
for review. Payment never lifts a pause or bypasses bounce or complaint checks.

People on either plan can open Help in Mail and send Support a request for a
higher limit. Include the expected volume and reason. A request does not
change limits automatically. The settings above apply to an entire tier.

## 2. Start the stack

```bash
docker compose -f deploy/compose/compose.prod.yaml \
  --env-file deploy/compose/.env.production pull
docker compose -f deploy/compose/compose.prod.yaml \
  --env-file deploy/compose/.env.production up -d
```

`compose.prod.yaml` is separate from `compose.yaml` on purpose. The
development file turns cookie security off, sets `SESAME_ENV=development`,
and sends mail to a local catcher. Do not run it on a public host.

Migrations run once, as their own service, before the API starts. The API
refuses to start if a required value is missing or if an HTTPS origin is
paired with insecure cookies. A misconfiguration fails closed instead of
serving insecurely.

Every application container runs with a read-only root filesystem, all Linux
capabilities dropped, `no-new-privileges`, and fixed process and memory
limits. Only `/tmp` is writable in the Go containers. The account and admin
portals also mount the nginx cache and pid directories, and run as the
image's `nginx` user, UID 101. PostgreSQL keeps a writable data volume and
the capabilities its entrypoint needs to own the data directory. An existing
deployment picks the container settings up when
`docker compose -f deploy/compose/compose.prod.yaml --env-file deploy/compose/.env.production up -d`
recreates the changed containers; no extra step is required.

Check it:

```bash
docker compose -f deploy/compose/compose.prod.yaml \
  --env-file deploy/compose/.env.production ps
curl -fsS http://127.0.0.1:8787/livez
```

`/livez` reports the version and full source commit baked into the released
API image. The account and admin images expose the same identity in
`/release.json`.

## 3. Build and place the website

The marketing site is a separate repository and is deliberately not part of
the server stack. A deployment of the API must not depend on it.

```bash
git clone https://github.com/usesesame/sesame-website.git
cd sesame-website
npm ci
VITE_SESAME_SITE_ORIGIN=https://usesesame.app \
VITE_SESAME_API_URL=https://api.usesesame.app \
VITE_SESAME_ACCOUNT_URL=https://account.usesesame.app \
VITE_SESAME_PRIVACY_EMAIL=privacy@usesesame.app \
npm run build
sudo rsync -a --delete dist/ /srv/usesesame.app/
```

No production origin is compiled into the site, so these must be supplied
on every build. A wrong `VITE_SESAME_SITE_ORIGIN` ships silently as an SEO
defect, which is why an absent one fails the build.

## 4. Put the proxy in front

```bash
sudo systemctl edit caddy
```

In the editor, give Caddy the address it registers with the certificate
authority, then save:

```ini
[Service]
Environment=SESAME_ACME_EMAIL=you@example.com
Environment="SESAME_MAIL_ENGINE_ADDRESSES=192.0.2.10/32 2001:db8::10/128"
```

Leave out the second line until a mail engine runs. While it is unset, the
proxy refuses the internal mail routes for everyone.

Then install the Caddyfile and reload:

```bash
sudo cp deploy/caddy/Caddyfile.example /etc/caddy/Caddyfile
sudo systemctl reload caddy
```

The Caddyfile example reads the address from `SESAME_ACME_EMAIL` and holds no
mailbox of its own. Caddy issues and renews certificates for every name in the
file on its own.

Keep the website's headers in the Caddyfile in step with `public/_headers`
in the website repository, including the inline script hash in its CSP.
Both portals set their own headers from the policy compiled into their
image, so the proxy must not add a second Content-Security-Policy for them.

## 5. Create the first administrator

```bash
docker compose -f deploy/compose/compose.prod.yaml \
  --env-file deploy/compose/.env.production \
  run --rm --entrypoint /sesame-adminctl api bootstrap you@usesesame.app
```

This prints a one-time setup link that expires after one hour. Opening it
consumes it: the enrollment secret is shown once, and the administrator has
30 minutes from that first open to set a password and TOTP. After that the
link is spent and `adminctl reset` issues a fresh one. There is no public
administrator registration, and no session is issued until TOTP is
configured.

Every administrator mutation writes its audit row in the same database
transaction as the change. A database trigger chains each row with a SHA-256
hash over its stored values, so inserts from an earlier revision during an
upgrade are chained too. The hourly maintenance run verifies the chain and
writes a signed checkpoint, covering the newest row, with the capability
signing key whenever new rows exist. It logs the covered sequence, the chain
hash, the signing key id and the signature in hex. Keep that log line outside
the database. It proves the covered history was not rewritten after the
checkpoint. It does not prove the entries were accurate.

## Updating to a new release

A semantic version tag starts the protected `server-release` workflow. The
workflow runs the server, portal, migration, compose, and container smoke
gates before it pushes any image. It publishes three version tags to GHCR,
records their digest references in `server-release.json`, and attaches a
dependency SBOM and signed provenance to each digest. Production uses the
digest references, never the version tags.

Before it changes anything, the deploy tool verifies each image's provenance
attestation with the GitHub CLI against the pinned release repository
`usesesame/sesame-server`, the release workflow, and the release tag. An image
whose attestation is missing, was signed for another ref, or names another
repository stops the deploy. A host with no GitHub access cannot deploy;
verification is not skippable.

The GitHub `server-release` environment must require release approval and
define `SESAME_API_ORIGIN`, `SESAME_PUBLIC_SITE_ORIGIN`, and
`SESAME_CAPABILITY_PUBLIC_KEY`. The key is the public half of the
production capability signing key. GitHub supplies registry and
attestation credentials only to the workflow. Host and deployment
credentials never enter the release job.

Deploy one release artifact set end to end. Check out the release tag on the
host and run the tool with Node. The tool imports only Node builtins, so it
needs no install step.

A deployment that predates the database roles needs one migration step
first. Add `SESAME_DATABASE_OWNER_PASSWORD`, `SESAME_DATABASE_APP_PASSWORD`,
and `SESAME_DATABASE_BACKUP_PASSWORD` from `deploy/compose/.env` to
`.env.production`, start the database, and run the role script once:

```bash
docker compose -f deploy/compose/compose.prod.yaml \
  --env-file deploy/compose/.env.production up -d --wait db
docker compose -f deploy/compose/compose.prod.yaml \
  --env-file deploy/compose/.env.production \
  exec -T db sh /docker-entrypoint-initdb.d/10-roles.sh
```

The script is idempotent. It creates the three roles and hands the existing
tables and functions to `sesame_owner` so the deploy tool can migrate them.
Then run the deploy:

```bash
git fetch --tags
git checkout v<version>
node scripts/deploy-release.mjs plan server-release.json     # what would happen, nothing changes
node scripts/deploy-release.mjs deploy server-release.json
node scripts/deploy-release.mjs status
node scripts/deploy-release.mjs rollback [version]
```

The deploy tool runs these stages, and every stage is safe to retry after
an interruption:

1. Pull all three images and verify their digests, identity labels, and
   GitHub provenance.
2. Take a `pg_dump` backup and encrypt it to the age recipients.
3. Stream a fresh copy of the live database into a scratch database and run
   the candidate migration and the previous revision's API against it. This
   is the rehearsal. The previous revision gets the production settings
   without the Stripe, billing and SMTP values and with
   `SESAME_BACKGROUND_JOBS=off`, so it can neither send mail nor change
   licences from the copy. The rehearsal stops when the production API
   settings cannot be resolved. The host holds no age identity, so the
   encrypted backup from step 2 cannot be read here.
4. Apply the migration to the production database.
5. Start the candidate API beside the live stack on a port Caddy does not
   route, and probe `/livez` and `/readyz`. The candidate runs on the
   production database with `SESAME_BACKGROUND_JOBS=off` and with no Stripe
   or SMTP settings, so it runs no maintenance and sends no mail.
6. Rename the staged env file over `.env.production` and bring the
   production stack up with a bounded readiness wait.
7. Probe the live endpoints and both portals, then record the deployment.

If a stage fails, the failure is contained and recorded:

- A failed image verification stops the run before the backup, the rehearsal,
  or any change.
- A failed health check before the switch changes no traffic. The previous
  revision keeps serving, and the env file is untouched.
- A failed health check after the switch rolls back automatically. The tool
  rewrites the three image lines in `.env.production` back to the recorded
  previous digests, restarts the stack, probes it, and records the rollback.
  The interrupted attempt is recorded, and rerunning `deploy` with the same
  `server-release.json` converges on that revision instead of duplicating it.
- Deploying an older release than the recorded one is refused. Re-presenting
  the same release with changed bytes is refused. Artifact identity is
  immutable.
- A release before migration 0094 asks for a licence to sync, and every account
  made on it counts as invited to Mail. Before a rollback to one, set the
  `registration_mode` flag back to `invite`. The database keeps refusing a
  mailbox for an account made without an invitation on the newer release.
- A release before migration 0085 never lifts a restriction whose reason is
  withheld. After a rollback to one, run this read-only query at least once a
  day and lift by hand every account it lists:

  ```sql
  SELECT id AS account_id, 'suspension' AS restriction, suspended_until AS ends_at
  FROM sesame_accounts
  WHERE suspended_reason = 'reason_withheld' AND suspended_until <= NOW() + INTERVAL '1 day'
  UNION ALL
  SELECT account_id, 'mail pause', outbound_paused_until
  FROM sesame_mail_mailboxes
  WHERE outbound_paused_reason = 'staff_reason_withheld' AND outbound_paused_until <= NOW() + INTERVAL '1 day'
  ORDER BY ends_at;
  ```

  Lift each one at its end, not before. The older release sends no notice when
  you do, so write to the person yourself.

  That release also keeps the notices that are already owed and sends none of
  them. List them once, right after the rollback:

  ```sql
  WITH owed AS (
    SELECT account_id, measure, 'ended' AS notice, NULL::timestamptz AS started_at
    FROM sesame_owed_end_notices
    UNION ALL
    SELECT account_id, measure, 'running', started_at
    FROM sesame_owed_start_notices
  ), current AS (
    SELECT id AS account_id, 'account_suspend' AS measure, suspended_at IS NOT NULL AS active,
      suspended_at AS current_start, suspended_reason AS reason,
      suspended_until AS ends_at, suspension_extensions AS extensions
    FROM sesame_accounts
    UNION ALL
    SELECT account_id, 'mail_outbound_pause', NOT outbound_enabled, outbound_paused_at, outbound_paused_reason,
      outbound_paused_until, outbound_pause_extensions
    FROM sesame_mail_mailboxes
  )
  SELECT account_id, measure, notice, started_at, CASE WHEN active THEN ends_at END AS ends_at
  FROM owed LEFT JOIN current USING (account_id, measure)
  WHERE (notice = 'ended' AND active IS NOT TRUE)
    OR (notice = 'running' AND extensions = 0 AND started_at IS NOT DISTINCT FROM current_start
      AND reason IN ('reason_withheld', 'staff_reason_withheld'))
  ORDER BY notice, account_id;
  ```

  If a release with migration 0085 will run again with background jobs on
  within a day, leave the rows, because it sends every notice that is still
  true. Otherwise write to each person yourself. Tell them the restriction
  ended, or when it started and when it ends, and in both cases how to ask for a
  review. An empty `started_at` on a `running` row means the start is unknown.
  Leave the rows in place then too. The person may get the same notice
  again after the next deployment, which is better than getting none.
- A release before migration 0092 shows encrypted support tickets and staff
  notes as unreadable text. Nothing is lost, and a release with migration 0092
  reads them again. Text written by the new release is encrypted at once. Older
  text is first encrypted one hour after the API starts, so an automatic
  rollback leaves it as it was.
- A release before migration 0093 cannot find people by an encrypted email
  address. Set `SESAME_ENCRYPT_ADDRESSES` to `off` and recreate the API before
  you go back to one.
- The rehearsal proves the previous revision still runs against the
  migrated schema, so an ordinary rollback after migration is safe.
  Rollback restores the recorded image references and leaves every other
  value in `.env.production` in place. It never reverts migrations. If a
  release ships an incompatible database contraction, recovery means
  restoring the recorded backup,
  `deploy/state/backups/sesame-<version>-<timestamp>.sql.gz.age`, onto the
  previous revision by hand with the age identity. That is a deliberate
  operator procedure.

State and backups live under `deploy/state/`, which is gitignored:
`deployed.json`, `pending.json`, and `backups/`. The tool reads
`.env.production` at mode 0600 and never prints it. It records the image
references it needs for rollback in `deployed.json` and writes no copy of the
env file, so the deploy state holds no secrets. The encrypted files in
`backups/` are the only database copies the host keeps. If an earlier
checkout left plaintext env copies under `deploy/state/history/`, delete that
directory; nothing reads it, and it holds every secret from that deployment.

## Upgrading an existing stack

An earlier `compose.prod.yaml` set `SESAME_DEPLOYMENT_PROFILE` to `project` by
itself. It now reads the variable and defaults to `operator`. A deployment that
serves Sesame's release, plan, and download routes must add
`SESAME_DEPLOYMENT_PROFILE=project` to `.env.production` before its next
deploy, because the deploy tool rewrites only the three image lines. Without
the line the API runs as `operator` and answers `404` on the release
administration routes and `503` on the download routes.

Before updating to a release with migration 0094, set the `registration_mode`
flag to `invite`, because every account made on an older release counts as
invited to Mail. Keep the Stripe settings until every existing subscription has
ended, even though hosted Sync is free from that release on.

An existing `.env.production` keeps its own values. The deploy tool rewrites
only the three image lines, so nothing narrows a wide
`SESAME_TRUSTED_PROXIES` for you. Set it to the pinned Compose subnet,
`172.30.0.0/24` in the example, and keep it equal to
`SESAME_COMPOSE_SUBNET`. The API refuses to start when the value holds an
address outside loopback, private, or link-local space, such as `0.0.0.0/0`,
`0.0.0.0/1`, or `::ffff:0.0.0.0/96`. The old `172.16.0.0/12` still starts
with a warning that the range is wider than `/24`, and it trusts every peer
in that range, not only the proxy.

Changing the Compose `ipam` subnet recreates the `sesame-prod_default`
network on the next `up -d`. Docker stops and recreates every container
attached to that network, including the database, so expect a short outage.

The old `mail.usesesame.app:host-gateway` mapping is gone. When the relay
runs on this host and must be reached by its certificate name, set
`SESAME_SMTP_HOST_GATEWAY` to that name. Review host firewall and Postfix
`mynetworks` rules written for the old bridge subnet. They no longer match.

## Backups

Two things matter, and they fail differently.

Every `npm run deploy:release -- deploy` streams a `pg_dump` through `gzip`
and `age` and writes the result under `deploy/state/backups/` as
`sesame-<version>-<timestamp>.sql.gz.age`. `SESAME_BACKUP_AGE_RECIPIENTS`
supplies the public recipients. The host holds no private identity, so it
cannot read the backups it writes. Keep the identity on a separate device and
keep a copy of the encrypted files off the host as well.

A manual backup looks the same:

```bash
set -o pipefail
out=sesame-$(date +%F).sql.gz.age
docker compose -f deploy/compose/compose.prod.yaml \
  --env-file deploy/compose/.env.production \
  exec -T db pg_dump -U sesame_backup sesame | gzip \
  | age -r age1... > "$out" \
  || { rm -f "$out"; echo "backup failed" >&2; }
```

With `pipefail` set, the pipeline fails when `pg_dump` fails, and the
failure branch removes the partial file and warns on stderr.

Restore is a manual procedure that needs the identity. A scratch database
has only the bootstrap superuser. The dump carries `OWNER TO` and grant
statements for `sesame_owner`, `sesame_app`, and `sesame_backup`, and
`pg_dump` does not dump roles, so create them in the scratch database first:

```bash
docker exec -i <scratch-database> psql -q -v ON_ERROR_STOP=1 -U sesame -d sesame <<'SQL'
CREATE ROLE sesame_owner LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE sesame_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE sesame_backup LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
GRANT pg_read_all_data TO sesame_backup;
GRANT CREATE, USAGE ON SCHEMA public TO sesame_owner;
SQL
```

Then decrypt with the identity and load the dump:

```bash
set -o pipefail
age --decrypt --identity /path/to/backup-identity.txt sesame-<version>.sql.gz.age \
  | gunzip \
  | docker exec -i <scratch-database> psql -q -v ON_ERROR_STOP=1 -U sesame -d sesame \
  || echo "restore failed" >&2
```

Run the restore where the identity is available and the scratch database is
reachable, and do not write the decrypted dump to disk. Check the schema
version and a known account row. Restoring over the live database destroys
it, so rehearse first.

A lost database loses accounts. A lost `SESAME_ADMIN_ENCRYPTION_KEY` locks
every administrator out while the database stays perfectly intact, which is
the harder failure to recover from. Customers with two-step sign-in can then
sign in only with a passkey or their recovery code. With
`SESAME_ENCRYPT_ADDRESSES` on, a lost key also loses every customer's email
address. Back up `deploy/compose/.env.production`
separately, somewhere other than this host.

### Nightly backups and the off-site copy

`npm run deploy:release -- backup` takes one backup outside a deploy. It
writes the encrypted dump and an age-encrypted copy of `.env.production` under
`deploy/state/backups/scheduled/` as `sesame-<stamp>.sql.gz.age` and
`sesame-<stamp>.env.age`, and it keeps the newest 14 of each unless
`SESAME_BACKUP_KEEP` says otherwise. After its own backup worked, and the
upload too when one is set up, it also deletes the backups a deploy took more
than 90 days ago. It always keeps the three newest of them and the ones that
the current or an unfinished deploy names in `deploy/state/`.
`deploy/state/backups/` belongs to the release script, so keep copies you make
by hand somewhere else. A backup left by a deploy that was killed midway,
ending in `.part-` and random letters, is for you to delete. A deploy or a
rollback holds `deploy/state/operation.lock` while it runs, and a backup holds
it only while it dumps the database and copies the env file, and again while
it deletes old deploy backups, so an upload to a slow bucket never blocks a
rollback. When a deploy holds the lock at that second moment, the old backups
wait until the next night. A second backup refuses to start while
`deploy/state/backup.lock` is held. Both are kernel locks that end when their
process ends. The run also stops before dumping when less than 1 GiB, or three
times the largest earlier dump, is free next to the backups.

When the four `SESAME_BACKUP_OFFSITE_` settings are set, every scheduled file
that has not been uploaded yet goes to an S3-compatible bucket at another
provider. A file counts as uploaded only when the bucket answers 200, and a
file that has not been uploaded is never pruned, so a failed upload is tried
again on the next run. The upload uses `curl --aws-sigv4`, gives curl the key
on standard input and sends the MD5 of each file in `Content-MD5`, which S3
buckets check against what they receive. Setting only some of the four stops
the run before it dumps anything.

```bash
SESAME_BACKUP_OFFSITE_URL=https://s3.example-provider.test/sesame-backups/production
SESAME_BACKUP_OFFSITE_REGION=eu-example-1
SESAME_BACKUP_OFFSITE_ACCESS_KEY_ID=...
SESAME_BACKUP_OFFSITE_SECRET_ACCESS_KEY=...
```

Turn on versioning and object lock for the bucket, with a retention of at
least 90 days, and give the host's key the narrowest permission the provider
offers, with no delete where the provider has that. Without versioning, an
upload under an existing name replaces the old copy, so a compromised host
could overwrite every copy. With object lock it only adds a version, and the
copies already sent stay. A single upload is limited to 5 GB on most
S3-compatible services. If you change `SESAME_BACKUP_OFFSITE_URL`, delete the
`.uploaded` files in `deploy/state/backups/scheduled/` so the backups still
on the host go to the new bucket. The files are
encrypted to your age recipients, so the provider cannot read them either.

`SESAME_BACKUP_PING_URL` is called after a good run and
`SESAME_BACKUP_FAILURE_PING_URL` after a failed one. Point them at a
heartbeat check that expects one ping a day, so a dead host raises an alert
too.

The units run with the system `PATH`, so `node`, `age`, `curl`, `flock` and
the `docker compose` plugin must be installed system-wide, not under `/root`.
The host checkout must be at a release that has the `backup` mode. Install the
timer once, as root on the host:

```bash
install -m 0644 deploy/compose/systemd/sesame-backup.service deploy/compose/systemd/sesame-backup-failed.service deploy/compose/systemd/sesame-backup.timer /etc/systemd/system/
systemctl daemon-reload
systemctl start sesame-backup.service
journalctl -u sesame-backup.service -n 20
systemctl enable --now sesame-backup.timer
```

The first `start` runs one backup straight away so you can read its result
before enabling the timer. The timer runs at 03:30 UTC with up to 15
minutes of random delay, and it catches up after the host was off. If the
unit fails, `sesame-backup-failed.service` sends the failure ping as well,
so a failed run that reports itself pings twice. A malformed ping address
stops both units before they can ping, and the missing daily success ping is
then the only alert.

To restore from the bucket, download the newest pair with your own
credentials rather than the host's, then follow the restore steps above with
the `.sql.gz.age` file, and decrypt the `.env.age` file with the settings
identity, or with the same identity when
`SESAME_BACKUP_SETTINGS_AGE_RECIPIENTS` is empty, to get the secrets back.

Restore one backup at least quarterly: decrypt it with the identity, load it
into a scratch database, and check the schema version and a known account row.
Record the date and the result. A drill that has not run is not a pass.

## Watching a running deployment

The API writes one line per request to its container log:

```bash
docker compose -f deploy/compose/compose.prod.yaml \
  --env-file deploy/compose/.env.production logs -f api
```

Caddy writes one access line per request to `api.usesesame.app` into the
journal, where the Caddy service log lives:

```bash
journalctl -u caddy -f
```

Every request the API answers logs `Sesame API request` with `requestId`,
`method`, `route`, `audience`, `status`, and `durationMs`. `route` is the
registered pattern, so a support request logs as
`/v1/account/support/{ticketID}` and never carries the ticket id. `audience` is
`public`, `website`, `admin`, `desktop`, or `release`, and `unknown` for a
request that matched no route. The response `X-Request-ID` header carries the
same id as the line, and any handler error line for that request carries it
too. The line is INFO, except a response with status 500 or higher, which is
ERROR, and the `/livez`, `/readyz`, and `/healthz` probes, which are DEBUG. A
busy refusal is WARN and carries `refusal` `busy`, because the client is told
to retry and nothing failed.


### Metrics

Set `SESAME_METRICS_ADDR` to serve counters at `/metrics` on a listener of
its own, in the Prometheus text format. It is off when the value is empty,
and the public API port never serves it. The production compose file sets
`SESAME_METRICS_ADDR=0.0.0.0:9101` inside the container and publishes the
port to the host's loopback only, as `127.0.0.1:9101:9101`, so a collector on
the host can read it and nothing outside can.

The counters are:

- `sesame_http_requests_total` and `sesame_http_request_seconds_total`, by
  route pattern and status class. Three refusals the server marks as busy
  count under `busy` instead of `5xx`: a Sync transfer over the memory
  budget, `password_check_busy` and `webhook_busy`. Every other 503 counts
  under `5xx`.
- `sesame_db_open_connections`, `sesame_db_in_use_connections`,
  `sesame_db_max_open_connections`, `sesame_db_waits_total` and
  `sesame_db_wait_seconds_total`, for the `accounts` and `admin` pools. A
  rising wait count means requests are queueing for a database connection.
- `sesame_sync_conflict_retries_total`, the Sync updates retried after a
  serialization conflict or deadlock
- `sesame_urgent_reports_waiting`, a gauge of open urgent abuse reports with
  no recorded decision. It's missing when the database can't be read, so an
  alert should also fire when the value is absent.
- `sesame_urgent_report_newest_timestamp_seconds`, the Unix time when the newest
  of those reports arrived, or 0 when none waits. It rises when a new report
  arrives, even if another one was closed and the count stayed the same.
- `sesame_go_goroutines`, `sesame_go_heap_bytes` and `sesame_go_memory_bytes`

The hourly maintenance run logs `purged delivered email outbox records` and
`purged failed email outbox records` with a `count` field only when it removed
rows. A failed purge logs a warning instead:
`Sesame API could not purge expired security records`,
`Sesame API could not purge delivered email outbox records`, or
`Sesame API could not purge failed email outbox records`. The counters are
normal; the warnings are not. The warning
`Sesame Sync could not purge expired records` means the hourly Sync job failed.
The job runs only while the `cloud_sync_available` flag is on.

`GET /livez` answers 200 while the process runs. `GET /readyz`, and its
deprecated alias `GET /healthz`, answer 200 only while the database answers,
and 503 with `status` `not_ready` and `accounts` `unavailable` when it does
not.

Alert on:

- The 5xx rate at `api.usesesame.app` from the Caddy access log. It covers the
  502 and 504 responses Caddy sends when the API is down, which the API cannot
  log itself.
- `Sesame API request` lines with status 500 or higher, to name the route and
  the `requestId` behind that rate. One failed request is not an incident;
  alert on the rate over a window.
- A `/readyz` probe that fails twice in a row. `/livez` stays green while the
  database is unreachable.
- Any maintenance warning above.

Do not alert on the DEBUG probe lines, on 4xx statuses, or on `route=unmatched`.
Those are normal.

## Operating notes

- **Email action links are sealed, never stored in plaintext.** The API seals
  each queued action link with a key derived from
  `SESAME_ADMIN_ENCRYPTION_KEY`, and the delivery worker opens it only to send
  the message. A delivered or failed outbox row,
  including its sealed link, is purged seven days after its last update; an
  undelivered row expires at its own deadline first. Verification links live
  24 hours, recovery and email-change links 30 minutes, and support access
  links seven days. Deploying this release fails every queued action email
  that carries a single-use token and clears its link, so those users request
  a new one. Queued notifications without a token stay pending and send, with
  their link cleared.
- **Support text is encrypted only while the key is confirmed.** That needs at
  least one administrator, and every administrator's MFA secret must open with
  `SESAME_ADMIN_ENCRYPTION_KEY`. Otherwise the API stores tickets, messages and
  staff notes readable, logs `Sesame keeps support messages readable in the
  database` for each new one and every hour, and encrypts them later once the
  key is confirmed. Without the key they stay readable, and the API says so
  once when it starts. The sender's address, account notices and queued
  email, which can hold a staff reply, are always readable in the database.
  Only confirmation codes and action links in queued email are encrypted.
  Backups made before the text was encrypted stay readable too. Encrypted text
  that the key can't open shows as `This text cannot be read`, and the API
  logs which one it was.
- **Write to every account** when the terms, the privacy policy or the service
  changes in a way people have to know about. Put the text in a file, with an
  empty line between paragraphs, and run:

  ```bash
  docker compose -f deploy/compose/compose.prod.yaml \
    --env-file deploy/compose/.env.production \
    run --rm -T --entrypoint /sesame-adminctl api \
    notify-all "The Sesame terms change on 1 March" < notice.txt
  ```

  This shows the text and the number of accounts and sends nothing. Add
  `--send` after the subject to send it, but only once the new version has
  proved itself. Every account gets the notice on its account page, and one
  email is queued for every confirmed address, also when the account is
  deleted before it goes out. It ignores the email choices people made, so
  never use it for advertising. One subject can be queued once, and the
  administrator log keeps when that was and for how many accounts. It doesn't
  show which emails arrived. An email that can't be sent is tried eight times
  over about two hours. For a correction, use a new subject.

  Before a rollback to a version without this command, wait until this shows
  0. The older version would still send the waiting emails, but it writes a
  refused address to its log and to the saved error.

  ```bash
  docker compose -f deploy/compose/compose.prod.yaml \
    --env-file deploy/compose/.env.production \
    exec -T db psql -U sesame_backup -d sesame -Atc \
    "SELECT COUNT(*) FROM sesame_email_outbox WHERE kind = 'service-change' AND status IN ('pending', 'processing')"
  ```
- **Registration** defaults to `invite`. With the administration portal
  running, the `registration_mode` feature flag in the database wins over
  the environment variable. `adminctl invite` with no address prints a
  one-time registration link that lasts 24 hours and works for an email
  sign-up or a username sign-up. The local wrapper issues the same link with
  `npm run account:invite -- --unbound`. Keep it private because anyone who
  has it can register. `adminctl invite <email>`
  prints one bound to that address, which only an email sign-up with that
  address can use.
- **Sync starts off.** The `cloud_sync_available` flag is false until you
  turn it on in the administration portal. The protocol has not had an
  independent security review, and a green deployment is not that review.
  Say so wherever you offer it.
- **Public downloads stay off** until the Windows release gate is met: a
  versioned artifact built from recorded source, a valid Tauri updater
  signature, a recorded SHA-256, clean-profile verification, and
  Authenticode. Candidates without verified Authenticode evidence are
  lab-only and must not reach any download channel.
- **Artifact delivery is a separate gate from Authenticode.** Authenticode
  signs the executable. Delivering it needs `SESAME_ARTIFACT_GATEWAY_URL`
  and `SESAME_ARTIFACT_GATEWAY_SIGNING_KEY` set together, plus
  `SESAME_DESKTOP_UPDATE_BASE_URL` for the Tauri updater format. The
  gateway must serve release files at their object key and reject requests
  without a valid `expires` and `signature` pair. Public buckets are not
  supported. While those values are unset the stack runs, but desktop
  download and update delivery is off and the System page reports artifact
  delivery as not configured.
- **Trusted proxy ranges** are a reviewed configuration change, since they
  decide how a client address is trusted before authentication. The
  dashboard shows the active count and cannot edit it at runtime.
- **Container limits** live in `deploy/compose/compose.prod.yaml`. If a
  service is killed for exceeding its memory limit, `docker inspect` reports
  `OOMKilled` for that container; raise its `mem_limit` and run `up -d`
  again. Keep the limits and the read-only root filesystem in place.
- The API never accepts a vault. That boundary needs its own threat model
  and is outside anything here.

## Before opening registration to the public

The privacy policy and terms currently describe an invite-only beta and
defer the operator's legal identity. Before public registration is enabled,
replace that wording with the legal operator's name and postal contact,
name the hosting and other processors the deployment actually uses, state
retention periods and transfer safeguards, and complete the governing-law
and consumer information sections. Taking payment for Sync makes this a
legal requirement rather than a tidy-up. These details must match the real
business. Do not invent them in copy.
