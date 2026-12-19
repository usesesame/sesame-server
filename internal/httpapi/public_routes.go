package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"strings"

	"usesesame.app/backend/internal/accounts"
	"usesesame.app/backend/internal/product"
)

const securityUpdated = "2026-07-13"

func (a *api) livez(response http.ResponseWriter, request *http.Request) {
	writeJSON(response, http.StatusOK, map[string]any{"status": "ok", "service": "sesame-api", "version": a.config.Version, "commit": a.config.Commit})
}

func (a *api) readyz(response http.ResponseWriter, request *http.Request) {
	accountStore := "unconfigured"
	if a.config.Accounts != nil {
		if err := a.config.Accounts.Ping(request.Context()); err != nil {
			writeJSON(response, http.StatusServiceUnavailable, map[string]any{"status": "not_ready", "service": "sesame-api", "version": a.config.Version, "commit": a.config.Commit, "accounts": "unavailable"})
			return
		}
		accountStore = "ready"
	}
	writeJSON(response, http.StatusOK, map[string]any{"status": "ok", "service": "sesame-api", "version": a.config.Version, "commit": a.config.Commit, "accounts": accountStore})
}

func (a *api) productStatus(response http.ResponseWriter, request *http.Request) {
	if !a.projectProfile() {
		writeJSON(response, http.StatusOK, map[string]any{
			"webSignInAvailable":         a.config.Accounts != nil,
			"desktopConnectionAvailable": hasDesktopStore(a.config.Accounts),
			"registrationMode":           a.runtimeRegistrationMode(request.Context()),
			"cloudSyncAvailable":         a.syncEnabled(request.Context()),
			"updated":                    securityUpdated,
		})
		return
	}
	registrationMode := a.runtimeRegistrationMode(request.Context())
	publicDownload := a.runtimeFlagBool(request.Context(), "public_download", false)
	// Every other field here is read from runtime state, so the phase is too.
	// A literal would keep announcing an invite-only beta to the website long
	// after the download gate was opened.
	phase := "private-beta-foundation"
	accountPurposes := []string{"beta access", "signed downloads", "licences", "connected-device management"}
	if publicDownload {
		phase = "public-beta"
		accountPurposes = []string{"signed downloads", "licences", "connected-device management"}
	}
	writeJSON(response, http.StatusOK, map[string]any{
		"phase":                      phase,
		"platforms":                  []string{"windows", "linux"},
		"accountRequired":            false,
		"webSignInAvailable":         a.config.Accounts != nil,
		"desktopConnectionAvailable": hasDesktopStore(a.config.Accounts),
		"registrationMode":           registrationMode,
		"accountPurposes":            accountPurposes,
		"cloudSyncAvailable":         a.syncEnabled(request.Context()),
		"publicDownload":             publicDownload,
		"updated":                    securityUpdated,
	})
}

func (a *api) plans(response http.ResponseWriter, request *http.Request) {
	if !a.projectProfile() {
		writeJSON(response, http.StatusOK, map[string]any{"plans": []any{}})
		return
	}
	if a.config.Admin != nil {
		if plans, err := a.config.Admin.Plans(request.Context()); err == nil {
			writeJSON(response, http.StatusOK, map[string]any{"plans": plans})
			return
		}
	}
	writeJSON(response, http.StatusOK, map[string]any{"plans": product.Plans()})
}

func (a *api) latestRelease(response http.ResponseWriter, request *http.Request) {
	if !a.requireProjectArtifacts(response) {
		return
	}
	platform := request.URL.Query().Get("platform")
	if platform == "" {
		platform = "windows"
	}
	if platform != "windows" && platform != "linux" {
		writeError(response, http.StatusBadRequest, "unsupported_platform", "This platform has no Sesame release channel.")
		return
	}
	if a.config.Admin != nil && a.runtimeFlagBool(request.Context(), "public_download", false) {
		if release, err := a.config.Admin.LatestPublishedRelease(request.Context(), platform); err == nil {
			message := "This build is verified with Sigstore and carries no updater signature."
			if release.Signature != "" {
				message = "This build has a verified Tauri updater signature."
			}
			supported := []string{}
			if platform == "windows" {
				supported = splitPublicList(release.SupportedWindows)
			}
			artifacts := make([]map[string]any, 0, len(release.Artifacts))
			for _, artifact := range release.Artifacts {
				artifacts = append(artifacts, map[string]any{
					"name": artifactName(artifact.URL), "format": artifact.Format,
					"url": artifact.URL, "sha256": artifact.SHA256, "signed": artifact.UpdaterSignature != "",
				})
			}
			writeJSON(response, http.StatusOK, map[string]any{
				"channel": release.Channel, "platform": release.Platform, "available": true,
				"version": release.Version, "url": release.URL, "sha256": release.SHA256, "signed": release.Signature != "",
				"message": message, "publishedAt": release.PublishedAt, "artifacts": artifacts,
				"supportedWindows": supported, "rollbackNotice": release.RollbackNotice,
				"releaseNotesUrl": release.ReleaseNotesURL, "signingKeyId": release.SigningKeyID,
			})
			return
		}
	}
	if platform == "linux" {
		writeJSON(response, http.StatusOK, product.LatestLinuxRelease())
		return
	}
	writeJSON(response, http.StatusOK, product.LatestWindowsRelease())
}

func (a *api) projectActivity(response http.ResponseWriter, request *http.Request) {
	if a.config.ProjectActivity == nil {
		writeError(response, http.StatusServiceUnavailable, "project_activity_unavailable", "Project activity has not been counted yet.")
		return
	}
	snapshot, ok := a.config.ProjectActivity.Snapshot()
	if !ok {
		writeError(response, http.StatusServiceUnavailable, "project_activity_unavailable", "Project activity has not been counted yet.")
		return
	}
	response.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(response, http.StatusOK, snapshot)
}

func (a *api) boundaries(response http.ResponseWriter, request *http.Request) {
	writeJSON(response, http.StatusOK, map[string]any{
		"acceptsVaultData":        false,
		"storesVaultData":         false,
		"acceptsVaultCredentials": false,
		"acceptsAccountPassword":  a.config.Accounts != nil,
		"purposes":                []string{"public product metadata", "beta eligibility", "signed download access", "licence metadata", "website sessions", "connected-device management"},
		"prohibitedData":          []string{"vault credentials", "TOTP secrets", "backup codes", "recovery notes", "credential imports", "vault files", "vault keys", "master passwords"},
		"updated":                 securityUpdated,
	})
}

func (a *api) support(response http.ResponseWriter, request *http.Request) {
	writeJSON(response, http.StatusOK, map[string]any{
		"status":              "private-beta",
		"url":                 strings.TrimRight(a.config.WebBaseURL, "/") + "/support",
		"intake":              "/v1/support/requests",
		"attachmentsAccepted": false,
		"receiptEmail":        a.config.EmailSender != nil,
		"message":             "Describe what happened without sending vault files, passwords, TOTP seeds, backup codes, recovery notes, or tokens.",
	})
}

func (a *api) runtimeRegistrationMode(ctx context.Context) string {
	if a.config.Admin != nil {
		if value, err := a.config.Admin.FeatureFlag(ctx, "registration_mode"); err == nil && a.validFeatureFlag("registration_mode", value) {
			return value
		}
		return "closed"
	}
	if a.config.mailTestOrigin() {
		return "closed"
	}
	return a.config.RegistrationMode
}

func (a *api) syncEnabled(ctx context.Context) bool {
	return a.runtimeFlagBool(ctx, "cloud_sync_available", false) && a.config.Sync != nil && syncOwnerPepperUsable(a.config.SyncOwnerPepper)
}

func (a *api) runtimeFlagBool(ctx context.Context, key string, fallback bool) bool {
	if a.config.Admin != nil {
		if value, err := a.config.Admin.FeatureFlag(ctx, key); err == nil {
			return value == "true"
		}
		return false
	}
	return fallback
}

// Fails closed when the admin flag store is unavailable; no-admin mode keeps the configured baseline.
func (a *api) capabilityEnabled(ctx context.Context, key string) bool {
	return a.runtimeFlagBool(ctx, key, a.config.Admin == nil)
}

func splitPublicList(value string) []string {
	parts := strings.FieldsFunc(value, func(character rune) bool { return character == ',' || character == '|' })
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

func artifactName(artifactURL string) string {
	parsed, err := url.Parse(artifactURL)
	if err != nil {
		return ""
	}
	return path.Base(parsed.EscapedPath())
}

func hasDesktopStore(store accounts.Store) bool {
	_, ok := store.(accounts.DesktopStore)
	return ok
}
