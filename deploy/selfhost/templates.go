package selfhostdeploy

import (
	_ "embed"
	"strings"
	"text/template"
)

//go:embed compose.yaml
var composeYAML string

//go:embed compose.mail.yaml.tmpl
var mailComposeYAML string

//go:embed compose.mail-accounts.yaml.tmpl
var mailAccountsYAML string

//go:embed Caddyfile
var caddyfile string

func Compose() string { return composeYAML }

func MailCompose() string { return mailComposeYAML }

func MailAccounts(domain string, smtpLoopback, autoRestart bool) (string, error) {
	t, err := template.New("mail-accounts").Parse(mailAccountsYAML)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	err = t.Execute(&out, struct {
		Domain       string
		SMTPLoopback bool
		AutoRestart  bool
	}{domain, smtpLoopback, autoRestart})
	return out.String(), err
}

func Caddy() string { return caddyfile }
