# Sesame account API

This document is the complete closed request and response schema contract for
the Go API. The generated OpenAPI inventories are the source of truth for route
and method enumeration, authentication and CSRF classes, availability, and Go
handler ownership: [project](./openapi/openapi.json) for Sesame's own publishing
deployment and [operator](./openapi/openapi.operator.json) for a self-hosted
operator deployment. Regenerate both with `npm run openapi:generate` from this
directory; server CI compares them byte for byte.

The API is vault-blind. These contracts must never carry a vault file,
encrypted vault blob, vault password, TOTP seed, backup code, recovery note, or
encryption key.

Every website mutation requires the configured `Origin` plus a matching
`X-Sesame-CSRF` value obtained from `GET /v1/auth/csrf`. Browser sessions travel
in an HttpOnly, SameSite=Lax cookie; the separate CSRF cookie uses
SameSite=Strict. Those origin and CSRF checks are what protect unsafe requests.
Only account auth routes accept passwords, and those values are never logged.
JSON decoders reject unknown fields. Every response carries an `X-Request-ID`,
which support may be given, but it must never be combined with secrets or
email-action links. The server keeps an incoming `X-Request-ID` that is 16 to 64
letters, digits, hyphens or underscores and replaces any other value with a
generated one. It writes the ID to the request log line and to the error log
lines of that request.

Credential routes are budgeted twice: first by the client address the request
arrives from, then by the identity it targets. An address-keyed budget on its
own bounds one network peer rather than one account, so a caller spread across
many addresses was not bounded at all. Sign-in, reauthentication, password
change, and account deletion are additionally budgeted per account;
registration, password recovery, email verification, and email change are
additionally budgeted per email address, including the destination address of
an email change. The identity is peppered and hashed before it becomes a
limiter key. Exceeding a budget returns `429 too_many_attempts` with
`Retry-After`, except for password recovery, which keeps answering `202` so the
status code cannot reveal whether an address holds an account or recent
activity. When the limiter itself cannot be checked, the route answers
`503 rate_limit_unavailable` with `Retry-After`.

A successful sign-in, username sign-up, recovery code reset or username choice
sets the HttpOnly cookie `sesame_browser`, named `__Host-sesame_browser` on
HTTPS without a session domain. It marks the browser as known for that account
for 90 days, and a browser holds one at a time. The cookie is bound to the
sign-in name, the username or for an older account its email. A known browser
skips that name's shared sign-in ceiling and gets its own budget of 10 guesses
every five minutes instead, and the same holds for recovery code guesses on a
username. For an account that signs in by email it also skips the shared
password recovery budget, and the limit of 2 recovery emails an hour for each
email and client address still applies. Someone who spends the shared budgets
from other addresses therefore cannot lock the owner out of their usual
browser. Other browsers keep the shared budgets. The cookie stops counting
when the account's security state changes, such as at email verification, a
password change or signing out everywhere, and when the account is deleted. It
is signed with a key derived from `SESAME_ADMIN_IP_PEPPER`, so changing that
pepper ends every such cookie, and it is neither set nor accepted when that
pepper is shorter than 32 characters.

Password checks share a small number of hashing slots. When every slot stays
busy for 2 seconds, a route that checks or sets a password answers
`503 password_check_busy` with `Retry-After: 2` instead of judging the
password, and a client should retry after that delay. That answer never means
the password was wrong.

When the account store cannot be read, sign-in, the session check, a password
confirmation, passkey sign-in, admin sign-in and the admin session check answer
`503 service_unavailable` with
`Retry-After` and the message "Sesame cannot check that right now. Try again
shortly." instead of a `401`. A wrong password and an account or session that
does not exist still get the `401` answer. The budgets for each client are
spent before the lookup. A request with a known-browser cookie whose signature
checks out is matched against the account before the email's budgets, and every
other request spends those budgets before the lookup too. The answer is the
same whether or not the email has an account.

A request that fails inside the server before any part of the answer was sent
answers `500 internal_error` with a fixed message, and that answer is never
cached. When part of the answer was already sent, the server closes the
connection instead. The log line names the route pattern, the request ID, the
kind of failure and the function, file and line where it happened, and never
its details.

## Deployment profiles

`SESAME_DEPLOYMENT_PROFILE` selects what the API serves. Unset or `operator` is
the default self-hosted deployment. `project` is only for Sesame's own
publishing deployments. Any other value stops startup instead of guessing.

Under `operator`:

- The release, extension-publication, and plan administration routes, the
  owner-ring user action, `POST /v1/release-candidates`, and
  `GET /v1/project/activity` and `GET /v1/extensions` are not registered.
  Every role, including `super`, receives `404 not_found`.
- `GET /v1/plans` returns `{plans:[]}`.
- `GET /v1/product/status` returns
  `{webSignInAvailable,desktopConnectionAvailable,registrationMode,cloudSyncAvailable,updated}`.
  It carries no product phase, platform list, account purpose, or download
  state.
- `GET /v1/releases/latest`, `GET /v1/desktop/updates`,
  `GET /v1/desktop/update-tickets/{ticket}`, `GET /v1/account/downloads`,
  `POST /v1/account/download-tickets`, and `GET /v1/downloads/{ticket}` return
  `503 release_artifacts_unavailable`. An operator artifact path is not
  defined yet.
- `updater_enabled` and `public_download` are absent from
  `GET /v1/admin/flags` and the feature flags of
  `GET /v1/admin/system/config`, and `PATCH /v1/admin/flags/{key}` rejects
  them. The signed capability document reports `downloads` and `updater` false.
- `GET /v1/admin/system/config` reports `deploymentProfile`.

Under `project`, the full release, publication, plan, and download surface is
registered and behaves as described below. The admin console hides Releases,
Product plans, and the owner-ring action outside `project`, and the account
portal hides its download surfaces.

## Signed capability contract

`GET /v1/capabilities` returns an ETag-cacheable envelope that holds a base64url
JSON payload, an Ed25519 signature, and a key ID. The payload is
`{schemaVersion,minimumDesktopVersion,latestDesktopVersion,features,serviceStatus,expiresAt}`.
Website and desktop builds pin the matching public key and verify the raw
payload before enabling a capability. Missing, expired, malformed, or
unverifiable configuration fails closed for desktop linking, downloads,
updater use, and Sync. The API also enforces the linking and download flags.

Unauthenticated requests return `not_authenticated`; an invalid or expired
session cookie returns `session_expired` and clears the cookie. Both use `401`.
The distinct codes let the website clear only the stale signed-in state. When
the session cannot be checked because the account store is unavailable, the API
answers `503 service_unavailable` with `Retry-After` and leaves the cookie in
place.

## Health

- `GET /livez` returns `200 {status,service,version,commit}`. A lightweight liveness probe
  that only confirms the process is running.
- `GET /readyz` returns `200 {status,service,version,commit,accounts}` when the database is
  reachable, otherwise `503`. Load balancers and deployment systems use it.
- `GET /healthz` is a deprecated alias for `/readyz`.

## Public metadata

These endpoints are read-only. They reject mutation methods and parse no request
body.

- `GET /v1/plans` returns the free app and Sesame Sync, which is free too, each with
  an optional `annualPrice` and its `currency`, which is `EUR`. Whether hosted
  Sync is open is in `cloudSyncAvailable` from `GET /v1/product/status`.
- `GET /v1/product/status` returns current phase, platform, account, sign-in, sync,
  and download availability.
- `GET /v1/project/activity` returns
  `{generatedAt,windowDays,repositories:[{name,pushedAt,recentCommits}]}` for
  the four Sesame repositories, counted on each default branch over the last
  30 days. The API asks GitHub on start and every 15 minutes, and a request
  only reads that copy. A failed refresh keeps the last good copy. Before the
  first count it returns `503 project_activity_unavailable`. Project profile
  only.
- `GET /v1/extensions` returns `{extensions:[{store,version?,status,listingUrl?}]}`.
  A store whose newest approved, published or withdrawn registry record is
  approved or published gets an entry with that version, and a withdrawn
  record leaves the store out. The Chrome entry is `published` with a
  `listingUrl` whenever the `browser_extension_visible` flag is on and the
  server holds `SESAME_CHROME_EXTENSION_ID`, and the server builds the address
  from that id. With no Chrome record it then has no `version`. Every other
  entry reports `approved` with no address. It never returns admin evidence.
  `GET /v1/admin/extension-publications` adds `chrome:{listingUrl,visible,public}`
  so the admin can link the listing and show what the website receives.
  Project profile only.
- `GET /v1/releases/latest?platform=windows|linux` returns release availability for
  the platform. Stays unavailable until the full release set clears the gate:
  exact-workflow Sigstore evidence for every package, and a verified Tauri
  updater signature on the Windows NSIS artifact alone. `signed` reports only
  the updater signature. `artifacts` lists every distributable package with
  its file name, format, URL, SHA-256, and updater-signature state. Production
  additionally requires verified Authenticode evidence.
- `GET /v1/security/boundaries` returns machine-readable confirmation that the API
  accepts and stores no vault data or credentials.
- `GET /v1/support` returns public support availability, a safe-submission
  warning, and `receiptEmail`, a boolean stating whether intake receipts are
  emailed on this deployment. It never returns a staff address.

## Registration and email

- `GET /v1/auth/registration` returns
  `{mode:"closed"|"invite"|"public",enabled,requiresInvite,emailDeliveryAvailable}`.
- `POST /v1/auth/work-challenge` with `{purpose}`, where `purpose` is
  `register`, `username-check` or `abuse-report`, returns `{required:false}` when the check is
  off, or `{required:true,challenge,bits,expiresAt}`. The client finds a
  decimal `counter` with no leading zero so that SHA-256 of
  `challenge + "." + counter` starts with `bits` zero bits, then sends
  `work:{challenge,counter}` with the request. A challenge lasts 10 minutes and
  is spent on first use, even when the request then fails. A missing, wrong,
  reused or expired proof answers `400 work_required`. Issuing is limited to 30
  a minute per client and writes nothing to the database.
  `SESAME_SIGNUP_WORK_BITS` and `SESAME_ABUSE_REPORT_WORK_BITS` set the
  difficulty, 18 and 16 by default, and `0` turns the check off. The sign-up
  setting also sets the difficulty of `username-check`.
- `POST /v1/auth/username/check` with `{username,work?}` returns
  `200 {available}`. A name that breaks the name rules or is reserved answers
  `400 invalid_username` before any proof of work is spent. A name is taken
  when any account, mailbox or Sesame address ever used it, including deleted
  ones. The check is limited to 30 a minute per client and spends a proof of
  work with the purpose `username-check` before it looks the name up. Without
  a valid `SESAME_NAME_PEPPER` it answers `503 names_unavailable`.
- `POST /v1/auth/register` with
  `{username,password,recoveryEmail?,inviteCode?,work?}` creates an account
  that signs in with its username and has no email address. It returns
  `201 {user,recoveryCode}` and a browser session. With `recoveryEmail` the
  response adds `recoveryEmailSent`, and the address gets a code that the new
  session confirms with `POST /v1/account/recovery-email/confirm`, described
  below. A `recoveryEmail` that is not an address answers `400 invalid_email`
  and creates nothing. `recoveryCode` is 25
  characters in five groups and is shown only in this response. The username
  is 2 to 64 lowercase letters, digits, dots, dashes or underscores, starts and
  ends with a letter or digit, and must not be reserved. A name that breaks
  those rules answers `400 invalid_username`, a taken one answers
  `409 username_taken`, and a body with both `username` and `email` answers
  `400 invalid_registration`. In `invite` mode the request needs an invitation
  code that is not bound to an email address and is unused, unexpired and not
  revoked, and any other code answers `403 registration_not_eligible`. In
  `public` mode the code is optional, and one that is sent has to pass the same
  check. Only an account made with an invitation can open a Sesame Mail
  mailbox. The
  name, the account, the recovery code, the session and the invitation use
  are written in one transaction, so a refused sign-up leaves the name free.
  Without a valid `SESAME_NAME_PEPPER` it answers `503 names_unavailable`.
  Each client address can make 20 sign-up attempts of either kind in 24 hours
  and then gets `429 too_many_attempts`.
- `POST /v1/auth/register` with
  `{email,password,inviteCode?,work?}` and no `username` returns `202`
  with an empty body. `work` is required while the sign-up check is on. The server enforces the registration mode and consumes
  eligibility/invites transactionally. An address that already has an account,
  an invitation that was already used, an eligible new address, and an address
  that is not on the beta list or was taken off it all receive the same
  response. An invitation code that is unknown, expired, revoked or meant for
  another address answers `403 registration_not_eligible` for every address,
  whether or not it is on the beta list, and nothing is created. Only a new account
  receives a verification email, and the
  outbox result does not change the response; a queued message does not mean the
  upstream SMTP relay accepted it. A failure to queue it is logged with the
  request ID and without the address, and the signed-in account then sees
  `verificationEmail.state` `none` in `GET /v1/account/bootstrap`. Registration
  does not create a browser session.
- `POST /v1/auth/login` with `{username,password}` or `{email,password}`
  returns `200 {user}` and a browser session. An account with a username signs
  in only by its username, and an account without one only by its email, so
  each account has one sign-in name and one set of budgets. A body with both
  fields, an unknown name and a wrong password all answer
  `401 invalid_credentials`, and an unknown name spends the same password
  check as a wrong password. A suspended account answers
  `423 account_suspended` only after the right password or passkey, and the
  body adds `statement`, the latest statement of reasons sent since the
  suspension, as `{id,kind,subject,body,createdAt}`. A wrong password answers
  `401` with no statement.
  An account with two-step sign-in gets no session yet. After the right
  password it answers `403 second_step_required` and sets the HttpOnly cookie
  `sesame_second_step` for ten minutes. A wrong password answers as for any
  other account. An account that signs in only with a passkey has no password,
  so it answers `401 invalid_credentials`.
- `POST /v1/auth/second-step` with `{code}` or `{recoveryCode}` finishes that
  sign-in and returns `200 {user}` with a browser session. It needs the cookie
  from sign-in. Without it, after ten minutes, or after a security change on
  the account, it answers `401 second_step_expired`. A wrong or already used
  code answers `401 wrong_code`, and one that is not 6 digits answers
  `400 invalid_code`. Five wrong codes in 15 minutes or 30 in a day answer
  `429 too_many_codes` with `Retry-After`, counted for the account and not for
  the client. `503 codes_unavailable` means that the server cannot read the
  stored secret with its key, while a passkey and the recovery code still work.
  A recovery code works once and turns two-step sign-in off. It signs out every
  other browser session, and the response adds `twoStepTurnedOff:true` and, for
  an account with a username, the replacement `recoveryCode`. A wrong one
  answers `401 invalid_recovery_code`.
- `POST /v1/auth/email/verification/request` with no body returns `202`.
- `POST /v1/auth/email/verification/confirm` with `{token}` or
  `{token,password}` returns `200 {user,credentialSetupRequired}` and a
  replacement browser session. Verification revokes every browser session,
  passkey, and desktop connection created while the account was unverified,
  cancels its pending desktop-link codes, and deletes its pending email-change
  tokens, in the same transaction that marks the address verified.
  The mailbox proves the address, not who chose the registration password,
  because anyone can register an address with a password they know. A first
  verification therefore clears the registration password unless the same
  request carries `password` and it matches. A matching password is kept and
  `credentialSetupRequired` is false. A `password` that does not match returns
  `401 incorrect_password`, changes nothing and leaves the link usable, so the
  person can try again or confirm without a password to choose a new one. A
  `password` for an account that has none is refused the same way. Without
  `password`, `credentialSetupRequired` is true when the account has no
  password and no passkey. A password over 1024 bytes returns
  `400 invalid_verification`. A valid link of a suspended account answers
  `423 account_suspended` with the statement described under sign-in, changes
  nothing and leaves the link usable. An account with two-step sign-in or
  without a password by choice refuses every verification link with
  `400 verification_expired`.
- `POST /v1/auth/password/recovery/request` with `{email}` returns `202`. Missing,
  malformed, and known emails receive the same response shape.
  With `{username}` it mails a reset link to the account's verified recovery
  email. An unknown name and an account with no verified recovery email get the
  same `202` and no mail. A suspended account gets the same `202`, and the
  address that would get the link gets its current statement of reasons
  instead, or a short notice when it has none. That is decided when the mail is
  sent, so it can't be seen in the answer, and it isn't recorded as a new
  notice. A new request ends any earlier unused link, so a suspended person who
  asks again needs one more request after the suspension ends. Requests are
  limited per
  username and per username and client, and a known browser of the account
  keeps its own budget.
- `POST /v1/auth/password/recovery/confirm` with `{token,newPassword}` returns
  `200 {user,otherSessionsRevoked:true}` and a replacement session. Every
  linked desktop token is revoked with the old browser sessions. A valid link of
  a suspended account answers `423 account_suspended` with the statement
  described under sign-in, keeps the password and leaves the link usable. An
  unknown, used or expired link answers `400 recovery_expired` whatever the
  state of the account. An account with two-step sign-in also needs `code` or
  `recoveryCode` in the body, and answers `403 second_step_required` without
  one. An account that signs in only with a passkey needs `recoveryCode`, and
  answers `403 recovery_code_required`. Both refusals and a wrong code leave
  the link usable. The response adds `passkeysKept`, which is true only after a
  reset with a `code`. A reset with the recovery code turns the protection off
  and adds `twoStepTurnedOff:true` and, for an account with a username, the
  replacement `recoveryCode`.
- `POST /v1/auth/recovery-code/confirm` with `{username,code,newPassword}`
  returns `200 {user,recoveryCode,otherSessionsRevoked:true}` and a
  replacement session. It sets the new password, signs out every browser
  session, revokes every linked desktop, removes every passkey, and drops
  pending email-change and recovery links, like a link recovery. The used code
  stops working in the same transaction and `recoveryCode` is its
  replacement, so two requests with one code cannot both succeed. Spaces,
  dashes and case in the code are ignored, and `O`, `I` and `L` read as `0`,
  `1` and `1`. An unknown username, a wrong code and another account's code
  all answer `401 invalid_recovery_code`. A suspended account answers
  `423 account_suspended` after a matching code and changes nothing, with the
  account's current statement of reasons as described under sign-in. Guesses
  are limited per client and username, like sign-in, before the code is
  compared, and a known browser of the account keeps its own budget. It also
  turns off two-step sign-in and passkey only sign-in. The code is stored only as a SHA-256 hash, and a password change
  does not replace it.
- `POST /v1/account/username` with `{username}` gives an older account that
  signs in by email a username. It returns `200 {user,recoveryCode}` and needs
  a confirmation, described below. From then on the account signs in only with
  its username, and its verified email stays for recovery. An account with a
  mailbox gets its mailbox name in place of any valid name it asks for, and
  answers `400 invalid_username` when that mailbox name breaks the name rules.
  An account that already has a username answers `409 username_already_set`, and
  one whose email is not verified answers `403 email_verification_required`.
  The name rules and answers are the same as at sign-up.
- `POST /v1/account/recovery-code` with no body returns `200 {recoveryCode}`.
  It needs a confirmation, described below, and the old code stops working at
  once. An account that has neither a username nor one of the two sign-in
  protections below answers `409 email_account`.
  `GET /v1/account/bootstrap` reports `security.recoveryCodeSet` and never the
  code.
- `POST /v1/account/recovery-email` with `{email}` returns
  `202 {expiresInSeconds}` and mails a 6-digit code to that address. It needs
  a confirmation, described below. The code lasts 30 minutes, belongs to the
  account, the address and the account's security generation. The pending
  code is kept as a SHA-256 hash, and the queued email holds the code in
  plain text until the outbox purge. Codes are
  limited to 5 an hour per account and per address, and past that the route
  answers `429 rate_limited`. A new request replaces the pending code.
- `POST /v1/account/recovery-email/confirm` with `{code}` returns `200 {user}`
  and sets the address as the verified recovery email. A wrong, used, expired
  or another account's code, or one from before a security change, answers
  `400 invalid_code`, and the fifth wrong code ends the pending one. An
  address another account signs in with or has verified answers
  `409 email_unavailable`. It drops pending password reset links, and the
  change notice goes to the new address and the old one.
- `DELETE /v1/account/recovery-email` returns `200 {user}`. It needs a
  confirmation, removes the address, drops pending codes and password reset
  links, and sends a notice to the removed address if it was verified. An
  account with no recovery email answers `404 no_recovery_email`.
- The three recovery email routes are only for accounts with a username, and
  an account that signs in by email answers `409 email_account`.
- `POST /v1/account/email/change/request` with `{newEmail}` returns `202`. An
  account whose email is not verified receives
  `403 email_verification_required`, and an account with a username receives
  `409 username_account` because it changes its recovery email instead.
- `POST /v1/account/email/change/confirm` with `{token}` returns
  `200 {user,otherSessionsRevoked:true}` and a replacement session. An account
  with two-step sign-in or passkey only sign-in keeps its passkeys and gets
  `200 {signInRequired:true,otherSessionsRevoked:true}` with no session, so the
  link alone never opens it.

## Two-step sign-in and passkey only

An account that is ready can protect its sign-in in one of two ways.
`GET /v1/account/bootstrap` reports which one is on as `security.twoStep`, with
`off`, `code` or `passkey`, and `capabilities.twoStep` is true when this server
offers them. Turning either on gives the account a new recovery code, signs out
every other browser session and advances the security generation, which also
ends Mail app passwords. Linked desktops stay connected.

- `POST /v1/account/two-step/begin` with no body returns `200 {secret,uri}` for
  an authenticator app. It needs a recent session and a confirmation. Nothing
  changes for sign-in until the next step, and an unfinished setup is deleted
  after 30 minutes. It answers `409 two_step_already_on`,
  `409 password_required`, `403 email_verification_required`, or
  `503 two_step_unavailable` on a server without `SESAME_ADMIN_ENCRYPTION_KEY`.
- `POST /v1/account/two-step/confirm` with `{code}` turns it on, returns
  `200 {recoveryCode}` once and replaces the session. A wrong code answers
  `401 wrong_code`, and a setup older than 30 minutes answers
  `400 setup_expired`.
- `DELETE /v1/account/two-step` with no body returns `204`. It needs a recent
  session and a confirmation. An account without a username loses its recovery
  code with it, because nothing asks for that code any more.
- `POST /v1/account/password/remove` with no body removes the password, so only
  a passkey signs in. It needs a recent session and a confirmation, returns
  `200 {recoveryCode}` once and replaces the session. It ends two-step sign-in.
  An account without a passkey answers `409 passkey_required`. Setting a
  password again with `POST /v1/account/password/setup` ends passkey only.

The authenticator secret is stored encrypted with a key derived from
`SESAME_ADMIN_ENCRYPTION_KEY` and bound to the account. A code works once.
A passkey sign-in never asks for a code. Every change records an account event
and sends a security notice.

Every account carries a security generation. Email verification, password
change, password reset, sign out everywhere, a completed email change, and an
administrator's suspension or session revoke each advance it in the same
transaction that revokes the account's sessions. An email-change token and a
desktop-link code record the generation they were issued under, and a token or
code from an earlier generation is refused. A request that was authenticated
before one of those actions and reaches the database after it receives
`401 session_expired` instead of issuing a new token or code. A password or
passkey sign-in reads the generation when it looks up the account, and gets a
session only while it still matches. A sign-in that loses that race answers
`401 invalid_credentials` or `401 passkey_login_failed` and sets no cookie, and
a password rehash during sign-in is written only under the same condition.

Verification tokens live for 24 hours. Recovery and email-change tokens live
for 30 minutes. Only SHA-256 token hashes are stored. Tokens are single-use;
creating another token for the same purpose invalidates the previous one. A
password change, password reset, sign out everywhere, or a completed email change
invalidates every pending email-change token and every unused desktop-link code,
and a completed email change invalidates every pending recovery token.
The queued action email stores its link sealed with the deployment's admin
encryption key, never in plaintext; a delivered or failed outbox row is
purged seven days after its last update.

Action emails contain links such as `/verify-email#token={token}`. The token
is in the URL fragment so it is never sent to the server in the request line,
never appears in access logs, and is not included in `Referer` headers.
Client-side code must read the fragment and submit the token in the POST body
of the confirmation endpoint.

`user` is `{id,username,email,emailVerified,ready,betaAccess}`. `username` and
`email` are left out when the account has none. `ready` is true when the
account has a username or a verified email, and only a ready account may use
Sync, Mail, desktop linking, Sync checkout, the billing portal and Sesame app
sign-in. Confirming an email change or
password recovery revokes every older browser session in the same transaction
that applies the account change. A password reset also revokes every linked
desktop token in that transaction. A password reset and a completed email
change both remove every passkey on the account in that transaction, including
one added while the link was pending, except as described above for an account
with two-step sign-in or passkey-only sign-in. An account without a password
signs in with the new password after a reset. After an email change, one that
removed its password signs in with a passkey it kept, and any other reports
`credentialSetupRequired` in its account summary until it adds a password or a
passkey. A completed email change also
sends the security notice to the previous address. Recovery also revokes every
desktop connection created while the account was unverified, cancels its
pending desktop-link codes, and revokes every desktop connection regardless of
when it was created. Credentials an attacker attached to an unverified account
do not survive verification or recovery. Verification without a `password`
clears the password set at registration, and a `password` that does not match
is refused with `401` and clears nothing. The address owner who did not start
that registration therefore sets a new password right after verifying, with
`POST /v1/account/password/setup` and `{newPassword}`. It returns `204`. It
requires a recently authenticated session, a verified email, and an account
that has no password yet, and it answers `409 password_already_set` otherwise.
An account that already has a passkey also needs a confirmation, described
below.
The account portal shows this step after verification when
`credentialSetupRequired` is true, and again on the account overview while it
stays true. A passkey registered from the
same session also ends the setup state. A session older than the recent-auth
window receives `403 recent_auth_required`, and the owner then uses password
recovery.

## Recent authentication and browser sessions

Password login, passkey login, verification completion, recovery completion,
and email change completion mark a browser session as recently authenticated.
The default recent-auth window is ten minutes.

- `POST /v1/account/reauthenticate` with `{password}` returns `204`. With
  two-step sign-in on it also needs `code`, and answers
  `403 second_step_required` without one.
- `POST /v1/account/reauthenticate/passkey/begin` returns `200` with the
  assertion options for one of the account's own passkeys, or
  `400 passkey_not_found` when the account has no passkey.
  `POST /v1/account/reauthenticate/passkey/finish` takes the assertion and
  returns `204`. Any account with a passkey can confirm this way, including
  one that also has a password.
- `GET /v1/account/sessions` returns `{sessions:[Session]}`.
- `DELETE /v1/account/sessions` returns `204` and revokes every website session
  and every linked desktop token.
- `DELETE /v1/account/sessions/{id}` returns `204`.

`Session` is
`{id,label,createdAt,lastSeenAt,authenticatedAt,expiresAt,current}`. Session
labels are coarse browser/OS names; raw User-Agent strings and IP addresses are
not stored. `lastSeenAt` is midnight UTC of the day the session was last used.

Recent authentication is required before password changes, passkey removal,
desktop-link cancellation, connected-device revocation, synced vault deletion,
and browser-session revocation. A stale request receives
`403 recent_auth_required`; the website should reauthenticate and retry the
original operation once.

An email change, choosing a username, a new recovery code, the start of a
passkey registration, passkey removal, desktop-link creation, synced vault
deletion, deleting an account that has no password, and setting a first password
on an account that has a passkey need a confirmation instead, because a stolen
cookie from a fresh sign-in would otherwise be enough. Either reauthenticate
route sets the confirmation on that session. It lasts five minutes and covers
one of these changes, and the change uses it only after its own input checks,
rate limits and password hashing pass. Without one the request receives
`403 confirmation_required`. Desktop-link cancellation, connected-device
removal or renaming and browser-session revocation clear a confirmation the
session holds. An account with no password and no passkey can still start its
first passkey registration or set its first password with a recent session.

`POST /v1/account/password` accepts `{currentPassword,newPassword}`. The new
password, revocation of every old session and every linked desktop token, and
creation of the replacement current session are one database transaction. With
two-step sign-in on it also needs `code` or a confirmation on the session, and
`POST /v1/account/delete` does the same.

Every request that sets a password, at sign-up, in a change, a setup or a
recovery, answers `400 common_password` for one that is easy to guess, and
leaves a recovery link or code usable. That is a password from a list of common
ones, or one made of two parts that are each on the list or up to four digits.
Capitals and punctuation around a part don't count. Sign-in never checks this.

## Passkeys

- `POST /v1/account/passkey/register/begin` and `.../finish` register a
  WebAuthn passkey for the signed-in account. Registration requires a
  confirmation, described above. The finish step answers
  `400 passkey_ceremony_mismatch` to a ceremony that was not started as a
  registration for this account. The passkey is saved only while the session
  that finishes it still exists, so a finish that arrives after a reset by
  email or an email change ended that session answers `401 session_expired`
  and saves nothing.
- `POST /v1/auth/passkey/login/begin` and `.../finish` sign in with a
  discoverable passkey and mark the session recently authenticated.
- `GET /v1/account/passkeys` lists them; `DELETE /v1/account/passkeys?id=<hex>`
  removes one after a confirmation. An account with no password keeps its last
  passkey and the request receives `409 last_sign_in_method`.

A passkey authenticates the website account only. It never unlocks,
identifies, or touches a local vault, and no vault material is part of any
ceremony. If an authenticator reports a possible clone after a successful
assertion, the API records a `passkey_clone_warning` security event and
refuses the sign-in instead of creating a session.

## Account state and deletion

- `GET /v1/auth/me` returns `{user}` for the signed-in account.
- `GET /v1/account/bootstrap` returns the combined first-paint state the website
  needs, so a signed-in page load does not fan out into several requests. Its
  `security` object includes `credentialSetupRequired`, `passwordSet`,
  `recoveryCodeSet` and `twoStep`, and
  `capabilities.billing` is true only when the billing routes below exist.
  While the account's
  email is not verified it also carries
  `verificationEmail:{state,lastAttemptAt?}` for the newest verification
  message queued to the account's own address since the account was created.
  `state` is `none` when no such message is in the outbox, `waiting` before the
  first attempt, `sent` once the SMTP relay accepted it, `delayed` after a
  failed attempt with another one scheduled, and `failed` once every attempt is
  used or the link expired first. `lastAttemptAt` is present after at least one
  attempt. The field never holds the SMTP error, the relay's reply, the link,
  the token or the subject, and it is left out when the outbox cannot be read.
  Delivered and failed rows are purged after seven days, after which the state
  is `none`.
- `GET /v1/account/activity` returns `{events:[...]}`, the account's own 50 most
  recent security events.
- `GET /v1/account/notices` returns
  `{notices:[{id,kind,subject,body,createdAt}]}`, the account's own 100 newest
  notices, newest first. A notice is every security email, a billing
  withdrawal or refund confirmation, an abuse warning, a statement of reasons
  and a `service-change` notice sent to every account with `adminctl
  notify-all`. Each one is saved in the same transaction that queues its
  emails, and it is queued once for every address of the account. A
  `service-change` notice is queued once for each distinct confirmed address,
  mailbox addresses included, even when two accounts share it. An account
  whose sign-in address is not confirmed gets only the saved notice. An
  account that signs in by email uses its sign-in address, an account with a
  username uses its verified recovery email, and an account with a mailbox
  also uses its mailbox address. A notice is saved even when the account has
  no address, so an account without email still reads it here. A server
  without SMTP sends no notices and saves only statements of reasons and
  recovery email changes. Notices are deleted with the account.
- `GET /v1/account/notifications` returns `{securityMandatory:true,preferences}`.
  `PATCH` the same path with `{betaReleases,supportReplies,productAnnouncements}`
  returns `204`. `supportReplies` defaults to on for every account and can be
  switched off. Security mail cannot be switched off.
- `POST /v1/account/delete` with `{password}` deletes the account. Requires
  recent authentication and re-verifies the password. An account without a
  password must confirm with its passkey first, and each confirmation works
  once. Without one it answers `403 confirmation_required`. It answers
  `503 account_delete_unavailable` and changes nothing when the synced vault
  cannot be deleted. That includes a server that holds synced vaults while its
  `SESAME_SYNC_OWNER_PEPPER` is missing, too short or different from the value
  the vaults were saved with. When the account had a mailbox, the same
  transaction records that its mail has to go, as
  [Sesame Mail deletion](#sesame-mail-deletion) describes. A staff deletion
  does the same.
- `GET /v1/account/sync-vault` returns
  `{available,hasVault,approvedDevices,updatedAt?}`. `available` is false when
  this server has no Sync store, and the response never holds ciphertext,
  device ids or keys.
- `DELETE /v1/account/sync-vault` with no body deletes the account's synced
  vault and returns `204`, also when there was none. It requires recent
  authentication and a confirmation, records a `sync_vault_deleted` activity
  event, emails the account when a vault was deleted, and answers
  `503 sync_vault_unavailable` with `Retry-After` when the Sync store fails, or
  when synced vaults exist while `SESAME_SYNC_OWNER_PEPPER` is missing, too
  short or different from the value they were saved with. Only the operator can
  fix that. It
  removes only the encrypted copy on the server, so a device keeps its local
  vault, gets `404 sync_vault_not_found` from `/v1/sync/*`, and can create a new
  synced vault.

## Beta access, licences, and verified private-beta downloads

- `GET /v1/account/access` returns
  `{betaAccess,emailVerified,ready,downloadsAllowed,licences:[Licence]}`.
- `GET /v1/account/downloads` returns `{releases:[Release]}`.
- `POST /v1/account/download-tickets` with
  `{releaseId,platform}` and a random `Idempotency-Key` header returns
  `{downloadUrl,expiresAt,releaseId,platform}`. A retry with the same key and
  payload refreshes the unredeemed ticket without creating another audit event.
- `GET /v1/downloads/{ticket}` requires the same signed-in account, accepts a
  ticket once, then redirects to the selected artifact. It returns `410` for a
  used or expired ticket.

`Licence` is `{id,product,status,issuedAt,expiresAt?,graceEndsAt?}`. Its state
is constrained in PostgreSQL: `pending` can become `active` or `revoked`;
`active` can become `grace_period`, `expired`, or `revoked`; and
`grace_period` can recover to `active` or become `expired` or `revoked`.
Every state transition, and every change of a licence's end or grace end,
writes an internal entitlement event with the reason for the change. A licence
is written either by an administrator or by the billing core, and each account
has at most one live licence from each. A ready account may download when it
has beta access, a live active licence, or an unexpired grace period. Provider
receipt references are stored internally; Sesame never accepts card data.

Under the `operator` profile, Sync keeps the rule above: creating a vault,
starting a pairing, approving a device and uploading need a ready account with beta access or a live licence, and otherwise answer
`402 sync_not_entitled`.

Under the `project` profile, hosted Sync is free for every ready account and
needs no licence. For an account that is not ready, creating a vault, starting
a pairing, approving a device and uploading answer `402 sync_not_entitled`.
Every other Sync route stays open to it.

`Release` contains one immutable artifact set for a channel, platform,
architecture, and version. Each artifact records its package format,
architecture, SHA-256 digest, byte count, download location, Sigstore evidence,
and updater capability. Windows sets contain NSIS. Linux sets contain AppImage,
DEB, and RPM records. Linux records do not claim updater capability. Only
`published` sets whose complete artifact set has eligible evidence can be
returned. An `early_access` artifact remains Authenticode-unsigned;
`production` also requires verified Authenticode evidence.

Each canonical release manifest also records its architecture, monotonic
revision, rollout percentage, update-enabled state, and kill switch. The
operations control plane changes these fields transactionally and audits the
change. A kill switch excludes the release from account download eligibility
immediately; it does not require a website deployment.

Release controls use `POST` commands for publish, rollout, emergency stop, and
withdrawal. Every command includes the current manifest revision. Stale
commands return `409`; artifact fields are never accepted by these routes.

Release candidates are accepted only through `POST /v1/release-candidates`.
The release pipeline authenticates with its dedicated bearer credential, never
an admin browser session or CSRF token, and submits a schema version 3,
Ed25519-signed release set. Its digest binds every package format,
architecture, artifact hash, byte length, download URL, updater capability,
updater signature when applicable, distribution class, exact Sigstore issuer
and workflow identity, bundle hash, normalized Sigstore evidence digest, and
optional Authenticode evidence. The API recomputes the set digest and verifies
the receipt before writing all artifact records in one transaction. Sigstore
and Authenticode remain separate evidence. Neither substitutes for an updater
signature on an updater-capable package.

The exact candidate signing payload, signing-key ID, and signature are retained
with every immutable artifact in the set. Older artifact rows without that
receipt are not eligible for desktop update delivery.

Replaying the same signed candidate returns the existing release and does not
add another audit row. A request for the same channel, platform, architecture,
and version with different signed evidence returns `409`.

Artifact locations are never included in an account response. Tickets expire
after five minutes, are one-time, bound to the issuing account, release and
platform, and stored only as SHA-256 hashes. Ticket issue and redemption are
recorded in the account activity log without the raw ticket or artifact object key.

## Desktop linking and devices

- `GET /v1/account/desktop-link` returns the latest `{state,linkId?,createdAt?,expiresAt?,deviceId?,device?}`.
- `POST /v1/account/desktop-link` with no body returns
  `201 {state:"pending",linkId,code,createdAt,expiresAt}`. Creating another
  request cancels the previous unused code.
- `DELETE /v1/account/desktop-link` returns `204` and cancels the pending request.
- `POST /v1/desktop/link` with `{code,deviceName}` is called by the desktop app
  and returns its opaque device token.
- `GET /v1/desktop/status` reports the calling device's connection.
- `POST /v1/desktop/heartbeat` with
  `{appVersion,platform,architecture,updateChannel,protocolVersion,browserHelperCapable,browserHelperObserved}`
  records runtime details for the calling device and returns `{device}`.
- `GET /v1/desktop/config` returns
  `{minimumProtocolVersion,syncAvailable,browserHelper:{capable,lastObservedAt}}`.
- `GET /v1/desktop/account` returns
  `{billing,email,username?,sync:{state}}`
  for the linked account on the hosted service only. `billing` says whether the
  account has a billing page to open. A username account gets its
  `username`, and its `email` is empty until the recovery email is confirmed.
  `state` is `included` or `email_unverified`, and it follows the same check
  that hosted Sync uses.
- `DELETE /v1/desktop/connection` revokes the connection from the desktop.
- `GET /v1/account/devices` returns `{devices:[...]}`.
- `PATCH /v1/account/devices/{deviceId}` with `{deviceName}` returns `204` and
  renames a connected desktop.
- `DELETE /v1/account/devices/{deviceId}` returns `204`.

Link states are `none`, `pending`, `connected`, or `expired`. The raw code is
returned once on creation and is never stored in recoverable form. A connected
state remains briefly so the website can show a clear success result. A
password change, a password reset, and revoking every website session delete
every linked desktop token in the same transaction. The desktop receives the
normal authorization failure and must link again.

## Desktop updates

- `GET /v1/desktop/updates?format=tauri&currentVersion=<SemVer>` requires a
  linked desktop token. The Tauri dynamic-updater variant returns top-level
  `{version,notes,pub_date,url,signature,candidateReceipt}` for a newer release
  and `204 No Content` when no update is available. `candidateReceipt` is
  `{payload,signingKeyId,signature}` and is verified by the desktop before it
  trusts the version label. `url` is an opaque, account- and
  device-bound ticket URL, never an artifact location. Release selection uses
  the server-side owner ring when the account is enrolled; clients cannot
  self-select that ring. The non-Tauri account response retains the
  `{available:false}` shape. This route is retained for compatibility with
  earlier account-bound desktop builds. Current desktop builds discover
  updates from the release workflow's static signed manifest and do not call
  this route or send a linked-desktop token for update discovery.
- `GET /v1/desktop/update-tickets/{ticket}` requires the same linked desktop
  token. It redirects to the verified artifact and can be redeemed repeatedly
  by that device until the 30-minute expiry, allowing HTTP range resumption.
  It returns `410 update_ticket_expired` after expiry. The API stores an opaque
  artifact object key and returns only a short-lived gateway URL after a ticket
  has been redeemed by the linked desktop.

## Support intake

- `GET /v1/support` describes the policy.
- `POST /v1/support/requests` accepts
  `{email,subject,message,category?,appVersion?,diagnosticCode?,browserIntegration?,requestId?}` and
  returns `202 {requestId,status:"open"}`. `category` is one of `general`
  (default), `account`, `import`, `sync`, `browser_helper`, `billing`, or
  `bug`; an unrecognized value is rejected with `400 invalid_ticket_category`.
  A signed-in account's request uses the account's own email and ignores the
  body's `email`. An account with no email opens the request with none, gets
  no receipt email and reads replies in the portal. A guest still needs a valid
  `email`.
  Admin ticket list and detail responses, and the signed-in account's own
  ticket list and detail responses, all include the stored `category`. The
  admin ticket list additionally accepts a `category` query filter using the
  same allowlist.
- `POST /v1/abuse/reports` takes
  `{name?,email?,reportedAddress,kind,details,headers?,bonaFide,work?}` and returns
  `202 {reference}`. `kind` is `danger`, `spam`, `phishing`, `malware`, `harassment`,
  `child_abuse` or `other`. `name` is optional, up to 120 characters with no
  line breaks or control characters. `email` is required except when `kind` is
  `child_abuse` or `danger`, where it may be omitted to submit anonymously,
  though a non-empty email is still validated. `bonaFide` must be `true`. `details` is
  10 to 4,000 characters and `headers` up to 3,500. The report becomes a
  support ticket in the `abuse` category, with `urgent` priority for
  `child_abuse` and `danger`, `high` for phishing, malware and harassment, and `normal`
  otherwise. One client can send 5 reports an hour, and 5 a day for one
  reporter email from one client. One email gets at most 5 receipts a day;
  reports without an email queue no receipt.
  The support form cannot file `abuse` tickets.
- `GET /v1/account/support` lists requests owned by the signed-in account,
  including unread staff-reply counts and close/reopen eligibility.
- `GET /v1/account/support/{id}` returns that account's user/staff conversation
  without changing its unread count.
- `POST /v1/account/support/{id}/read` takes `{messageId}` after the portal
  displays a staff reply. It marks that account's conversation as read through
  the specified reply and returns `204`. Later replies remain unread.
- `POST /v1/account/support/{id}/reply` adds a text-only user follow-up.
- `POST /v1/account/support/{id}/close` closes the user's open request.
- `POST /v1/account/support/{id}/reopen` reopens a request closed by the user
  within 30 days.
- `POST /v1/account/support/{id}/attach` attaches a guest request to the
  signed-in account when the account is verified and its address matches the
  request address, then returns the ticket. A closed guest request may still be
  attached. Attaching revokes every live guest link in the same transaction.
- `POST /v1/support/access` with `{token}` returns `200 {ticket}` for a live
  guest link and `POST /v1/support/access/reply` with `{token,message}` adds a
  text-only follow-up and returns `201 {ticket}`. Neither route reads or sets a
  session cookie, and both are origin- and CSRF-checked like the intake route.

A staff reply to a guest request queues one email that carries only a link and
a short instruction, never the reply body, subject, or reference. The link
secret is 32 random bytes stored only as a SHA-256 hash; the raw value travels
in the URL fragment and in JSON request bodies. A link is repeatable for 7 days,
issuing a newer link revokes the older ones, and closing or attaching the
request revokes every live link. Redemption resolves only the one request the
token was issued for and requires the request to stay unattached, open, and at
the same address. Unknown, expired, revoked, closed, attached, and
address-mismatched links all return the same `400 support_link_invalid` body.
Redemption is limited to 60 requests per client per minute; replies are limited
to 12 per client per hour and 20 per link per hour.

Account ticket list and detail responses carry `autoClosed`. It is `true` when
the system closed the request, after 14 days without activity for a waiting
request or 60 days without activity or a staff note for an open or in-progress
one; the 30-day reopen window is unchanged, and no email is sent for that
close. Scheduled maintenance deletes a closed request and its linked email
outbox rows 90 days after closure. Open, in-progress, and waiting requests are
never deleted by retention, and a request with recent activity is never closed
automatically. An abuse report referred to the authorities is kept until staff
release it. A released report is deleted 90 days after closing or release,
whichever is later, or at once if its reporter deletes their account after the
release.

Guest and signed-in intake returns the reference and, when SMTP is configured,
queues a receipt to the requester that carries only the reference and the
portal link. Intake is capped per client and per recipient address. When
`SESAME_SUPPORT_NOTIFY_EMAIL` is set, a new request and a signed-in follow-up
queue one notice to that address with the reference, category, and admin
console link. Staff replies queue a notice only when the owning account's
support-reply preference is on; that enqueue shares the reply transaction, so a
failed enqueue fails the reply. No notification contains the subject or
message.

The admin ticket detail and reply responses carry a server-computed
`emailDeliveryReason` on each staff message: `delivered`, `pending`, `failed`,
`guest` (the request has no account), `anonymous` (an abuse report sent
without a contact email), `mail-off` (no SMTP sender), `opted-out` (the
account turned reply email off), or `not-queued` (no outbox row, including a
preference lookup failure). A lookup failure never reports
`opted-out`. User messages carry no reason. The ticket detail response also
carries `mail: {deliveryConfigured, staffNotifyConfigured}` so support staff can
see the deployment's mail state without `system:read`. The list response and
account responses are unchanged, and neither field exposes an address or a
secret.

The intake accepts JSON only, rejects attachment fields and multipart bodies,
and refuses secret-shaped content: `key: value` assignments, the prose form of
the same thing where the value looks like a secret rather than like the rest of
a sentence, OTPAuth URLs, PEM private-key headers, long token-like strings,
unpadded base32 runs long enough to be a TOTP secret, and Sesame's own
recovery-kit shape. It does not echo submitted text. This is a guard rail, not
a guarantee: no filter recognises every secret, so the intake copy still asks
people not to send one. It is tuned to let ordinary problem reports through,
including sentences that merely mention a password.
Users should send a diagnostic code or safe request ID generated by the app,
not logs that could contain secrets. Browser-integration state is a short
allowlisted label, never an extension-installation claim.

When `diagnosticCode` is the code of a diagnostics report that has not expired,
the request is linked to that report. The link carries no trust: the request
keeps the account and email it would have had without the code, because anyone
can type a code.

Account support reads are scoped by both ticket ID and account ID. Public
reference numbers do not grant access. Internal notes, assignment, priority,
admin identities, email-delivery state, and audit data are never returned by
account endpoints. A guest link is a capability for one request only: it is
bound to the requester address stored at issue time and stops working on close,
attach, or a newer link.

## Diagnostics reports

`POST /v1/support/diagnostics` accepts a report the desktop built from its own
event log and answers
`201 {"reportCode":"SD-XXXXX-XXXXX","expiresAt":"...","tied":"account"}`.
`tied` is `account` when the report was bound to an account through a linked
desktop or a signed-in portal session, and `none` otherwise. A token or
session the server did not accept gives `none` with the same `201` as an
anonymous send, and the answer never names the account or device.
It is registered in both deployment profiles, like support intake. The body is
UTF-8 JSON of at most 256 KiB. The `Content-Type` must be `application/json`
with no charset or a UTF-8 charset, or the answer is `415 json_required`, and
multipart bodies get `415 attachments_not_accepted`. Every level refuses
unknown keys, repeated keys and keys that differ from the names below only by
letter case:

```json
{
  "format": "sesame-diagnostics-v1",
  "appVersion": "0.6.1",
  "platform": "linux",
  "syncState": "set_up",
  "droppedLines": 0,
  "events": [
    {"timestamp": 1795300000, "session": "k3J9fictional", "operation": "sync", "code": "sync_busy", "level": "warn", "crashSite": 1234567890}
  ]
}
```

| Field | Rule |
| --- | --- |
| `format` | Exactly `sesame-diagnostics-v1` |
| `appVersion` | `^\d{1,3}\.\d{1,3}\.\d{1,3}$` |
| `platform` | `linux`, `windows` or `macos` |
| `syncState` | Optional, `^[a-z_]{1,32}$` |
| `droppedLines` | Optional integer from 0 to 100000 |
| `events` | Required array of 0 to 2000 events |
| `timestamp` | Integer Unix seconds from 2026-01-01 to one day past the server clock |
| `session` | `^[A-Za-z0-9_-]{8,32}$` |
| `operation`, `code` | `^[a-z0-9][a-z0-9_.:-]{0,47}$` |
| `level` | `error`, `warn` or `info` |
| `crashSite` | Optional unsigned 64-bit integer sent as a JSON number |

After the shape passes, the whole report is refused when any `operation`,
`code`, `session` or `syncState` value matches the support intake's
secret-shaped patterns or holds 32 or more hex characters in a row. That
refuses, for example, `token:` and `password:` prefixes, a recovery kit and a
base32 run of 16 or more characters in either case that contains a digit.
Every refusal answers the same `400 invalid_diagnostics_report` body and never
echoes the report.

A request with no `Origin` header is a desktop call. A valid
`Authorization: Sesame <token>` ties the report to that desktop's account and
device, and a desktop of a suspended account gets `423 account_suspended`. A
request from the account portal origin must carry the usual CSRF cookie and
header, and a valid session cookie ties the report to that account. A session
cookie on a request without the portal origin is ignored. Everything else,
including an unknown or expired token or session, is stored as an anonymous
report. A failed credential lookup answers `503 diagnostics_unavailable`.

An anonymous report holds at most 500 events, and a network may send 10
anonymous reports a day, counted per /24 for IPv4 and per /56 for IPv6, under
a peppered hash like the other budgets. The server keeps at most 1,000
anonymous reports that have not expired, and past that it answers
`429 too_many_attempts` with a `Retry-After` of at most an hour, or until the
oldest anonymous report expires if that is sooner. Reports tied to an account
are not counted. Reports are limited to 3 an hour per client address and 6 a
day per tied account. Both budgets are kept under a peppered hash, so the rate-limit table
holds no address or account id. The server stores the parsed values and
writes the events out again itself, never the raw request. It stores no
client address, user agent or token. An anonymous report is deleted 7 days
after it arrives and a tied report after 30 days, by the hourly maintenance
run, and `expiresAt` in the answer is that report's own date. Deleting an
account deletes the reports tied to it.

No account, desktop or public route returns a report, including to its sender.

## Sesame Mail mailbox and username

`POST /v1/mail/mailbox` opens the caller's mailbox at its username on the
primary Mail domain. It answers `201` with the new mailbox, or `200` with the
mailbox the account already has, whatever name the body gives. This answer and
`GET /v1/mail/mailbox` carry `billing`, which says whether the account has a
billing page to open. Before the mailbox exists, the body may leave out
`localPart` or give the username, and any other name answers
`409 mailbox_name_mismatch`. An account without a username and without a mailbox
answers `409 username_required`. An account without a mailbox that was not made
with an invitation answers `403 mail_invitation_required` on both routes, and
the database refuses the mailbox too.
Accounts from before migration 0094 count as invited.
Opening the mailbox records no new name, because the username was recorded
when the account chose it.

Sign in with Sesame has a `profile` scope. With it, userinfo and introspection
carry `preferred_username`, the account's username, and an account without a
username gets no such claim. The Mail engine reads that claim and adds the
primary Mail domain to it.

## Sesame Mail saved keys and automatic pauses

`GET /v1/mail/key-pins` returns `{version,sealed}` for the caller's mailbox,
with `Cache-Control: no-store`. A mailbox with no saved list returns
`{"version":0,"sealed":null}`. `PUT /v1/mail/key-pins` takes
`{version,sealed}` and stores `sealed` only when `version` matches the stored
version, or is `0` when nothing is stored yet. It returns the new
`{version,sealed}`, or `409 mail_key_pins_changed` when another device saved
first. `sealed` must be one ASCII-armored OpenPGP message of at most 512 KiB
that starts with a session key packet, and any other value, a missing field or
an unknown field answers `400 invalid_mail_request`. The server cannot read the
list. Mail encrypts and signs it with the person's own key, so it holds the
recipient fingerprints Mail has seen. Both routes take a Mail bearer token or a
browser session, answer `404 mail_not_found` without a mailbox, and are
deleted with the mailbox.

`GET /v1/mail/key-backup` returns `{version,fingerprint,sealed}`, the caller's
Mail private key as the browser locked it with the person's passphrase. The
last two are `null` when there is no backup. It also returns
`needsConfirmation`, which is `true` with `sealed` as `null` when there is a
backup but the person last confirmed it's them more than five minutes ago. Mail
then sends them through sign-in with `prompt=login` and asks again.
`POST /v1/mail/app-passwords` has the same limit, answers `403 confirmation_required`
past it, and emails the person about each new app password.
`PUT /v1/mail/key-backup` takes the same three fields and stores them only when
`version` matches the stored version, or is `0` when none was ever stored.
`DELETE /v1/mail/key-backup` takes `{version}`, removes the stored key and
keeps the version number and update time, so an older number never matches
again. Both return the new state, or `409 mail_key_backup_changed` when another
device wrote first. `fingerprint`
must be the published key's, in upper case without spaces, or the answer is
`409 mail_key_backup_other_key`. `sealed` must be one ASCII-armored OpenPGP
message of at most 128 KiB, encrypted with AES and locked with one passphrase
through Argon2 with at least 3 passes and between 64 MiB and 1 GiB. A bare private key, a message for a public key, anything after the message or a weaker
lock answers `400 mail_key_backup_invalid`. The server never receives
the passphrase and cannot check how strong it is. Publishing a different key
with `PUT /v1/mail/pgp-key` removes the backup of the old one. All three routes
take a Mail bearer token or a browser session, answer `404 mail_not_found`
without a mailbox, and the backup is deleted with the mailbox.

`POST /v1/mail/unsubscribe` takes `{url}` and sends the RFC 8058 one-click
request for the caller, a POST of `List-Unsubscribe=One-Click` as a form with
no cookies, no credentials and no referrer. The URL must be https on port 443
with a DNS name, no user info and at most 2048 characters, or the route answers
`400 invalid_unsubscribe_url` without sending anything. The server connects
only to public addresses, checked on the address it actually connects to, so a
name that resolves to a loopback, private, link-local or other reserved address
is refused. It follows no redirect, gives up after 10 seconds and reads at most
4 KiB of the answer. It answers `204` when the sender accepts the request and
`502 unsubscribe_failed` otherwise, and it never stores or logs the URL. The
route takes a Mail bearer token or a browser session, answers
`404 mail_not_found` without a mailbox, and allows 30 requests an hour for each
account and 30 a minute for each client address, answering `429 too_many_attempts`
past either limit. A server with Mail turned off has no such route and answers
`404 not_found`, and `503 unsubscribe_unavailable` means Mail is on without the
unsubscribe sender.

When the sending, hard bounce or complaint limit pauses a mailbox's outgoing
mail, the server queues one `statement-of-reasons` email to the account email
in the same transaction as the pause, its event and its operator alert. The
email names the limit, says the decision was automated, and explains how to
ask for a review and the other routes to redress. Feedback or a send for a
mailbox that is already paused queues nothing. If the statement cannot be
queued, the pause, the event and the alert roll back and the feedback or MTA
hook call fails. Without mail delivery the statement is stored in the
account instead.

## Sesame Mail deletion

Deleting an account records a deletion for its mailbox in the same
transaction, for a person and for staff alike. The record holds an id, the
primary address, the aliases and the time. An account without a mailbox records
nothing, and a deletion that rolls back records nothing.

Three private routes serve the mail engine with the `X-Sesame-Mail-Secret`
header.

- `GET /v1/internal/mail/deletions` returns
  `{deletions:[{id,address,aliases,deletedAt}],withheld}`, at most 10 in id
  order. `after` takes the last id of a page and returns the next one. A
  deletion whose primary address belongs to a mailbox again is left out and
  counted in `withheld`, so nobody loses mail to an older deletion.
- `DELETE /v1/internal/mail/deletions/{deletionID}` forgets the record and its
  addresses. The engine calls it once the mailbox, the waiting messages and the
  stored bodies are gone. It answers `204`, also for an id that is already gone.
- `POST /v1/internal/mail/deletions/leftovers` takes `{addresses}`, at most
  500, and returns `{leftover,waiting}`. `leftover` counts the addresses with no
  mailbox and no deletion, `waiting` the ones a deletion still covers. It never
  returns an address, and a suspended account's mailbox counts as neither.

The engine starts within a minute or two of the deletion and finishes in a few
hours. Backups made before that keep the mail until they expire.

The collector on the Mail host has its own secret, sent in
`X-Sesame-Mail-Health-Secret`. It opens one route and no other.

- `POST /v1/internal/mail/health` takes `{sampledAt}` in Unix seconds and any of
  `queued`, `overdueSeconds`, `mailboxBytes`, `diskUsedBytes` with
  `diskTotalBytes`, `backupAgeSeconds`, `offsiteBackupAgeSeconds` and
  `certificateDaysLeft`. At least one of them is needed. Every value is a whole
  number from zero up. Counts and bytes end at 9007199254740991, ages at
  315360000 seconds and the certificate at 3650 days. Leave out what could not
  be measured, because `null` is refused. The disk total is above zero and not
  below the used part, and an empty queue has no delay. The body has at most
  4096 bytes and comes as `application/json`. It answers `204`, `400` for any
  other field, value or shape, `415` for another content type, and
  `409 stale_mail_health` for a reading that is not newer than the last one, is
  over a minute old or is more than 5 seconds ahead.

## Sync (off until the operator turns it on)

`/v1/sync/*` exists and refuses. Every route returns `403 sync_unavailable`
while the `cloud_sync_available` runtime flag is false, which is its default.
Turning the flag on needs no code change. An API process keeps the flag value
it read for up to 5 seconds, so a change made through the admin API applies at
once on the process that received it and within 5 seconds everywhere else.
Sync has not had an independent security review.

A client should retry later when a Sync route answers `503` with a
`Retry-After` header. That happens when the flag or the desktop link cannot be
read, and when too many snapshot transfers are running at once. A request body
over the route's limit gets `413 sync_too_large`. A query cursor or a signed
entry's `snapshotFloor` above 9223372036854775807 gets `400 sync_invalid`,
since the store keeps every number as a signed 64-bit value. An index, revision
or epoch that large cannot match the vault's next value, so the server refuses
it with the same error as any other mismatch. Deleting an account also
deletes its synced vault. A self-hosted server answers `507 sync_server_full`
when its disk is full, and the hosted service does not send that code.

On the hosted service, each Sync operation has a limit per client address, per
device and per account. A request the device limit refuses does not count
against the account, and the account limit is larger than any one device's, so
one token cannot use the whole account's budget. A self-hosted server limits
each operation per client address and per device.

Authentication is the desktop device token (`Authorization: Sesame <token>`),
never a website session, and every route that changes state also needs a
`Sesame-Request-Signature` header from the device behind the token. The
signature covers the method, the request target, the body, the token, a
timestamp and a nonce. The service accepts a timestamp within five minutes and
refuses a nonce it has seen in the last eleven, and a request that passed
signature checks and then failed keeps its nonce spent. There is no cookie path
into any Sync handler.

- `GET /v1/sync/state` returns the vault epoch, the device list head, the
  current revision and the state of the calling device.
- `POST /v1/sync/vault` creates the vault from a signed `create` device list
  entry, and emails the account that a device was added.
- `GET /v1/sync/device-list?after=N` returns signed device list entries.
- `GET /v1/sync/devices` returns device states and open pairings.
- `POST /v1/sync/pairings`, `GET /v1/sync/pairings/mine`,
  `POST /v1/sync/pairings/{deviceId}/answer`,
  `POST /v1/sync/pairings/mine/confirm` and `DELETE /v1/sync/pairings/{deviceId}`
  relay the messages of the pairing exchange. The service cannot read them.
- `POST /v1/sync/devices` appends a signed `add` entry and the new device's key
  package in one step. The service cannot produce the package. Each approval
  emails the account that a device was added.
  A device's package key in the entry is either a 32 byte X25519 key or a 1216
  byte X-Wing key, in unpadded base64url, and the service checks only the length.
- `POST /v1/sync/devices/remove` appends a signed `remove` entry with a new key
  package for every device that stays. A device leaves the same way. Each
  removal emails the account.
- `POST /v1/sync/devices/key` appends a signed `key` entry in which a device
  replaces its own 32 byte package key with a 1216 byte X-Wing key. It changes
  neither the epoch nor any key package, and the service refuses it from a device
  that already has the larger key.
- `POST /v1/sync/devices/rotate` appends a signed `rotate` entry that raises the
  epoch by one without removing a device, with a new key package for every other
  device.
- `GET /v1/sync/key-package` and `POST /v1/sync/activate` hand a device its
  package and record that it holds the key. Activation deletes the package, so
  a fetch afterwards answers `404 sync_not_found`, and activating again at the
  same epoch succeeds without one.
- `POST /v1/sync/snapshots` stores a signed header and one padded ciphertext.
  `409 sync_conflict` means another device got there first, and a client never
  retries by overwriting. Before it reads the body, the service checks the
  signature header's form, its timestamp and nonce, and that the device is
  approved and has activated the current epoch, and refuses at once when one
  of these fails. The signature itself covers the body, so it is checked after
  the body is read, and a forged request from a device that has not activated
  answers `403 sync_forbidden` rather than `401 sync_signature_invalid`. Each
  device can run one upload at a time, so another device on the account keeps
  uploading while one transfer waits. The uploads of one account together take
  at most half of the server's upload budget, and an upload past that answers
  `503 sync_unavailable` with `Retry-After` before its body is read.
- `GET /v1/sync/headers?after=N` and `GET /v1/sync/snapshot` return signed
  headers with receipts, and the newest ciphertext.
- `POST /v1/sync/checkpoints` stores the newest signed checkpoint of the calling
  device, which names the device list head and header head it has seen and the
  time. `GET /v1/sync/checkpoints` returns one checkpoint per device. The
  service keeps them so devices can compare what each saw, and a client checks
  them itself. It stores a checkpoint that names a head above its own, so a
  device that saw something the service no longer shows can still say so.
- `POST /v1/sync/reset` deletes the vault when the caller names its epoch, and
  emails the account that the vault was reset.

These emails are always sent, carry no link, device id or vault id, and are
queued only after the change succeeds. A failed email never changes the Sync
answer.

The service verifies signatures and chains so that it does not store nonsense,
and a client verifies all of it again, so a lying service cannot make a device
accept anything. The service stores opaque ciphertext, signed headers, signed
device list entries and sealed device names. It does not decrypt, parse or log
`ciphertext`. It keeps the newest ciphertext that fits a 128 MiB budget per
vault, never the previous head, and at most 10,000 headers.

Receipts are signed with the capability signing key, the same key that signs
`GET /v1/capabilities`.

## Billing (project profile, off until configured)

These routes exist only under the `project` profile with a Stripe key
configured, as DEPLOYMENT.md describes. Otherwise they answer `404`.

- `GET /v1/account/billing` is limited to 60 reads per client per minute, like
  the other account reads, and returns
  `{state:"none"|"active"|"payment_due"|"ended"|"incomplete"|"paused",interval?,currentPeriodEnd?,cancelAtPeriodEnd,graceEndsAt?,withdrawUntil?,withdrawnAt?,refundPending?}`
  for the signed-in account. `interval` is `monthly` or `yearly`. It carries
  no provider id. `withdrawUntil` is the first instant the purchase can no
  longer be withdrawn. It is the end of the 14th day after the purchase day in
  Lithuanian time, and never less than 14 days after the purchase. It is left
  out when Stripe has not reported the purchase time, when the first payment
  never succeeded, and after a withdrawal. `withdrawnAt` and `refundPending`
  appear once the purchase was withdrawn. `refusedAt` is described under the
  checkout below.
- `POST /v1/account/billing/checkout` with `{interval:"yearly"}`
  returns `{url}`, a Stripe Checkout address on `stripe.com`. Sesame Sync is
  sold only yearly, so any other interval answers
  `400 billing_interval_not_offered` without calling Stripe. Unless
  the published Sync plan is available, has billing and has a yearly price
  above zero, every checkout answers `409 sync_is_free` without calling
  Stripe, as now. The session takes
  cards only and always collects the billing address. The first event for the
  subscription after its checkout session is complete binds it to the account
  only if that address is in one of the 27 EU member states. Otherwise it is
  cancelled and refunded through the pending cancel queue, and the account gets
  nothing. For 30 days, while the plan is `none` or `ended` and no newer
  checkout or subscription exists, `GET /v1/account/billing` reports
  `refusedAt` and `refusalPending`, which stays true until the refund is made.
  Events that arrive while the session is still open are ignored until it is
  complete or expired. It needs a
  ready account, CSRF and the account origin, and it is rate limited per
  client and per account. It answers `409 billing_subscription_exists` while
  the account has a subscription that is not cancelled or expired, which
  includes the `incomplete` and `paused` states, and
  `409 billing_account_busy` while another checkout, a webhook or a deletion
  is updating the account's billing. At most four checkouts wait on Stripe at once, and a fifth gets
  `503 billing_unavailable` with `Retry-After`. A checkout
  grants nothing by itself.
- `POST /v1/account/billing/portal` with no body returns `{url}`, a Stripe
  customer portal session for the account's own customer, where the person
  changes plan, updates the card and reads invoices. It answers
  `404 billing_customer_not_found` before the first payment.
- `POST /v1/account/billing/withdraw` with no body withdraws the current
  purchase while `withdrawUntil` is in the future. It needs a session, CSRF
  and the account origin, but not a ready account, and it is rate limited per
  client and per account. Inside the account's billing lock it stores a
  pending cancel that refunds every invoice of the subscription, records a
  `billing_withdrawn` account event and queues the confirmation email in one
  transaction, then asks Stripe to cancel and refund. If Stripe does not
  answer, the billing maintenance loop retries until both are done. It answers
  `202` with the state above, also when the purchase was already withdrawn,
  `409 withdrawal_period_over` after the deadline and
  `409 withdrawal_not_available` when there is nothing to withdraw. The Sync
  licence ends when Stripe confirms the cancel through the webhook.
- `POST /v1/billing/stripe/webhook` takes Stripe events. It has no session and
  no CSRF token, it refuses any request with an `Origin` header, and the body
  limit is 256 KiB. The `Stripe-Signature` header is checked over the raw body
  in constant time before the body is parsed, with a timestamp no more than
  300 seconds from the server clock. An event from the other Stripe mode is
  refused. Every refusal is the same `400 webhook_rejected` body. A signed
  event whose object has no id answers `200` and changes nothing. At most four
  events are handled at once, and a fifth gets `503 webhook_busy` with
  `Retry-After`. Each event id applies once. The server never trusts the state in an event: it fetches the
  subscription from Stripe and applies Stripe's current answer, and it answers
  `500` when Stripe cannot be reached so Stripe delivers the event again.

Only the two configured prices, and any configured price that a bound
subscription has paid for while it was configured, grant anything, so changing
the configured prices keeps Sync for subscribers who paid on the old ones. A
price listed in `SESAME_STRIPE_RETIRED_PRICES` grants nothing. Only rows of the
mode the configured key belongs to count, test or live.

`active` and `trialing` give a Sync licence until the end of the paid period
plus one day. `past_due` keeps the licence for 3 days from the time Stripe reports for
the failed payment, which is when the latest invoice was finalized, or the
start of the period when Stripe gives no invoice time. A later failure in the
same period does not extend that. `canceled`, `unpaid`, `incomplete_expired`
and `paused` end the licence, and `incomplete` grants nothing. Hosted Sync does
not ask for this licence while it is free, so the state of the plan does not
affect it.

A full refund of the subscription's latest invoice, or a dispute on any of its
invoices that is open or lost, cancels the subscription at Stripe and ends the
licence. A partial refund, a refund of an older invoice, and a dispute that is
won or still only an inquiry, change nothing. A full refund whose event arrives
after the latest invoice has moved on to a renewal also changes nothing, and
the subscription then ends through Stripe or by its own dates.

Two checkouts for the same account, interval, price and day reuse one Stripe
session until that session completes or expires. Every decision is made on a
fetch from Stripe taken while the account is locked.

The server binds a subscription for the first time only when it carries the
`sesame_account` field the server sets at checkout, names an account in this
database, and this database recorded the checkout session that created it. A
subscription already bound in this database keeps working without that check.
A second live subscription for the same account is refunded and cancelled at
Stripe under the same rule. The server refunds and cancels a subscription it
cannot bind only when this database recorded its checkout session, and those
records survive the deletion of the account, so someone who pays in an open
checkout tab after deleting the account is refunded. A subscription that was
bound before and whose account was deleted is only cancelled, from deletion's
own record of the subscriptions it handled, and when that cancel had to wait,
every invoice paid after the deletion is refunded in full, once each. Every
other subscription on the Stripe account, including one created by another
Sesame server, by a copy of this database, or before a database restore, is
left alone and only counted in a log line with no ids. When a bound
subscription's record disagrees with the stored account or customer, the
stored account is kept and nothing is cancelled.

A scheduled job lists the provider's `active`, `trialing` and `past_due`
subscriptions, at most 5 pages and 15 seconds per run with backoff after a
failure, continuing where the previous run stopped, and handles every one that
the database does not know the same way as a webhook. It remembers the ones it
ignored for a day. It also fetches every stored live, unpaid, unfinished or
paused subscription at least every 12 hours, at most 100 per run, and applies
Stripe's answer. A subscription that fails to apply is backed off and checked
again later. A subscription Stripe answers "not found" for is checked again,
and only a second confirmed "not found" ends its access, never a timeout. The
same job expires licences whose period or grace has ended even when no event
arrives.

Deleting an account, by the person or by an administrator, holds a lock on the
account that event handling and checkout also take. It deletes the synced
vault, expires the account's open checkouts, and cancels its subscription at
Stripe, in that order, before the account row goes. It records each
subscription id it handled, with no other data, for 90 days so a late event
knows the subscription was bound. When Stripe cannot be reached the server
keeps a
row that holds only the subscription id, deletes the account anyway, and
retries the cancel with backoff until Stripe confirms it. Suspending an account
does not cancel anything.

## Administration

`/v1/admin/*` is called only by the separate admin origin. It uses a distinct
cookie, session table, CSRF token and eight-hour TTL. Password plus TOTP is
required. There is no public admin registration; `cmd/adminctl bootstrap`
creates the first one-time setup link. Admin sign-in allows 20 attempts a
minute from one client before any password is checked, whatever the email
looks like, and then 5 a minute for each email address.

Destructive actions also require a fresh credential check: user deletion,
owner release and beta changes, suspension, session and device revocation,
feature-flag changes, release publication, rollout, emergency stop and
withdrawal, extension publication acceptance and transition, plan changes,
Sync licence grants and ends, and administrator creation, update and deletion.
The admin session must have re-authenticated within the last five minutes.
Sign-in and setup count as a fresh re-authentication. A missing or expired check returns
`403 admin_step_up_required` and commits no change.

- `GET /v1/admin/users?query=` finds an account by its full email address,
  in any letter case, by its username, or by its full account id, and returns
  `{users,total}` with at most that one account. Each user carries
  `username?`, `email`, `emailVerified` and `ready`. Part of an email finds
  nothing, and an empty `query` answers `400 user_search_required`, so the
  console cannot list every account.
- `POST /v1/admin/invites` takes `{expiresInHours}` from 1 to 168 and answers
  `201 {inviteUrl,expiresAt}`. The link opens `/register` on the account portal
  with a one-use invitation that is bound to no address. The server stores
  the hash and returns the link only on creation. New audit entries identify
  the invitation by an opaque reference derived from that hash. Creation needs
  step-up and `users:manage`, and any other expiry answers
  `400 invalid_invite_expiry`.
- Invitation management requires a Mail test origin and a configured Mail
  test health file. With both configured, creation also returns an opaque
  `id` and the Admin identity advertises `mailTestInvites: true` to staff
  with `users:manage`. Only these staff can use the following two routes.
  `GET /v1/admin/invites?page=1&size=25` returns `{invites,more}` with the
  newest unused, unexpired single-use links first. Each item has `id`,
  `createdAt`, `expiresAt` and `bound`. The reference cannot redeem the link.
  `DELETE /v1/admin/invites/{inviteID}` requires step-up and revokes just
  that link. It returns 204 after the audit record commits or 404 when the
  invitation is no longer available.
- With a Mail test origin, `GET /v1/admin/flags` returns
  `mailTestRegistration: true` even without a configured health file.
  To pause or resume registration, send `PATCH /v1/admin/flags/registration_mode`
  with `value` set to `closed` or `invite` and `mailTestUpdatedAt` copied
  from that flag's `updatedAt`. Changing it requires `flags:manage` and step-up.
  A stale or unchanged setting returns `409 registration_changed`. Public
  registration is unavailable even if a stored setting says otherwise.
  Both sign-up paths check the pause again inside the database transaction.
- `POST /v1/admin/users/{accountID}/suspend` takes `{reason,source?,details?,endsAt?}`.
  `reason` is one of `abuse`, `account_takeover`, `payment_fraud`,
  `reason_withheld` or `person_asked`. Any other reason answers
  `400 invalid_suspend_reason`, so no free text reaches the audit log. `source`
  is `own_initiative` or `notice`, and `details` is up to 1,500 characters
  with no secret-shaped text. When mail delivery is configured, it queues one
  `statement-of-reasons` email in the same transaction as the suspension and its audit entry, or answers
  `503 email_unavailable` when the email outbox cannot join that transaction.
  Without mail delivery the statement is stored in the account in that
  transaction and `statementEmailed` is `false`, so a suspended person still
  reads it at sign-in. The same holds for a pause below, also an automatic one.
  Repeating a suspension with the same reason skips sending a duplicate email.
  `DELETE` on the same path unsuspends and takes no reason.
- `POST /v1/admin/users/{accountID}/mail-outbound` takes
  `{reason,source?,details?,endsAt?}`, where `reason` is one of `abuse`,
  `account_takeover`, `reason_withheld` or `person_asked`, and pauses the
  mailbox's outgoing mail. Incoming mail still arrives. When mail delivery is
  configured, it queues one
  `statement-of-reasons` email in the same transaction as the pause and its
  audit entry, or answers `503 email_unavailable` when the email outbox cannot
  join that transaction. Repeating a pause with the same staff reason skips
  sending a duplicate email. Changing the reason, for example from
  `abuse` to `account_takeover`, sends a fresh statement. `DELETE` on the same path
  resumes it, including after an automatic pause, and the sending, bounce and
  complaint limits then count only mail after the resume. The audit entry keeps the reason it replaced
  or cleared. An account without a mailbox answers `404`. Both need step-up and
  `users:manage`.
- `POST /v1/admin/users/{accountID}/mail-limit` takes
  `{hour,day,days,reason,source?,details?}` and gives one mailbox its own limit
  on recipients outside Sesame, `hour` in 60 minutes and `day` in 24 hours, for
  `days` days. `hour` is 1 to 250, `day` is at least `hour` and at most 2000,
  and `days` is 1 to 90. When either number is above the usual limit, `reason`
  has to be `person_asked`, and a paused mailbox answers `409 mail_paused`.
  Otherwise `reason` is `abuse`, `account_takeover` or `person_asked`. When
  either number is below the usual limit, the person gets a
  `statement-of-reasons` email with the end, queued in the same transaction.
  When none is, they get a short notice. Without mail delivery both are only
  stored in the account notices in that transaction. The usual limit answers
  `409 usual_limit`. The limit ends by itself without a job. After a pause is lifted, a limit set before that can only lower the
  usual one. A message to more recipients than the higher of both hourly limits
  still pauses the mailbox. `DELETE` on the same path returns the person to the
  usual limit and tells them, or answers `404` when no own limit runs. Both
  need step-up and `mail:control`, which only `super` has, and write
  `mail.limit.set` or `mail.limit.clear`.
- `POST /v1/admin/mail/outgoing-pause` takes `{hours}`, one of 1, 3, 12 or 24,
  and pauses new mail to addresses outside Sesame for everyone until then.
  Sending it again moves the end. The engine then answers `451 4.7.1`, and the
  message counts toward no limit. Mail between Sesame addresses, incoming mail
  and mail the engine already accepted are not affected. `DELETE` ends the
  pause, or answers `404` when none runs. Both need step-up and
  `mail:control`, exist only in the project profile and write
  `mail.outgoing.pause` or `mail.outgoing.resume`.
- `GET /v1/admin/mail/people?after=` returns `{people,next}` for `users:read`,
  100 people a page whose outgoing mail is paused or who have their own limit
  now, with the account ID, username, email, the pause reason and the ends.
  `next` is there when more people follow. Send it back as `after` to read on
  from the last person, even if somebody before them has left the list. A
  malformed `after` answers `400 invalid_page`. A read writes a `mail.people.list`
  audit entry with the last account ID of the page before, and the same
  administrator reading the same page again within a minute adds none.
- `reason_withheld` is a suspension or pause whose reason the owner can't give
  yet. Only a `super` admin can set, change, extend or lift it, and anyone else
  gets `403 owner_only_restriction`. It needs `endsAt`, an RFC 3339 time at most
  48 hours away, rounded down to the minute, and takes no `source` or
  `details`. A missing or later end, or an `endsAt` with any other reason,
  answers `400 invalid_restriction_end`. An account that already has that
  restriction answers `409 restriction_active`.
  `POST /v1/admin/users/{accountID}/suspend/extend` and
  `POST /v1/admin/users/{accountID}/mail-outbound/extend` take `{endsAt}`, a
  later end at most 30 days from now, and answer `409 nothing_to_extend` when
  no such restriction is running.
- The person is told when a `reason_withheld` restriction starts and is
  extended, in the same transaction as the change and its audit entry. The text
  gives the end and the ways to contest it, and it is the same whatever the
  cause. An extension also names the start and says that there is no fixed total
  limit. Without a transactional email sender, setting or extending answers
  `503 email_unavailable`, and with `SESAME_BACKGROUND_JOBS=off` it answers
  `503 background_jobs_off`, because nothing would lift the restriction.
- A `reason_withheld` restriction lifts by itself within about a minute of its
  end. Lifting, by itself or by hand, never waits for email. It records in the
  same transaction that an end notice is owed, and a separate job sends that
  notice once. Both jobs run every minute, and a failed lift or notice is logged
  and tried again. A pass of notices takes at most 30 seconds and never holds up
  a lift. The `user.unsuspend.notice` or `mail.outbound.resume.notice` audit
  entry marks the notice as sent.
- Migration 0085 gives every older `legal_order` restriction the reason
  `reason_withheld` and an end 48 hours later, and records that its start notice
  is owed. The same job sends it once, with the real start if it is known and
  the end, and `user.suspend.notice` or `mail.outbound.pause.notice` marks it as
  sent. If the restriction was lifted, extended or changed first, no start
  notice is sent.
- With `SESAME_BACKGROUND_JOBS=off` owed notices are kept and wait until the
  server runs with background jobs on.
- `statementEmailed` in an audit entry is `true` when the notice was queued to
  at least one address, and `false` when it was only stored in the account.
- `POST /v1/admin/support/{ticketID}/decision` takes `{outcome,summary}`,
  where `outcome` is `action_taken`, `no_action` or `referred` and `summary`
  is 10 to 2,000 characters with no secret-shaped text. It requires
  `support:manage` and an open abuse ticket, records the decision on the
  ticket with an audit entry, and when the reporter gave an email address
  queues one `abuse-decision` email with redress options in the same
  transaction, or answers `503 email_unavailable` when mail delivery is not
  configured. It answers `400 not_abuse_ticket` for non-abuse tickets,
  `409 ticket_closed` for closed tickets, and `409 decision_already_recorded`
  when a decision was already recorded. A `referred` report is held.
  It isn't closed or deleted automatically, even after staff close it or its
  reporter deletes their account, until staff release it. It returns
  `200 {ticket,emailSent}`. Replying through
  `POST /v1/admin/support/{ticketID}/reply` to an anonymous abuse ticket with
  no reporter email answers `409 anonymous_ticket`. A reply to a ticket from a
  signed-in account with no email is posted in the support portal and sends no
  email. Support tickets carry `accountUsername?` when the requester's account
  has a username, and the ticket list `query` also matches that username.
- `POST /v1/admin/support/{ticketID}/release` ends the hold on a `referred`
  report with an audit entry and returns `204`. It needs step-up and
  `support:manage`. The report is then deleted 90 days after it was closed or
  released, whichever is later, or at once if its reporter deletes their
  account. It answers `409 report_not_held` when the
  report was never referred or is already released.
- `POST /v1/admin/users/{accountID}/warn` takes `{reason}`, one of `spam`,
  `phishing`, `malware`, `harassment` or `terms`, and queues one warning email
  in the same transaction as its audit entry. It answers `503` when the email
  outbox cannot take part in that transaction. It needs step-up and
  `users:manage`.
- `GET /v1/admin/users/{accountID}` includes `mailbox?:{address,outboundEnabled,outboundPausedReason?,outboundPausedAt?,outboundPausedUntil?,outboundPauseExtensions?,sending?}`
  when the account has a mailbox. `sending` has the `usual` limit, the `limit`
  that applies now, what was `sent` in the last 60 minutes and 24 hours, and
  `endsAt` while the person has an own limit. `suspendedUntil?` and
  `suspensionExtensions?` come beside `suspendedReason?`. The start of a pause, both
  ends and both counts are present only for `reason_withheld`, and a count is
  left out until the first extension. The person's own mailbox answer and the engine's directory answer never carry a
  pause reason.
- Mail to a suspended account is refused as temporary for the first 48 hours
  after the suspension, whatever its reason, and as permanent after that. In
  those 48 hours the recipient lookup answers `423 recipient_unavailable`, and
  after them `404 directory_entry_not_found`.
- `GET /v1/admin/users/{accountID}` includes
  `licences:[{id,product,source,status,issuedAt,expiresAt?,graceEndsAt?}]`,
  the account's last 20 Sync licences with live ones first. `source` is
  `manual`, `billing` or `refund`, and no provider reference is returned. A
  `refund` licence keeps Sync after a refund from the console.
- `POST /v1/admin/users/{accountID}/sync-licence` with `{expiresAt?}` grants
  the account a Sync licence by hand, or moves the end of the one it has, and
  `DELETE` on the same path revokes that licence and any `refund` licence. Both need the `billing` or
  `super` role and a fresh step-up, write `user.sync_licence.grant` or
  `user.sync_licence.end` to the audit chain in the same transaction, and
  answer `204`. `expiresAt` is an RFC 3339 time in the future, and leaving it
  out grants a licence with no end. Hosted Sync no longer needs a licence, and
  the admin console does not show them. They never change a licence the billing
  core wrote. An unknown account, or ending when no hand-made licence is live,
  answers `404 admin_record_not_found`.
- `GET /v1/admin/users/{accountID}/billing` needs `users:read`, exists only
  when billing is on, allows each admin 60 reads a minute and then answers
  `429`, writes `user.billing.read` to the audit chain, and returns
  `{billing:{plan,subscriptions,refusals,refunds,invoices,invoicesUnavailable,invoicesProblem?}}`.
  `plan` has the fields of `GET /v1/account/billing` plus `status`,
  `startedAt` and `firstFailureAt`. `subscriptions` and `refusals` are the ten
  newest of this mode, each with whether its refund is still queued, and
  `refunds` are the ten newest refunds made from the console, each with
  whether it is still queued. `invoices` are
  the five newest invoices of the current subscription and up to two more,
  read from Stripe for each request and never stored. When they cannot be
  read within four seconds, the stored facts are still returned with
  `invoicesUnavailable:true` and `invoicesProblem` set to `unreachable`,
  `key_refused`, `refused`, `other_mode` or `invalid`. The answer holds no card
  data, billing email, name, address, subscription, customer, payment intent
  or charge id.
- `GET /v1/admin/users/{accountID}/billing/refund` needs `licences:write`
  and returns
  `{payment:{invoiceId,status,amountMinor,refundableMinor,currency,paidAt?,disputed,alreadyRefunded,refundablePayments},periodEnd?,withdrawn,canKeepSync}`
  for the latest invoice of the account's current subscription, read from
  Stripe, so the console can show the payment before anyone refunds it.
- `POST /v1/admin/users/{accountID}/billing/refund` with
  `{action:"refund_keep"|"refund_end",reason,invoiceId}` refunds the latest payment of
  the account's current subscription. It exists only when billing is on, needs
  the `licences:write` permission and a fresh step-up, and takes a `reason`
  that is one of `withdrawal_by_message`, `service_problem`,
  `charged_in_error` or `goodwill`, so no free text reaches the audit log.
  Any other reason answers `400 invalid_refund_reason`. The
  `invoiceId` must still be the latest invoice, or it answers
  `409 refund_payment_changed`. It reads the latest invoice from Stripe,
  then, inside the account's billing lock and one transaction, records the
  refund, a pending cancel that cancels the subscription and refunds every
  invoice paid since that payment, the `user.billing.refund` audit entry with
  the action, reason code, amount and currency but no Stripe id, and the email to the person. With
  `refund_keep` it also grants or extends a Sync licence of the source
  `refund` until the end of the paid period, and never shortens it. With
  `refund_end` it revokes a `refund` licence that an earlier refund kept. It
  never changes a manual licence an admin granted. It then asks Stripe to cancel and
  refund, and the billing maintenance loop retries until both are done. It
  answers `200` with
  `{refund:{action,amountMinor,currency,alreadyRefunded,refundPending,keepUntil?}}`.
  A payment already covered by an earlier refund from the console answers
  the same with `alreadyRefunded:true`, the action and amount of that refund,
  and changes nothing. A payment that is still marked disputed is refused, and
  Stripe keeps that mark after a dispute closes, so such a payment is refunded
  in the Stripe dashboard. A partly
  refunded payment is refunded for what is left, and `amountMinor` names that.
  The audit entry also holds the time the refund starts from. A later withdrawal of any purchase on the account
  revokes the `refund` licence too. An invoice paid in more than one part
  answers `409 refund_split_payment` and is refunded in the Stripe dashboard. It answers
  `404 billing_subscription_not_found` with no subscription,
  `409 refund_nothing_paid` when the latest invoice paid nothing,
  `409 refund_already_refunded` when Stripe shows it refunded,
  `409 refund_disputed` while it is disputed, `409 refund_wrong_mode` for an
  invoice of the other Stripe mode,
  `409 refund_already_withdrawn` after a withdrawal,
  `409 refund_no_paid_period` for `refund_keep` when the paid period has ended,
  `503 billing_key_refused` when the Stripe key may not read invoices, invoice
  payments or payment intents, and `503 billing_unavailable` when Stripe cannot
  be read, and then nothing is recorded. The admin identity from `GET /v1/admin/auth/me` carries
  `billing:true` when billing is on, so the console shows the action only then.
- `POST /v1/admin/auth/step-up` renews the re-authentication of the caller's
  own admin session. Send both `password` and `code`. The code is a current
  six-digit TOTP value and is rejected if its time step was already used.
  Sign-in and step-up share the same counter, so a code used to sign in cannot
  be reused for step-up. The password is checked first, so a wrong password
  does not use up the code. A request missing either field returns
  `400 invalid_admin_step_up`, and a wrong password or code returns
  `401 invalid_admin_credentials`. The pending action still enforces its role
  permission separately. Success returns the `200` receipt
  `{"stepUpExpiresAt": "...", "windowSeconds": 300}` and writes one
  `admin.step_up` audit entry with the method `password_and_totp` and the code
  counter. The route is rate limited per administrator and per peer.

The API exposes role-checked routes for account support, feature flags,
release metadata, product plans, administrators, aggregated system status and
the append-only audit log. Every mutation writes its audit entry in the same
database transaction as the change. Requests are decoded with a small body
limit and unknown-field rejection, and vault-shaped fields are rejected before
route decoding.

- `GET /v1/admin/overview` returns `{overview}` for a signed-in admin.
  Account counts and the separate `numbers` object require `users:read`.
  Ticket counts and `numbers.days[].newTickets` require `support:read`.
  Only roles that can view Administrators receive `activeAdminSessions`.
  A permitted count can be zero. Other fields are absent. Operations receives
  an empty overview and reads service health separately. `numbers` holds
  counts only, counted as of the database's current time. It covers accounts,
  ready accounts, new accounts in the last 30 days, accounts that signed in
  on the website in the last 30 days, linked desktops, linked desktops seen in
  the last 7 days, Sync vaults, and ready accounts with a live Sync
  licence, judged by the same licence rule as Sync access. A sign-in is a `sign_in` or `password_recovered` activity entry or
  a website session started in that time, which covers the session that email
  verification starts. It also counts linked desktops by platform and by app
  version, after trimming spaces. Only `linux`, `windows` and `macos`, and
  versions shaped like `0.7.0`, are named. Any other value a desktop reports
  is counted as `other`, the smallest known groups past the first seven are
  folded into `other` too, and an empty value stays its own group. `days`
  holds the rows of `sesame_daily_totals` from the Monday on or before the date
  182 days ago. If the numbers cannot be read, the overview answers without
  them and with `numbersUnavailable: true`.
- After the maintenance pass at startup and after each hourly one, on its own
  30 second budget, the server writes one row of `sesame_daily_totals` for the
  UTC day that last ended by the database clock, unless that day already has a
  row. The row is counted the same way as `numbers`, as of the end of that
  day: accounts and vaults created before it ended, ready accounts with a
  Sync licence that was live when it ended, desktops created before it ended
  and not expired then, desktops among those seen in the 7 days before it
  ended or since, sign-ins in the 30 days before it ended, and the new
  accounts and tickets inside the day. Verification and the licence status
  itself are read when the row is written. The row never changes later, and rows older
  than two years are deleted.
- `GET /v1/admin/system/health` returns a typed operational snapshot for
  `system:read`. It reports deployed version and commit, schema and database
  readiness, release pipeline and artifact delivery state, capped email outbox
  pending and failed totals, and the last maintenance result. Dependency waits
	stop after two seconds and return a safe status rather than config values
  or credentials. Each outbox total is capped at 100.
  The optional `mail` section reports test Mail service states, queue depth
  capped at 100, the oldest overdue delivery in seconds, disk usage and
  the shortest certificate lifetime. It excludes addresses and message data.
  A fresh report includes `freshForMs`, the milliseconds left before the
  reading reaches 61 seconds of age. Use elapsed request time to reduce
  this lifetime. The sample timestamp is for display.
  A stale report keeps its sample time and omits the measurements. The
  separate `emailOutbox` counts describe account notifications. A fresh
  `mail.accountOutbox` reports pending and failed notification counts,
  each capped at 100, even when the sender is off. A delay of 60 seconds
  or more sets its status to `degraded`. The response omits the delay
  duration and keeps mailbox health separate.
  Invalid or incomplete notification measurements are omitted.
- `GET /v1/admin/mail/health` returns the live Mail numbers for `system:read`.
  `{configured:false}` means that no collector is set up. Otherwise `current`
  is the last reading, or null before the first one. `problems` lists what
  needs a look: `silent`, `incomplete`, `overdue` from 30 minutes, `disk` from
  85 percent, `backup` when the local
  backup is over 26 hours old and `certificate` under 14 days. A reading
  older than 90 seconds is `silent` and keeps only its time. A number that was
  not measured is absent, never zero. `deletions` counts the mailboxes that
  still wait to be erased. `hours` has at most 30 days of UTC hours with the
  number of readings, the longest queue, the longest delay, the last mailbox
  total and the least free space. An hour without readings is absent.
  `outgoingPause` is `{startedAt,endsAt}` while mail to outside addresses is
  paused for everyone, null when it is not, and absent on a server without
  Mail.
- `GET /v1/admin/system/config` returns the feature-flag document for
  `system:read`.
- `GET /v1/admin/support?status=overdue` requires `support:read`. It matches
  `overview.overdueTickets` and includes active tickets still awaiting a first
  reply more than 24 hours after creation. Reopening keeps the original
  deadline. The list and detail return `slaBreached` for overdue tickets and
  `firstResponseLate` for a first reply after the deadline. A reply exactly
  at the deadline is on time. The active queue sorts by priority, newest
  update and then ID. An active ticket's `queuePosition` appears in its
  detail and in the unfiltered `status=not_closed` queue.
- Opening one user with `GET /v1/admin/users/{id}`, one ticket with
  `GET /v1/admin/support/{id}` or one report with
  `GET /v1/admin/diagnostics/{code}` writes a `user.read`, `ticket.read` or
  `diagnostics.read` audit entry naming the administrator and the target. A
  ticket list without `query` writes a `ticket.list` entry. A user lookup
  writes a `user.search` entry with a `termKey`, and a ticket list with a
  non-empty `query` writes a `ticket.search` entry with the page, the filters
  and a `termKey`. A `termKey` is the first
  32 hex characters of an HMAC-SHA256 of the trimmed lowercase term keyed with
  `SESAME_ADMIN_IP_PEPPER`, and never the term. A search entry is skipped when
  the same administrator wrote one with the same action, term key, page and
  filters in the last minute. Opening a ticket and the report linked to it are two
  requests and write a `ticket.read` and a `diagnostics.read` entry. If the entry cannot be written, the read answers
  `503 admin_read_unavailable` and returns no data.
- `GET /v1/admin/diagnostics/{code}` returns `{report}` for `diagnostics:read`,
  which `super` and `support` hold. The report carries `reportCode`, `tiedBy`
  of `desktop`, `session` or `none`, the tied `accountId` and the `deviceId`
  when there is one, but no email address, `appVersion`,
  `platform`, `syncState`, `droppedLines`, `createdAt`, `expiresAt` and the
  stored `events`. Each event's `crashSite` is a decimal string so a browser
  keeps all 64 bits. An unknown, malformed or expired code returns
  `404 admin_record_not_found`.
- The admin ticket detail carries `diagnosticReportCode` when the ticket is
  linked to a report that has not expired.
- `GET /v1/admin/saved-replies` lists the saved replies for `support:read`.
  `POST /v1/admin/saved-replies` creates one, and
  `PATCH`/`DELETE /v1/admin/saved-replies/{id}` updates or deletes one, for
  `support:manage`. A title is capped at 120 characters and a body at 8,000,
  both must be non-empty, and both pass the secret-shaped-content guard before
  storage. Every mutation writes its audit entry in the same transaction.
  Updates and deletes return `404 admin_record_not_found` for an unknown id.
