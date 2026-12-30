package httpapi

import (
	"net/http"
	"strings"
	"testing"

	"usesesame.app/backend/internal/accounts"
)

const easyPassword = "Password2024!"

func TestEveryWayToSetAPasswordRefusesACommonOne(t *testing.T) {
	env := newUsernameEnv(t, "public", WorkProofOff, true)
	username := uniqueUsername("common")
	visitor := newPreHijackClient(t, env)
	easy := map[string]any{"password": easyPassword}
	expectAnswer(t, "sign up with a username", visitor.request(http.MethodPost, "/v1/auth/register", usernameSignUpBody(username, easy)), http.StatusBadRequest, "common_password")
	if env.accountsNamed(t, username) != 0 {
		t.Fatal("a refused sign-up left an account")
	}
	byEmail := usernameSignUpBody("", easy)
	delete(byEmail, "username")
	byEmail["email"] = env.uniqueEmail("common")
	expectAnswer(t, "sign up with an email address", visitor.request(http.MethodPost, "/v1/auth/register", byEmail), http.StatusBadRequest, "common_password")

	owner := newPreHijackClient(t, env)
	created := env.signUpWithUsername(t, owner, username)
	expectAnswer(t, "change the password", owner.request(http.MethodPost, "/v1/account/password", map[string]any{"currentPassword": ownerPassword, "newPassword": easyPassword}), http.StatusBadRequest, "common_password")
	expectAnswer(t, "set a password", owner.request(http.MethodPost, "/v1/account/password/setup", map[string]any{"newPassword": easyPassword}), http.StatusBadRequest, "common_password")
	expectAnswer(t, "use the recovery code", recoverWithCode(newPreHijackClient(t, env), username, created.RecoveryCode, easyPassword), http.StatusBadRequest, "common_password")
	expectAnswer(t, "the old password after the refusals", newPreHijackClient(t, env).signIn(map[string]any{"username": username, "password": ownerPassword}), http.StatusOK, "")
	expectAnswer(t, "the same recovery code with a better password", recoverWithCode(newPreHijackClient(t, env), username, created.RecoveryCode, ownerReplacementWord), http.StatusOK, "")
}

func TestARefusedCommonPasswordKeepsTheResetLink(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID, email := env.verifiedOwner(t, "common-reset")
	owner := &protectedOwner{client: client, accountID: accountID, email: email}
	link := env.resetLink(t, owner)
	refused := newPreHijackClient(t, env).reset(link, map[string]any{"newPassword": easyPassword})
	expectAnswer(t, "a reset to a common password", refused, http.StatusBadRequest, "common_password")
	if strings.Contains(refused.Body.String(), easyPassword) {
		t.Fatal("the answer repeats the password")
	}
	expectAnswer(t, "the same link with a better password", newPreHijackClient(t, env).reset(link, nil), http.StatusOK, "")
}

func TestAnOldCommonPasswordStillSignsIn(t *testing.T) {
	env := newPreHijackEnv(t)
	client, accountID, email := env.verifiedOwner(t, "common-old")
	hash, err := accounts.HashPassword(easyPassword)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.db.ExecContext(t.Context(), `UPDATE sesame_accounts SET password_hash = $2 WHERE id = $1`, accountID, hash); err != nil {
		t.Fatal(err)
	}
	expectAnswer(t, "sign in", newPreHijackClient(t, env).signIn(map[string]any{"email": email, "password": easyPassword}), http.StatusOK, "")
	expectAnswer(t, "change it", client.request(http.MethodPost, "/v1/account/password", map[string]any{"currentPassword": easyPassword, "newPassword": ownerReplacementWord}), http.StatusOK, "")
}

func TestAnAdminCannotChooseACommonPassword(t *testing.T) {
	env := newAdminStepUpEnv(t)
	setup := map[string]any{"token": strings.Repeat("a", 43), "password": easyPassword, "code": "123456"}
	response := adminSessionRequest(t, env, "", http.MethodPost, "/v1/admin/auth/setup/complete", setup)
	expectAnswer(t, "finish admin setup", response, http.StatusBadRequest, "common_password")
}
