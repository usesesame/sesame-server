package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/admin"
	"usesesame.app/backend/internal/names"
)

var (
	errUsage    = errors.New("usage: sesame-mailctl invite | pending [page] | revoke <reference> | sign-out <username>")
	errConfig   = errors.New("run this command inside the local Mail API with invitation registration enabled")
	errSchema   = errors.New("run the Mail migration before managing access")
	errDatabase = errors.New("the Mail database is unavailable")
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err := run(ctx, os.Args[1:], os.Getenv, os.Stdout)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type command struct {
	action string
	target string
	page   int
}

func parse(args []string) (command, error) {
	if len(args) == 1 && (args[0] == "invite" || args[0] == "pending") {
		return command{action: args[0], page: 1}, nil
	}
	if len(args) != 2 {
		return command{}, errUsage
	}
	value := args[1]
	switch args[0] {
	case "pending":
		page, err := strconv.Atoi(value)
		if err == nil && page > 0 && page <= 1_000_000 {
			return command{action: "pending", page: page}, nil
		}
	case "revoke":
		if len(value) == 64 && value == strings.ToLower(value) {
			if _, err := hex.DecodeString(value); err == nil {
				return command{action: "revoke", target: value}, nil
			}
		}
	case "sign-out":
		if name, err := names.Normalize(value); err == nil {
			return command{action: "sign-out", target: name}, nil
		}
	}
	return command{}, errUsage
}

func run(ctx context.Context, args []string, getenv func(string) string, out io.Writer) error {
	cmd, err := parse(args)
	if err != nil {
		return err
	}
	domain := getenv("SESAME_MAIL_PRIMARY_DOMAIN")
	origin := getenv("SESAME_WEB_ORIGIN")
	portal, err := url.Parse(origin)
	if err != nil || domain == "" || origin != "https://account."+domain+":8443" ||
		portal.Hostname() != "account."+domain || portal.User != nil ||
		getenv("SESAME_DEPLOYMENT_PROFILE") != "operator" || getenv("SESAME_REGISTRATION_MODE") != "invite" ||
		getenv("SESAME_ADMIN_ORIGIN") != "" || getenv("SESAME_ADMIN_ENCRYPTION_KEY") != "" {
		return errConfig
	}

	store, err := accounts.OpenService(ctx, getenv("DATABASE_URL"))
	if err != nil {
		return errDatabase
	}
	defer store.Close()
	pending, err := store.PendingMigrations(ctx)
	if err != nil {
		return errDatabase
	}
	if len(pending) > 0 {
		return errSchema
	}
	return cmd.execute(ctx, admin.NewMailOperator(store.DB()), origin, out)
}

func (cmd command) execute(ctx context.Context, op *admin.MailOperator, origin string, out io.Writer) error {
	switch cmd.action {
	case "invite":
		code, err := op.Invite(ctx)
		if err != nil {
			return errors.New("could not create the invitation")
		}
		ref := admin.InviteReference(admin.HashToken(code))
		if _, err := fmt.Fprintf(out, "%s\n%s/register?invite=%s\n", ref, origin, url.QueryEscape(code)); err != nil {
			return errors.New("the invitation was created but could not be printed. Check pending invitations")
		}
	case "pending":
		items, more, err := op.Pending(ctx, cmd.page)
		if err != nil {
			return errors.New("could not list pending invitations")
		}
		for _, item := range items {
			if _, err := fmt.Fprintf(out, "%s\t%s\n", item.ID, item.ExpiresAt.UTC().Format(time.RFC3339)); err != nil {
				return errors.New("could not print pending invitations")
			}
		}
		if more {
			_, err = fmt.Fprintf(out, "Next page: pending %d\n", cmd.page+1)
		}
		return err
	case "revoke":
		if err := op.Revoke(ctx, cmd.target); errors.Is(err, admin.ErrNotFound) {
			return errors.New("no pending invitation has that reference")
		} else if err != nil {
			return errors.New("could not revoke the invitation")
		}
	case "sign-out":
		if err := op.SignOut(ctx, cmd.target); errors.Is(err, admin.ErrNotFound) {
			return errors.New("no account has that username")
		} else if err != nil {
			return errors.New("could not sign out the account")
		}
	default:
		return errUsage
	}
	return nil
}
