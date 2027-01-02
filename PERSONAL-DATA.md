# Personal data the server keeps

This page lists every table in the hosted server's PostgreSQL database, what each one holds about a person, how long it is kept and whether deleting the account removes it. The self-hosted server keeps its own SQLite store, which this page does not cover. The server never holds vault contents in a form it can read, because Sesame Sync stores only ciphertext. A contract test fails when a migration adds a table this page does not name.

The hourly maintenance pass in `cmd/api/main.go` runs the clean-up, and `PurgeExpired` in `internal/accounts/accounts.go` holds most of it. Deleting an account removes every row that refers to it except the audit log and abuse reports held after a referral, which lose their link to the account. A trigger from migration 0087 refuses to delete a held report. When the account's email address was verified, a trigger from migration 0063 also removes the support tickets sent from that address while signed out and its registered beta row. When it was not verified, the trigger makes the address eligible for the beta again instead, so a stranger who signed up with someone else's address cannot lock that person out.

When `SESAME_ENCRYPT_ADDRESSES` is on, the email addresses in `sesame_accounts`, `sesame_account_tokens`, `sesame_beta_eligibility`, `sesame_beta_invites`, `sesame_contact_codes`, `sesame_email_outbox`, `sesame_support_requests` and `sesame_support_access_links` are encrypted with a key kept outside the database. The same address always gives the same encrypted text, so equal rows can still be matched. When it is off, those addresses are readable.

## Accounts and sign-in

| Table | What it holds | How long it is kept | Deleted with the account |
| --- | --- | --- | --- |
| `sesame_accounts` | Username, the sign-in email or the optional recovery email, password hash, sign-up and verification times, the accepted terms and privacy versions, beta access, whether the account was invited to Sesame Mail, and a suspension time with a reason code and, when the reason is withheld, its end and how often it was extended. Migration 0063 cleared the typed reasons of older suspensions | While the account exists | Yes |
| `sesame_sessions` | A browser and system label such as "Firefox on Linux", made from the user agent, sign-in times and the day it was last used, also counted without names in the project numbers | 30 days | Yes |
| `sesame_account_tokens` | Hashed one-time tokens, including one for a sign-in that still waits for its second step, and for an email change the new address | Until used or expired | Yes |
| `sesame_account_two_step` | Whether the account signs in with two steps or only with a passkey, the encrypted secret shared with the person's authenticator app, which code was used last, how many wrong codes were tried and when, and when it was turned on | Until the person turns it off, or 30 minutes for a setup that was not finished | Yes |
| `sesame_webauthn_credentials` | Passkey public keys and the names the person gave them | Until the person removes them | Yes |
| `sesame_webauthn_sessions` | Short passkey ceremony state | Until it expires | Yes |
| `sesame_account_events` | The account activity the person sees, such as a sign-in label or a device name, also counted without names in the project numbers | 90 days | Yes |
| `sesame_account_notices` | A copy of each security email, billing confirmation, abuse warning, statement of reasons and notice to every account sent to or stored in the account, with its kind, subject, text and time, and for a suspension statement the suspension reason it belongs to | 180 days, and a statement of reasons stays while the account is suspended | Yes |
| `sesame_owed_end_notices` | That an account still has to be told that a suspension or mail pause with a withheld reason ended, which of the two it was and since when | Until the notice is sent, usually within two minutes | Yes |
| `sesame_owed_start_notices` | That an account still has to be told about a suspension or mail pause that migration 0085 gave an end, which of the two it is, when it started and since when the notice is owed | Until the notice is sent, or the restriction has been lifted or changed, usually within a minute of background jobs running | Yes |
| `sesame_contact_codes` | The recovery email address waiting for confirmation, a SHA-256 hash of its 6-digit code, a random delivery ID, the tries used and when it expires | Until confirmed, replaced, five wrong tries or 30 minutes | Yes |
| `sesame_account_notification_preferences` | Which emails the person wants | While the account exists | Yes |
| `sesame_beta_eligibility` | Email addresses allowed into the beta, with a status and a note | No clean-up removes an eligible or revoked row | The registered row when the address was verified, and otherwise the row becomes eligible again |
| `sesame_beta_invites` | Hashed invite codes, some bound to an email address | Until the invite expires or is revoked | No, it expires |
| `sesame_rate_limits` | Attempt counters keyed by a peppered hash of the client address or email, or by an account or device id, never a raw address | 1 day after the last attempt | No, it expires |
| `sesame_spent_work_challenges` | A SHA-256 digest of each sign-up or abuse report check that was used, so it works once. It holds no address or account | Until the hourly clean-up after the check expires, about 1 hour and 12 minutes at most | No, it expires |
| `sesame_oidc_auth_requests` | Pending OpenID Connect sign-in requests, PKCE challenges and hashed single-use authorization codes for Sesame apps | Until they expire | Yes |
| `sesame_oidc_refresh_tokens` | Hashed rotating OpenID Connect refresh tokens, token family ids and granted scopes for Sesame apps | 30 days, or until revoked and expired | Yes |
| `sesame_oidc_access_tokens` | OpenID Connect access token ids, token family ids, granted scopes and revocation times for Sesame apps | Until they expire | Yes |

## Desktops and downloads

| Table | What it holds | How long it is kept | Deleted with the account |
| --- | --- | --- | --- |
| `sesame_desktop_connections` | Device name, app version, platform, architecture, update channel and the day it was last seen | 90 days without use | Yes |
| `sesame_desktop_link_codes` | Hashed linking codes | 1 day | Yes |
| `sesame_download_tickets` | Hashed download tickets with a platform and release | Until used or expired | Yes |
| `sesame_desktop_update_tickets` | Hashed update tickets with a device id and release | Until they expire | Yes |
| `sesame_release_ring_members` | Accounts that get updates early | Until an admin removes them | Yes |
| `sesame_diagnostics_reports` | App version, platform, Sync state and a list of event codes, with no vault data or free text | 30 days, or 7 days when no account sent it | Yes |

## Sesame Sync

| Table | What it holds | How long it is kept | Deleted with the account |
| --- | --- | --- | --- |
| `sesame_sync3_vaults` | A vault keyed by a keyed hash of the account id | While Sync is used | Yes |
| `sesame_sync3_devices` | Device public keys and a sealed label the server cannot read | While Sync is used | Yes |
| `sesame_sync3_device_list` | The signed list of devices | While Sync is used | Yes |
| `sesame_sync3_key_packages` | Vault keys sealed to each device | While Sync is used | Yes |
| `sesame_sync3_headers` | Signed change headers | Pruned by count and size | Yes |
| `sesame_sync3_ciphertexts` | Encrypted vault changes | Pruned by count and size | Yes |
| `sesame_sync3_checkpoints` | Signed records of the latest device list and change each device has seen | While Sync is used | Yes |
| `sesame_sync3_nonces` | Replay guards | Until they expire | Yes |
| `sesame_sync3_pairings` | Short pairing state between two devices | Until it expires | Yes |
| `sesame_sync3_owner_key_check` | One check value for the server's owner key, with nothing about a person | Always | Not applicable |

## Sesame Mail

The server stores only mail directory metadata, verified OpenPGP public keys, abuse counters and, when the person uses it, a backup of their private key that the browser locked with their passphrase. It never stores decrypted email bodies, an unlocked private key or the passphrase.

| Table | What it holds | How long it is kept | Deleted with the account |
| --- | --- | --- | --- |
| `sesame_mail_mailboxes` | Primary Sesame Mail address, pairwise mail subject id, mail shard, verified OpenPGP public key fingerprint, armor, binary bytes and expiry, storage quota and usage, and outbound pause state with its end and number of extensions when the reason is withheld, and a temporary sending limit with its start and end | While the mailbox exists | Yes |
| `sesame_mail_aliases` | Email aliases, domains, Web Key Directory hashes and active flags | While the mailbox exists | Yes |
| `sesame_mail_custom_domains` | Claimed custom domains, DNS verification tokens, DKIM selector and public key, verification status and pending expiry | Pending claims for 7 days; verified domains while configured | Yes |
| `sesame_mail_app_passwords` | Per-device IMAP and SMTP app password labels, Argon2id hashes, security generation and revocation time and the day it was last used | Until revoked or the account is deleted | Yes |
| `sesame_mail_preferences` | Whether remote images load and whether summary cards show, with a version number and update time | While the mailbox exists | Yes |
| `sesame_mail_key_pins` | The saved recipient key list, encrypted and signed in the browser with the person's own OpenPGP key so the server cannot read it, with a version number and update time | While the mailbox exists | Yes |
| `sesame_mail_key_backups` | The person's OpenPGP private key, locked in the browser with their Mail passphrase before it is sent, with the key's fingerprint, a version number and update time. The passphrase is never sent, so the server cannot open it | Until the person removes it or publishes a different key. The version number and update time stay while the mailbox exists | Yes |
| `sesame_mail_deletions` | The primary address and aliases of a deleted account's mailbox and when it was deleted, so the mail engine can find and remove the mail | Until the mail engine reports that the mail is gone, normally within a day | No, it is made by the deletion |
| `sesame_name_claims` | A keyed hash of each username, mailbox name and alias name on a Sesame domain and the day it was claimed, so a name is never given to another person. It holds no readable name and no account id | Always | No, so a deleted person's username or address is never reused |
| `sesame_name_key_check` | One check value for the server's name key and when existing names were first recorded, with nothing about a person | Always | Not applicable |
| `sesame_mail_outbound_events` | Counts and timestamps of outbound sends, bounces and complaints used for abuse tripwires, with no recipient addresses or email contents | 30 days | Yes |
| `sesame_mail_operator_alerts` | Abuse tripwire alert codes, severity and messages tied to a mailbox | While the mailbox exists | Yes |

## Billing

Stripe keeps the person's name, card details and invoices. The server keeps only Stripe ids, dates, states and the amount of each refund made from the console.

| Table | What it holds | How long it is kept | Deleted with the account |
| --- | --- | --- | --- |
| `sesame_billing_customers` | The Stripe customer id | While the account exists | Yes |
| `sesame_billing_subscriptions` | The Stripe subscription id, price, status and dates | While the account exists | Yes |
| `sesame_billing_checkouts` | Open checkout session ids | 48 hours | Yes |
| `sesame_billing_checkout_generations` | A checkout counter for the account and the time of its last checkout | While the account exists | Yes |
| `sesame_billing_refusals` | The Stripe subscription id and time of a purchase refused because the billing address was outside the EU, but not the address or its country | While the account exists, and the account page shows it for 30 days | Yes |
| `sesame_billing_created_checkouts` | Checkout session ids with no account link | 400 days | No, it expires |
| `sesame_billing_pending_cancels` | Stripe subscription ids still to cancel or refund, with no account link | Retried until Stripe confirms, then removed once it is 90 days old | No, it expires |
| `sesame_billing_events` | Stripe event ids already handled | 30 days | No, it expires |
| `sesame_billing_prices` | Price ids, with nothing about a person | Always | Not applicable |
| `sesame_billing_admin_refunds` | Refunds made from the admin console, with the Stripe invoice and subscription ids, the amount, the currency and whether Sync was kept, so one payment is never refunded twice | While the account exists | Yes |
| `sesame_licences` | Sync licences with a status, dates and a Stripe subscription reference | While the account exists | Yes |
| `sesame_entitlement_events` | The history of each licence | While the account exists | Yes |

## Support and email

| Table | What it holds | How long it is kept | Deleted with the account |
| --- | --- | --- | --- |
| `sesame_support_requests` | The sender's email address, or blank for an anonymous report of child sexual abuse or of someone in danger, optional reporter name in the message body, subject, message, category, app version and diagnostics code. The message of an abuse report also holds the reported address, the kind of abuse, the good-faith confirmation and any message headers the reporter pasted. The report also has any recorded abuse decision outcome, its time and the time staff released a referred report. The subject and message are encrypted with a key kept outside the database when every administrator's MFA secret confirms that key at the moment they are saved. Otherwise they are saved readable. A job encrypts readable ones every hour once the key is confirmed, and the first time an hour after the server starts. On a server without an administrator or the key they stay readable. What is stored outside the subject and message, such as the category, is always readable, and the sender's address follows the setting at the top of this page | 90 days after closing. An open ticket with no activity or staff note for 60 days, or a waiting one with no activity for 14 days, is closed first. An abuse report marked `referred` isn't closed or deleted automatically until staff release it, and is then deleted 90 days after closing or release, whichever is later | Yes, and also when it was sent while signed out from the account's verified address. A `referred` report that staff haven't released stays, with its messages and notes |
| `sesame_support_messages` | The messages of a ticket. Each one is encrypted on its own by the same rule, so one ticket can hold encrypted and readable messages until the hourly job has run | With its ticket | Yes |
| `sesame_support_notes` | Staff notes on a ticket. Each one is encrypted on its own by the same rule as the messages | With its ticket | Yes |
| `sesame_support_access_links` | Hashed links that let a signed-out sender read a ticket, with their email address | Until they expire or the ticket closes | Yes |
| `sesame_support_saved_replies` | Reply templates written by staff, with nothing about a person | Until staff remove them | Not applicable |
| `sesame_email_outbox` | Queued emails with the address, subject and body. The outbox encrypts confirmation bodies and action links. | Superseded recovery messages are discarded at dispatch. Other rows stay for 7 days after sending or failing | Support replies and `abuse-decision` emails linked to a ticket message yes, other emails are still sent |

## Administration

| Table | What it holds | How long it is kept | Deleted with the account |
| --- | --- | --- | --- |
| `sesame_admin_audit_log` | Who did what and when, naming the admin, the action and the target id. A notice to every account names the server command instead of an admin and keeps its subject, which is free text. Apart from that, reasons are codes from a list, searches hold a keyed hash of the term, and no entry holds a customer's email address, free text, card data or Stripe id. Admin addresses are stored as a peppered hash. Older entries can still hold a typed suspension reason or an invitee's email, because the log cannot be edited | Always, because the log is append-only and hash-chained | No, it keeps the account id, which then matches no account |
| `sesame_admin_audit_chain_head` | The latest hash of the audit chain | Always | Not applicable |
| `sesame_admin_audit_checkpoints` | Signed checkpoints of the audit chain | Always | Not applicable |
| `sesame_admin_accounts` | Admin email addresses, roles and second-factor secrets | While the admin exists | Not applicable |
| `sesame_admin_sessions` | Admin sessions with a hashed address and the browser's user agent | 8 hours | Not applicable |
| `sesame_admin_setup_tokens` | Hashed setup links for new admins | Until used or expired | Not applicable |

## Tables with no personal data

`sesame_feature_flags`, `sesame_product_plans`, `sesame_releases`, `sesame_release_artifacts` and `sesame_extension_publications` hold settings and release records. `sesame_schema_migrations`, which `internal/accounts/migrate.go` creates, records which migrations ran. `sesame_daily_totals` keeps one row of totals per UTC day for 2 years, such as the number of accounts, active desktops and Sync vaults, and nothing that names or links to a person. While there are very few accounts, a total can still describe one person, so only admins who may already read users see these totals. `sesame_mail_outgoing_pause` holds the start and end of the last pause on outgoing mail for everyone, if no one ended it early. `sesame_mail_health_latest` holds the last reading from the Mail host and `sesame_mail_health_hours` one row per UTC hour for 30 days. They hold totals for the whole server, such as how many messages wait, how overdue the earliest scheduled step is and how much space all mailboxes use, with no address, domain or account. While there are very few mailboxes a total can still describe one person, so only admins who may read the system state see them.

## What the admin console shows

An admin finds a person only by their full email address or account id, so the console has no list of every account. Opening a person, a ticket or a diagnostics report writes an audit entry. For admins who may read users, the Overview shows project totals counted from the account, activity, session, desktop, vault, licence and support request tables, and their history from `sesame_daily_totals`. It shows counts only, and names a desktop platform or version only when it is a known one. The console shows sessions, devices, licences and billing dates, and it reads invoices and the latest payment live from Stripe without storing them. It never shows vault contents, passwords, card data or IP addresses.
