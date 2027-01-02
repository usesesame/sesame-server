package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/mail"
	"net/url"
	"os"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	adminstore "usesesame.app/backend/internal/admin"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "notify-all" {
		if err := runNotifyAll(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			slog.Error("could not write to every account", "error", err)
			os.Exit(1)
		}
		return
	}
	leaveOut := len(os.Args) == 3 && os.Args[2] == leaveOutUnreadable
	if len(os.Args) >= 2 && os.Args[1] == "open-stored-text" && (len(os.Args) == 2 || leaveOut) {
		if err := openStoredText(os.Stdin, os.Stdout, os.Stderr, os.Getenv("SESAME_ADMIN_ENCRYPTION_KEY"), leaveOut); err != nil {
			slog.Error("could not open the stored text", "error", err)
			os.Exit(1)
		}
		return
	}
	inviteWithoutEmail := len(os.Args) == 2 && os.Args[1] == "invite"
	if !inviteWithoutEmail && (len(os.Args) != 3 || (os.Args[1] != "bootstrap" && os.Args[1] != "reset" && os.Args[1] != "invite")) {
		fmt.Fprintln(os.Stderr, "usage: adminctl <bootstrap|reset> <email>, adminctl invite [email], adminctl open-stored-text ["+leaveOutUnreadable+"], or "+notifyAllUsage)
		os.Exit(2)
	}
	email := ""
	if !inviteWithoutEmail {
		email = strings.ToLower(strings.TrimSpace(os.Args[2]))
		parsedEmail, err := mail.ParseAddress(email)
		if err != nil || parsedEmail.Address != email {
			slog.Error("invalid email")
			os.Exit(2)
		}
	}
	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	keyValue := strings.TrimSpace(os.Getenv("SESAME_ADMIN_ENCRYPTION_KEY"))
	adminOrigin := strings.TrimSuffix(strings.TrimSpace(os.Getenv("SESAME_ADMIN_ORIGIN")), "/")
	if databaseURL == "" || keyValue == "" || adminOrigin == "" {
		slog.Error("DATABASE_URL, SESAME_ADMIN_ENCRYPTION_KEY, and SESAME_ADMIN_ORIGIN are required")
		os.Exit(1)
	}
	key, err := adminstore.ParseEncryptionKey(keyValue)
	if err != nil {
		slog.Error("invalid admin encryption key", "error", err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	accountStore, err := accounts.OpenWithoutMigrate(ctx, databaseURL)
	if err != nil {
		slog.Error("could not open the account database", "error", err)
		os.Exit(1)
	}
	pendingMigrations, err := accountStore.PendingMigrations(ctx)
	if err != nil {
		_ = accountStore.Close()
		slog.Error("could not verify the account database schema", "error", err)
		os.Exit(1)
	}
	if len(pendingMigrations) > 0 {
		_ = accountStore.Close()
		slog.Error("the account database schema is not current",
			"pending", strings.Join(pendingMigrations, ", "),
			"fix", "run the migrate job for this release first")
		os.Exit(1)
	}
	_ = accountStore.Close()
	store, err := adminstore.Open(ctx, databaseURL, key)
	if err != nil {
		slog.Error("could not open admin database", "error", err)
		os.Exit(1)
	}
	defer store.Close()
	followAddressSetting(store)
	var token string
	if os.Args[1] == "invite" {
		webOrigin := strings.TrimSuffix(strings.TrimSpace(os.Getenv("SESAME_WEB_ORIGIN")), "/")
		if webOrigin == "" {
			slog.Error("SESAME_WEB_ORIGIN is required to print the registration link")
			os.Exit(1)
		}
		admins, err := store.Admins(ctx)
		if err != nil {
			slog.Error("could not read administrators", "error", err)
			os.Exit(1)
		}
		if len(admins) == 0 {
			slog.Error("no administrator exists; run adminctl bootstrap first")
			os.Exit(1)
		}
		token, err := store.CreateBetaInvite(ctx, admins[0], email, time.Now().UTC().Add(24*time.Hour), "")
		if err != nil {
			slog.Error("could not create the invitation", "error", err)
			os.Exit(1)
		}
		fmt.Printf("Open this one-time registration link within 24 hours:\n%s/register?invite=%s\n", webOrigin, url.QueryEscape(token))
		return
	}
	if os.Args[1] == "bootstrap" {
		token, err = store.BootstrapSuper(ctx, email, time.Now().UTC().Add(time.Hour))
	} else {
		if readable, checkErr := store.SecretReadable(ctx, email); checkErr == nil && !readable {
			fmt.Fprintln(os.Stderr, "Warning: this account's MFA secret does not decrypt with the configured")
			fmt.Fprintln(os.Stderr, "SESAME_ADMIN_ENCRYPTION_KEY. That, not a forgotten password, is why sign-in")
			fmt.Fprintln(os.Stderr, "was failing. Resetting now re-encrypts under the current key; if the key is")
			fmt.Fprintln(os.Stderr, "not the one the API runs with, the lockout will come back.")
		}
		token, err = store.ResetSetup(ctx, email, time.Now().UTC().Add(time.Hour))
	}
	if err != nil {
		slog.Error("could not prepare admin setup", "error", err)
		os.Exit(1)
	}
	fmt.Printf("Open this one-time setup link within one hour:\n%s/setup?token=%s\n", adminOrigin, url.QueryEscape(token))
}

func followAddressSetting(store *adminstore.Store) {
	if strings.TrimSpace(os.Getenv("SESAME_ENCRYPT_ADDRESSES")) == "on" {
		store.TextSealer().SealAddresses()
	}
}
