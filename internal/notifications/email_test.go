package notifications

import (
	"bytes"
	"encoding/base64"
	"errors"
	"html"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"regexp"
	"strings"
	"testing"
	"time"

	"usesesame.app/backend/internal/httpapi"
)

type composedEmail struct {
	header mail.Header
	text   string
	html   string
	raw    string
	images map[string][]byte
}

func readParts(t *testing.T, body io.Reader, boundary string, result *composedEmail) []string {
	t.Helper()
	reader := multipart.NewReader(body, boundary)
	var types []string
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return types
		}
		if err != nil {
			t.Fatalf("next part: %v", err)
		}
		partType, params, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		types = append(types, partType)
		if partType == "multipart/related" {
			inner := readParts(t, part, params["boundary"], result)
			if strings.Join(inner, ",") != "text/html,image/png" {
				t.Fatalf("related parts = %v, want HTML then the mark", inner)
			}
			continue
		}
		bodyBytes, err := io.ReadAll(part)
		if err != nil {
			t.Fatalf("read part: %v", err)
		}
		switch partType {
		case "text/plain":
			result.text = strings.ReplaceAll(string(bodyBytes), "\r\n", "\n")
		case "text/html":
			result.html = strings.ReplaceAll(string(bodyBytes), "\r\n", "\n")
		case "image/png":
			if part.Header.Get("Content-Transfer-Encoding") != "base64" {
				t.Fatalf("image encoding = %q", part.Header.Get("Content-Transfer-Encoding"))
			}
			decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(string(bodyBytes), "\r\n", ""))
			if err != nil {
				t.Fatalf("decode image: %v", err)
			}
			result.images[strings.Trim(part.Header.Get("Content-ID"), "<>")] = decoded
		}
	}
}

func composeForTest(t *testing.T, message httpapi.AccountEmail) composedEmail {
	t.Helper()
	sender, err := NewSMTPForLocalDevelopment("127.0.0.1:2525", "Sesame <accounts@example.invalid>")
	if err != nil {
		t.Fatalf("new SMTP sender: %v", err)
	}
	raw, err := sender.composeAccountEmail(message)
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	parsed, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("parse message: %v", err)
	}
	mediaType, params, err := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/alternative" {
		t.Fatalf("content type = %q, %v, want multipart/alternative", mediaType, err)
	}
	result := composedEmail{header: parsed.Header, raw: string(raw), images: map[string][]byte{}}
	if types := readParts(t, parsed.Body, params["boundary"], &result); strings.Join(types, ",") != "text/plain,multipart/related" {
		t.Fatalf("parts = %v, want text then the related HTML", types)
	}
	return result
}

func linkEmail(kind, url string) httpapi.AccountEmail {
	return httpapi.AccountEmail{Kind: kind, To: "river@example.invalid", ActionURL: url, ExpiresAt: time.Date(2026, 12, 12, 9, 13, 0, 0, time.UTC)}
}

func TestLinkEmailsCarryAButtonTheFullLinkAndTheExpiry(t *testing.T) {
	url := "https://account.example.invalid/verify-email#token=abc123"
	for kind, subject := range map[string]string{
		"verify-email":     "Verify your Sesame account email",
		"recover-password": "Reset your Sesame account password",
		"change-email":     "Confirm your new Sesame account email",
	} {
		email := composeForTest(t, linkEmail(kind, url))
		if got := email.header.Get("Subject"); got != subject {
			t.Fatalf("%s subject = %q, want %q", kind, got, subject)
		}
		if !strings.Contains(email.text, "\n"+url+"\n") {
			t.Fatalf("%s text part does not keep the link on its own line:\n%s", kind, email.text)
		}
		if !strings.Contains(email.html, `href="`+url+`"`) {
			t.Fatalf("%s HTML part has no working link", kind)
		}
		for _, part := range []string{email.text, email.html} {
			if !strings.Contains(part, "This link expires Sat 12 Dec 2026 at 09:13 UTC.") {
				t.Fatalf("%s part does not state the expiry:\n%s", kind, part)
			}
			if !strings.Contains(part, "Sesame never asks for your vault password") {
				t.Fatalf("%s part lost the safety line", kind)
			}
		}
	}
}

func TestEmailsWithoutATokenLinkNeverMentionAnExpiringLink(t *testing.T) {
	messages := []httpapi.AccountEmail{
		{Kind: "security-sign-in", To: "river@example.invalid", Subject: "New Sesame account sign-in", Body: "Someone signed in to your Sesame website account from Chrome on Linux.", ExpiresAt: time.Now().Add(time.Hour)},
		{Kind: "support-receipt", To: "river@example.invalid", Subject: "Sesame received your support request", Body: "Your support request reference is SR-1.", ActionURL: "https://account.example.invalid/support", ExpiresAt: time.Now().Add(time.Hour)},
		{Kind: "billing-refund", To: "river@example.invalid", Subject: "Sesame refunded your Sync payment", Body: "Sesame refunded EUR 10.00.", ExpiresAt: time.Now().Add(time.Hour)},
	}
	for _, message := range messages {
		email := composeForTest(t, message)
		for _, part := range []string{email.text, email.html} {
			if strings.Contains(part, "expires") || strings.Contains(part, "didn't ask for it") || strings.Contains(part, "did not request") {
				t.Fatalf("%s mentions an expiring link it does not have:\n%s", message.Kind, part)
			}
		}
	}
}

func TestSecurityNoticesHaveNoLinkAndSayWhatToDo(t *testing.T) {
	email := composeForTest(t, httpapi.AccountEmail{Kind: "security-sign-in", To: "river@example.invalid", Subject: "New Sesame account sign-in", Body: "Someone signed in to your Sesame website account from Chrome on Linux.", ExpiresAt: time.Now().Add(time.Hour)})
	if strings.Contains(email.html, "<a ") || strings.Contains(email.text, "http") {
		t.Fatalf("security notice carries a link:\n%s", email.html)
	}
	withLink := composeForTest(t, httpapi.AccountEmail{Kind: "security-desktop-linked", To: "river@example.invalid", Subject: "A Sesame desktop was linked", Body: "A desktop named Office was linked.", ActionURL: "https://phish.example.invalid/", ExpiresAt: time.Now().Add(time.Hour)})
	if strings.Contains(withLink.html, "phish.example.invalid") || strings.Contains(withLink.text, "phish.example.invalid") {
		t.Fatalf("a security notice passed its action link through:\n%s", withLink.text)
	}
	namedLikeAdvice := composeForTest(t, httpapi.AccountEmail{Kind: "security-desktop-linked", To: "river@example.invalid", Subject: "A Sesame desktop was linked", Body: "A desktop named PC contact support was linked.", ExpiresAt: time.Now().Add(time.Hour)})
	if !strings.Contains(namedLikeAdvice.text, "If this wasn't you, reset your Sesame account password") {
		t.Fatalf("a device name removed the security advice:\n%s", namedLikeAdvice.text)
	}
	if !strings.Contains(email.text, "If this wasn't you, reset your Sesame account password") {
		t.Fatalf("security notice does not say what to do:\n%s", email.text)
	}
	changedAway := composeForTest(t, httpapi.AccountEmail{Kind: "security-email-changed", To: "old@example.invalid", Subject: "Your Sesame account email changed", Body: "The email address for your Sesame website account was changed away from this address. Other website sessions were revoked.", ExpiresAt: time.Now().Add(time.Hour)})
	if !strings.Contains(changedAway.text, "If you didn't make this change, contact Sesame support.") || strings.Contains(changedAway.text, "reset your Sesame account password") {
		t.Fatalf("the email-changed notice gives the wrong advice:\n%s", changedAway.text)
	}
}

func TestSyncNoticesPointAtSyncInsteadOfThePassword(t *testing.T) {
	for kind, closing := range map[string]string{
		"security-sync-device-added":   "If you don't know this device, remove it from Sync on a device you trust and contact Sesame support.",
		"security-sync-device-removed": "If this wasn't you, contact Sesame support.",
		"security-sync-vault-reset":    "If this wasn't you, contact Sesame support.",
	} {
		email := composeForTest(t, httpapi.AccountEmail{Kind: kind, To: "river@example.invalid", Subject: "Sesame Sync changed", Body: "A fictional Sync change happened.", ExpiresAt: time.Now().Add(time.Hour)})
		for part, want := range map[string]string{email.text: closing, email.html: html.EscapeString(closing)} {
			if !strings.Contains(part, want) || strings.Contains(part, "reset your Sesame account password") {
				t.Fatalf("%s gives the wrong advice:\n%s", kind, part)
			}
		}
	}
	deleted := composeForTest(t, httpapi.AccountEmail{Kind: "security-sync-vault-deleted", To: "river@example.invalid", Subject: "Your synced vault was deleted", Body: "Your synced vault was deleted from the website.", ExpiresAt: time.Now().Add(time.Hour)})
	if !strings.Contains(deleted.text, "If this wasn't you, reset your Sesame account password") {
		t.Fatalf("a website deletion lost the password advice:\n%s", deleted.text)
	}
}

func TestPersonSuppliedTextIsEscapedInTheHTMLPart(t *testing.T) {
	email := composeForTest(t, httpapi.AccountEmail{Kind: "security-desktop-linked", To: "river@example.invalid", Subject: "A Sesame desktop was linked", Body: `A desktop named <img src="https://tracker.example.invalid/x.png"><script>alert(1)</script> was linked.`, ExpiresAt: time.Now().Add(time.Hour)})
	if strings.Contains(email.html, "<script") || strings.Count(email.html, "<img") != 1 {
		t.Fatalf("person-supplied markup reached the HTML part:\n%s", email.html)
	}
	if !strings.Contains(email.html, "&lt;script&gt;") {
		t.Fatalf("person-supplied text was not escaped:\n%s", email.html)
	}
}

func TestAnActionURLThatIsNotAnHTTPAddressIsRefused(t *testing.T) {
	sender, err := NewSMTPForLocalDevelopment("127.0.0.1:2525", "Sesame <accounts@example.invalid>")
	if err != nil {
		t.Fatalf("new SMTP sender: %v", err)
	}
	for _, actionURL := range []string{"javascript:alert(1)", "mailto:river@example.invalid", "//phish.example.invalid/reset", "https:///no-host", "https://:443/reset", "ftp://files.example.invalid/x", "https://river:secret@account.example.invalid/support", "data:text/html,hi"} {
		for _, message := range []httpapi.AccountEmail{
			{Kind: "support-reply", To: "river@example.invalid", Subject: "Sesame support replied to your request", Body: "Sign in to read the reply.", ActionURL: actionURL, ExpiresAt: time.Now().Add(time.Hour)},
			linkEmail("recover-password", actionURL),
		} {
			if raw, err := sender.composeAccountEmail(message); err == nil {
				t.Fatalf("%s email with %q was composed:\n%s", message.Kind, actionURL, raw)
			}
		}
	}
	composeForTest(t, httpapi.AccountEmail{Kind: "support-reply", To: "river@example.invalid", Subject: "Sesame support replied", Body: "Read the reply.", ActionURL: "https://account.example.invalid/support", ExpiresAt: time.Now().Add(time.Hour)})
}

func TestEachMessageHasItsOwnMessageIDOnTheSenderDomain(t *testing.T) {
	first := composeForTest(t, linkEmail("verify-email", "https://account.example.invalid/verify-email#token=abc")).header.Get("Message-ID")
	second := composeForTest(t, linkEmail("verify-email", "https://account.example.invalid/verify-email#token=abc")).header.Get("Message-ID")
	for _, id := range []string{first, second} {
		if !strings.HasPrefix(id, "<") || !strings.HasSuffix(id, "@example.invalid>") || len(id) < len("<@example.invalid>")+32 {
			t.Fatalf("Message-ID = %q, want <random@example.invalid>", id)
		}
	}
	if first == second {
		t.Fatalf("two messages share Message-ID %q", first)
	}
}

func TestTheHTMLPartLoadsNothingRemote(t *testing.T) {
	for _, message := range []httpapi.AccountEmail{
		linkEmail("verify-email", "https://account.example.invalid/verify-email#token=abc"),
		{Kind: "support-reply", To: "river@example.invalid", Subject: "Sesame support replied", Body: "Read the reply.", ActionURL: "https://account.example.invalid/support", ExpiresAt: time.Now().Add(time.Hour)},
	} {
		html := composeForTest(t, message).html
		for _, remote := range []string{"url(", "@import", "<link", "@font-face", "background="} {
			if strings.Contains(html, remote) {
				t.Fatalf("%s HTML part loads something remote through %q", message.Kind, remote)
			}
		}
		sources := regexp.MustCompile(`src="([^"]*)"`).FindAllStringSubmatch(html, -1)
		if len(sources) != 1 || sources[0][1] != "cid:sesame-mark@usesesame.app" {
			t.Fatalf("%s HTML part image sources = %v, want only the inline mark", message.Kind, sources)
		}
	}
}

func TestNoLineExceedsTheSMTPLimitWhateverTheBodyLength(t *testing.T) {
	long := strings.Repeat("A long refund explanation without any break. ", 200)
	email := composeForTest(t, httpapi.AccountEmail{Kind: "billing-refund", To: "river@example.invalid", Subject: "Sesame refunded your Sync payment", Body: long, ExpiresAt: time.Now().Add(time.Hour)})
	for _, line := range strings.Split(email.raw, "\r\n") {
		if len(line) > 998 {
			t.Fatalf("line of %d characters exceeds the SMTP limit", len(line))
		}
	}
	if !strings.Contains(email.text, long) {
		t.Fatal("the long body did not survive encoding")
	}
}

func TestComposeRefusesHeaderBreaksUnknownKindsAndLinkEmailsWithoutALink(t *testing.T) {
	sender, err := NewSMTPForLocalDevelopment("127.0.0.1:2525", "Sesame <accounts@example.invalid>")
	if err != nil {
		t.Fatalf("new SMTP sender: %v", err)
	}
	for name, message := range map[string]httpapi.AccountEmail{
		"recipient break":   {Kind: "security-sign-in", To: "river@example.invalid\r\nBcc: other@example.invalid", Subject: "Hi", Body: "Body."},
		"subject break":     {Kind: "security-sign-in", To: "river@example.invalid", Subject: "Hi\r\nBcc: other@example.invalid", Body: "Body."},
		"body break":        {Kind: "security-sign-in", To: "river@example.invalid", Subject: "Hi", Body: "Body\r\nBcc: other@example.invalid"},
		"body bare newline": {Kind: "security-sign-in", To: "river@example.invalid", Subject: "Hi", Body: "Body\nSecond line"},
		"action URL break":  {Kind: "verify-email", To: "river@example.invalid", ActionURL: "https://example.invalid/\r\nBcc: x"},
		"unknown kind":      {Kind: "mystery", To: "river@example.invalid"},
		"link without link": {Kind: "recover-password", To: "river@example.invalid"},
	} {
		if _, err := sender.composeAccountEmail(message); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

func TestANonASCIISubjectIsEncodedInTheHeader(t *testing.T) {
	email := composeForTest(t, httpapi.AccountEmail{Kind: "billing-refund", To: "river@example.invalid", Subject: "Sesame grąžino mokėjimą", Body: "Body.", ExpiresAt: time.Now().Add(time.Hour)})
	if got := email.header.Get("Subject"); !strings.HasPrefix(got, "=?utf-8?q?") {
		t.Fatalf("raw subject header = %q, want an encoded word", got)
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(email.header.Get("Subject"))
	if err != nil || decoded != "Sesame grąžino mokėjimą" {
		t.Fatalf("decoded subject = %q, %v", decoded, err)
	}
}

func TestTheMarkTravelsInsideTheMessage(t *testing.T) {
	email := composeForTest(t, linkEmail("verify-email", "https://account.example.invalid/verify-email#token=abc"))
	mark, ok := email.images["sesame-mark@usesesame.app"]
	if !ok || !bytes.Equal(mark, markPNG) || !bytes.HasPrefix(mark, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("inline mark missing or changed: %d bytes", len(mark))
	}
	if !strings.Contains(email.html, `<img src="cid:sesame-mark@usesesame.app"`) {
		t.Fatal("the HTML part does not show the inline mark")
	}
}

func TestResetAndEmailChangeLinksSayEveryPasskeyIsRemoved(t *testing.T) {
	for kind, wants := range map[string]bool{"recover-password": true, "change-email": true, "verify-email": false} {
		email := composeForTest(t, linkEmail(kind, "https://account.example.invalid/flow#token=abc123"))
		for _, part := range []string{email.text, email.html} {
			if got := strings.Contains(part, "This removes every passkey on the account"); got != wants {
				t.Fatalf("%s part mentions passkey removal = %v, want %v:\n%s", kind, got, wants, part)
			}
		}
	}
}

func TestAbuseWarningButtonSaysContactSupport(t *testing.T) {
	email := composeForTest(t, httpapi.AccountEmail{Kind: "abuse-warning", To: "river@example.invalid", Subject: "A warning about your Sesame account", Body: "We received reports that your Sesame account sent spam.", ActionURL: "https://account.example.invalid/support", ExpiresAt: time.Now().Add(time.Hour)})
	if !strings.Contains(email.html, "Contact support") || !strings.Contains(email.text, "Contact support") || strings.Contains(email.text, "Open Sesame") {
		t.Fatalf("warning email button:\n%s", email.text)
	}
}

func TestANoticeToEveryoneKeepsItsParagraphs(t *testing.T) {
	email := composeForTest(t, httpapi.AccountEmail{Kind: "service-change", To: "river@example.invalid", Subject: "The Sesame terms change", Body: "First paragraph.\n\nSecond paragraph.", ExpiresAt: time.Now().Add(time.Hour)})
	if got := strings.Count(email.html, `<p class="text"`); got != 2 || !strings.Contains(email.text, "First paragraph.\n\nSecond paragraph.") {
		t.Fatalf("paragraphs = %d:\n%s", got, email.text)
	}
}

func TestDSADecisionAndStatementOfReasonsEmailsComposeAndEscapeHTML(t *testing.T) {
	sender, err := NewSMTPForLocalDevelopment("127.0.0.1:2525", "Sesame <accounts@example.invalid>")
	if err != nil {
		t.Fatalf("new SMTP sender: %v", err)
	}
	for _, kind := range []string{"abuse-decision", "statement-of-reasons"} {
		t.Run(kind, func(t *testing.T) {
			email := composeForTest(t, httpapi.AccountEmail{
				Kind:      kind,
				To:        "river@example.invalid",
				Subject:   "Sesame notice for <script>alert(1)</script>",
				Body:      "First summary sentence.\n\nReviewed without automated decision-making. Facts: <img src=x onerror=alert(1)> & RRT redress.\n\nContact Sesame support.",
				ActionURL: "https://account.example.invalid/support",
				ExpiresAt: time.Now().Add(time.Hour),
			})
			if !strings.Contains(email.html, "Contact support") || !strings.Contains(email.text, "Contact support") {
				t.Fatalf("%s missing Contact support button:\n%s", kind, email.text)
			}
			if got := strings.Count(email.html, `<p class="text"`); got != 3 {
				t.Fatalf("%s HTML paragraphs = %d, want 3:\n%s", kind, got, email.html)
			}
			if !strings.Contains(email.html, `mso-hide:all;">First summary sentence.</div>`) {
				t.Fatalf("%s HTML preheader should hold only the first paragraph:\n%s", kind, email.html)
			}
			if !strings.Contains(email.text, "First summary sentence.\n\nReviewed without automated decision-making.") {
				t.Fatalf("%s plain text missing paragraph break:\n%s", kind, email.text)
			}
			if strings.Contains(email.html, "<script>") || strings.Contains(email.html, "<img src=x") {
				t.Fatalf("%s left raw HTML unescaped:\n%s", kind, email.html)
			}
			if !strings.Contains(email.html, "&lt;img src=x onerror=alert(1)&gt; &amp; RRT redress.") {
				t.Fatalf("%s missing escaped body:\n%s", kind, email.html)
			}
			if _, err := sender.composeAccountEmail(httpapi.AccountEmail{
				Kind: kind, To: "river@example.invalid", Subject: "Hi", Body: "Line1\r\nBcc: evil@example.invalid",
			}); err == nil {
				t.Fatalf("%s accepted CR in body", kind)
			}
		})
	}
}

func TestARecoveryCodeNoticeSaysToMakeANewCode(t *testing.T) {
	email := composeForTest(t, httpapi.AccountEmail{Kind: "security-recovery-code", To: "river@example.invalid", Subject: "Your Sesame recovery code changed", Body: "A new recovery code was made for your Sesame account, and the old one no longer works.", ExpiresAt: time.Now().Add(time.Hour)})
	closing := "If this wasn't you, make a new recovery code, change your Sesame account password and contact support."
	for part, want := range map[string]string{email.text: closing, email.html: html.EscapeString(closing)} {
		if !strings.Contains(part, want) {
			t.Fatalf("the recovery code notice gives the wrong advice:\n%s", part)
		}
	}
	username := composeForTest(t, httpapi.AccountEmail{Kind: "security-username", To: "river@example.invalid", Subject: "Your Sesame username", Body: "Your Sesame account now signs in with a username instead of this email address.", ExpiresAt: time.Now().Add(time.Hour)})
	if !strings.Contains(username.text, "If this wasn't you, reset your Sesame account password") {
		t.Fatalf("the username notice does not say what to do:\n%s", username.text)
	}
}
