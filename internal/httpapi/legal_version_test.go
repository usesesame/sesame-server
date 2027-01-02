package httpapi

import (
	"fmt"
	"net/http"
	"testing"
)

const publishedLegalVersion = "2027-01-02"

func TestTheServerRecordsThePublishedPolicyVersion(t *testing.T) {
	if termsVersion != publishedLegalVersion || privacyVersion != publishedLegalVersion {
		t.Fatalf("server records terms %s and privacy %s, want the published %s", termsVersion, privacyVersion, publishedLegalVersion)
	}
}

func TestRegistrationRecordsOnlyThePublishedPolicyVersion(t *testing.T) {
	store := &enumerationStoreStub{}
	handler := newEnumerationAPI(store, &recordingEmailSender{}, "public")
	for index, version := range []string{"2026-08-18", "2026-09-14", "2026-12-03", "2026-12-06", "2026-12-30", ""} {
		body := fmt.Sprintf(`{"email":"legal-old-%d@example.invalid","password":%q,"termsAccepted":true,"termsVersion":%q,"privacyAcknowledged":true,"privacyVersion":%q}`,
			index, enumerationPassword, version, version)
		response := registerRequest(handler, fmt.Sprintf("10.250.9.%d:40000", index+1), body)
		if response.Code != http.StatusBadRequest || errorCode(t, response) != "legal_documents_not_accepted" {
			t.Fatalf("registration with version %q = %d %s, want legal_documents_not_accepted", version, response.Code, response.Body.String())
		}
	}
	if len(store.registrations) != 0 {
		t.Fatalf("old versions created %d registrations", len(store.registrations))
	}
	response := registerRequest(handler, "10.250.9.9:40000", registrationBody("legal-current@example.invalid", ""))
	if response.Code != http.StatusCreated && response.Code != http.StatusAccepted {
		t.Fatalf("registration with the published version = %d %s", response.Code, response.Body.String())
	}
	if len(store.registrations) != 1 || store.registrations[0].TermsVersion != publishedLegalVersion || store.registrations[0].PrivacyVersion != publishedLegalVersion {
		t.Fatalf("registrations = %+v, want one at %s", store.registrations, publishedLegalVersion)
	}
}
