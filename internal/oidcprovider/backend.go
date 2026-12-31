package oidcprovider

import (
	"context"
	"time"
)

type AccountSnapshot struct {
	ID                 string
	Username           string
	Email              string
	EmailVerified      bool
	Suspended          bool
	SecurityGeneration int64
	ActiveProducts     []string
}

type AuthRequestRecord struct {
	ID                  string
	ClientID            string
	RedirectURI         string
	State               string
	Nonce               string
	Scopes              []string
	CodeChallenge       string
	CodeChallengeMethod string
	AccountID           string
	SessionID           string
	SecurityGeneration  int64
	AuthTime            time.Time
	Done                bool
	CodeIssued          bool
	CodeRedeemed        bool
	RedemptionToken     string
	ReplayDetected      bool
	RequestedAt         time.Time
	ExpiresAt           time.Time
}

type RefreshTokenRecord struct {
	ID                 string
	FamilyID           string
	AuthRequestID      string
	TokenHash          []byte
	AccountID          string
	SessionID          string
	ClientID           string
	SecurityGeneration int64
	Scopes             []string
	AuthTime           time.Time
	ExpiresAt          time.Time
	AbsoluteExpiresAt  time.Time
}

type AccessTokenRecord struct {
	ID                 string
	FamilyID           string
	AuthRequestID      string
	AccountID          string
	SessionID          string
	ClientID           string
	SecurityGeneration int64
	Scopes             []string
	AuthTime           time.Time
	ExpiresAt          time.Time
}

type Backend interface {
	Ping(context.Context) error
	CreateAuthRequest(context.Context, AuthRequestRecord) error
	GetAuthRequestByID(context.Context, string, time.Time) (AuthRequestRecord, error)
	ApproveAuthRequest(context.Context, string, string, string, int64, time.Time, time.Time) (AuthRequestRecord, error)
	VerifyCallbackSession(context.Context, string, string, string, int64, time.Time) error
	SaveAuthCode(context.Context, string, []byte, time.Time) error
	LookupAuthRequestByCode(context.Context, []byte, string, time.Time) (AuthRequestRecord, bool, error)
	RedeemAuthCodeAndIssueTokens(context.Context, string, string, AccessTokenRecord, *RefreshTokenRecord, time.Time) error
	LookupRefreshToken(context.Context, []byte, time.Time) (RefreshTokenRecord, bool, error)
	RotateRefreshTokenAndIssueAccess(context.Context, []byte, RefreshTokenRecord, AccessTokenRecord, time.Time) error
	LookupActiveAccessToken(context.Context, string, time.Time) (AccessTokenRecord, AccountSnapshot, error)
	SessionHasOpenedClient(context.Context, string, string) (bool, error)
	LookupAccountSnapshot(context.Context, string, time.Time) (AccountSnapshot, error)
	RevokeToken(context.Context, string, string, []byte, time.Time) error
	RevokeAccountClientTokens(context.Context, string, string, time.Time) error
}
