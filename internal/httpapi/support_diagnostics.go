package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"usesesame.app/backend/internal/accounts"
)

const (
	diagnosticsFormat                 = "sesame-diagnostics-v1"
	maxDiagnosticsBodyBytes           = 256 * 1024
	maxDiagnosticsEvents              = 2000
	maxAnonymousDiagnosticsEvents     = 500
	diagnosticsAnonymousNetworkLimit  = 10
	diagnosticsAnonymousNetworkWindow = 24 * time.Hour
	maxDiagnosticsDroppedLines        = 100000
	diagnosticsClientLimit            = 3
	diagnosticsClientWindow           = time.Hour
	diagnosticsAccountLimit           = 6
	diagnosticsAccountWindow          = 24 * time.Hour
	diagnosticsFutureAllowance        = 24 * time.Hour
	diagnosticsRefusalCode            = "invalid_diagnostics_report"
	diagnosticsRefusalMessage         = "The diagnostics report was refused."
	diagnosticsUnavailableCode        = "diagnostics_unavailable"
	diagnosticsUnavailableText        = "Diagnostics reports are temporarily unavailable."
	diagnosticsSuspendedMessage       = "This Sesame account is suspended. The desktop connection will resume after the account is restored."
)

var (
	diagnosticsEarliestTimestamp = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	diagnosticsVersionPattern    = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$`)
	diagnosticsSyncStatePattern  = regexp.MustCompile(`^[a-z_]{1,32}$`)
	diagnosticsSessionPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{8,32}$`)
	diagnosticsNamePattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9_.:-]{0,47}$`)
	diagnosticsHexRunPattern     = regexp.MustCompile(`[0-9A-Fa-f]{32,}`)
	diagnosticsLowerBase32Run    = regexp.MustCompile(`[a-z2-7]{16,}`)
	diagnosticsReportKeys        = map[string]bool{"format": true, "appVersion": true, "platform": true, "syncState": true, "droppedLines": true, "events": true}
	diagnosticsEventKeys         = map[string]bool{"timestamp": true, "session": true, "operation": true, "code": true, "level": true, "crashSite": true}
	diagnosticsPlatforms         = map[string]bool{"linux": true, "windows": true, "macos": true}
	diagnosticsLevels            = map[string]bool{"error": true, "warn": true, "info": true}
)

type diagnosticsReportInput struct {
	Format       string                   `json:"format"`
	AppVersion   string                   `json:"appVersion"`
	Platform     string                   `json:"platform"`
	SyncState    *string                  `json:"syncState"`
	DroppedLines *int64                   `json:"droppedLines"`
	Events       *[]diagnosticsEventInput `json:"events"`
}

type diagnosticsEventInput struct {
	Timestamp *int64  `json:"timestamp"`
	Session   string  `json:"session"`
	Operation string  `json:"operation"`
	Code      string  `json:"code"`
	Level     string  `json:"level"`
	CrashSite *uint64 `json:"crashSite"`
}

type diagnosticsSender struct {
	accountID string
	deviceID  string
	tiedBy    string
}

func (a *api) createDiagnosticsReport(response http.ResponseWriter, request *http.Request) {
	if !a.requireAccounts(response) || !a.allowIdentity(response, request, "diagnostics-client", a.clientLimitKey(request), diagnosticsClientLimit, diagnosticsClientWindow) {
		return
	}
	if strings.HasPrefix(strings.ToLower(request.Header.Get("Content-Type")), "multipart/") {
		writeError(response, http.StatusUnsupportedMediaType, "attachments_not_accepted", "Sesame support does not accept attachments.")
		return
	}
	store, ok := a.config.Accounts.(accounts.DiagnosticsReportStore)
	if !ok {
		writeTemporarilyUnavailable(response, diagnosticsUnavailableCode, diagnosticsUnavailableText)
		return
	}
	if !diagnosticsContentType(request.Header.Get("Content-Type")) {
		writeError(response, http.StatusUnsupportedMediaType, "json_required", "Send the diagnostics report as UTF-8 JSON.")
		return
	}
	input, decoded := decodeDiagnosticsReport(response, request)
	if !decoded {
		writeError(response, http.StatusBadRequest, diagnosticsRefusalCode, diagnosticsRefusalMessage)
		return
	}
	report, valid := parseDiagnosticsReport(input, time.Now().UTC())
	if !valid {
		writeError(response, http.StatusBadRequest, diagnosticsRefusalCode, diagnosticsRefusalMessage)
		return
	}
	sender, ok := a.diagnosticsSenderFor(response, request)
	if !ok {
		return
	}
	if sender.accountID == "" {
		if len(report.Events) > maxAnonymousDiagnosticsEvents {
			writeError(response, http.StatusBadRequest, diagnosticsRefusalCode, diagnosticsRefusalMessage)
			return
		}
		if !a.allowIdentity(response, request, "diagnostics-network", diagnosticsNetworkKey(a.clientIP(request)), diagnosticsAnonymousNetworkLimit, diagnosticsAnonymousNetworkWindow) {
			return
		}
	}
	if sender.accountID != "" && !a.allowIdentity(response, request, "diagnostics-account", sender.accountID, diagnosticsAccountLimit, diagnosticsAccountWindow) {
		return
	}
	report.AccountID, report.DeviceID, report.TiedBy = sender.accountID, sender.deviceID, sender.tiedBy
	receipt, err := store.CreateDiagnosticsReport(request.Context(), report)
	var ceiling accounts.DiagnosticsCeilingError
	if errors.As(err, &ceiling) {
		response.Header().Set("Retry-After", strconv.Itoa(max(1, int(ceiling.RetryAfter/time.Second))))
		writeError(response, http.StatusTooManyRequests, "too_many_attempts", "Try again later.")
		return
	}
	if err != nil {
		writeTemporarilyUnavailable(response, diagnosticsUnavailableCode, diagnosticsUnavailableText)
		return
	}
	tied := "none"
	if sender.accountID != "" {
		tied = "account"
	}
	writeJSON(response, http.StatusCreated, map[string]any{"reportCode": receipt.Code, "expiresAt": receipt.ExpiresAt, "tied": tied})
}

func diagnosticsNetworkKey(client string) string {
	address, err := netip.ParseAddr(client)
	if err != nil {
		return client
	}
	address = address.Unmap()
	bits := 56
	if address.Is4() {
		bits = 24
	}
	prefix, err := address.Prefix(bits)
	if err != nil {
		return client
	}
	return prefix.String()
}

func diagnosticsContentType(value string) bool {
	mediaType, parameters, err := mime.ParseMediaType(value)
	if err != nil || mediaType != "application/json" {
		return false
	}
	for name, parameter := range parameters {
		if name != "charset" || !strings.EqualFold(parameter, "utf-8") {
			return false
		}
	}
	return true
}

func decodeDiagnosticsReport(response http.ResponseWriter, request *http.Request) (diagnosticsReportInput, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(response, request.Body, maxDiagnosticsBodyBytes))
	if err != nil || !utf8.Valid(body) || !diagnosticsKeysExact(body) {
		return diagnosticsReportInput{}, false
	}
	var input diagnosticsReportInput
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return diagnosticsReportInput{}, false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return diagnosticsReportInput{}, false
	}
	return input, true
}

type diagnosticsJSONFrame struct {
	object  bool
	allowed map[string]bool
	seen    map[string]bool
	key     string
}

func diagnosticsKeysExact(body []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	var stack []*diagnosticsJSONFrame
	expectKey := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return len(stack) == 0
		}
		if err != nil {
			return false
		}
		var parent *diagnosticsJSONFrame
		if len(stack) > 0 {
			parent = stack[len(stack)-1]
		}
		if parent != nil && parent.object && expectKey {
			if delimiter, ok := token.(json.Delim); ok && delimiter == '}' {
				stack = stack[:len(stack)-1]
				expectKey = len(stack) > 0 && stack[len(stack)-1].object
				continue
			}
			key, ok := token.(string)
			if !ok || !parent.allowed[key] || parent.seen[key] {
				return false
			}
			parent.seen[key] = true
			parent.key = key
			expectKey = false
			continue
		}
		switch token {
		case json.Delim('{'):
			var allowed map[string]bool
			switch {
			case parent == nil:
				allowed = diagnosticsReportKeys
			case !parent.object && parent.key == "events":
				allowed = diagnosticsEventKeys
			default:
				return false
			}
			stack = append(stack, &diagnosticsJSONFrame{object: true, allowed: allowed, seen: map[string]bool{}})
			expectKey = true
		case json.Delim('['):
			key := ""
			if parent != nil && parent.object {
				key = parent.key
			}
			stack = append(stack, &diagnosticsJSONFrame{key: key})
			expectKey = false
		case json.Delim(']'):
			stack = stack[:len(stack)-1]
			expectKey = len(stack) > 0 && stack[len(stack)-1].object
		default:
			expectKey = parent != nil && parent.object
		}
	}
}

func parseDiagnosticsReport(input diagnosticsReportInput, now time.Time) (accounts.DiagnosticsReport, bool) {
	if input.Format != diagnosticsFormat || !diagnosticsVersionPattern.MatchString(input.AppVersion) || !diagnosticsPlatforms[input.Platform] {
		return accounts.DiagnosticsReport{}, false
	}
	report := accounts.DiagnosticsReport{AppVersion: input.AppVersion, Platform: input.Platform}
	if input.SyncState != nil {
		if !diagnosticsSyncStatePattern.MatchString(*input.SyncState) {
			return accounts.DiagnosticsReport{}, false
		}
		report.SyncState = *input.SyncState
	}
	if input.DroppedLines != nil {
		if *input.DroppedLines < 0 || *input.DroppedLines > maxDiagnosticsDroppedLines {
			return accounts.DiagnosticsReport{}, false
		}
		report.DroppedLines = *input.DroppedLines
	}
	if input.Events == nil || len(*input.Events) > maxDiagnosticsEvents {
		return accounts.DiagnosticsReport{}, false
	}
	latest := now.Add(diagnosticsFutureAllowance).Unix()
	report.Events = make([]accounts.DiagnosticsEvent, 0, len(*input.Events))
	for _, event := range *input.Events {
		if event.Timestamp == nil || *event.Timestamp < diagnosticsEarliestTimestamp || *event.Timestamp > latest {
			return accounts.DiagnosticsReport{}, false
		}
		if !diagnosticsSessionPattern.MatchString(event.Session) || !diagnosticsNamePattern.MatchString(event.Operation) ||
			!diagnosticsNamePattern.MatchString(event.Code) || !diagnosticsLevels[event.Level] {
			return accounts.DiagnosticsReport{}, false
		}
		stored := accounts.DiagnosticsEvent{
			Timestamp: *event.Timestamp, Session: event.Session, Operation: event.Operation, Code: event.Code, Level: event.Level,
		}
		if event.CrashSite != nil {
			crashSite := *event.CrashSite
			stored.CrashSite = &crashSite
		}
		report.Events = append(report.Events, stored)
	}
	if diagnosticsValueLooksSecret(report.SyncState) {
		return accounts.DiagnosticsReport{}, false
	}
	for _, event := range report.Events {
		if diagnosticsValueLooksSecret(event.Operation) || diagnosticsValueLooksSecret(event.Code) || diagnosticsValueLooksSecret(event.Session) {
			return accounts.DiagnosticsReport{}, false
		}
	}
	return report, true
}

func diagnosticsValueLooksSecret(value string) bool {
	if value == "" {
		return false
	}
	if containsSecretShapedText(value) || diagnosticsHexRunPattern.MatchString(value) {
		return true
	}
	for _, run := range diagnosticsLowerBase32Run.FindAllString(value, -1) {
		if base32DigitPattern.MatchString(run) {
			return true
		}
	}
	return false
}

func (a *api) diagnosticsSenderFor(response http.ResponseWriter, request *http.Request) (diagnosticsSender, bool) {
	anonymous := diagnosticsSender{tiedBy: accounts.DiagnosticsTiedByNone}
	if request.Header.Get("Origin") == "" {
		token, present := strings.CutPrefix(request.Header.Get("Authorization"), "Sesame ")
		if !present || token == "" {
			return anonymous, true
		}
		store, ok := a.config.Accounts.(accounts.DesktopStore)
		if !ok {
			return anonymous, true
		}
		connection, err := store.DesktopConnectionForToken(request.Context(), accounts.HashSessionToken(token))
		switch {
		case errors.Is(err, accounts.ErrNotFound):
			return anonymous, true
		case err != nil:
			writeTemporarilyUnavailable(response, diagnosticsUnavailableCode, diagnosticsUnavailableText)
			return diagnosticsSender{}, false
		case connection.AccountSuspended:
			writeError(response, http.StatusLocked, "account_suspended", diagnosticsSuspendedMessage)
			return diagnosticsSender{}, false
		}
		return diagnosticsSender{accountID: connection.AccountID, deviceID: connection.DeviceID, tiedBy: accounts.DiagnosticsTiedByDesktop}, true
	}
	cookie, err := request.Cookie(a.sessionCookieName())
	if err != nil || cookie.Value == "" {
		return anonymous, true
	}
	user, err := a.config.Accounts.UserBySession(request.Context(), accounts.HashSessionToken(cookie.Value))
	switch {
	case errors.Is(err, accounts.ErrNotFound):
		return anonymous, true
	case err != nil:
		writeTemporarilyUnavailable(response, diagnosticsUnavailableCode, diagnosticsUnavailableText)
		return diagnosticsSender{}, false
	}
	return diagnosticsSender{accountID: user.ID, tiedBy: accounts.DiagnosticsTiedBySession}, true
}
