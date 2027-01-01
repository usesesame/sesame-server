package notifications

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"usesesame.app/backend/internal/httpapi"
)

const (
	safetyLine    = "Sesame never asks for your vault password, recovery kit, TOTP seeds or backup codes."
	markContentID = "sesame-mark@usesesame.app"

	queuedLineBreak = " \u2028"
)

//go:embed sesame-mark.png
var markPNG []byte

type emailContent struct {
	Subject     string
	Heading     string
	Paragraphs  []string
	ActionLabel string
	ActionURL   string
	Expiry      string
	Closing     string
	Safety      string
	MarkID      string
}

type linkCopy struct {
	subject string
	heading string
	purpose string
	label   string
}

var linkKinds = map[string]linkCopy{
	"verify-email": {
		subject: "Verify your Sesame account email",
		heading: "Verify your email",
		purpose: "Confirm this address to finish setting up your Sesame account.",
		label:   "Verify email",
	},
	"recover-password": {
		subject: "Reset your Sesame account password",
		heading: "Reset your password",
		purpose: "Choose a new password for your Sesame website account. This removes every passkey on the account, and your vault's master password stays the same.",
		label:   "Choose a new password",
	},
	"change-email": {
		subject: "Confirm your new Sesame account email",
		heading: "Confirm your new email",
		purpose: "Confirm this address to move your Sesame website account to it. This removes every passkey on the account.",
		label:   "Confirm email",
	},
}

var actionLabels = map[string]string{
	"abuse-decision":       "Contact support",
	"abuse-warning":        "Contact support",
	"statement-of-reasons": "Contact support",
	"support-receipt":      "Open support",
	"support-reply":        "Read the reply",
	"support-staff-notify": "Open the admin console",
}

func isMultiParagraphKind(kind string) bool {
	return kind == "abuse-decision" || kind == "statement-of-reasons" || kind == "service-change"
}

func splitEmailParagraphs(body string) []string {
	parts := strings.Split(body, "\n\n")
	paragraphs := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			paragraphs = append(paragraphs, trimmed)
		}
	}
	if len(paragraphs) == 0 {
		return []string{body}
	}
	return paragraphs
}

func safeActionURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Hostname() != "" && parsed.User == nil
}

func emailContentFor(message httpapi.AccountEmail) (emailContent, error) {
	if message.ActionURL != "" && !safeActionURL(message.ActionURL) {
		return emailContent{}, errors.New("account email link must be an http or https address")
	}
	content := emailContent{Safety: safetyLine, MarkID: markContentID}
	if message.Subject != "" && message.Body != "" {
		content.Subject = message.Subject
		content.Heading = message.Subject
		if isMultiParagraphKind(message.Kind) {
			content.Paragraphs = splitEmailParagraphs(message.Body)
		} else {
			content.Paragraphs = []string{message.Body}
		}
		if strings.HasPrefix(message.Kind, "security-") {
			content.Closing = securityClosing(message.Kind)
			return content, nil
		}
		if message.ActionURL != "" {
			content.ActionURL = message.ActionURL
			content.ActionLabel = actionLabels[message.Kind]
			if content.ActionLabel == "" {
				content.ActionLabel = "Open Sesame"
			}
		}
		return content, nil
	}
	link, ok := linkKinds[message.Kind]
	if !ok {
		return emailContent{}, errors.New("unsupported account email kind")
	}
	if message.ActionURL == "" {
		return emailContent{}, errors.New("account email link is missing")
	}
	content.Subject = link.subject
	content.Heading = link.heading
	content.Paragraphs = []string{link.purpose}
	content.ActionLabel = link.label
	content.ActionURL = message.ActionURL
	content.Expiry = "This link expires " + message.ExpiresAt.UTC().Format("Mon 2 Jan 2006 at 15:04 MST") + ". If you didn't ask for it, ignore this email."
	return content, nil
}

func securityClosing(kind string) string {
	switch kind {
	case "security-email-changed", "security-two-step-on", "security-passkey-only":
		return "If you didn't make this change, contact Sesame support."
	case "security-sync-device-added":
		return "If you don't know this device, remove it from Sync on a device you trust and contact Sesame support."
	case "security-sync-device-removed", "security-sync-vault-reset":
		return "If this wasn't you, contact Sesame support."
	case "security-recovery-code":
		return "If this wasn't you, make a new recovery code, change your Sesame account password and contact support."
	}
	return "If this wasn't you, reset your Sesame account password and contact support."
}

func (content emailContent) plainText() string {
	var text strings.Builder
	text.WriteString(content.Heading + "\n\n")
	for _, paragraph := range content.Paragraphs {
		text.WriteString(paragraph + "\n\n")
	}
	if content.ActionURL != "" {
		text.WriteString(content.ActionLabel + ":\n" + content.ActionURL + "\n\n")
	}
	if content.Expiry != "" {
		text.WriteString(content.Expiry + "\n\n")
	}
	if content.Closing != "" {
		text.WriteString(content.Closing + "\n\n")
	}
	text.WriteString(content.Safety + "\n")
	return text.String()
}

var emailHTML = htmltemplate.Must(htmltemplate.New("email").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light dark">
<meta name="supported-color-schemes" content="light dark">
<title>{{.Subject}}</title>
<style>
body { margin: 0; padding: 0; }
a.button-link:hover { background: #38543f !important; }
@media (prefers-color-scheme: dark) {
  .page { background: #131210 !important; }
  .card { background: #201f1a !important; border-color: #2a2923 !important; }
  .wordmark, .heading { color: #e9efe1 !important; }
  .text { color: #d2dac8 !important; }
  .muted { color: #9aa595 !important; }
  .rule { border-color: #2e2d27 !important; }
  .link { color: #83bd90 !important; }
  .button-cell, a.button-link { background: #3d6a4b !important; color: #f1f7ec !important; }
}
@media (max-width: 480px) {
  .card { padding: 28px 22px !important; }
  .heading { font-size: 24px !important; }
}
</style>
</head>
<body class="page" style="margin:0;padding:0;background:#f6f4ee;">
<div style="display:none;max-height:0;overflow:hidden;mso-hide:all;">{{index .Paragraphs 0}}</div>
<table role="presentation" class="page" width="100%" cellpadding="0" cellspacing="0" border="0" style="background:#f6f4ee;">
<tr><td align="center" style="padding:40px 16px 48px;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width:520px;">
<tr><td style="padding:0 4px 20px;">
<table role="presentation" cellpadding="0" cellspacing="0" border="0"><tr>
<td style="padding-right:10px;vertical-align:middle;"><img src="cid:{{.MarkID}}" width="28" height="28" alt="" style="display:block;border:0;outline:none;"></td>
<td class="wordmark" style="vertical-align:middle;font-family:'Iowan Old Style','Palatino Linotype',Palatino,Georgia,serif;font-size:20px;line-height:1;letter-spacing:-0.02em;color:#273329;">Sesame</td>
</tr></table>
</td></tr>
<tr><td class="card" style="background:#fffefa;border:1px solid #ece9df;border-radius:18px;padding:32px;box-shadow:0 1px 2px rgba(45,55,45,0.05),0 8px 24px rgba(45,55,45,0.06);font-family:-apple-system,'Segoe UI',Helvetica,Arial,sans-serif;">
<h1 class="heading" style="margin:0 0 10px;font-family:'Iowan Old Style','Palatino Linotype',Palatino,Georgia,serif;font-size:26px;font-weight:400;line-height:1.2;letter-spacing:-0.01em;color:#273329;">{{.Heading}}</h1>
{{range .Paragraphs}}<p class="text" style="margin:0 0 16px;font-size:15px;line-height:1.6;color:#334136;">{{.}}</p>
{{end}}{{if .ActionURL}}<table role="presentation" cellpadding="0" cellspacing="0" border="0" style="margin:24px 0;">
<tr><td class="button-cell" style="background:#2e4735;border-radius:10px;"><a class="button-link" href="{{.ActionURL}}" style="display:inline-block;padding:13px 22px;border-radius:10px;background:#2e4735;color:#fffdf6;font-size:15px;font-weight:600;line-height:1.2;text-decoration:none;">{{.ActionLabel}}</a></td></tr>
</table>
<p class="muted" style="margin:0 0 16px;font-size:13px;line-height:1.55;color:#5d695e;">Or paste this link into your browser:<br><a class="link" href="{{.ActionURL}}" style="color:#3e6047;word-break:break-all;">{{.ActionURL}}</a></p>
{{end}}{{if .Expiry}}<p class="muted" style="margin:0;font-size:13px;line-height:1.55;color:#5d695e;">{{.Expiry}}</p>
{{end}}{{if .Closing}}<p class="text rule" style="margin:8px 0 0;padding-top:18px;border-top:1px solid #ece9df;font-size:14px;line-height:1.6;color:#334136;">{{.Closing}}</p>
{{end}}</td></tr>
<tr><td class="muted" style="padding:20px 4px 0;font-family:-apple-system,'Segoe UI',Helvetica,Arial,sans-serif;font-size:12px;line-height:1.6;color:#5d695e;">{{.Safety}}</td></tr>
</table>
</td></tr>
</table>
</body>
</html>
`))

func (content emailContent) html() (string, error) {
	var out bytes.Buffer
	if err := emailHTML.Execute(&out, content); err != nil {
		return "", err
	}
	return out.String(), nil
}

func writeQuotedPrintable(parts *multipart.Writer, contentType, text string) error {
	header := textproto.MIMEHeader{}
	header.Set("Content-Type", contentType)
	header.Set("Content-Transfer-Encoding", "quoted-printable")
	writer, err := parts.CreatePart(header)
	if err != nil {
		return err
	}
	encoder := quotedprintable.NewWriter(writer)
	if _, err := encoder.Write([]byte(text)); err != nil {
		return err
	}
	return encoder.Close()
}

func relatedHTML(htmlBody string) (string, []byte, error) {
	var body bytes.Buffer
	parts := multipart.NewWriter(&body)
	if err := writeQuotedPrintable(parts, "text/html; charset=UTF-8", htmlBody); err != nil {
		return "", nil, err
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Type", "image/png")
	header.Set("Content-Transfer-Encoding", "base64")
	header.Set("Content-ID", "<"+markContentID+">")
	header.Set("Content-Disposition", `inline; filename="sesame.png"`)
	writer, err := parts.CreatePart(header)
	if err != nil {
		return "", nil, err
	}
	encoded := base64.StdEncoding.EncodeToString(markPNG)
	for len(encoded) > 76 {
		if _, err := io.WriteString(writer, encoded[:76]+"\r\n"); err != nil {
			return "", nil, err
		}
		encoded = encoded[76:]
	}
	if _, err := io.WriteString(writer, encoded+"\r\n"); err != nil {
		return "", nil, err
	}
	if err := parts.Close(); err != nil {
		return "", nil, err
	}
	return parts.Boundary(), body.Bytes(), nil
}

func newMessageID(senderAddress string) (string, error) {
	domain := "localhost"
	if at := strings.LastIndex(senderAddress, "@"); at >= 0 && at < len(senderAddress)-1 {
		domain = senderAddress[at+1:]
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return "<" + hex.EncodeToString(random) + "@" + domain + ">", nil
}

func composeMIME(from, senderAddress, to string, content emailContent, now time.Time) ([]byte, error) {
	messageID, err := newMessageID(senderAddress)
	if err != nil {
		return nil, err
	}
	htmlBody, err := content.html()
	if err != nil {
		return nil, err
	}
	relatedBoundary, related, err := relatedHTML(htmlBody)
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	parts := multipart.NewWriter(&body)
	if err := writeQuotedPrintable(parts, "text/plain; charset=UTF-8", content.plainText()); err != nil {
		return nil, err
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Type", fmt.Sprintf(`multipart/related; type="text/html"; boundary=%q`, relatedBoundary))
	writer, err := parts.CreatePart(header)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(related); err != nil {
		return nil, err
	}
	if err := parts.Close(); err != nil {
		return nil, err
	}
	head := "From: " + from + "\r\n" +
		"To: " + to + "\r\n" +
		"Subject: " + mime.QEncoding.Encode("utf-8", content.Subject) + "\r\n" +
		"Date: " + now.UTC().Format(time.RFC1123Z) + "\r\n" +
		"Message-ID: " + messageID + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		fmt.Sprintf("Content-Type: multipart/alternative; boundary=%q\r\n\r\n", parts.Boundary())
	return append([]byte(head), body.Bytes()...), nil
}
