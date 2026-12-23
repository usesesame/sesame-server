package install

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMailRequiresCaddyAndDistinctHosts(t *testing.T) {
	for _, options := range []Options{localOptions(t), tailscaleOptions(t)} {
		options.MailDomain = "example.org"
		assertMailRefused(t, options)
	}
	for _, domain := range []string{
		"localhost", "127.0.0.1", "example.test", "Example.org", "example.org.", "https://example.org",
		"example.org:8080", "example..org", "example.org\nservices:", "example.${DOMAIN}", " example.org",
		strings.Repeat("a", 64) + ".org", strings.Repeat(strings.Repeat("a", 61)+".", 4) + "org",
	} {
		options := caddyOptions(t)
		options.MailDomain = domain
		assertMailRefused(t, options)
	}
	for _, prefix := range []string{"", "mail.", "api.", "account.", "mx1."} {
		options := caddyOptions(t)
		options.MailDomain = "example.org"
		options.Host = prefix + options.MailDomain
		assertMailRefused(t, options)
	}
}

func assertMailRefused(t *testing.T, options Options) {
	t.Helper()
	_, err := Generate(context.Background(), options)
	if err == nil || !strings.Contains(err.Error(), "mail") || strings.Contains(err.Error(), options.MailDomain) {
		t.Fatalf("unexpected result for %q and %q: %v", options.Host, options.MailDomain, err)
	}
	assertDirectoryAbsent(t, options.Directory)
}

func TestMailOverlayPublication(t *testing.T) {
	options := caddyOptions(t)
	base := caddyOptions(t)
	basePlan, err := Generate(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	options.MailDomain = "example.org"
	other := options
	other.MailDomain = "example.net"
	contended := false
	g := generator{hook: func(step string) error {
		if step == "sync-file:compose.mail.yaml" {
			contended = true
			if _, err := Generate(context.Background(), other); err == nil {
				t.Fatal("second install took over an unfinished plan")
			}
		}
		return nil
	}}
	plan, err := g.generate(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if !contended {
		t.Fatal("the Mail overlay was never written")
	}
	assertPlan(t, options, plan, []string{composeName, envName, caddyfileName, caddyEnvName, "compose.mail.yaml", "compose.mail-accounts.yaml"})
	assertPlanJSON(t, options.Directory)
	assertModes(t, options.Directory)
	assertPrerequisites(t, plan, []string{"docker", "port_8787", "subnet", "dns", "tls", "mail_web"})
	if !strings.Contains(plan.Prerequisites[len(plan.Prerequisites)-1].Message, "local delivery") {
		t.Fatal("the plan must describe local delivery")
	}
	for _, file := range basePlan.Files {
		assertFileEquals(t, filepath.Join(options.Directory, file.Path), string(mustRead(t, filepath.Join(base.Directory, file.Path))))
	}
	before := snapshot(t, options.Directory)
	if _, err := Generate(context.Background(), other); err == nil || !reflect.DeepEqual(before, snapshot(t, options.Directory)) {
		t.Fatal("replaying the install changed the first plan")
	}
}

func TestMailOverlayFailureCleansUp(t *testing.T) {
	for _, name := range []string{"compose.mail.yaml", "compose.mail-accounts.yaml"} {
		t.Run(name, func(t *testing.T) {
			testInterruptedMailWrite(t, name)
		})
	}
}

func testInterruptedMailWrite(t *testing.T, name string) {
	options := caddyOptions(t)
	options.MailDomain = "example.org"
	failure := errors.New("interrupted Mail write")
	g := generator{hook: func(step string) error {
		if step == "sync-file:"+name {
			return failure
		}
		return nil
	}}
	if _, err := g.generate(context.Background(), options); !errors.Is(err, failure) {
		t.Fatalf("expected interruption, got %v", err)
	}
	assertDirectoryAbsent(t, options.Directory)
}

func TestMailSMTPNeedsExplicitOptIn(t *testing.T) {
	for _, options := range []Options{localOptions(t), tailscaleOptions(t), caddyOptions(t)} {
		options.MailSMTPLoopback = true
		if _, err := Generate(context.Background(), options); err == nil || !strings.Contains(err.Error(), "--mail-domain") {
			t.Fatal("SMTP requires Mail")
		}
		assertDirectoryAbsent(t, options.Directory)
	}
	for _, enabled := range []bool{false, true} {
		options := caddyOptions(t)
		options.MailDomain = "example.org"
		options.MailSMTPLoopback = enabled
		plan, err := Generate(context.Background(), options)
		if err != nil {
			t.Fatal(err)
		}
		data := string(mustRead(t, filepath.Join(options.Directory, "compose.mail-accounts.yaml")))
		for _, marker := range []string{"mail-smtp:", "127.0.0.1:2525:2525", "--smtp-loopback", "mail-ingress:"} {
			if strings.Contains(data, marker) != enabled {
				t.Fatalf("unexpected %q with SMTP enabled = %v", marker, enabled)
			}
		}
		if (plan.Prerequisites[len(plan.Prerequisites)-1].ID == "mail_smtp") != enabled {
			t.Fatal("SMTP prerequisite disagrees with installation")
		}
	}
}
